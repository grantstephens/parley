package sqlite

import (
	"sync"
	"testing"
	"time"

	"github.com/grantstephens/parley/listcore"
)

func (e *env) confirm(t *testing.T, email, name string, requested time.Time, policy listcore.JoinPolicy) (listcore.JoinOutcome, listcore.Subscriber) {
	t.Helper()
	out, sub, err := e.s.ConfirmJoin(e.ctx, listcore.ConfirmParams{
		ListID: e.list.ID, Email: email, Name: name, RequestedAt: requested,
		Policy: policy, Origin: "https://club.example.org", NoticeVersion: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	return out, sub
}

func (e *env) activeEmails(t *testing.T) []string {
	t.Helper()
	subs, err := e.s.ActiveSubscribers(e.ctx, e.list.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, s := range subs {
		out = append(out, s.Member.Email)
	}
	return out
}

func (e *env) rows(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.s.db.QueryRow(`SELECT count(*) FROM subscriptions`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestConfirmOnOpenListCreatesOneActiveMemberWithConsentRecord(t *testing.T) {
	e := newEnv(t)
	req := e.now.Add(-time.Hour)
	out, sub := e.confirm(t, "sam@example.org", "Sam", req, listcore.JoinOpen)
	if out != listcore.JoinActivated {
		t.Fatalf("outcome = %v", out)
	}
	got, err := e.s.Subscriber(e.ctx, e.list.ID, "SAM@example.org")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []listcore.Subscriber{sub, got} {
		sp := s.Sub
		if !sp.Active || sp.Status != listcore.StatusActive || sp.Method != listcore.MethodWebForm ||
			!sp.RequestedAt.Equal(req) || !sp.ConfirmedAt.Equal(*e.now) || sp.SourceOrigin != "https://club.example.org" ||
			sp.NoticeVersion != 4 || sp.Role != listcore.RoleMember || sp.Mode != e.list.DefaultMode {
			t.Errorf("sub = %+v", sp)
		}
		if s.Member.DisplayName != "Sam" {
			t.Errorf("name = %q", s.Member.DisplayName)
		}
	}
}

func TestSecondConfirmIsAlreadyActiveAndWritesNothing(t *testing.T) {
	e := newEnv(t)
	e.confirm(t, "sam@example.org", "Sam", *e.now, listcore.JoinOpen)
	*e.now = e.now.Add(time.Hour)
	out, _ := e.confirm(t, "sam@example.org", "Other", *e.now, listcore.JoinOpen)
	if out != listcore.JoinAlreadyActive {
		t.Fatalf("outcome = %v", out)
	}
	if e.rows(t) != 1 {
		t.Errorf("rows = %d", e.rows(t))
	}
	got, _ := e.s.Subscriber(e.ctx, e.list.ID, "sam@example.org")
	if got.Sub.ConfirmedAt.Equal(*e.now) || got.Member.DisplayName != "Sam" {
		t.Errorf("record was rewritten: %+v", got)
	}
}

func TestConfirmOnApprovalListIsPendingUntilApproved(t *testing.T) {
	e := newEnv(t)
	out, sub := e.confirm(t, "priya@example.org", "Priya", *e.now, listcore.JoinApproval)
	if out != listcore.JoinPendingApproval || sub.Sub.Active || sub.Sub.Status != listcore.StatusPendingApproval {
		t.Fatalf("%v %+v", out, sub.Sub)
	}
	if len(e.activeEmails(t)) != 0 {
		t.Fatal("pending member would receive posts")
	}
	// Confirming again stays pending.
	if out, _ := e.confirm(t, "priya@example.org", "", *e.now, listcore.JoinApproval); out != listcore.JoinPendingApproval {
		t.Errorf("repeat outcome = %v", out)
	}
	*e.now = e.now.Add(time.Hour)
	if err := e.s.ApproveMember(e.ctx, e.list.ID, sub.Member.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := e.s.Subscriber(e.ctx, e.list.ID, "priya@example.org")
	if !got.Sub.Active || got.Sub.Status != listcore.StatusActive || !got.Sub.ApprovedAt.Equal(*e.now) {
		t.Errorf("%+v", got.Sub)
	}
	if len(e.activeEmails(t)) != 1 {
		t.Error("approved member not delivered to")
	}
}

func TestUnsubscribeStopsDeliveryAndIsIdempotent(t *testing.T) {
	e := newEnv(t)
	_, sub := e.confirm(t, "sam@example.org", "Sam", *e.now, listcore.JoinOpen)
	first := e.now.Add(time.Hour)
	*e.now = first
	if err := e.s.Unsubscribe(e.ctx, e.list.ID, sub.Member.ID, listcore.ReasonOneClick); err != nil {
		t.Fatal(err)
	}
	*e.now = first.Add(time.Hour)
	if err := e.s.Unsubscribe(e.ctx, e.list.ID, sub.Member.ID, listcore.ReasonMember); err != nil {
		t.Fatal(err)
	}
	got, _ := e.s.Subscriber(e.ctx, e.list.ID, "sam@example.org")
	if got.Sub.Active || got.Sub.Status != listcore.StatusUnsubscribed ||
		!got.Sub.UnsubscribedAt.Equal(first) || got.Sub.UnsubscribeReason != listcore.ReasonOneClick {
		t.Errorf("%+v", got.Sub)
	}
	if len(e.activeEmails(t)) != 0 {
		t.Error("unsubscribed member still active")
	}
}

func TestOldConfirmCannotResubscribeSomeoneWhoLeft(t *testing.T) {
	e := newEnv(t)
	req := *e.now
	_, sub := e.confirm(t, "sam@example.org", "Sam", req, listcore.JoinOpen)
	*e.now = e.now.Add(time.Hour)
	e.s.Unsubscribe(e.ctx, e.list.ID, sub.Member.ID, listcore.ReasonMember)

	// A confirm requested before they left is refused.
	if out, _ := e.confirm(t, "sam@example.org", "", req, listcore.JoinOpen); out != listcore.JoinRefused {
		t.Fatalf("old confirm outcome = %v", out)
	}
	if len(e.activeEmails(t)) != 0 {
		t.Fatal("old mail resubscribed them")
	}
	// A fresh request after they left is a deliberate rejoin and writes a new pair.
	*e.now = e.now.Add(time.Hour)
	fresh := e.now.Add(-time.Minute)
	out, got := e.confirm(t, "sam@example.org", "", fresh, listcore.JoinOpen)
	if out != listcore.JoinActivated || !got.Sub.Active || !got.Sub.RequestedAt.Equal(fresh) || !got.Sub.ConfirmedAt.Equal(*e.now) {
		t.Fatalf("%v %+v", out, got.Sub)
	}
	if got.Sub.UnsubscribeReason != "" || !got.Sub.UnsubscribedAt.IsZero() {
		t.Errorf("rejoin left old leave data: %+v", got.Sub)
	}
	if e.rows(t) != 1 {
		t.Errorf("rows = %d", e.rows(t))
	}
}

func TestSuppressedAddressConfirmIsRefused(t *testing.T) {
	e := newEnv(t)
	if err := e.s.SuppressMember(e.ctx, "Bounce@Example.org", "hard bounce"); err != nil {
		t.Fatal(err)
	}
	if out, _ := e.confirm(t, "bounce@example.org", "", *e.now, listcore.JoinOpen); out != listcore.JoinRefused {
		t.Fatalf("outcome = %v", out)
	}
	if ok, _ := e.s.IsSuppressed(e.ctx, "BOUNCE@example.org"); !ok {
		t.Error("IsSuppressed false")
	}
	if ok, _ := e.s.IsSuppressed(e.ctx, "fine@example.org"); ok {
		t.Error("IsSuppressed true for a clean address")
	}
}

func TestConfirmNeverOverwritesAName(t *testing.T) {
	e := newEnv(t)
	e.member(t, "jane@members.example.org") // display name = the address
	if err := e.s.SetProfile(e.ctx, 1, "Jane Real", true); err != nil {
		t.Fatal(err)
	}
	e.confirm(t, "jane@members.example.org", "Mallory", *e.now, listcore.JoinOpen)
	m, _ := e.s.MemberByID(e.ctx, 1)
	if m.DisplayName != "Jane Real" || !m.ShowAddress {
		t.Errorf("%+v", m)
	}
}

func TestNewMemberWithNoNameStaysNameless(t *testing.T) {
	e := newEnv(t)
	_, sub := e.confirm(t, "sam.smith@example.org", "", *e.now, listcore.JoinOpen)
	if sub.Member.DisplayName != "" {
		t.Errorf("a name was made up from the address: %q", sub.Member.DisplayName)
	}
}

func TestMembersListsPendingFirst(t *testing.T) {
	e := newEnv(t)
	e.member(t, "b@example.org")
	e.member(t, "a@example.org")
	e.confirm(t, "z@example.org", "Z", *e.now, listcore.JoinApproval)
	subs, err := e.s.Members(e.ctx, e.list.ID)
	if err != nil || len(subs) != 3 {
		t.Fatal(subs, err)
	}
	if subs[0].Member.Email != "z@example.org" || subs[1].Member.Email != "a@example.org" || subs[2].Member.Email != "b@example.org" {
		t.Errorf("order: %s %s %s", subs[0].Member.Email, subs[1].Member.Email, subs[2].Member.Email)
	}
}

func TestRemoveMemberDeletesOnlyTheSubscription(t *testing.T) {
	e := newEnv(t)
	sub := e.member(t, "a@example.org")
	if err := e.s.RemoveMember(e.ctx, e.list.ID, sub.Member.ID); err != nil {
		t.Fatal(err)
	}
	if e.rows(t) != 0 {
		t.Error("subscription survived")
	}
	if _, err := e.s.MemberByID(e.ctx, sub.Member.ID); err != nil {
		t.Errorf("member row removed: %v", err)
	}
}

func TestUpdateListChangesJoinPolicyAndNotice(t *testing.T) {
	e := newEnv(t)
	l := e.list
	l.JoinPolicy, l.PrivacyNotice, l.NoticeVersion = listcore.JoinOpen, "hello", 2
	if err := e.s.UpdateList(e.ctx, l); err != nil {
		t.Fatal(err)
	}
	got, _ := e.s.ListByID(e.ctx, l.ID)
	if got.JoinPolicy != listcore.JoinOpen || got.PrivacyNotice != "hello" || got.NoticeVersion != 2 {
		t.Errorf("%+v", got)
	}
}

func TestConcurrentConfirmsLeaveOneRow(t *testing.T) {
	e := newEnv(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.s.ConfirmJoin(e.ctx, listcore.ConfirmParams{ListID: e.list.ID, Email: "sam@example.org", RequestedAt: *e.now, Policy: listcore.JoinOpen})
		}()
	}
	wg.Wait()
	if e.rows(t) != 1 {
		t.Fatalf("rows = %d", e.rows(t))
	}
	var n int
	e.s.db.QueryRow(`SELECT count(*) FROM members`).Scan(&n)
	if n != 1 {
		t.Fatalf("members = %d", n)
	}
}

func TestRejoiningDoesNotRestoreAStaffRole(t *testing.T) {
	e := newEnv(t)
	sub := e.member(t, "mod@x.example")
	if err := e.s.SetRole(e.ctx, e.list.ID, sub.Member.ID, listcore.RoleModerator); err != nil {
		t.Fatal(err)
	}
	yes := true
	e.s.SetCanPost(e.ctx, e.list.ID, sub.Member.ID, &yes)
	if err := e.s.Unsubscribe(e.ctx, e.list.ID, sub.Member.ID, listcore.ReasonAdmin); err != nil {
		t.Fatal(err)
	}
	e.confirm(t, "mod@x.example", "", *e.now, listcore.JoinOpen)
	got, err := e.s.SubscriberByMemberID(e.ctx, e.list.ID, sub.Member.ID)
	if err != nil || !got.Sub.Active {
		t.Fatalf("not rejoined: %+v %v", got.Sub, err)
	}
	if got.Sub.Role != listcore.RoleMember || got.Sub.CanPost != nil {
		t.Errorf("a removed moderator came back as %v (can_post %v)", got.Sub.Role, got.Sub.CanPost)
	}
}
