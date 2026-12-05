package listcore_test

import (
	"strings"
	"testing"
	"time"

	"github.com/grantstephens/parley/listcore"
)

// failAll gives up on every queued copy, as if the provider kept refusing.
func (f *fx) failAll(reason string) int {
	f.t.Helper()
	items, err := f.st.ClaimOutbox(f.ctx, 100)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, it := range items {
		if err := f.st.AbandonOutbox(f.ctx, it, reason); err != nil {
			f.t.Fatal(err)
		}
	}
	return len(items)
}

func TestFailedDeliveriesAreReportedAlertedOnceAndCanBeRetried(t *testing.T) {
	f := newFx(t)
	a, fk, _ := f.admin()
	owner, err := f.st.AddMember(f.ctx, f.list.ID, listcore.Member{Email: "owner@members.example.org", DisplayName: "Olive"}, listcore.RoleOwner, listcore.ModeAll)
	if err != nil {
		t.Fatal(err)
	}
	res := f.ingest(f.msg("jane@members.example.org", "<one@x>"))
	if n := f.failAll("daily_quota_exceeded: you have reached your daily email sending quota"); n != 3 {
		t.Fatalf("expected copies for bob, dee and the owner, failed %d", n)
	}
	rep, err := f.st.DeliveryReport(f.ctx, f.list.ID, f.now.Add(-listcore.DeliveryWindow))
	if err != nil {
		t.Fatal(err)
	}
	if rep.FailedRecent != 3 || len(rep.Failures) != 1 || rep.Failures[0].Copies != 3 || rep.Waiting != 0 {
		t.Fatalf("report: %+v", rep)
	}
	if h := listcore.DeliveryHint(rep.Failures[0].LastError); !strings.Contains(h, "100 emails a day") {
		t.Fatalf("a quota error should say so: %q", h)
	}
	items := listcore.CheckDelivery(rep, *f.now)
	if items[2].Status != listcore.DNSFail || items[0].Status != listcore.DNSOK {
		t.Fatalf("check lines: %+v", items)
	}

	// The owner, and only the owner, is told, once.
	if n, err := a.NotifyDeliveryProblems(f.ctx); err != nil || n != 1 {
		t.Fatalf("alerts: %d %v", n, err)
	}
	sent := fk.Sent()
	if len(sent) != 1 || sent[0].To.Address != owner.Member.Email || !strings.Contains(sent[0].Text, "/admin/council/dns#delivery") {
		t.Fatalf("alert mail: %+v", sent)
	}
	if n, _ := a.NotifyDeliveryProblems(f.ctx); n != 0 || len(fk.Sent()) != 1 {
		t.Fatal("the same failures were alerted twice")
	}
	// Later, with nothing new, still quiet; with something new, one more.
	*f.now = f.now.Add(7 * time.Hour)
	if n, _ := a.NotifyDeliveryProblems(f.ctx); n != 0 {
		t.Fatal("alerted about failures it had already reported")
	}
	f.ingest(f.msg("jane@members.example.org", "<two@x>"))
	f.failAll("401 unauthorized")
	if n, _ := a.NotifyDeliveryProblems(f.ctx); n != 1 || len(fk.Sent()) != 2 {
		t.Fatalf("new failures after the quiet period were not reported: %d", len(fk.Sent()))
	}

	// Retrying puts that post's copies back, for that list only.
	if n, _ := f.st.RetryFailed(f.ctx, f.list.ID+99, res.MessageID); n != 0 {
		t.Fatal("retried a post through another list")
	}
	if n, err := f.st.RetryFailed(f.ctx, f.list.ID, res.MessageID); err != nil || n != 3 {
		t.Fatalf("retry: %d %v", n, err)
	}
	rep, _ = f.st.DeliveryReport(f.ctx, f.list.ID, f.now.Add(-listcore.DeliveryWindow))
	if rep.Waiting != 3 || rep.Retrying != 0 || rep.FailedRecent != 3 {
		t.Fatalf("after retry (the second post is still failed): %+v", rep)
	}
}

