package httpd

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/grantstephens/parley/listcore"
)

// fakeSiteverify stands in for Cloudflare: it accepts one secret and one token
// and records what it was asked.
type fakeSiteverify struct {
	*httptest.Server
	mu    sync.Mutex
	calls []url.Values
}

func newFakeSiteverify(t *testing.T, secret, goodToken string) *fakeSiteverify {
	t.Helper()
	f := &fakeSiteverify{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		f.mu.Lock()
		f.calls = append(f.calls, r.PostForm)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.PostForm.Get("secret") != secret:
			w.Write([]byte(`{"success":false,"error-codes":["invalid-input-secret"]}`))
		case r.PostForm.Get("response") == goodToken:
			w.Write([]byte(`{"success":true}`))
		default:
			w.Write([]byte(`{"success":false,"error-codes":["invalid-input-response"]}`))
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeSiteverify) seen() []url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]url.Values(nil), f.calls...)
}

func TestTurnstileGatesTheSignupForm(t *testing.T) {
	cf := newFakeSiteverify(t, "s3cret", "good-token")
	f := newSfxWith(t, listcore.JoinOpen, "CF-Connecting-IP", &Turnstile{Secret: "s3cret", VerifyURL: cf.URL})

	t.Run("a good token gets through, with the visitor's address passed on", func(t *testing.T) {
		w := f.subscribe("ok@example.org", turnstileField, "good-token")
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/lists/allotments/check-email" {
			t.Fatalf("got %d %q", w.Code, w.Header().Get("Location"))
		}
		if len(f.fk.Sent()) != 1 {
			t.Fatalf("want one confirmation mail, got %d", len(f.fk.Sent()))
		}
		calls := cf.seen()
		if len(calls) != 1 || calls[0].Get("secret") != "s3cret" || calls[0].Get("response") != "good-token" {
			t.Fatalf("siteverify saw %v", calls)
		}
	})

	t.Run("no token, a wrong token and a stray token are all refused and send nothing", func(t *testing.T) {
		before := len(f.fk.Sent())
		for name, extra := range map[string][]string{
			"missing": nil,
			"wrong":   {turnstileField, "made-up"},
			"blank":   {turnstileField, "   "},
		} {
			w := f.subscribe("victim-"+name+"@example.org", extra...)
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "a person") {
				t.Errorf("%s: got %d %.200s", name, w.Code, w.Body.String())
			}
		}
		if got := len(f.fk.Sent()); got != before {
			t.Fatalf("a refused sign-up sent mail: %d -> %d", before, got)
		}
	})

	t.Run("the hidden field is answered like success, without asking Cloudflare, and sends nothing", func(t *testing.T) {
		before, calls := len(f.fk.Sent()), len(cf.seen())
		w := f.subscribe("bot@example.org", "website", "http://spam.example")
		if w.Code != http.StatusSeeOther {
			t.Fatalf("got %d", w.Code)
		}
		if len(f.fk.Sent()) != before || len(cf.seen()) != calls {
			t.Fatalf("honeypot hit sent mail or called Cloudflare")
		}
	})
}

func TestTurnstileRemoteIPIsTheTrustedHeader(t *testing.T) {
	cf := newFakeSiteverify(t, "s3cret", "good-token")
	f := newSfxWith(t, listcore.JoinOpen, "CF-Connecting-IP", &Turnstile{Secret: "s3cret", VerifyURL: cf.URL})
	v := url.Values{"email": {"a@example.org"}, "consent": {"1"}, turnstileField: {"good-token"}}
	f.do("POST", "/lists/allotments/subscribe", v.Encode(), "CF-Connecting-IP", "203.0.113.9")
	calls := cf.seen()
	if len(calls) != 1 || calls[0].Get("remoteip") != "203.0.113.9" {
		t.Fatalf("siteverify saw %v", calls)
	}
}

func TestTurnstileFailsClosed(t *testing.T) {
	t.Run("Cloudflare unreachable", func(t *testing.T) {
		cf := newFakeSiteverify(t, "s3cret", "good-token")
		url := cf.URL
		cf.Close()
		f := newSfxWith(t, listcore.JoinOpen, "", &Turnstile{Secret: "s3cret", VerifyURL: url})
		w := f.subscribe("a@example.org", turnstileField, "good-token")
		if w.Code != http.StatusBadRequest || len(f.fk.Sent()) != 0 {
			t.Fatalf("got %d, %d mails", w.Code, len(f.fk.Sent()))
		}
	})
	t.Run("a wrong secret refuses everyone", func(t *testing.T) {
		cf := newFakeSiteverify(t, "right-secret", "good-token")
		f := newSfxWith(t, listcore.JoinOpen, "", &Turnstile{Secret: "wrong-secret", VerifyURL: cf.URL})
		w := f.subscribe("a@example.org", turnstileField, "good-token")
		if w.Code != http.StatusBadRequest || len(f.fk.Sent()) != 0 {
			t.Fatalf("got %d, %d mails", w.Code, len(f.fk.Sent()))
		}
	})
	t.Run("an unreadable answer", func(t *testing.T) {
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("<html>")) }))
		t.Cleanup(bad.Close)
		ok, err := (&Turnstile{Secret: "s", VerifyURL: bad.URL}).Verify(t.Context(), "tok", "")
		if ok || err == nil {
			t.Fatalf("got ok=%v err=%v", ok, err)
		}
	})
}

func TestSignupIsUnchangedWithoutTurnstile(t *testing.T) {
	f := newSfx(t, listcore.JoinOpen, "")
	if w := f.subscribe("a@example.org"); w.Code != http.StatusSeeOther || len(f.fk.Sent()) != 1 {
		t.Fatalf("got %d, %d mails", w.Code, len(f.fk.Sent()))
	}
}

func TestEmbedSnippetCarriesTheWidgetOnlyWhenTurnstileIsOn(t *testing.T) {
	off := embedSnippet("https://lists.example.org", "club", false, "", "", nil)
	if strings.Contains(off, "turnstile") {
		t.Fatalf("snippet mentions turnstile when it is off:\n%s", off)
	}
	on := embedSnippet("https://lists.example.org", "club", true, "0xKEY", "", nil)
	for _, want := range []string{`class="cf-turnstile" data-sitekey="0xKEY"`, "challenges.cloudflare.com/turnstile/v0/api.js", `action="https://lists.example.org/lists/club/subscribe"`} {
		if !strings.Contains(on, want) {
			t.Errorf("snippet lacks %q:\n%s", want, on)
		}
	}
	if !strings.Contains(embedSnippet("https://x", "club", true, "", "", nil), "YOUR_TURNSTILE_SITE_KEY") {
		t.Error("no placeholder when the site key is not configured")
	}
}
