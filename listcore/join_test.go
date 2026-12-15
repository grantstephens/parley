package listcore_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/grantstephens/parley/listcore"
	"github.com/grantstephens/parley/provider/fake"
	"github.com/grantstephens/parley/store/sqlite"
)

type jfx struct {
	t      *testing.T
	ctx    context.Context
	st     *sqlite.Store
	fk     *fake.Sender
	j      *listcore.Joiner
	signer *listcore.Signer
	now    *time.Time
	list   listcore.List
	n      int
}

const joinBase = "https://lists.example.org"

func newJfx(t *testing.T, policy listcore.JoinPolicy, notice string) *jfx {
	t.Helper()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "j.db"), clock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	signer, err := listcore.NewSigner(bytes.Repeat([]byte{3}, 32), nil, clock)
	if err != nil {
		t.Fatal(err)
	}
	l := listcore.NewList("allotments", "Riverside Allotments", "allotments@lists.example.org")
	l.JoinPolicy, l.PrivacyNotice, l.NoticeVersion = policy, notice, 2
	f := &jfx{t: t, ctx: context.Background(), st: st, fk: fake.New(), signer: signer, now: &now}
	if f.list, err = st.CreateList(f.ctx, l); err != nil {
		t.Fatal(err)
	}
	f.j = &listcore.Joiner{Store: st, Sender: f.fk, Signer: signer, Limiter: listcore.NewLimiter(clock), Now: clock, BaseURL: joinBase}
	return f
}

func (f *jfx) join(email string) listcore.JoinResult {
	f.n++
	return f.j.RequestJoin(f.ctx, listcore.JoinRequest{
		Slug: f.list.Slug, Email: email, Name: "Sam", Consent: true,
		Origin: "https://club.example.org", ClientIP: fmt.Sprintf("203.0.113.%d", f.n%250+1),
	})
}

var confirmLink = regexp.MustCompile(`/c/([A-Za-z0-9_.\-]+)`)

func (f *jfx) lastToken() string {
	f.t.Helper()
	sent := f.fk.Sent()
	if len(sent) == 0 {
		f.t.Fatal("no mail was sent")
	}
	m := confirmLink.FindStringSubmatch(sent[len(sent)-1].Text)
	if m == nil {
		f.t.Fatalf("no confirm link in %q", sent[len(sent)-1].Text)
	}
	return m[1]
}

