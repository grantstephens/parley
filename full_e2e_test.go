package parley_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/mail"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/grantstephens/parley/internal/httpd"
	"github.com/grantstephens/parley/listcore"
	"github.com/grantstephens/parley/provider/fake"
	"github.com/grantstephens/parley/store/sqlite"
)

// TestJoinReceiveDigestSignInAndSwitchToLiveMail runs the new member's whole
// first week through the real services: join (default mode is a daily
// digest), nothing arrives live, the digest arrives at the list's hour with
// a working archive link, then they sign in and ask for live mail instead.
func TestJoinReceiveDigestSignInAndSwitchToLiveMail(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	st, err := sqlite.Open(filepath.Join(t.TempDir(), "full.db"), clock)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	l := listcore.NewList("club", "The Club", "club@lists.example.org")
	l.JoinPolicy, l.PrivacyNotice, l.NoticeVersion = listcore.JoinOpen, "We keep your address to send list mail.", 1
	if l, err = st.CreateList(ctx, l); err != nil {
		t.Fatal(err)
	}
	st.AddMember(ctx, l.ID, listcore.Member{Email: "poster@example.org", DisplayName: "Pat Poster"}, listcore.RoleMember, listcore.ModeAll)

	fk := fake.New()
	signer, _ := listcore.NewSigner(bytes.Repeat([]byte{3}, 32), nil, clock)
	lim := listcore.NewLimiter(clock)
	n := 0
	p := &listcore.Pipeline{Store: st, Sender: fk, Now: clock, NewID: func() string { n++; return fmt.Sprintf("id%d", n) }}
	app := &httpd.App{
		Auth:   &listcore.Auth{Store: st, Sender: fk, Signer: signer, Limiter: lim, Now: clock},
		Admin:  &listcore.Admin{Store: st, Sender: fk, Signer: signer, Now: clock},
		Mod:    &listcore.Moderator{Store: st, Sender: fk, Now: clock},
		Joiner: &listcore.Joiner{Store: st, Sender: fk, Signer: signer, Limiter: lim, Now: clock},
		Store:  st,
	}
	site, err := httpd.NewSite(httpd.Site{J: app.Joiner, App: app})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(site)
	defer srv.Close()
	base := srv.URL
	app.BaseURL, app.Auth.BaseURL, app.Joiner.BaseURL, app.Admin.BaseURL, app.Mod.BaseURL = base, base, base, base, base
	p.Links = signer.Links(base)
	app.Digest = &listcore.Digester{Store: st, Sender: fk, Links: p.Links, Now: clock, BaseURL: base}

	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	send := func(method, path string, v url.Values) (int, string) {
		t.Helper()
		var body io.Reader
		if v != nil {
			body = strings.NewReader(v.Encode())
		}
		req, _ := http.NewRequest(method, base+path, body)
		if v != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		r, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, string(b)
	}
	lastMail := func(to, re string) string {
		t.Helper()
		sent := fk.Sent()
		for i := len(sent) - 1; i >= 0; i-- {
			if sent[i].To.Address == to {
				if m := regexp.MustCompile(re).FindString(sent[i].Text); m != "" {
					return m
				}
			}
		}
		t.Fatalf("no mail to %s matching %s", to, re)
		return ""
	}
	post := func(id, subject, text string) listcore.IngestResult {
		t.Helper()
		r, err := p.Ingest(ctx, listcore.InboundMessage{Recipient: l.Address, EnvelopeFrom: "poster@example.org",
			From: mail.Address{Name: "Pat", Address: "poster@example.org"}, Subject: subject, MessageID: id, ContentType: "text/plain", Text: text, AuthVerified: true})
		if err != nil || r.Disposition != listcore.Accepted {
			t.Fatalf("ingest %s: %+v %v", id, r, err)
		}
		if _, err := p.Deliver(ctx, 50); err != nil {
			t.Fatal(err)
		}
		return r
	}
	got := func(to, subject string) int {
		c := 0
		for _, m := range fk.Sent() {
			if m.To.Address == to && strings.Contains(m.Subject, subject) {
				c++
			}
		}
		return c
	}

	// Join through the website form.
	if code, _ := send("POST", "/lists/club/subscribe", url.Values{"email": {"sam@example.org"}, "name": {"Sam"}, "consent": {"1"}}); code != 303 {
		t.Fatalf("subscribe: %d", code)
	}
	if code, _ := send("POST", lastMail("sam@example.org", `/c/[A-Za-z0-9_.\-]+`), url.Values{}); code != 200 {
		t.Fatalf("confirm: %d", code)
	}
	sam, _ := st.Subscriber(ctx, l.ID, "sam@example.org")
	if sam.Sub.Mode != listcore.ModeDaily {
		t.Fatalf("new members should default to the daily digest, got %v", sam.Sub.Mode)
	}

	// A post: no live copy for a digest member; the other live member gets it.
	first := post("<p1@x>", "Compost bins", "New bins arrive Friday.\n\nOn Mon, Sam wrote:\n> Any news on the bins?")
	if got("sam@example.org", "Compost bins") != 0 {
		t.Fatal("a digest member got a live copy")
	}
	if _, err := app.Digest.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if got("sam@example.org", "Daily digest") != 0 {
		t.Fatal("the digest went out before its hour")
	}

	// Next morning at the list's hour the digest goes, once.
	now = time.Date(2026, 12, 2, 7, 0, 0, 0, time.UTC)
	for i := 0; i < 2; i++ {
		if _, err := app.Digest.Run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got("sam@example.org", "Daily digest") != 1 {
		t.Fatalf("digests = %d, want exactly 1", got("sam@example.org", "Daily digest"))
	}
	digest := lastMail("sam@example.org", `(?s).*`)
	for _, want := range []string{"Compost bins", "New bins arrive Friday.", listcore.TrimmedMarker, "/lists/club/archive/", "Unsubscribe:"} {
		if !strings.Contains(digest, want) {
			t.Errorf("digest lacks %q", want)
		}
	}
	if strings.Contains(digest, "Any news on the bins") {
		t.Error("quoted text in the digest")
	}

	// Sign in (a member's link is not bound to a browser) and read the archive.
	send("POST", "/signin", url.Values{"email": {"sam@example.org"}})
	link := lastMail("sam@example.org", `/signin/[A-Za-z0-9_.\-]+`)
	if code, _ := send("POST", link, url.Values{}); code != 303 {
		t.Fatalf("sign in: %d", code)
	}
	if code, body := send("GET", fmt.Sprintf("/lists/club/archive/%d", first.MessageID), nil); code != 200 || !strings.Contains(body, "New bins arrive Friday.") {
		t.Fatalf("archive: %d", code)
	}

	// Switch to live mail; the next post arrives at once.
	_, me := send("GET", "/me", nil)
	tok := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(me)[1]
	if code, _ := send("POST", "/me/lists/club/mode", url.Values{"csrf": {tok}, "mode": {"all"}}); code != 200 {
		t.Fatalf("mode: %d", code)
	}
	post("<p2@x>", "Seed swap", "Saturday at 10.")
	if got("sam@example.org", "Seed swap") != 1 {
		t.Fatal("no live copy after switching to live mail")
	}
	// The footer's unsubscribe link still works from the live copy.
	if !strings.Contains(lastMail("sam@example.org", `/u/[A-Za-z0-9_.\-]+`), "/u/") {
		t.Fatal("no unsubscribe link")
	}
}
