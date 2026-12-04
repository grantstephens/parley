package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/grantstephens/parley/listcore"
	"github.com/grantstephens/parley/provider/fake"
	"github.com/grantstephens/parley/store/sqlite"
)

type cfx struct {
	t   *testing.T
	st  *sqlite.Store
	fk  *fake.Sender
	env cliEnv
}

func newCfx(t *testing.T, withSender bool) *cfx {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "c.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &cfx{t: t, st: st, fk: fake.New()}
	f.env = cliEnv{Store: st, Now: time.Now}
	if withSender {
		f.env.Sender = f.fk
	}
	return f
}

func (f *cfx) run(args ...string) (int, string, string) {
	f.t.Helper()
	var out, errw bytes.Buffer
	code := runCLI(args, f.env, &out, &errw)
	return code, out.String(), errw.String()
}

func (f *cfx) ok(args ...string) string {
	f.t.Helper()
	code, out, errw := f.run(args...)
	if code != 0 {
		f.t.Fatalf("%v: exit %d: %s%s", args, code, out, errw)
	}
	return out
}

func (f *cfx) notice(text string) string {
	p := filepath.Join(f.t.TempDir(), "notice.txt")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *cfx) list() listcore.List {
	l, err := f.st.ListBySlug(context.Background(), "club")
	if err != nil {
		f.t.Fatal(err)
	}
	return l
}

func TestListCreateAndShow(t *testing.T) {
	f := newCfx(t, false)
	f.ok("list", "create", "club", "The Club", "club@lists.example.org")
	l := f.list()
	if l.Name != "The Club" || l.Address != "club@lists.example.org" || l.JoinPolicy != listcore.JoinInviteOnly {
		t.Fatalf("%+v", l)
	}
	out := f.ok("list", "show", "club")
	for _, want := range []string{"club", "The Club", "invite", "club@lists.example.org"} {
		if !strings.Contains(out, want) {
			t.Errorf("show lacks %q: %s", want, out)
		}
	}
}

func TestOpenJoiningNeedsAPrivacyNotice(t *testing.T) {
	f := newCfx(t, false)
	if code, _, errw := f.run("list", "create", "club", "The Club", "club@lists.example.org", "--join", "open"); code == 0 || !strings.Contains(errw, "notice") {
		t.Fatalf("create open with no notice: %d %q", code, errw)
	}
	f.ok("list", "create", "club", "The Club", "club@lists.example.org")
	if code, _, errw := f.run("list", "set", "club", "--join", "approval"); code == 0 || !strings.Contains(errw, "notice") {
		t.Fatalf("set approval with no notice: %d %q", code, errw)
	}
	if f.list().JoinPolicy != listcore.JoinInviteOnly {
		t.Fatal("policy changed despite the refusal")
	}
	f.ok("list", "set", "club", "--notice-file", f.notice("We keep your address to send list mail.\n"), "--join", "open")
	if l := f.list(); l.JoinPolicy != listcore.JoinOpen || l.NoticeVersion != 1 || !strings.Contains(l.PrivacyNotice, "We keep") {
		t.Fatalf("%+v", l)
	}
}

func TestNoticeVersionBumpsOnlyWhenTheTextChanges(t *testing.T) {
	f := newCfx(t, false)
	f.ok("list", "create", "club", "The Club", "club@lists.example.org")
	p := f.notice("one")
	f.ok("list", "set", "club", "--notice-file", p)
	f.ok("list", "set", "club", "--notice-file", p)
	if v := f.list().NoticeVersion; v != 1 {
		t.Fatalf("same text bumped the version to %d", v)
	}
	f.ok("list", "set", "club", "--notice-file", f.notice("two"))
	if v := f.list().NoticeVersion; v != 2 {
		t.Fatalf("changed text: version %d", v)
	}
}

func TestMemberAddListApproveRemove(t *testing.T) {
	f := newCfx(t, true)
	f.ok("list", "create", "club", "The Club", "club@lists.example.org")
	f.ok("list", "set", "club", "--notice-file", f.notice("notice"), "--join", "approval")
	f.ok("member", "add", "club", "dave@example.org", "--name", "Dave", "--role", "moderator")

	l := f.list()
	d, err := f.st.Subscriber(context.Background(), l.ID, "dave@example.org")
	if err != nil || d.Sub.Role != listcore.RoleModerator || d.Sub.Method != listcore.MethodAdminAdded || d.Member.DisplayName != "Dave" {
		t.Fatalf("%+v %v", d, err)
	}

	// A pending member, as the web form would create.
	if out, _, err := f.st.ConfirmJoin(context.Background(), listcore.ConfirmParams{ListID: l.ID, Email: "priya@example.org", Name: "Priya", RequestedAt: time.Now(), Policy: listcore.JoinApproval}); err != nil || out != listcore.JoinPendingApproval {
		t.Fatal(out, err)
	}
	listing := f.ok("member", "list", "club")
	lines := strings.Split(strings.TrimSpace(listing), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "PENDING") || !strings.Contains(lines[0], "priya@example.org") || strings.Contains(lines[1], "PENDING") {
		t.Fatalf("listing:\n%s", listing)
	}

	out := f.ok("member", "approve", "club", "priya@example.org")
	sent := f.fk.Sent()
	if len(sent) != 1 || sent[0].To.Address != "priya@example.org" || !strings.HasPrefix(sent[0].ID, "approved-club-") || strings.Contains(out, "not notified") {
		t.Fatalf("sent=%+v out=%q", sent, out)
	}
	var auto bool
	for _, h := range sent[0].Headers {
		auto = auto || (h.Name == "Auto-Submitted" && h.Value == "auto-generated")
	}
	if !auto {
		t.Error("approval mail lacks Auto-Submitted")
	}
	if p, _ := f.st.Subscriber(context.Background(), l.ID, "priya@example.org"); !p.Sub.Active {
		t.Error("not active after approve")
	}
	if code, _, _ := f.run("member", "approve", "club", "priya@example.org"); code == 0 {
		t.Error("approving an active member succeeded")
	}

	f.ok("member", "remove", "club", "dave@example.org")
	if _, err := f.st.Subscriber(context.Background(), l.ID, "dave@example.org"); err == nil {
		t.Error("still a member")
	}
}

