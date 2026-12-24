package httpd

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/grantstephens/parley/listcore"
	"github.com/grantstephens/parley/provider/fake"
	"github.com/grantstephens/parley/store/sqlite"
)

type sfx struct {
	t      *testing.T
	st     *sqlite.Store
	fk     *fake.Sender
	h      http.Handler
	signer *listcore.Signer
	joiner *listcore.Joiner
	list   listcore.List
	now    *time.Time
	ctx    context.Context
}

func newSfx(t *testing.T, policy listcore.JoinPolicy, trust string) *sfx {
	t.Helper()
	return newSfxWith(t, policy, trust, nil)
}

func newSfxWith(t *testing.T, policy listcore.JoinPolicy, trust string, ts *Turnstile) *sfx {
	t.Helper()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "s.db"), clock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	signer, _ := listcore.NewSigner(bytes.Repeat([]byte{5}, 32), nil, clock)
	l := listcore.NewList("allotments", "Riverside Allotments", "allotments@lists.example.org")
	l.JoinPolicy, l.PrivacyNotice, l.NoticeVersion = policy, "We keep your address to send list mail.\n\nYou can leave at any time.", 1
	ctx := context.Background()
	if l, err = st.CreateList(ctx, l); err != nil {
		t.Fatal(err)
	}
	fk := fake.New()
	j := &listcore.Joiner{Store: st, Sender: fk, Signer: signer, Limiter: listcore.NewLimiter(clock), Now: clock, BaseURL: "https://lists.example.org"}
	h, err := NewSite(Site{J: j, TrustHeader: trust, Turnstile: ts})
	if err != nil {
		t.Fatal(err)
	}
	return &sfx{t: t, st: st, fk: fk, h: h, signer: signer, joiner: j, list: l, now: &now, ctx: ctx}
}

func (f *sfx) do(method, target, body string, hdr ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

func (f *sfx) subscribe(email string, extra ...string) *httptest.ResponseRecorder {
	v := url.Values{"email": {email}, "name": {"Sam"}, "consent": {"1"}, "website": {""}}
	for i := 0; i+1 < len(extra); i += 2 {
		v.Set(extra[i], extra[i+1])
	}
	return f.do("POST", "/lists/allotments/subscribe", v.Encode(), "Origin", "https://club.example.org")
}

var linkRE = regexp.MustCompile(`https://lists\.example\.org(/c/[A-Za-z0-9_.\-]+)`)

func (f *sfx) confirmPath() string {
	f.t.Helper()
	sent := f.fk.Sent()
	if len(sent) == 0 {
		f.t.Fatal("no mail sent")
	}
	m := linkRE.FindStringSubmatch(sent[len(sent)-1].Text)
	if m == nil {
		f.t.Fatalf("no link in %q", sent[len(sent)-1].Text)
	}
	return m[1]
}

func (f *sfx) activeCount() int {
	subs, err := f.st.ActiveSubscribers(f.ctx, f.list.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	return len(subs)
}

func (f *sfx) member(email string) listcore.Subscriber {
	s, err := f.st.AddMember(f.ctx, f.list.ID, listcore.Member{Email: email, DisplayName: "Dave"}, listcore.RoleMember, listcore.ModeAll)
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

func (f *sfx) tok(p listcore.Purpose, memberID int64) string {
	return f.signer.Sign(listcore.Claims{Purpose: p, ListID: f.list.ID, MemberID: memberID})
}

func TestSubscribeRedirectsIdenticallyWhateverHappens(t *testing.T) {
	f := newSfx(t, listcore.JoinOpen, "")
	f.member("known@example.org")
	f.st.SuppressMember(f.ctx, "bounced@example.org", "hard bounce")
	var first *httptest.ResponseRecorder
	cases := []*httptest.ResponseRecorder{
		f.subscribe("new@example.org"),
		f.subscribe("known@example.org"),
		f.subscribe("bounced@example.org"),
		f.subscribe("bot@example.org", "website", "http://spam.example"),
	}
	for i := 0; i < 3; i++ { // trips the per-address limit
		cases = append(cases, f.subscribe("hammer@example.org"))
	}
	for i, w := range cases {
		if first == nil {
			first = w
		}
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/lists/allotments/check-email" || w.Body.Len() != 0 {
			t.Errorf("case %d: %d %q body=%q", i, w.Code, w.Header().Get("Location"), w.Body.String())
		}
	}
	if len(f.fk.Sent()) != 2 { // new@ and the first hammer@
		t.Errorf("sent %d", len(f.fk.Sent()))
	}
}

func TestSubscribeWithBadInputShowsFormError(t *testing.T) {
	f := newSfx(t, listcore.JoinOpen, "")
	w := f.subscribe("not an address")
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Problem:") || strings.Contains(w.Body.String(), "not an address") {
		t.Errorf("%d %s", w.Code, w.Body.String())
	}
	w = f.do("POST", "/lists/allotments/subscribe", url.Values{"email": {"sam@example.org"}}.Encode())
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "tick") {
		t.Errorf("no consent: %d %s", w.Code, w.Body.String())
	}
	if len(f.fk.Sent()) != 0 {
		t.Error("sent mail for bad input")
	}
}

