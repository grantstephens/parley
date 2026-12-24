// Command parley runs the list server: the Resend webhook endpoint and the
// outbox delivery loop.
package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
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
	// LinkKey signs the unsubscribe, manage and confirm links; the previous
	// keys only verify, so the key can be rotated without killing old footers.
	LinkKey         []byte
	LinkKeyPrevious [][]byte
	// TrustHeader names the header the one trusted proxy sets to the visitor's IP.
	TrustHeader string
	// Accent is the optional PARLEY_ACCENT theme colour, normalised to #rrggbb.
	Accent string
	// TurnstileSecret turns on the Cloudflare Turnstile check on the public
	// sign-up form (PARLEY_TURNSTILE_SECRET). TurnstileSiteKey is the widget's
	// public key (PARLEY_TURNSTILE_SITEKEY), used only for the embed snippet in
	// the admin.
	TurnstileSecret, TurnstileSiteKey string
	// TurnstileVerifyURL and TurnstileScriptURL point the check at a
	// Turnstile-compatible service; empty means Cloudflare.
	TurnstileVerifyURL, TurnstileScriptURL string
	// The shadow check runs beside Turnstile and never changes an answer
	// (PARLEY_SHADOW_URL, _SITEKEY, _SECRET: all three or none).
	ShadowURL, ShadowSiteKey, ShadowSecret string
	// The first list is created on first start when the database has none: its
	// address comes from PARLEY_BASE_URL's host (list@host) and its owner from
	// PARLEY_OWNER_EMAIL. Everything else about it is edited in the admin.
	ListAddress, OwnerEmail string
	// BackupDir, when set, is where the server keeps a daily backup of the
	// database (PARLEY_BACKUP_DIR); BackupKeep is how many it keeps.
	BackupDir  string
	BackupKeep int
}

// accentColour normalises an optional PARLEY_ACCENT to #rrggbb, so a typo
// cannot quietly theme a whole installation.
func accentColour(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	v = strings.TrimPrefix(v, "#")
	if len(v) != 6 {
		return "", errors.New("PARLEY_ACCENT must be a hex colour like #c8402a")
	}
	for _, r := range v {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return "", errors.New("PARLEY_ACCENT must be a hex colour like #c8402a")
		}
	}
	return "#" + strings.ToLower(v), nil
}

// linkKey decodes a base64 signing key and insists on at least 32 bytes.
func linkKey(name, v string) ([]byte, error) {
	v = strings.TrimSpace(v)
	b, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		if b, err = base64.RawStdEncoding.DecodeString(v); err != nil {
			return nil, fmt.Errorf("%s is not base64 (generate one with: openssl rand -base64 32)", name)
		}
	}
	if len(b) < 32 {
		return nil, fmt.Errorf("%s must decode to at least 32 bytes (generate one with: openssl rand -base64 32)", name)
	}
	return b, nil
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

var siteKeyRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// webURL reads an optional http(s) address. Some end up in the copy-paste HTML,
// so characters that would break out of an attribute are refused.
func webURL(get func(string) string, name string) (string, error) {
	v := strings.TrimSpace(get(name))
	if v == "" {
		return "", nil
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || strings.ContainsAny(v, " \"'<>") {
		return "", errors.New(name + " must be a web address such as https://example.org/path")
	}
	return v, nil
}

func loadConfig(get func(string) string) (config, error) {
	c := config{DB: get("PARLEY_DB"), Addr: get("PARLEY_ADDR"), BaseURL: strings.TrimRight(get("PARLEY_BASE_URL"), "/"),
		TrustHeader: strings.TrimSpace(get("PARLEY_TRUST_PROXY_HEADER"))}
	var err error
	if c.APIKey, err = secret(get, "RESEND_API_KEY"); err != nil {
		return c, err
	}
	if c.WebhookSecret, err = secret(get, "RESEND_WEBHOOK_SECRET"); err != nil {
		return c, err
	}
	rawKey, err := secret(get, "PARLEY_LINK_KEY")
	if err != nil {
		return c, err
	}
	if rawKey == "" {
		return c, errors.New("PARLEY_LINK_KEY is required (generate one with: openssl rand -base64 32)")
	}
	if c.LinkKey, err = linkKey("PARLEY_LINK_KEY", rawKey); err != nil {
		return c, err
	}
	prev, err := secret(get, "PARLEY_LINK_KEY_PREVIOUS")
	if err != nil {
		return c, err
	}
	if prev != "" {
		k, err := linkKey("PARLEY_LINK_KEY_PREVIOUS", prev)
		if err != nil {
			return c, err
		}
		c.LinkKeyPrevious = [][]byte{k}
	}
	if c.DB == "" {
		c.DB = "parley.db"
	}
	if c.Addr == "" {
		c.Addr = "127.0.0.1:8080"
	}
	if c.Accent, err = accentColour(get("PARLEY_ACCENT")); err != nil {
		return c, err
	}
	c.BackupDir = strings.TrimSpace(get("PARLEY_BACKUP_DIR"))
	if c.BackupKeep, err = backupKeep(get("PARLEY_BACKUP_KEEP")); err != nil {
		return c, err
	}
	if c.TurnstileSecret, err = secret(get, "PARLEY_TURNSTILE_SECRET"); err != nil {
		return c, err
	}
	c.TurnstileSecret = strings.TrimSpace(c.TurnstileSecret)
	c.TurnstileSiteKey = strings.TrimSpace(get("PARLEY_TURNSTILE_SITEKEY"))
	if c.TurnstileSiteKey != "" && c.TurnstileSecret == "" {
		return c, errors.New("PARLEY_TURNSTILE_SITEKEY is set but PARLEY_TURNSTILE_SECRET is not")
	}
	if c.TurnstileVerifyURL, err = webURL(get, "PARLEY_TURNSTILE_VERIFY_URL"); err != nil {
		return c, err
	}
	if c.TurnstileScriptURL, err = webURL(get, "PARLEY_TURNSTILE_SCRIPT_URL"); err != nil {
		return c, err
	}
	if c.ShadowURL, err = webURL(get, "PARLEY_SHADOW_URL"); err != nil {
		return c, err
	}
	c.ShadowURL = strings.TrimRight(c.ShadowURL, "/")
	c.ShadowSiteKey = strings.TrimSpace(get("PARLEY_SHADOW_SITEKEY"))
	if c.ShadowSecret, err = secret(get, "PARLEY_SHADOW_SECRET"); err != nil {
		return c, err
	}
	c.ShadowSecret = strings.TrimSpace(c.ShadowSecret)
	if (c.ShadowURL == "") != (c.ShadowSiteKey == "") || (c.ShadowURL == "") != (c.ShadowSecret == "") {
		return c, errors.New("PARLEY_SHADOW_URL, PARLEY_SHADOW_SITEKEY and PARLEY_SHADOW_SECRET must be set together")
	}
	if c.ShadowSiteKey != "" && !siteKeyRe.MatchString(c.ShadowSiteKey) {
		return c, errors.New("PARLEY_SHADOW_SITEKEY must be 1 to 64 letters, digits, - or _")
	}
	for _, r := range []struct{ name, v string }{{"RESEND_API_KEY", c.APIKey}, {"RESEND_WEBHOOK_SECRET", c.WebhookSecret}, {"PARLEY_BASE_URL", c.BaseURL}} {
		if r.v == "" {
			return c, errors.New(r.name + " is required")
		}
	}
	u, err := url.Parse(c.BaseURL)
	if err != nil || u.Hostname() == "" {
		return c, errors.New("PARLEY_BASE_URL must be a web address such as https://lists.example.org")
	}
	// The list's own address starts as list@ the host the service is on, which is
	// where the guide tells people to point their mail; it is edited in Settings.
	c.ListAddress = "list@" + u.Hostname()
	if c.OwnerEmail = strings.TrimSpace(get("PARLEY_OWNER_EMAIL")); c.OwnerEmail != "" {
		if _, ok := listcore.ParseAddress(c.OwnerEmail); !ok {
			return c, errors.New("PARLEY_OWNER_EMAIL is not an email address")
		}
	}
	return c, nil
}

// proxyWarning returns a message when the service is public but no client-IP
// header is configured: behind any proxy the socket peer is the proxy, which
// would make the per-visitor signup limit one global limit.
func proxyWarning(baseURL, trustHeader string) string {
	if trustHeader != "" {
		return ""
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
		return ""
	}
	return "PARLEY_BASE_URL is not a loopback address but PARLEY_TRUST_PROXY_HEADER is not set: behind a proxy every visitor will look like the proxy, so the per-visitor signup limit becomes one global limit. Set it to the header your trusted proxy sets (CF-Connecting-IP behind Cloudflare)."
}

// cliMain runs an administration command against the configured database.
func cliMain(args []string, get func(string) string, out, errw io.Writer) int {
	dbPath := get("PARLEY_DB")
	if dbPath == "" {
		dbPath = "parley.db"
	}
	st, err := sqlite.Open(dbPath, time.Now)
	if err != nil {
		fmt.Fprintln(errw, "parley:", err)
		return 1
	}
	defer st.Close()
	env := cliEnv{Store: st, Now: time.Now}
	if key, err := secret(get, "RESEND_API_KEY"); err != nil {
		fmt.Fprintln(errw, "parley:", err)
		return 1
	} else if key != "" {
		env.Sender = resend.NewSender(resend.Config{APIKey: key, UserAgent: userAgent()})
	}
	return runCLI(args, env, out, errw)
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

// userAgent identifies this build to Resend, e.g. "parley/0.3.2".
func userAgent() string { return "parley/" + version }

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
		case "backup":
			os.Exit(backupMain(os.Args[2:], os.Getenv, os.Stdout, os.Stderr))
		case "list", "member", "setup":
			os.Exit(cliMain(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
		case "serve":
		default:
			fmt.Fprintln(os.Stderr, "usage: parley [serve|version|healthcheck|backup [file]|setup ...|list ...|member ...]")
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
	if err := bootstrapList(context.Background(), st, c, log); err != nil {
		return err
	}
	v, err := resend.NewVerifier(c.WebhookSecret, nil)
	if err != nil {
		return err
	}
	rc := resend.Config{APIKey: c.APIKey, UserAgent: userAgent()}
	sender := resend.NewSender(rc)
	signer, err := listcore.NewSigner(c.LinkKey, c.LinkKeyPrevious, time.Now)
	if err != nil {
		return err
	}
	clock := time.Now
	limiter := listcore.NewLimiter(clock)
	p := &listcore.Pipeline{
		Store: st, Sender: sender, Now: clock, NewID: newID, Log: log,
		Links: signer.Links(c.BaseURL),
	}
	joiner := &listcore.Joiner{Store: st, Sender: sender, Signer: signer, Limiter: limiter,
		Now: clock, BaseURL: c.BaseURL, Log: log, Async: true}
	defer joiner.Wait()
	auth := &listcore.Auth{Store: st, Sender: sender, Signer: signer, Limiter: limiter, Now: clock, BaseURL: c.BaseURL, Log: log, Async: true}
	defer auth.Wait()
	passkeys, err := listcore.NewPasskeys(st, auth, limiter, c.BaseURL)
	if err != nil {
		// Not an error: passkeys need an https address, and the emailed link
		// does everything without them.
		log.Info("passkeys are off", "why", err.Error())
		passkeys = nil
	} else {
		passkeys.Now, passkeys.Log = clock, log
	}
	twoFactor := listcore.NewTwoFactor(st, auth, passkeys, limiter, c.BaseURL)
	twoFactor.Now, twoFactor.Log = clock, log
	digester := &listcore.Digester{Store: st, Sender: sender, Links: signer.Links(c.BaseURL), Now: clock, BaseURL: c.BaseURL, Log: log}
	moderator := &listcore.Moderator{Store: st, Sender: sender, Now: clock, BaseURL: c.BaseURL, Log: log}
	admin := &listcore.Admin{Store: st, Sender: sender, Signer: signer, Now: clock, BaseURL: c.BaseURL, Log: log, Limiter: limiter}
	app := &httpd.App{
		Auth: auth, Joiner: joiner, Digest: digester, Mod: moderator, Store: st, BaseURL: c.BaseURL, Log: log,
		Admin:   admin,
		Account: sender, Passkeys: passkeys, TwoFactor: twoFactor,
		Setup: listcore.SetupInfo{BaseURL: c.BaseURL, TrustHeader: c.TrustHeader,
			APIKeySet: c.APIKey != "", WebhookSecretSet: c.WebhookSecret != "",
			LinkKeySet: len(c.LinkKey) > 0, LinkKeyPreviousSet: len(c.LinkKeyPrevious) > 0},
	}
	var turnstile *httpd.Turnstile
	if c.TurnstileSecret != "" {
		turnstile = &httpd.Turnstile{Secret: c.TurnstileSecret, VerifyURL: c.TurnstileVerifyURL}
		log.Info("the sign-up form needs a Turnstile check")
	}
	var shadow *httpd.Shadow
	if c.ShadowURL != "" {
		shadow = &httpd.Shadow{URL: c.ShadowURL, SiteKey: c.ShadowSiteKey, Secret: c.ShadowSecret, Log: log}
		defer shadow.Wait()
		log.Info("the sign-up form is also checked in shadow; nothing is refused by it", "url", c.ShadowURL)
	}
	site, err := httpd.NewSite(httpd.Site{J: joiner, TrustHeader: c.TrustHeader, Log: log, App: app, Accent: c.Accent,
		Turnstile: turnstile, TurnstileSiteKey: c.TurnstileSiteKey,
		TurnstileScriptURL: c.TurnstileScriptURL, Shadow: shadow})
	if err != nil {
		return err
	}
	if w := proxyWarning(c.BaseURL, c.TrustHeader); w != "" {
		log.Warn(w)
	}
	mux := http.NewServeMux()
	mux.Handle("/healthz", httpd.Healthz())
	mux.Handle("/webhooks/resend", httpd.NewWebhookHandler(v, resend.NewDecoder(rc, v), p, log))
	mux.Handle("/", site)
	srv := &http.Server{Addr: c.Addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 32 << 10}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go runJobs(ctx, log, jobs{
		deliver: func(ctx context.Context) {
			if n, err := p.Deliver(ctx, 50); err != nil {
				log.Error("deliver", "err", err)
			} else if n > 0 {
				log.Info("delivered", "sent", n)
			}
		},
		minute: func(ctx context.Context) {
			if n, err := digester.Run(ctx); err != nil {
				log.Error("digests", "err", err)
			} else if n > 0 {
				log.Info("digests sent", "n", n)
			}
			if n, err := admin.NotifyApprovals(ctx); err != nil {
				log.Error("approval alerts", "err", err)
			} else if n > 0 {
				log.Info("approval alerts sent", "n", n)
			}
			if n, err := admin.NotifyDeliveryProblems(ctx); err != nil {
				log.Error("delivery alerts", "err", err)
			} else if n > 0 {
				log.Info("delivery alerts sent", "n", n)
			}
			if n, err := moderator.Notify(ctx); err != nil {
				log.Error("moderator notices", "err", err)
			} else if n > 0 {
				log.Info("moderator notices sent", "n", n)
			}
		},
		hour: func(ctx context.Context) {
			if c.BackupDir != "" {
				if err := runBackup(ctx, st, c.BackupDir, c.BackupKeep, time.Now(), log); err != nil {
					log.Error("daily backup failed", "err", err)
				}
			}
			if n, err := moderator.Purge(ctx); err != nil {
				log.Error("purge held posts", "err", err)
			} else if n > 0 {
				log.Info("expired held posts deleted", "n", n)
			}
			if err := st.PurgeExpired(ctx); err != nil {
				log.Error("purge sessions", "err", err)
			}
		},
	})
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
	}()
	if u, err := url.Parse(c.BaseURL); err == nil && u.Scheme != "https" && u.Hostname() != "localhost" && !net.ParseIP(u.Hostname()).IsLoopback() {
		log.Warn("PARLEY_BASE_URL is not https: cookies lose their Secure flag and sign-in links travel in clear", "base_url", c.BaseURL)
	}
	log.Info("listening", "addr", c.Addr, "version", version)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// jobs are the periodic tasks: the outbox every few seconds, digests and
// moderator notices every minute, clean-up every hour.
type jobs struct{ deliver, minute, hour func(context.Context) }

func runJobs(ctx context.Context, log *slog.Logger, j jobs) {
	fast, min, hr := time.NewTicker(5*time.Second), time.NewTicker(time.Minute), time.NewTicker(time.Hour)
	defer fast.Stop()
	defer min.Stop()
	defer hr.Stop()
	// Run the slow jobs once at start, so a restart after downtime catches up
	// (a missed digest goes out on recovery; the cursor makes that safe).
	j.minute(ctx)
	j.hour(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-fast.C:
			j.deliver(ctx)
		case <-min.C:
			j.minute(ctx)
		case <-hr.C:
			j.hour(ctx)
		}
	}
}
