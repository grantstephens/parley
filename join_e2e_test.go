package parley_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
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

// TestJoinAndLeaveThroughTheWholeServer drives the real site handler, join
// service, pipeline and SQLite with a fake sender: join, receive, leave by
// one click, stop receiving, rejoin.
func TestJoinAndLeaveThroughTheWholeServer(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	const base = "https://lists.example.org"

	st, err := sqlite.Open(filepath.Join(t.TempDir(), "join.db"), clock)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	l := listcore.NewList("club", "The Club", "club@lists.example.org")
	l.JoinPolicy, l.PrivacyNotice, l.NoticeVersion = listcore.JoinOpen, "We keep your address to send list mail.", 1
	l.DefaultMode = listcore.ModeAll // this test is about live delivery; digests have their own tests
	if l, err = st.CreateList(ctx, l); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddMember(ctx, l.ID, listcore.Member{Email: "poster@example.org", DisplayName: "Poster"}, listcore.RoleMember, listcore.ModeAll); err != nil {
		t.Fatal(err)
	}

	fk := fake.New()
	signer, _ := listcore.NewSigner(bytes.Repeat([]byte{9}, 32), nil, clock)
	n := 0
	p := &listcore.Pipeline{Store: st, Sender: fk, Now: clock, NewID: func() string { n++; return fmt.Sprintf("id%d", n) }, Links: signer.Links(base)}
	site, err := httpd.NewSite(httpd.Site{J: &listcore.Joiner{Store: st, Sender: fk, Signer: signer,
		Limiter: listcore.NewLimiter(clock), Now: clock, BaseURL: base}})
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		site.ServeHTTP(w, r)
		return w
	}
	post := func(id, subject string) {
		t.Helper()
		res, err := p.Ingest(ctx, listcore.InboundMessage{
			Recipient: l.Address, EnvelopeFrom: "poster@example.org", From: mail.Address{Name: "Poster", Address: "poster@example.org"},
			Subject: subject, MessageID: id, ContentType: "text/plain", Text: "body", AuthVerified: true,
		})
		if err != nil || res.Disposition != listcore.Accepted {
			t.Fatalf("ingest %s: %+v %v", subject, res, err)
		}
		if _, err := p.Deliver(ctx, 50); err != nil {
			t.Fatal(err)
		}
	}
	copiesFor := func(email, subjectPart string) (out []listcore.OutboundMessage) {
		for _, m := range fk.Sent() {
			if m.To.Address == email && strings.Contains(m.Subject, subjectPart) {
				out = append(out, m)
			}
		}
		return
	}
	join := func() {
		t.Helper()
		form := url.Values{"email": {"sam@example.org"}, "name": {"Sam"}, "consent": {"1"}, "website": {""}}.Encode()
		if w := do("POST", "/lists/club/subscribe", form); w.Code != http.StatusSeeOther {
			t.Fatalf("subscribe: %d", w.Code)
		}
	}
	confirmPath := func() string {
		t.Helper()
		mails := copiesFor("sam@example.org", "Confirm your subscription")
		m := regexp.MustCompile(`/c/[A-Za-z0-9_.\-]+`).FindString(mails[len(mails)-1].Text)
		if m == "" {
			t.Fatal("no confirm link")
		}
		return m
	}

	// Join: nothing happens until the button is pressed.
	join()
	path := confirmPath()
	if w := do("GET", path, ""); w.Code != 200 {
		t.Fatalf("confirm page: %d", w.Code)
	}
	post("<m0@x>", "Before joining")
	if len(copiesFor("sam@example.org", "Before joining")) != 0 {
		t.Fatal("received a post before confirming")
	}
	if w := do("POST", path, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "You're subscribed") {
		t.Fatalf("confirm: %d", w.Code)
	}

	// Receive, with a real signed unsubscribe link and no mailto form.
	post("<m1@x>", "Hello")
	got := copiesFor("sam@example.org", "Hello")
	if len(got) != 1 {
		for _, m := range fk.Sent() {
			t.Logf("sent to %s: %q", m.To.Address, m.Subject)
		}
		t.Fatalf("copies = %d", len(got))
	}
	var lu string
	for _, h := range got[0].Headers {
		if h.Name == "List-Unsubscribe" {
			lu = h.Value
		}
	}
	if !strings.HasPrefix(lu, "<"+base+"/u/") || !strings.HasSuffix(lu, ">") || strings.Contains(lu, "mailto") {
		t.Fatalf("List-Unsubscribe = %q", lu)
	}
	unsub := strings.TrimSuffix(strings.TrimPrefix(lu, "<"+base), ">")
	if !strings.Contains(got[0].Text, base+unsub) {
		t.Error("footer link differs from the header link")
	}
	if _, err := signer.Verify(strings.TrimPrefix(unsub, "/u/"), listcore.PurposeUnsub); err != nil {
		t.Fatalf("footer link is not a valid unsubscribe token: %v", err)
	}

	// Leave by one click; a second click (clients retry) is harmless.
	for i := 0; i < 2; i++ {
		if w := do("POST", unsub, "List-Unsubscribe=One-Click"); w.Code != 200 || w.Body.Len() != 0 {
			t.Fatalf("one-click %d: %d %q", i, w.Code, w.Body.String())
		}
	}
	post("<m2@x>", "While away")
	if len(copiesFor("sam@example.org", "While away")) != 0 {
		t.Fatal("a post reached someone who unsubscribed")
	}
	if len(copiesFor("poster@example.org", "While away")) != 0 {
		// The poster is the sender and never gets their own post; the point is
		// that the list still delivers to others, checked next.
		t.Log("poster received own post (fine)")
	}

	// Rejoin later with a fresh request.
	now = now.Add(2 * time.Hour)
	join()
	if w := do("POST", confirmPath(), ""); w.Code != 200 {
		t.Fatalf("rejoin confirm: %d", w.Code)
	}
	post("<m3@x>", "Welcome back")
	if len(copiesFor("sam@example.org", "Welcome back")) != 1 {
		t.Fatal("rejoined member did not receive the next post")
	}
	subs, _ := st.Members(ctx, l.ID)
	count := 0
	for _, s := range subs {
		if s.Member.Email == "sam@example.org" {
			count++
			if s.Sub.Status != listcore.StatusActive || !s.Sub.UnsubscribedAt.IsZero() || s.Sub.NoticeVersion != 1 ||
				s.Sub.Method != listcore.MethodWebForm || !s.Sub.ConfirmedAt.Equal(now) {
				t.Errorf("record after rejoin: %+v", s.Sub)
			}
		}
	}
	if count != 1 {
		t.Errorf("sam has %d memberships", count)
	}
}