func TestClosedAndUnknownListsLookTheSame(t *testing.T) {
	f := newSfx(t, listcore.JoinInviteOnly, "")
	closed := f.subscribe("sam@example.org")
	unknown := f.do("POST", "/lists/nonesuch/subscribe", url.Values{"email": {"sam@example.org"}, "consent": {"1"}}.Encode())
	if closed.Code != unknown.Code || closed.Body.String() != unknown.Body.String() || !strings.Contains(closed.Body.String(), "isn't taking sign-ups") {
		t.Errorf("closed %d vs unknown %d", closed.Code, unknown.Code)
	}
	if len(f.fk.Sent()) != 0 {
		t.Error("mail sent")
	}
}

func TestScannerGETsChangeNothing(t *testing.T) {
	f := newSfx(t, listcore.JoinOpen, "")
	d := f.member("dave@example.org")
	f.subscribe("sam@example.org")
	confirm := f.confirmPath()
	sent := len(f.fk.Sent())

	for _, path := range []string{confirm, "/u/" + f.tok(listcore.PurposeUnsub, d.Member.ID), "/m/" + f.tok(listcore.PurposeManage, d.Member.ID)} {
		for _, method := range []string{"GET", "HEAD"} {
			if w := f.do(method, path, ""); w.Code != 200 {
				t.Errorf("%s %s: %d", method, path[:3], w.Code)
			}
		}
	}
	if f.activeCount() != 1 { // dave only; sam never confirmed
		t.Errorf("active = %d", f.activeCount())
	}
	got, _ := f.st.Subscriber(f.ctx, f.list.ID, "dave@example.org")
	if !got.Sub.Active || got.Sub.Status != listcore.StatusActive {
		t.Errorf("dave: %+v", got.Sub)
	}
	if len(f.fk.Sent()) != sent {
		t.Error("a GET sent mail")
	}
}

func TestConfirmFlowEndToEnd(t *testing.T) {
	f := newSfx(t, listcore.JoinOpen, "")
	f.subscribe("sam@example.org")
	path := f.confirmPath()

	g := f.do("GET", path, "")
	body := g.Body.String()
	for _, want := range []string{"Join Riverside Allotments", "sam@example.org", "We keep your address", "You can leave at any time", "Confirm subscription"} {
		if !strings.Contains(body, want) {
			t.Errorf("confirm page lacks %q", want)
		}
	}
	p := f.do("POST", path, "")
	if p.Code != 200 || !strings.Contains(p.Body.String(), "You're subscribed") || f.activeCount() != 1 {
		t.Fatalf("%d active=%d %s", p.Code, f.activeCount(), p.Body.String())
	}
	p2 := f.do("POST", path, "")
	if !strings.Contains(p2.Body.String(), "already subscribed") || f.activeCount() != 1 {
		t.Errorf("second press: %s", p2.Body.String())
	}
	sub, _ := f.st.Subscriber(f.ctx, f.list.ID, "sam@example.org")
	if sub.Sub.SourceOrigin != "https://club.example.org" || sub.Sub.Method != listcore.MethodWebForm {
		t.Errorf("record = %+v", sub.Sub)
	}
}