func (f *jfx) active() int {
	subs, err := f.st.ActiveSubscribers(f.ctx, f.list.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	return len(subs)
}

func TestRequestJoinSendsConfirmationOnOpenList(t *testing.T) {
	f := newJfx(t, listcore.JoinOpen, "We keep your address to send list mail.")
	if r := f.join("sam@example.org"); r != listcore.JoinCheckEmail {
		t.Fatalf("result = %v", r)
	}
	if len(f.fk.Sent()) != 1 {
		t.Fatalf("sent %d", len(f.fk.Sent()))
	}
	if f.active() != 0 {
		t.Fatal("a member exists before confirming")
	}
	if all, err := f.st.Members(f.ctx, f.list.ID); err != nil || len(all) != 0 {
		t.Fatalf("personal data stored before consent: %d memberships, %v", len(all), err)
	}
}

func TestConfirmationEmailHeadersAndLink(t *testing.T) {
	f := newJfx(t, listcore.JoinOpen, "notice")
	f.join("sam@example.org")
	m := f.fk.Sent()[0]
	if m.To.Address != "sam@example.org" || m.From.Address != f.list.Address || m.From.Name != f.list.Name {
		t.Errorf("addresses: %+v %+v", m.To, m.From)
	}
	if m.Subject != "Confirm your subscription to Riverside Allotments" {
		t.Errorf("subject = %q", m.Subject)
	}
	if !strings.HasPrefix(m.ID, "confirm-") {
		t.Errorf("id = %q", m.ID)
	}
	var auto bool
	for _, h := range m.Headers {
		if strings.HasPrefix(h.Name, "List-") {
			t.Errorf("a confirmation must not carry %s", h.Name)
		}
		if h.Name == "Auto-Submitted" && h.Value == "auto-generated" {
			auto = true
		}
	}
	if !auto {
		t.Error("missing Auto-Submitted: auto-generated")
	}
	if !strings.Contains(m.Text, joinBase+"/c/") || !strings.Contains(strings.ToLower(m.Text), "ignore") {
		t.Errorf("text = %q", m.Text)
	}
	c, err := f.signer.Verify(f.lastToken(), listcore.PurposeConfirm)
	if err != nil || c.Email != "sam@example.org" || c.ListID != f.list.ID || c.Origin != "https://club.example.org" || c.Name != "Sam" {
		t.Errorf("claims = %+v, %v", c, err)
	}
}

func TestRequestJoinIsIdenticalForEveryOutcomeThatSendsNothing(t *testing.T) {
	f := newJfx(t, listcore.JoinOpen, "notice")
	// An existing active member.
	f.st.AddMember(f.ctx, f.list.ID, listcore.Member{Email: "known@example.org", DisplayName: "K"}, listcore.RoleMember, listcore.ModeAll)
	// A suppressed address.
	f.st.SuppressMember(f.ctx, "bounced@example.org", "hard bounce")

	for name, req := range map[string]listcore.JoinRequest{
		"known":      {Email: "known@example.org"},
		"suppressed": {Email: "bounced@example.org"},
		"honeypot":   {Email: "new@example.org", Honeypot: "http://spam.example"},
	} {
		req.Slug, req.Consent, req.ClientIP = f.list.Slug, true, "198.51.100.9"
		if r := f.j.RequestJoin(f.ctx, req); r != listcore.JoinCheckEmail {
			t.Errorf("%s: result = %v", name, r)
		}
	}
	if len(f.fk.Sent()) != 0 {
		t.Fatalf("sent %d mails for addresses that must get none", len(f.fk.Sent()))
	}
	if r := f.join("brand.new@example.org"); r != listcore.JoinCheckEmail || len(f.fk.Sent()) != 1 {
		t.Fatalf("new address: %v, sent %d", r, len(f.fk.Sent()))
	}
}

func TestInviteOnlyAndEmptyNoticeAreClosed(t *testing.T) {
	for name, f := range map[string]*jfx{
		"invite only":         newJfx(t, listcore.JoinInviteOnly, "notice"),
		"empty notice":        newJfx(t, listcore.JoinOpen, ""),
		"approval, no notice": newJfx(t, listcore.JoinApproval, "  \n"),
	} {
		if r := f.join("sam@example.org"); r != listcore.JoinClosed {
			t.Errorf("%s: result = %v", name, r)
		}
		if len(f.fk.Sent()) != 0 {
			t.Errorf("%s: sent mail", name)
		}
	}
	f := newJfx(t, listcore.JoinOpen, "notice")
	r := f.j.RequestJoin(f.ctx, listcore.JoinRequest{Slug: "nope", Email: "a@example.org", Consent: true})
	if r != listcore.JoinClosed {
		t.Errorf("unknown list: %v", r)
	}
}

func TestInvalidAddressAndMissingConsent(t *testing.T) {
	f := newJfx(t, listcore.JoinOpen, "notice")
	for _, email := range []string{"", "not an address", "a@", "@b.example", "Sam <sam@example.org>", "a@b.example\r\nBcc: x@y.example", strings.Repeat("a", 300) + "@example.org"} {
		if r := f.j.RequestJoin(f.ctx, listcore.JoinRequest{Slug: f.list.Slug, Email: email, Consent: true, ClientIP: "198.51.100.1"}); r != listcore.JoinInvalid {
			t.Errorf("%q: result = %v", email, r)
		}
	}
	if r := f.j.RequestJoin(f.ctx, listcore.JoinRequest{Slug: f.list.Slug, Email: "sam@example.org", Consent: false, ClientIP: "198.51.100.1"}); r != listcore.JoinInvalid {
		t.Errorf("no consent: %v", r)
	}
	if len(f.fk.Sent()) != 0 {
		t.Error("sent mail for invalid input")
	}
}

// One victim must not be mailed over and over: one an hour, three a day.
func TestPerAddressLimitOneAnHourThreeADay(t *testing.T) {
	f := newJfx(t, listcore.JoinOpen, "notice")
	for i := 0; i < 5; i++ {
		*f.now = f.now.Add(time.Second)
		if r := f.join("sam@example.org"); r != listcore.JoinCheckEmail {
			t.Fatalf("result = %v", r)
		}
	}
	if len(f.fk.Sent()) != 1 {
		t.Fatalf("sent %d, want 1", len(f.fk.Sent()))
	}
	for i := 0; i < 4; i++ {
		*f.now = f.now.Add(61 * time.Minute)
		f.join("sam@example.org")
	}
	if len(f.fk.Sent()) != 3 {
		t.Fatalf("sent %d in a day, want 3", len(f.fk.Sent()))
	}
	*f.now = f.now.Add(25 * time.Hour)
	f.join("sam@example.org")
	if len(f.fk.Sent()) != 4 {
		t.Errorf("next day: sent %d, want 4", len(f.fk.Sent()))
	}
}

func TestPerIPLimitTenAnHour(t *testing.T) {
	f := newJfx(t, listcore.JoinOpen, "notice")
	for i := 0; i < 14; i++ {
		f.j.RequestJoin(f.ctx, listcore.JoinRequest{Slug: f.list.Slug, Email: fmt.Sprintf("p%d@example.org", i), Consent: true, ClientIP: "198.51.100.77"})
	}
	if len(f.fk.Sent()) != 10 {
		t.Fatalf("sent %d, want 10", len(f.fk.Sent()))
	}
}

func flood(f *jfx, n int) {
	for i := 0; i < n; i++ {
		f.j.RequestJoin(f.ctx, listcore.JoinRequest{Slug: f.list.Slug, Email: fmt.Sprintf("p%d@example.org", i), Consent: true, ClientIP: fmt.Sprintf("10.1.%d.%d", i/200, i%200)})
	}
}

func (f *jfx) owner() {
	f.t.Helper()
	if _, err := f.st.AddMember(f.ctx, f.list.ID, listcore.Member{Email: "owner@example.org", DisplayName: "Olive"}, listcore.RoleOwner, listcore.ModeAll); err != nil {
		f.t.Fatal(err)
	}
}

func (f *jfx) mailsTo(addr string) (n int) {
	for _, m := range f.fk.Sent() {
		if m.To.Address == addr {
			n++
		}
	}
	return n
}

// A bot posting distinct addresses from distinct IPs is bounded by the hourly
// total, then the list's daily budget, and the owners are told once.
func TestSignupFloodIsCappedAndOwnersAreToldOnce(t *testing.T) {
	f := newJfx(t, listcore.JoinOpen, "notice")
	f.owner()
	flood(f, 200)
	confirms := len(f.fk.Sent()) - f.mailsTo("owner@example.org")
	if confirms != 40 {
		t.Fatalf("confirmations sent = %d, want the hourly cap of 40", confirms)
	}
	if got := f.mailsTo("owner@example.org"); got != 1 {
		t.Fatalf("owner alerts = %d, want exactly 1", got)
	}
	*f.now = f.now.Add(61 * time.Minute)
	flood(f, 200)
	if got := f.mailsTo("owner@example.org"); got != 1 {
		t.Fatalf("a second alert inside the alert interval: %d", got)
	}
	*f.now = f.now.Add(7 * time.Hour)
	flood(f, 5)
	f.join("late@example.org")
	if got := f.mailsTo("owner@example.org"); got != 2 {
		t.Fatalf("owner alerts after the interval = %d, want 2", got)
	}
}

func TestListBudgetFiftyADay(t *testing.T) {
	f := newJfx(t, listcore.JoinOpen, "notice")
	for h := 0; h < 3; h++ {
		for i := 0; i < 30; i++ {
			f.j.RequestJoin(f.ctx, listcore.JoinRequest{Slug: f.list.Slug, Email: fmt.Sprintf("h%dp%d@example.org", h, i), Consent: true, ClientIP: fmt.Sprintf("10.2.%d.%d", h, i)})
		}
		*f.now = f.now.Add(61 * time.Minute)
	}
	if len(f.fk.Sent()) != 50 {
		t.Fatalf("sent %d, want the daily budget of 50", len(f.fk.Sent()))
	}
	*f.now = f.now.Add(25 * time.Hour)
	f.join("later@example.org")
	if len(f.fk.Sent()) != 51 {
		t.Errorf("next day: sent %d", len(f.fk.Sent()))
	}
}

func TestSendFailureStillShowsCheckEmail(t *testing.T) {
	f := newJfx(t, listcore.JoinOpen, "notice")
	f.fk.FailNext(1)
	if r := f.join("sam@example.org"); r != listcore.JoinCheckEmail {
		t.Fatalf("result = %v", r)
	}
}

func TestConfirmViewDoesNotChangeAnything(t *testing.T) {
	f := newJfx(t, listcore.JoinOpen, "We keep your address.")
	f.join("sam@example.org")
	v, err := f.j.ConfirmView(f.ctx, f.lastToken())
	if err != nil || v.Email != "sam@example.org" || v.List.PrivacyNotice != "We keep your address." {
		t.Fatalf("%+v %v", v, err)
	}
	if f.active() != 0 {
		t.Fatal("viewing the confirm page joined someone")
	}
}

func TestConfirmCreatesExactlyOneMemberWithConsent(t *testing.T) {
	f := newJfx(t, listcore.JoinOpen, "notice")
	f.join("sam@example.org")
	tok := f.lastToken()
	*f.now = f.now.Add(10 * time.Minute)
	for i, want := range []listcore.ConfirmResult{listcore.ConfirmJoined, listcore.ConfirmAlready, listcore.ConfirmAlready} {
		got, l, err := f.j.Confirm(f.ctx, tok)
		if err != nil || got != want || l.ID != f.list.ID {
			t.Fatalf("confirm %d: %v %v %v", i, got, l.ID, err)
		}
	}
	if f.active() != 1 {
		t.Fatalf("active = %d", f.active())
	}
	sub, err := f.st.Subscriber(f.ctx, f.list.ID, "sam@example.org")
	if err != nil {
		t.Fatal(err)
	}
	s := sub.Sub
	if s.Method != listcore.MethodWebForm || s.NoticeVersion != 2 || s.SourceOrigin != "https://club.example.org" ||
		s.ConfirmedAt.Sub(s.RequestedAt) != 10*time.Minute || sub.Member.DisplayName != "Sam" {
		t.Errorf("record = %+v / %+v", s, sub.Member)
	}
}

func TestConfirmOnApprovalListIsPending(t *testing.T) {
	f := newJfx(t, listcore.JoinApproval, "notice")
	f.join("priya@example.org")
	got, _, err := f.j.Confirm(f.ctx, f.lastToken())
	if err != nil || got != listcore.ConfirmPending {
		t.Fatalf("%v %v", got, err)
	}
	if f.active() != 0 {
		t.Fatal("pending member is active")
	}
}

func TestConfirmRefusedAfterUnsubscribe(t *testing.T) {
	f := newJfx(t, listcore.JoinOpen, "notice")
	f.join("sam@example.org")
	old := f.lastToken()
	if _, _, err := f.j.Confirm(f.ctx, old); err != nil {
		t.Fatal(err)
	}
	*f.now = f.now.Add(time.Hour)
	sub, _ := f.st.Subscriber(f.ctx, f.list.ID, "sam@example.org")
	f.st.Unsubscribe(f.ctx, f.list.ID, sub.Member.ID, listcore.ReasonMember)

	if _, _, err := f.j.Confirm(f.ctx, old); !errors.Is(err, listcore.ErrInvalidLink) {
		t.Fatalf("old mail resubscribed them: %v", err)
	}
	if _, err := f.j.ConfirmView(f.ctx, old); !errors.Is(err, listcore.ErrInvalidLink) {
		t.Fatalf("view err = %v", err)
	}
	if f.active() != 0 {
		t.Fatal("member active again")
	}
	// A fresh request, after leaving, is a deliberate rejoin.
	*f.now = f.now.Add(time.Minute)
	f.join("sam@example.org")
	if got, _, err := f.j.Confirm(f.ctx, f.lastToken()); err != nil || got != listcore.ConfirmJoined {
		t.Fatalf("rejoin: %v %v", got, err)
	}
}

func TestSuppressedAddressConfirmIsRefused(t *testing.T) {
	f := newJfx(t, listcore.JoinOpen, "notice")
	f.join("sam@example.org")
	tok := f.lastToken()
	f.st.SuppressMember(f.ctx, "sam@example.org", "complaint")
	if _, _, err := f.j.Confirm(f.ctx, tok); !errors.Is(err, listcore.ErrInvalidLink) {
		t.Fatalf("err = %v", err)
	}
}

func TestEveryBadTokenIsTheSameError(t *testing.T) {
	f := newJfx(t, listcore.JoinOpen, "notice")
	f.join("sam@example.org")
	good := f.lastToken()
	unsub := f.signer.Sign(listcore.Claims{Purpose: listcore.PurposeUnsub, ListID: f.list.ID, MemberID: 1})
	flipped := []byte(good)
	flipped[len(flipped)-3] ^= 1
	expired := func() string { *f.now = f.now.Add(49 * time.Hour); return good }
	tokens := map[string]string{"garbage": "x", "empty": "", "wrong purpose": unsub, "tampered": string(flipped)}
	for name, tok := range tokens {
		if _, err := f.j.ConfirmView(f.ctx, tok); !errors.Is(err, listcore.ErrInvalidLink) {
			t.Errorf("%s: view: %v", name, err)
		}
		if _, _, err := f.j.Confirm(f.ctx, tok); !errors.Is(err, listcore.ErrInvalidLink) {
			t.Errorf("%s: confirm: %v", name, err)
		}
	}
	if _, _, err := f.j.Confirm(f.ctx, expired()); !errors.Is(err, listcore.ErrInvalidLink) {
		t.Errorf("expired: %v", err)
	}
}

func TestConfirmWhenListHasClosedSinceIsInvalid(t *testing.T) {
	f := newJfx(t, listcore.JoinOpen, "notice")
	f.join("sam@example.org")
	tok := f.lastToken()
	l := f.list
	l.JoinPolicy = listcore.JoinInviteOnly
	if err := f.st.UpdateList(f.ctx, l); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.j.Confirm(f.ctx, tok); !errors.Is(err, listcore.ErrInvalidLink) {
		t.Fatalf("err = %v", err)
	}
}

func (f *jfx) member(email string) listcore.Subscriber {
	sub, err := f.st.AddMember(f.ctx, f.list.ID, listcore.Member{Email: email, DisplayName: "Dave"}, listcore.RoleMember, listcore.ModeAll)
	if err != nil {
		f.t.Fatal(err)
	}
	return sub
}

func (f *jfx) token(p listcore.Purpose, memberID int64) string {
	return f.signer.Sign(listcore.Claims{Purpose: p, ListID: f.list.ID, MemberID: memberID})
}

func TestUnsubscribeViewThenActionIsIdempotent(t *testing.T) {
	f := newJfx(t, listcore.JoinOpen, "notice")
	d := f.member("dave@example.org")
	tok := f.token(listcore.PurposeUnsub, d.Member.ID)

	v, err := f.j.UnsubView(f.ctx, tok)
	if err != nil || v.Email != "dave@example.org" || v.List.ID != f.list.ID {
		t.Fatalf("%+v %v", v, err)
	}
	if f.active() != 1 {
		t.Fatal("viewing the page unsubscribed them")
	}
	for i := 0; i < 2; i++ {
		if l, err := f.j.Unsubscribe(f.ctx, tok, listcore.ReasonOneClick); err != nil || l.ID != f.list.ID {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	got, _ := f.st.Subscriber(f.ctx, f.list.ID, "dave@example.org")
	if got.Sub.Active || got.Sub.UnsubscribeReason != listcore.ReasonOneClick {
		t.Errorf("%+v", got.Sub)
	}
}

func TestUnsubscribeForGoneMemberIsInvalid(t *testing.T) {
	f := newJfx(t, listcore.JoinOpen, "notice")
	d := f.member("dave@example.org")
	tok := f.token(listcore.PurposeUnsub, d.Member.ID)
	f.st.RemoveMember(f.ctx, f.list.ID, d.Member.ID)
	if _, err := f.j.UnsubView(f.ctx, tok); !errors.Is(err, listcore.ErrInvalidLink) {
		t.Errorf("err = %v", err)
	}
	if _, err := f.j.Unsubscribe(f.ctx, tok, listcore.ReasonMember); !errors.Is(err, listcore.ErrInvalidLink) {
		t.Errorf("err = %v", err)
	}
}

func TestManageSavesNameAndShowAddress(t *testing.T) {
	f := newJfx(t, listcore.JoinOpen, "notice")
	d := f.member("dave@example.org")
	tok := f.token(listcore.PurposeManage, d.Member.ID)
	v, err := f.j.ManageView(f.ctx, tok)
	if err != nil || v.Member.DisplayName != "Dave" {
		t.Fatalf("%+v %v", v, err)
	}
	if err := f.j.SaveProfile(f.ctx, tok, "  David\r\nBcc: x  ", true); err != nil {
		t.Fatal(err)
	}
	m, _ := f.st.MemberByID(f.ctx, d.Member.ID)
	if m.DisplayName != "David Bcc: x" || !m.ShowAddress {
		t.Errorf("%+v", m)
	}
	// An unsub token must not open the manage page.
	if _, err := f.j.ManageView(f.ctx, f.token(listcore.PurposeUnsub, d.Member.ID)); !errors.Is(err, listcore.ErrInvalidLink) {
		t.Errorf("cross-purpose: %v", err)
	}
}

// blockingSender holds every send until released, to prove the visitor's
// response does not wait for the provider.
type blockingSender struct {
	release chan struct{}
	sent    chan listcore.OutboundMessage
}

func (b *blockingSender) SendBatch(_ context.Context, msgs []listcore.OutboundMessage) []listcore.SendResult {
	<-b.release
	out := make([]listcore.SendResult, len(msgs))
	for i, m := range msgs {
		b.sent <- m
		out[i] = listcore.SendResult{ID: m.ID}
	}
	return out
}
func (b *blockingSender) Capabilities() listcore.Capabilities { return listcore.Capabilities{} }

func TestAsyncSendDoesNotMakeNewAddressesSlowerThanKnownOnes(t *testing.T) {
	f := newJfx(t, listcore.JoinOpen, "notice")
	bs := &blockingSender{release: make(chan struct{}), sent: make(chan listcore.OutboundMessage, 4)}
	f.j.Sender, f.j.Async = bs, true

	done := make(chan listcore.JoinResult, 1)
	go func() { done <- f.join("brand.new@example.org") }()
	select {
	case r := <-done:
		if r != listcore.JoinCheckEmail {
			t.Fatalf("result = %v", r)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the response waited for the mail provider: response time would reveal whether an address is new")
	}
	close(bs.release)
	f.j.Wait()
	select {
	case m := <-bs.sent:
		if m.To.Address != "brand.new@example.org" {
			t.Errorf("sent to %s", m.To.Address)
		}
	default:
		t.Fatal("the confirmation was never sent")
	}
}

func TestManageRefusesRoleNamesAndKeepsAnEmptyNameEmpty(t *testing.T) {
	f := newJfx(t, listcore.JoinOpen, "notice")
	d := f.member("dave@example.org")
	tok := f.token(listcore.PurposeManage, d.Member.ID)
	for _, n := range []string{"Moderator", "List Admin", "M0derator"} {
		if err := f.j.SaveProfile(f.ctx, tok, n, false); !errors.Is(err, listcore.ErrNameNotAllowed) {
			t.Errorf("%q: err = %v", n, err)
		}
	}
	if m, _ := f.st.MemberByID(f.ctx, d.Member.ID); m.DisplayName != "Dave" {
		t.Errorf("a refused name changed the profile: %q", m.DisplayName)
	}
	// Clearing the name must not fall back to the address ("dave").
	if err := f.j.SaveProfile(f.ctx, tok, "  ", false); err != nil {
		t.Fatal(err)
	}
	if m, _ := f.st.MemberByID(f.ctx, d.Member.ID); m.DisplayName != "" {
		t.Errorf("empty name became %q", m.DisplayName)
	}
}
