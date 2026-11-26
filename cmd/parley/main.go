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
	"net"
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

// secret reads a setting from NAME, or from the file named by NAME_FILE (for
// Docker and Portainer secrets). Setting both is an error, as is an unreadable
// or empty file, so a typo can never silently fall back to an empty secret.
func secret(get func(string) string, name string) (string, error) {
	plain, file := get(name), get(name+"_FILE")
	switch {
	case plain != "" && file != "":
		return "", errors.New(name + " and " + name + "_FILE are both set")
	case file != "":
		b, err := os.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("%s_FILE: %w", name, err)
		}
		v := strings.TrimSpace(string(b))
		if v == "" {
			return "", errors.New(name + "_FILE is empty")
		}
		return v, nil
	}
	return plain, nil
}

func loadConfig(get func(string) string) (config, error) {
	c := config{DB: get("PARLEY_DB"), Addr: get("PARLEY_ADDR"), BaseURL: strings.TrimRight(get("PARLEY_BASE_URL"), "/")}
	var err error
	if c.APIKey, err = secret(get, "RESEND_API_KEY"); err != nil {
		return c, err
	}
	if c.WebhookSecret, err = secret(get, "RESEND_WEBHOOK_SECRET"); err != nil {
		return c, err
	}
	if c.DB == "" {
		c.DB = "parley.db"
	}
	if c.Addr == "" {
		c.Addr = "127.0.0.1:8080"
	}
	for _, r := range []struct{ name, v string }{{"RESEND_API_KEY", c.APIKey}, {"RESEND_WEBHOOK_SECRET", c.WebhookSecret}, {"PARLEY_BASE_URL", c.BaseURL}} {
		if r.v == "" {
			return c, errors.New(r.name + " is required")
		}
	}
	return c, nil
}

// probeAddr turns a listen address into one a local health check can dial.
func probeAddr(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return listen
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// healthcheck is what the container's HEALTHCHECK runs: the runtime image has
// no curl, so the binary probes itself.
func healthcheck(addr string) error {
	cl := &http.Client{Timeout: 3 * time.Second}
	resp, err := cl.Get("http://" + addr + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health check: status %d", resp.StatusCode)
	}
	return nil
}

// version is set at build time: -ldflags "-X main.version=1.2.3".
var version = "dev"

func newID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic(err) // no entropy: nothing safe to do
	}
	return hex.EncodeToString(b)
}

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version":
			fmt.Println("parley", version)
			return
		case "healthcheck":
			addr := os.Getenv("PARLEY_ADDR")
			if addr == "" {
				addr = "127.0.0.1:8080"
			}
			if err := healthcheck(probeAddr(addr)); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		case "serve":
		default:
			fmt.Fprintln(os.Stderr, "usage: parley [serve|version|healthcheck]")
			os.Exit(2)
		}
	}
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
	mux.Handle("/healthz", httpd.Healthz())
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
	log.Info("listening", "addr", c.Addr, "version", version)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