func TestConfirmOnApprovalListWaits(t *testing.T) {
	f := newSfx(t, listcore.JoinApproval, "")
	f.subscribe("priya@example.org")
	p := f.do("POST", f.confirmPath(), "")
	if !strings.Contains(p.Body.String(), "approve") || f.activeCount() != 0 {
		t.Errorf("active=%d %s", f.activeCount(), p.Body.String())
	}
}

func TestOneClickUnsubscribePOST(t *testing.T) {
	f := newSfx(t, listcore.JoinOpen, "")
	d := f.member("dave@example.org")
	path := "/u/" + f.tok(listcore.PurposeUnsub, d.Member.ID)
	w := f.do("POST", path, "List-Unsubscribe=One-Click")
	if w.Code != 200 || w.Body.Len() != 0 {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
	got, _ := f.st.Subscriber(f.ctx, f.list.ID, "dave@example.org")
	if got.Sub.Active || got.Sub.UnsubscribeReason != listcore.ReasonOneClick {
		t.Errorf("%+v", got.Sub)
	}
	// A repeat (mail clients retry) is still a success.
	if w := f.do("POST", path, "List-Unsubscribe=One-Click"); w.Code != 200 {
		t.Errorf("repeat: %d", w.Code)
	}
}

func TestUnsubscribeButtonShowsAPageAndRecordsMemberReason(t *testing.T) {
	f := newSfx(t, listcore.JoinOpen, "")
	d := f.member("dave@example.org")
	path := "/u/" + f.tok(listcore.PurposeUnsub, d.Member.ID)
	if g := f.do("GET", path, ""); !strings.Contains(g.Body.String(), "Unsubscribe from Riverside Allotments") {
		t.Errorf("%s", g.Body.String())
	}
	w := f.do("POST", path, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "You've been unsubscribed") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	got, _ := f.st.Subscriber(f.ctx, f.list.ID, "dave@example.org")
	if got.Sub.Active || got.Sub.UnsubscribeReason != listcore.ReasonMember {
		t.Errorf("%+v", got.Sub)
	}
}

func TestEveryBadTokenGivesTheIdenticalPage(t *testing.T) {
	f := newSfx(t, listcore.JoinOpen, "")
	d := f.member("dave@example.org")
	good := f.tok(listcore.PurposeUnsub, d.Member.ID)
	flipped := []byte(good)
	flipped[len(flipped)-4] ^= 1
	wrongPurpose := f.tok(listcore.PurposeManage, d.Member.ID)
	var want string
	for _, tc := range []struct{ method, path string }{
		{"GET", "/u/garbage"}, {"POST", "/u/garbage"}, {"GET", "/c/" + good}, {"POST", "/c/" + good},
		{"GET", "/u/" + string(flipped)}, {"GET", "/u/" + wrongPurpose}, {"GET", "/m/" + good},
		{"GET", "/u/" + strings.Repeat("a", 3000)}, {"POST", "/m/x.y"},
	} {
		w := f.do(tc.method, tc.path, "")
		if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "This link isn't valid") {
			t.Errorf("%s %.12s: %d", tc.method, tc.path, w.Code)
		}
		if want == "" {
			want = w.Body.String()
		} else if w.Body.String() != want {
			t.Errorf("%s %.12s: body differs", tc.method, tc.path)
		}
	}
	// And nothing happened to Dave.
	if f.activeCount() != 1 {
		t.Error("a bad token changed state")
	}
}