func TestLastSentIsRecordedWhenACopyGoesOut(t *testing.T) {
	f := newFx(t)
	fk := f.withFake()
	f.ingest(f.msg("jane@members.example.org", "<one@x>"))
	rep, _ := f.st.DeliveryReport(f.ctx, f.list.ID, f.now.Add(-time.Hour))
	if rep.Waiting != 2 || !rep.LastSent.IsZero() {
		t.Fatalf("before: %+v", rep)
	}
	f.deliverWith(fk)
	rep, _ = f.st.DeliveryReport(f.ctx, f.list.ID, f.now.Add(-time.Hour))
	if rep.Waiting != 0 || !rep.LastSent.Equal(*f.now) {
		t.Fatalf("after: %+v (now %v)", rep, *f.now)
	}
}

func TestTheDeliveryCheckCallsAStuckQueueStuck(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	fresh := listcore.CheckDelivery(listcore.DeliveryReport{Waiting: 3, OldestWaiting: now.Add(-2 * time.Minute), LastSent: now.Add(-time.Minute)}, now)
	if fresh[0].Status != listcore.DNSOK || fresh[0].Fix != "" {
		t.Fatalf("a fresh queue is normal: %+v", fresh[0])
	}
	stuck := listcore.CheckDelivery(listcore.DeliveryReport{Waiting: 3, OldestWaiting: now.Add(-40 * time.Minute)}, now)
	if stuck[0].Status != listcore.DNSWarn || stuck[0].Fix == "" {
		t.Fatalf("a queue 40 minutes old is stuck: %+v", stuck[0])
	}
	retrying := listcore.CheckDelivery(listcore.DeliveryReport{Waiting: 1, Retrying: 1, OldestWaiting: now.Add(-time.Minute)}, now)
	if retrying[0].Status != listcore.DNSWarn {
		t.Fatalf("a copy already failing is a warning: %+v", retrying[0])
	}
	quiet := listcore.CheckDelivery(listcore.DeliveryReport{}, now)
	for _, it := range quiet {
		if it.Status != listcore.DNSOK {
			t.Fatalf("an idle, healthy list shows %+v", it)
		}
	}
}

func TestApprovalAlertsGoToOrganisersOncePerHourAndOnlyForNewRequests(t *testing.T) {
	f := newFx(t)
	a, fk, _ := f.admin()
	owner, _ := f.st.AddMember(f.ctx, f.list.ID, listcore.Member{Email: "owner@members.example.org", DisplayName: "Olive"}, listcore.RoleOwner, listcore.ModeAll)
	request := func(email string) {
		if _, _, err := f.st.ConfirmJoin(f.ctx, listcore.ConfirmParams{ListID: f.list.ID, Email: email, Name: "X", RequestedAt: *f.now, Policy: listcore.JoinApproval, NoticeVersion: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if n, _ := a.NotifyApprovals(f.ctx); n != 0 || len(fk.Sent()) != 0 {
		t.Fatal("alerted with nobody waiting")
	}
	request("wanda@example.org")
	if n, err := a.NotifyApprovals(f.ctx); err != nil || n != 1 {
		t.Fatalf("alerts: %d %v", n, err)
	}
	to := map[string]bool{}
	for _, m := range fk.Sent() {
		to[m.To.Address] = true
		if !strings.Contains(m.Text, "1 person is waiting") || !strings.Contains(m.Text, "/admin/council/members") {
			t.Fatalf("alert text: %q", m.Text)
		}
	}
	if len(to) != 2 || !to[owner.Member.Email] || !to[f.dee.Member.Email] {
		t.Fatalf("want the owner and the moderator, got %v", to)
	}
	// Wanda is still waiting but is not new: silence, even after the hour.
	*f.now = f.now.Add(2 * time.Hour)
	if n, _ := a.NotifyApprovals(f.ctx); n != 0 {
		t.Fatal("alerted again about the same person")
	}
	request("walter@example.org")
	before := len(fk.Sent())
	if n, _ := a.NotifyApprovals(f.ctx); n != 1 || len(fk.Sent()) != before+2 {
		t.Fatalf("a new request after the hour was not reported")
	}
	if last := fk.Sent()[len(fk.Sent())-1]; !strings.Contains(last.Text, "2 people are waiting") {
		t.Fatalf("the alert should count everyone waiting: %q", last.Text)
	}
	// Inside the hour, a further request waits for the next alert.
	request("wendy@example.org")
	if n, _ := a.NotifyApprovals(f.ctx); n != 0 {
		t.Fatal("alerts came less than an hour apart")
	}
}