func TestApproveWithoutASenderSaysTheyWereNotNotified(t *testing.T) {
	f := newCfx(t, false)
	f.ok("list", "create", "club", "The Club", "club@lists.example.org")
	l := f.list()
	f.st.ConfirmJoin(context.Background(), listcore.ConfirmParams{ListID: l.ID, Email: "priya@example.org", RequestedAt: time.Now(), Policy: listcore.JoinApproval})
	out := f.ok("member", "approve", "club", "priya@example.org")
	if !strings.Contains(out, "not notified") {
		t.Errorf("out = %q", out)
	}
	if p, _ := f.st.Subscriber(context.Background(), l.ID, "priya@example.org"); !p.Sub.Active {
		t.Error("not approved")
	}
}

func TestUsageErrors(t *testing.T) {
	f := newCfx(t, false)
	for _, args := range [][]string{
		{"list"}, {"list", "nope"}, {"list", "create", "only-slug"}, {"list", "show", "ghost"},
		{"member", "add", "ghost", "a@example.org"}, {"member", "add"}, {"member", "approve", "ghost", "a@b.example"},
		{"list", "create", "club", "Club", "club@lists.example.org", "--join", "sometimes"},
		{"list", "create", "club", "Club", "club@lists.example.org", "--bogus", "x"},
	} {
		if code, _, errw := f.run(args...); code == 0 || errw == "" {
			t.Errorf("%v: exit %d, stderr %q", args, code, errw)
		}
	}
	f.ok("list", "create", "club", "Club", "club@lists.example.org")
	if code, _, _ := f.run("member", "add", "club", "not an address"); code == 0 {
		t.Error("bad address accepted")
	}
	if code, _, _ := f.run("member", "add", "club", "a@example.org", "--role", "emperor"); code == 0 {
		t.Error("bad role accepted")
	}
	f.ok("member", "add", "club", "a@example.org")
	if code, _, errw := f.run("member", "add", "club", "A@example.org"); code == 0 || !strings.Contains(errw, "already") {
		t.Errorf("duplicate: %d %q", code, errw)
	}
}

func TestSetupCreatesTheListAndItsOwnerOnce(t *testing.T) {
	f := newCfx(t, false)
	out := f.ok("setup", "club", "The Club", "club@lists.example.org", "boss@example.org", "--owner-name", "Bea Boss")
	if !strings.Contains(out, "/signin") || !strings.Contains(out, "lists.example.org") {
		t.Fatalf("no next steps: %s", out)
	}
	ctx := context.Background()
	l, err := f.st.ListBySlug(ctx, "club")
	if err != nil {
		t.Fatal(err)
	}
	s, err := f.st.Subscriber(ctx, l.ID, "boss@example.org")
	if err != nil || s.Sub.Role != listcore.RoleOwner || s.Member.DisplayName != "Bea Boss" {
		t.Fatalf("%+v %v", s, err)
	}
	if l.JoinPolicy != listcore.JoinInviteOnly {
		t.Errorf("a new list must start closed, got %s", l.JoinPolicy)
	}
	if code, _, errw := f.run("setup", "other", "Other", "o@lists.example.org", "x@example.org"); code != 1 || !strings.Contains(errw, "already has a list (club)") {
		t.Fatalf("second setup: %d %s", code, errw)
	}
	if code, _, _ := f.run("setup", "x", "X"); code != 2 {
		t.Fatalf("usage: %d", code)
	}
	if code, _, errw := f.run("setup", "y", "Y", "not-an-address", "x@example.org"); code != 1 || !strings.Contains(errw, "not a plain email") {
		t.Fatalf("%d %s", code, errw)
	}
}

func TestSetupAndListCreateMakeTheSlugFromTheNameWhenNoneIsGiven(t *testing.T) {
	f := newCfx(t, false)
	f.ok("setup", "The Allotment Club", "list@lists.example.org", "boss@example.org")
	ctx := context.Background()
	l, err := f.st.ListBySlug(ctx, "the-allotment-club")
	if err != nil || l.Name != "The Allotment Club" {
		t.Fatalf("setup without a slug: %+v %v", l, err)
	}
	// A second list by the same route, with its own address.
	f.ok("list", "create", "Choir", "choir@lists.example.org")
	if c, err := f.st.ListBySlug(ctx, "choir"); err != nil || c.Name != "Choir" {
		t.Fatalf("list create without a slug: %+v %v", c, err)
	}
}