func TestBodiesOverEightKiBAreRefused(t *testing.T) {
	f := newSfx(t, listcore.JoinOpen, "")
	big := url.Values{"email": {"sam@example.org"}, "consent": {"1"}, "name": {strings.Repeat("x", 9<<10)}}.Encode()
	w := f.do("POST", "/lists/allotments/subscribe", big)
	if w.Code != http.StatusRequestEntityTooLarge || len(f.fk.Sent()) != 0 {
		t.Errorf("%d sent=%d", w.Code, len(f.fk.Sent()))
	}
}

func TestOriginFallsBackToRefererOrigin(t *testing.T) {
	f := newSfx(t, listcore.JoinOpen, "")
	v := url.Values{"email": {"sam@example.org"}, "consent": {"1"}}
	f.do("POST", "/lists/allotments/subscribe", v.Encode(), "Referer", "https://club.example.org/join/page?x=1")
	f.do("POST", "/c/"+strings.TrimPrefix(f.confirmPath(), "/c/"), "")
	sub, _ := f.st.Subscriber(f.ctx, f.list.ID, "sam@example.org")
	if sub.Sub.SourceOrigin != "https://club.example.org" {
		t.Errorf("origin = %q", sub.Sub.SourceOrigin)
	}
}

func TestManagePageSavesProfile(t *testing.T) {
	f := newSfx(t, listcore.JoinOpen, "")
	d := f.member("dave@example.org")
	path := "/m/" + f.tok(listcore.PurposeManage, d.Member.ID)
	g := f.do("GET", path, "")
	if !strings.Contains(g.Body.String(), `value="Dave"`) || !strings.Contains(g.Body.String(), "/u/") {
		t.Errorf("%s", g.Body.String())
	}
	w := f.do("POST", path, url.Values{"name": {"David"}, "show_address": {"1"}}.Encode())
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Saved") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	m, _ := f.st.MemberByID(f.ctx, d.Member.ID)
	if m.DisplayName != "David" || !m.ShowAddress {
		t.Errorf("%+v", m)
	}
	f.do("POST", path, url.Values{"name": {"David"}}.Encode()) // checkbox absent: off
	if m, _ = f.st.MemberByID(f.ctx, d.Member.ID); m.ShowAddress {
		t.Error("unticked box did not turn the setting off")
	}
}

func TestStaticStylesheetAndMethodHandling(t *testing.T) {
	f := newSfx(t, listcore.JoinOpen, "")
	w := f.do("GET", "/static/site.css", "")
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/css") || !strings.Contains(w.Body.String(), "--accent") {
		t.Errorf("%d %q", w.Code, w.Header().Get("Content-Type"))
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("no nosniff on the stylesheet")
	}
	if w := f.do("GET", "/static/favicon", ""); w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "image/svg+xml") ||
		!strings.Contains(w.Body.String(), `fill="#c8402a"`) || w.Header().Get("Cache-Control") != "no-cache" || w.Header().Get("ETag") == "" {
		t.Errorf("favicon: %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	if w := f.do("GET", "/lists/allotments/subscribe", ""); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET subscribe: %d", w.Code)
	}
	if w := f.do("GET", "/lists/anything/check-email", ""); w.Code != 200 || strings.Contains(w.Body.String(), "Riverside") {
		t.Errorf("check-email: %d", w.Code)
	}
	if w := f.do("GET", "/nope", ""); w.Code != 404 {
		t.Errorf("unknown path: %d", w.Code)
	}
}

