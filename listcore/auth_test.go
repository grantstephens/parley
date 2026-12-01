package listcore_test

import (
	"bytes"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/grantstephens/parley/listcore"
	"github.com/grantstephens/parley/provider/fake"
)

func (f *fx) auth() (*listcore.Auth, *fake.Sender) {
	fk := fake.New()
	clock := func() time.Time { return *f.now }
	signer, _ := listcore.NewSigner(bytes.Repeat([]byte{4}, 32), nil, clock)
	return &listcore.Auth{Store: f.st, Sender: fk, Signer: signer, Limiter: listcore.NewLimiter(clock), Now: clock, BaseURL: "https://lists.example.org"}, fk
}

var loginLink = regexp.MustCompile(`/signin/([A-Za-z0-9_.\-]+)`)

func tokenFrom(t *testing.T, fk *fake.Sender) string {
	t.Helper()
	sent := fk.Sent()
	if len(sent) == 0 {
		t.Fatal("no mail sent")
	}
	m := loginLink.FindStringSubmatch(sent[len(sent)-1].Text)
	if m == nil {
		t.Fatalf("no link in %q", sent[len(sent)-1].Text)
	}
	return m[1]
}

func TestMemberLoginLinkIsSingleUseAndWorksFromAnyBrowser(t *testing.T) {
	f := newFx(t)
	a, fk := f.auth()
	a.RequestLogin(f.ctx, listcore.LoginRequest{Email: "bob@members.example.org", ClientIP: "1.1.1.1", BindCookie: "browser-a"})
	tok := tokenFrom(t, fk)
	if err := a.LoginView(f.ctx, tok, ""); err != nil {
		t.Fatalf("view from another browser: %v", err)
	}
	id, sess, err := a.Login(f.ctx, tok, "")
	if err != nil || id == "" || sess.MemberID != f.bob.Member.ID {
		t.Fatalf("%v %+v", err, sess)
	}
	if _, _, err := a.Login(f.ctx, tok, ""); !errors.Is(err, listcore.ErrInvalidLink) {
		t.Fatalf("link reused: %v", err)
	}
	p, err := a.Principal(f.ctx, id)
	if err != nil || p.Member.Email != "bob@members.example.org" {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := a.Principal(f.ctx, id+"x"); !errors.Is(err, listcore.ErrNotSignedIn) {
		t.Fatalf("forged session: %v", err)
	}
	a.Logout(f.ctx, id)
	if _, err := a.Principal(f.ctx, id); !errors.Is(err, listcore.ErrNotSignedIn) {
		t.Fatal("logged out session still valid")
	}
}

func TestViewingTheButtonPageDoesNotUseTheLinkUp(t *testing.T) {
	f := newFx(t)
	a, fk := f.auth()
	a.RequestLogin(f.ctx, listcore.LoginRequest{Email: "bob@members.example.org", ClientIP: "1.1.1.1", BindCookie: "b"})
	tok := tokenFrom(t, fk)
	for i := 0; i < 3; i++ { // a mail scanner opening the link
		if err := a.LoginView(f.ctx, tok, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := a.Login(f.ctx, tok, ""); err != nil {
		t.Fatalf("scanner consumed the link: %v", err)
	}
}

func TestStaffLinkNeedsTheBrowserThatAskedForIt(t *testing.T) {
	f := newFx(t)
	a, fk := f.auth()
	a.RequestLogin(f.ctx, listcore.LoginRequest{Email: "dee@members.example.org", ClientIP: "1.1.1.1", BindCookie: "laptop"})
	tok := tokenFrom(t, fk)
	for _, wrong := range []string{"", "phone"} {
		if err := a.LoginView(f.ctx, tok, wrong); !errors.Is(err, listcore.ErrInvalidLink) {
			t.Errorf("bind %q: %v", wrong, err)
		}
		if _, _, err := a.Login(f.ctx, tok, wrong); !errors.Is(err, listcore.ErrInvalidLink) {
			t.Errorf("login with bind %q: %v", wrong, err)
		}
	}
	if _, _, err := a.Login(f.ctx, tok, "laptop"); err != nil {
		t.Fatalf("the right browser: %v", err)
	}
}

func TestLoginLinksExpireAndCannotBeForgedOrSwappedForOtherPurposes(t *testing.T) {
	f := newFx(t)
	a, fk := f.auth()
	a.RequestLogin(f.ctx, listcore.LoginRequest{Email: "bob@members.example.org", ClientIP: "1.1.1.1", BindCookie: "b"})
	tok := tokenFrom(t, fk)
	*f.now = f.now.Add(16 * time.Minute)
	if _, _, err := a.Login(f.ctx, tok, ""); !errors.Is(err, listcore.ErrInvalidLink) {
		t.Fatalf("expired: %v", err)
	}
	unsub := a.Signer.Sign(listcore.Claims{Purpose: listcore.PurposeUnsub, ListID: f.list.ID, MemberID: f.bob.Member.ID})
	if _, _, err := a.Login(f.ctx, unsub, ""); !errors.Is(err, listcore.ErrInvalidLink) {
		t.Fatalf("an unsubscribe link signed in: %v", err)
	}
	if err := a.LoginView(f.ctx, "garbage", ""); !errors.Is(err, listcore.ErrInvalidLink) {
		t.Fatalf("garbage: %v", err)
	}
}

func TestLoginRequestsRevealNothingAndAreRateLimited(t *testing.T) {
	f := newFx(t)
	a, fk := f.auth()
	a.RequestLogin(f.ctx, listcore.LoginRequest{Email: "stranger@elsewhere.example", ClientIP: "2.2.2.2", BindCookie: "b"})
	a.RequestLogin(f.ctx, listcore.LoginRequest{Email: "not an email", ClientIP: "2.2.2.2", BindCookie: "b"})
	if len(fk.Sent()) != 0 {
		t.Fatal("mail to a non-member")
	}
	for i := 0; i < 5; i++ {
		*f.now = f.now.Add(time.Second)
		a.RequestLogin(f.ctx, listcore.LoginRequest{Email: "bob@members.example.org", ClientIP: "3.3.3.3", BindCookie: "b"})
	}
	if n := len(fk.Sent()); n != 3 {
		t.Fatalf("sent %d, want 3 an hour per address", n)
	}
}

func TestSomeoneWhoLeftCannotSignIn(t *testing.T) {
	f := newFx(t)
	a, fk := f.auth()
	f.st.Unsubscribe(f.ctx, f.list.ID, f.bob.Member.ID, listcore.ReasonMember)
	a.RequestLogin(f.ctx, listcore.LoginRequest{Email: "bob@members.example.org", ClientIP: "1.1.1.1", BindCookie: "b"})
	if len(fk.Sent()) != 0 {
		t.Fatal("link sent to someone who left")
	}
}

func TestAccessLevels(t *testing.T) {
	f := newFx(t)
	a, _ := f.auth()
	bob := listcore.Principal{Member: f.bob.Member}
	dee := listcore.Principal{Member: f.dee.Member}
	if _, _, err := a.Access(f.ctx, bob, "council", listcore.LevelMember); err != nil {
		t.Fatalf("member: %v", err)
	}
	if _, _, err := a.Access(f.ctx, bob, "council", listcore.LevelModerator); !errors.Is(err, listcore.ErrForbidden) {
		t.Fatalf("member as moderator: %v", err)
	}
	if _, _, err := a.Access(f.ctx, dee, "council", listcore.LevelModerator); err != nil {
		t.Fatalf("moderator: %v", err)
	}
	if _, _, err := a.Access(f.ctx, dee, "council", listcore.LevelOwner); !errors.Is(err, listcore.ErrForbidden) {
		t.Fatalf("moderator as owner: %v", err)
	}
	if _, _, err := a.Access(f.ctx, dee, "no-such-list", listcore.LevelMember); !errors.Is(err, listcore.ErrForbidden) {
		t.Fatalf("missing list must look the same as no access: %v", err)
	}
	outsider := listcore.Principal{Member: listcore.Member{ID: 9999}}
	if _, _, err := a.Access(f.ctx, outsider, "council", listcore.LevelMember); !errors.Is(err, listcore.ErrForbidden) {
		t.Fatalf("outsider: %v", err)
	}
	f.st.Unsubscribe(f.ctx, f.list.ID, f.dee.Member.ID, listcore.ReasonMember)
	if _, _, err := a.Access(f.ctx, dee, "council", listcore.LevelModerator); !errors.Is(err, listcore.ErrForbidden) {
		t.Fatalf("a moderator who left keeps their rights: %v", err)
	}
}

func TestCSRFTokenMustMatchTheSession(t *testing.T) {
	p := listcore.Principal{Session: listcore.Session{CSRF: "secret"}}
	if !p.CSRFOK("secret") || p.CSRFOK("") || p.CSRFOK("secre") || p.CSRFOK("secretx") {
		t.Fatal("csrf comparison")
	}
}

func TestAlternateAddressNeedsConfirmationFromThatAddress(t *testing.T) {
	f := newFx(t)
	a, fk := f.auth()
	p := listcore.Principal{Member: f.bob.Member}
	if err := a.RequestAlternate(f.ctx, p, "bob.work@corp.example"); err != nil {
		t.Fatal(err)
	}
	sent := fk.Sent()
	if len(sent) != 1 || sent[0].To.Address != "bob.work@corp.example" {
		t.Fatalf("%+v", sent)
	}
	if _, err := f.st.Subscriber(f.ctx, f.list.ID, "bob.work@corp.example"); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatal("alternate active before confirming")
	}
	tok := regexp.MustCompile(`/a/([A-Za-z0-9_.\-]+)`).FindStringSubmatch(sent[0].Text)[1]
	if email, err := a.AlternateView(f.ctx, tok); err != nil || email != "bob.work@corp.example" {
		t.Fatalf("%q %v", email, err)
	}
	if _, err := a.ConfirmAlternate(f.ctx, tok); err != nil {
		t.Fatal(err)
	}
	if s, err := f.st.Subscriber(f.ctx, f.list.ID, "bob.work@corp.example"); err != nil || s.Member.ID != f.bob.Member.ID {
		t.Fatalf("%+v %v", s, err)
	}
	if err := a.RequestAlternate(f.ctx, p, "x"); err == nil {
		t.Fatal("accepted a bad address")
	}
	if _, err := a.ConfirmAlternate(f.ctx, "junk"); !errors.Is(err, listcore.ErrInvalidLink) {
		t.Fatalf("%v", err)
	}
	// An address that already belongs to another member cannot be claimed.
	tok2 := a.Signer.Sign(listcore.Claims{Purpose: listcore.PurposeAlt, MemberID: f.jane.Member.ID, Email: "bob@members.example.org", Expires: f.now.Add(time.Hour)})
	if _, err := a.ConfirmAlternate(f.ctx, tok2); !errors.Is(err, listcore.ErrInvalidLink) {
		t.Fatalf("took another member's address: %v", err)
	}
	if strings.Contains(sent[0].Text, "hopefully") {
		t.Error("wrong mail text")
	}
}

func TestAPostFromAnAlternateAddressIsRecognisedAsTheMember(t *testing.T) {
	f := newFx(t)
	f.st.AddAlt(f.ctx, f.bob.Member.ID, "bob.work@corp.example")
	in := f.msg("bob.work@corp.example", "<alt@x>")
	in.AuthResults = strings.ReplaceAll(f.aligned, "members.example.org", "corp.example")
	r := f.ingest(in)
	if r.Disposition != listcore.Accepted {
		t.Fatalf("%+v", r)
	}
	m, _ := f.st.MessageByID(f.ctx, r.MessageID)
	if m.SenderMemberID != f.bob.Member.ID {
		t.Fatalf("sender = %d", m.SenderMemberID)
	}
}
