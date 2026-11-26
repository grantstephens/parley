// Command parley runs the list server: the Resend webhook endpoint and the
// outbox delivery loop.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/grantstephens/parley/internal/httpd"
	"github.com/grantstephens/parley/listcore"
	"github.com/grantstephens/parley/provider/resend"
	"github.com/grantstephens/parley/store/sqlite"
)

type config struct {
	DB, Addr, BaseURL, APIKey, WebhookSecret string
}

func loadConfig(get func(string) string) (config, error) {
	c := config{DB: get("PARLEY_DB"), Addr: get("PARLEY_ADDR"), BaseURL: strings.TrimRight(get("PARLEY_BASE_URL"), "/"),
		APIKey: get("RESEND_API_KEY"), WebhookSecret: get("RESEND_WEBHOOK_SECRET")}
	if c.DB == "" {
		c.DB = "parley.db"
	}
	if c.Addr == "" {
		c.Addr = "127.0.0.1:8080"
	}
	for name, v := range map[string]string{"RESEND_API_KEY": c.APIKey, "RESEND_WEBHOOK_SECRET": c.WebhookSecret, "PARLEY_BASE_URL": c.BaseURL} {
		if v == "" {
			return c, errors.New(name + " is required")
		}
	}
	return c, nil
}

func newID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic(err) // no entropy: nothing safe to do
	}
	return hex.EncodeToString(b)
}

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	c, err := loadConfig(os.Getenv)
	if err != nil {
		return err
	}
	st, err := sqlite.Open(c.DB, time.Now)
	if err != nil {
		return err
	}
	defer st.Close()
	v, err := resend.NewVerifier(c.WebhookSecret, nil)
	if err != nil {
		return err
	}
	rc := resend.Config{APIKey: c.APIKey}
	p := &listcore.Pipeline{
		Store: st, Sender: resend.NewSender(rc), Now: time.Now, NewID: newID, Log: log,
		// Placeholder links: the pages behind them (magic-link unsubscribe and
		// manage) are not built yet and these URLs are not signed.
		Links: func(s listcore.Subscriber) (string, string) {
			return fmt.Sprintf("%s/u/%d", c.BaseURL, s.Member.ID), fmt.Sprintf("%s/m/%d", c.BaseURL, s.Member.ID)
		},
	}
	mux := http.NewServeMux()
	mux.Handle("/webhooks/resend", httpd.NewWebhookHandler(v, resend.NewDecoder(rc, v), p, log))
	srv := &http.Server{Addr: c.Addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if n, err := p.Deliver(ctx, 50); err != nil {
					log.Error("deliver", "err", err)
				} else if n > 0 {
					log.Info("delivered", "sent", n)
				}
			}
		}
	}()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
	}()
	log.Info("listening", "addr", c.Addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
