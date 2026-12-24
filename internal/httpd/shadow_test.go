package httpd

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/grantstephens/parley/listcore"
)

// fakeShadow records what it was sent and answers siteverify with reply.
type fakeShadow struct {
	*httptest.Server
	mu           sync.Mutex
	checks, outs []url.Values
}

func newFakeShadow(t *testing.T, reply http.HandlerFunc) *fakeShadow {
	t.Helper()
	f := &fakeShadow{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.URL.Path {
		case "/__shadow/turnstile/v0/siteverify":
			f.checks = append(f.checks, r.PostForm)
			f.mu.Unlock()
			reply(w, r)
			f.mu.Lock()
		case "/__shadow/turnstile/v0/outcome":
			f.outs = append(f.outs, r.PostForm)
			w.Write([]byte(`{"success":true,"error-codes":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeShadow) seen() (checks, outs []url.Values) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append(checks, f.checks...), append(outs, f.outs...)
}

func (f *fakeShadow) client() *Shadow {
	return &Shadow{URL: f.URL + "/__shadow", SiteKey: "key1", Secret: "shh"}
}

func shadowSfx(t *testing.T, policy listcore.JoinPolicy, sh *Shadow) *sfx {
	t.Helper()
	f := newSfx(t, policy, "")
	h, err := NewSite(Site{J: f.joiner, Shadow: sh})
	if err != nil {
		t.Fatal(err)
	}
	f.h = h
	return f
}

func TestShadowNeverChangesTheSignupAnswer(t *testing.T) {
	plain := newSfx(t, listcore.JoinOpen, "")
	want := plain.subscribe("a@example.org")

	refuse := newFakeShadow(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"success":false,"error-codes":["invalid-input-response"],"detomate":{"would":"refuse"}}`))
	})
	broken := newFakeShadow(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no", http.StatusBadGateway)
	})
	release := make(chan struct{})
	slow := newFakeShadow(t, func(http.ResponseWriter, *http.Request) { <-release })
	t.Cleanup(func() { close(release) }) // runs before the server's Close
	down := newFakeShadow(t, nil)
	down.Close()

	for name, srv := range map[string]*fakeShadow{"refuses": refuse, "broken": broken, "slow": slow, "down": down} {
		t.Run(name, func(t *testing.T) {
			f := shadowSfx(t, listcore.JoinOpen, srv.client())
			start := time.Now()
			w := f.subscribe("a@example.org")
			if took := time.Since(start); took > 5*time.Second {
				t.Fatalf("took %v", took)
			}
			if w.Code != want.Code || w.Header().Get("Location") != want.Header().Get("Location") || w.Body.String() != want.Body.String() {
				t.Fatalf("got %d %q, want %d %q", w.Code, w.Header().Get("Location"), want.Code, want.Header().Get("Location"))
			}
			if len(f.fk.Sent()) != 1 {
				t.Fatalf("want one mail, got %d", len(f.fk.Sent()))
			}
		})
	}
}

func TestShadowRunIsReportedOnceOnConfirm(t *testing.T) {
	for _, policy := range []listcore.JoinPolicy{listcore.JoinOpen, listcore.JoinApproval} {
		t.Run(string(policy), func(t *testing.T) {
			srv := newFakeShadow(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Write([]byte(`{"success":true,"detomate":{"run":"abc123","would":"refuse"}}`))
			})
			sh := srv.client()
			f := shadowSfx(t, policy, sh)
			f.subscribe("a@example.org", shadowField, "tok")
			path := f.confirmPath()
			f.do("GET", path, "")
			sh.Wait()
			if _, outs := srv.seen(); len(outs) != 0 {
				t.Fatalf("reported before confirming: %v", outs)
			}
			for range 2 {
				if w := f.do("POST", path, ""); w.Code != http.StatusOK {
					t.Fatalf("confirm: %d", w.Code)
				}
			}
			sh.Wait()
			checks, outs := srv.seen()
			if len(checks) != 1 || checks[0].Get("secret") != "shh" || checks[0].Get("response") != "tok" {
				t.Fatalf("checks %v", checks)
			}
			if len(outs) != 1 || outs[0].Get("secret") != "shh" || outs[0].Get("run") != "abc123" || outs[0].Get("outcome") != "real" {
				t.Fatalf("outcomes %v", outs)
			}
		})
	}
}

func TestShadowIsNotAskedAboutTheHoneypot(t *testing.T) {
	srv := newFakeShadow(t, func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`{"success":true}`)) })
	f := shadowSfx(t, listcore.JoinOpen, srv.client())
	f.subscribe("bot@example.org", "website", "spam")
	if checks, _ := srv.seen(); len(checks) != 0 {
		t.Fatalf("checks %v", checks)
	}
}

func TestEmbedSnippetUsesTheConfiguredScripts(t *testing.T) {
	got := embedSnippet("https://lists.example.org", "club", true, "0xKEY", "https://dt.example/turnstile/v0/api.js",
		&Shadow{URL: "https://sh.example/__shadow", SiteKey: "key1"})
	for _, want := range []string{
		`<script src="https://dt.example/turnstile/v0/api.js" async defer></script>`,
		`<div class="detomate" data-sitekey="key1"></div>`,
		`</form>`,
		`<script src="https://sh.example/__shadow/turnstile/v0/api.js?mode=alongside" async defer></script>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("snippet lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "challenges.cloudflare.com") || strings.Index(got, "class=\"detomate\"") > strings.Index(got, "</form>") {
		t.Errorf("wrong snippet:\n%s", got)
	}
}

// TestDetomateInterop runs the real Turnstile check against a running detomate
// with test_keys on: DETOMATE_URL=http://localhost:8092/__shadow go test ./internal/httpd
func TestDetomateInterop(t *testing.T) {
	base := strings.TrimRight(os.Getenv("DETOMATE_URL"), "/")
	if base == "" {
		t.Skip("DETOMATE_URL is not set")
	}
	for _, c := range []struct {
		secret string
		ok     bool
	}{
		{"1x0000000000000000000000000000000AA", true},
		{"2x0000000000000000000000000000000AA", false},
		{"3x0000000000000000000000000000000AA", false},
	} {
		ts := &Turnstile{Secret: c.secret, VerifyURL: base + "/turnstile/v0/siteverify"}
		ok, err := ts.Verify(t.Context(), "XXXX.DUMMY.TOKEN.XXXX", "203.0.113.9")
		if err != nil || ok != c.ok {
			t.Errorf("secret %s…: ok=%v err=%v, want ok=%v", c.secret[:2], ok, err, c.ok)
		}
	}
}