func TestPerIPLimitUsesTheTrustedHeader(t *testing.T) {
	f := newSfx(t, listcore.JoinOpen, "CF-Connecting-IP")
	for i := 0; i < 12; i++ {
		v := url.Values{"email": {fmt.Sprintf("p%d@example.org", i)}, "consent": {"1"}}
		f.do("POST", "/lists/allotments/subscribe", v.Encode(), "CF-Connecting-IP", "198.51.100.7")
	}
	if len(f.fk.Sent()) != 10 {
		t.Fatalf("one IP got %d mails, want 10", len(f.fk.Sent()))
	}
	// A different visitor behind the same proxy is not limited by that one.
	v := url.Values{"email": {"other@example.org"}, "consent": {"1"}}
	f.do("POST", "/lists/allotments/subscribe", v.Encode(), "CF-Connecting-IP", "198.51.100.8")
	if len(f.fk.Sent()) != 11 {
		t.Errorf("second IP was limited: sent %d", len(f.fk.Sent()))
	}
}

func TestClientIP(t *testing.T) {
	mk := func(remote string, hdr ...string) *http.Request {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = remote
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		return r
	}
	for _, tc := range []struct {
		name  string
		r     *http.Request
		trust string
		want  string
	}{
		{"no header configured ignores spoofing", mk("192.0.2.9:5000", "CF-Connecting-IP", "1.2.3.4"), "", "192.0.2.9"},
		{"trusted header", mk("10.0.0.2:5000", "CF-Connecting-IP", "1.2.3.4"), "CF-Connecting-IP", "1.2.3.4"},
		{"header missing falls back", mk("10.0.0.2:5000"), "CF-Connecting-IP", "10.0.0.2"},
		{"xff takes the last entry", mk("10.0.0.2:5000", "X-Forwarded-For", "6.6.6.6, 1.2.3.4"), "X-Forwarded-For", "1.2.3.4"},
		{"garbage falls back", mk("10.0.0.2:5000", "CF-Connecting-IP", "not-an-ip"), "CF-Connecting-IP", "10.0.0.2"},
		{"ipv6", mk("[2001:db8::1]:5000"), "", "2001:db8::1"},
	} {
		if got := clientIP(tc.r, tc.trust); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestManagePageOffersAndSavesTheDeliveryMode(t *testing.T) {
	f := newSfx(t, listcore.JoinOpen, "")
	d := f.member("dave@example.org")
	path := "/m/" + f.tok(listcore.PurposeManage, d.Member.ID)
	if body := f.do("GET", path, "").Body.String(); !strings.Contains(body, `name="mode"`) || !strings.Contains(body, "One daily digest") {
		t.Fatalf("no mode choice:\n%s", body)
	}
	if w := f.do("POST", path, url.Values{"name": {"Dave"}, "mode": {"weekly"}}.Encode()); w.Code != 200 {
		t.Fatalf("%d", w.Code)
	}
	if s, _ := f.st.Subscriber(f.ctx, f.list.ID, "dave@example.org"); s.Sub.Mode != listcore.ModeWeekly {
		t.Fatalf("mode = %v", s.Sub.Mode)
	}
	if w := f.do("POST", path, url.Values{"name": {"Dave"}, "mode": {"carrier-pigeon"}}.Encode()); w.Code != 400 || !strings.Contains(w.Body.String(), "isn&#39;t available") {
		t.Fatalf("junk mode: %d %s", w.Code, w.Body.String())
	}
	if s, _ := f.st.Subscriber(f.ctx, f.list.ID, "dave@example.org"); s.Sub.Mode != listcore.ModeWeekly {
		t.Fatalf("a refused mode changed the member: %v", s.Sub.Mode)
	}
}

func TestManagePageRefusesRoleNames(t *testing.T) {
	f := newSfx(t, listcore.JoinOpen, "")
	d := f.member("dave@example.org")
	path := "/m/" + f.tok(listcore.PurposeManage, d.Member.ID)
	w := f.do("POST", path, url.Values{"name": {"Moderator"}}.Encode())
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "That name can") {
		t.Fatalf("role name: %d %s", w.Code, w.Body.String())
	}
	if m, _ := f.st.MemberByID(f.ctx, d.Member.ID); m.DisplayName != "Dave" {
		t.Errorf("a refused name was saved: %q", m.DisplayName)
	}
}
