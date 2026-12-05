package sqlite

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/grantstephens/parley/listcore"
)

type env struct {
	s    *Store
	ctx  context.Context
	list listcore.List
	now  *time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	return newEnvAt(t, filepath.Join(t.TempDir(), "t.db"))
}

func newEnvAt(t *testing.T, path string) *env {
	t.Helper()
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	s, err := Open(path, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	ctx := context.Background()
	l, err := s.CreateList(ctx, listcore.NewList("council", "Council", "council@lists.example.org"))
	if err != nil {
		t.Fatal(err)
	}
	return &env{s: s, ctx: ctx, list: l, now: &now}
}

func (e *env) member(t *testing.T, email string) listcore.Subscriber {
	t.Helper()
	sub, err := e.s.AddMember(e.ctx, e.list.ID, listcore.Member{Email: email, DisplayName: email}, listcore.RoleMember, listcore.ModeAll)
	if err != nil {
		t.Fatal(err)
	}
	return sub
}

func (e *env) msg(orig string) listcore.StoredMessage {
	return listcore.StoredMessage{
		ListID: e.list.ID, OriginalMessageID: orig, OurMessageID: "<our-" + orig + ">",
		FromEmail: "a@x.example", Subject: "hi", Text: "body", Disposition: listcore.Accepted,
		ReceivedAt: *e.now,
	}
}

func TestSubscriberLookupIsCaseInsensitive(t *testing.T) {
	e := newEnv(t)
	e.member(t, "jane@members.example.org")
	got, err := e.s.Subscriber(e.ctx, e.list.ID, "Jane@Members.Example.ORG")
	if err != nil || got.Member.Email != "jane@members.example.org" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, err := e.s.Subscriber(e.ctx, e.list.ID, "nobody@x.example"); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestSaveMessageIsIdempotent(t *testing.T) {
	e := newEnv(t)
	m := e.msg("<a@x>")
	m.Attachments = []listcore.Attachment{{Filename: "r.pdf", ContentType: "application/pdf", Data: []byte{0, 1, 2, 255}}}
	m.Inline = []listcore.Attachment{{Filename: "l.png", ContentType: "image/png", Data: []byte("png"), ContentID: "cid1"}}
	id1, created1, err := e.s.SaveMessage(e.ctx, m, nil)
	if err != nil || !created1 {
		t.Fatal(id1, created1, err)
	}
	id2, created2, err := e.s.SaveMessage(e.ctx, m, nil)
	if err != nil || created2 || id2 != id1 {
		t.Fatal(id2, created2, err)
	}
	got, err := e.s.MessageByID(e.ctx, id1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Attachments) != 1 || !bytes.Equal(got.Attachments[0].Data, m.Attachments[0].Data) || got.Attachments[0].Filename != "r.pdf" {
		t.Errorf("attachments = %+v", got.Attachments)
	}
	if len(got.Inline) != 1 || got.Inline[0].ContentID != "cid1" || string(got.Inline[0].Data) != "png" {
		t.Errorf("inline = %+v", got.Inline)
	}
}

func (e *env) outboxIDs(t *testing.T) []string {
	t.Helper()
	rows, err := e.s.db.QueryContext(e.ctx, `SELECT id FROM outbox ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		rows.Scan(&id)
		ids = append(ids, id)
	}
	return ids
}

func TestSaveMessageEnqueuesAtomically(t *testing.T) {
	e := newEnv(t)
	id, _, err := e.s.SaveMessage(e.ctx, e.msg("<a@x>"), []int64{2, 3})
	if err != nil {
		t.Fatal(err)
	}
	ids := e.outboxIDs(t)
	if len(ids) != 2 || ids[0] != itoa(id)+"-2" || ids[1] != itoa(id)+"-3" {
		t.Fatalf("outbox = %v", ids)
	}
	held := e.msg("<b@x>")
	held.Disposition = listcore.Held
	if _, _, err := e.s.SaveMessage(e.ctx, held, []int64{2, 3}); err != nil {
		t.Fatal(err)
	}
	if got := e.outboxIDs(t); len(got) != 2 {
		t.Fatalf("held message enqueued: %v", got)
	}
}

func itoa(i int64) string { return strconv.FormatInt(i, 10) }

func TestSaveMessageDuplicateStillEnqueuesMissingRecipients(t *testing.T) {
	e := newEnv(t)
	m := e.msg("<a@x>")
	// Simulate a crash: message row and one outbox row only.
	res, err := e.s.db.ExecContext(e.ctx, `INSERT INTO messages (list_id, original_message_id, our_message_id, from_email, subject, body_text, disposition, received_at)
		VALUES (?, ?, ?, 'a@x.example', 'hi', 'body', 'accepted', ?)`, e.list.ID, m.OriginalMessageID, m.OurMessageID, e.now.Unix())
	if err != nil {
		t.Fatal(err)
	}
	mid, _ := res.LastInsertId()
	if _, err := e.s.db.ExecContext(e.ctx, `INSERT INTO outbox (id, message_id, member_id, state, attempts) VALUES (?, ?, 2, 'pending', 0)`, itoa(mid)+"-2", mid); err != nil {
		t.Fatal(err)
	}
	id, created, err := e.s.SaveMessage(e.ctx, m, []int64{2, 3})
	if err != nil || created || id != mid {
		t.Fatal(id, created, err)
	}
	ids := e.outboxIDs(t)
	if len(ids) != 2 || ids[0] != itoa(mid)+"-2" || ids[1] != itoa(mid)+"-3" {
		t.Fatalf("outbox = %v", ids)
	}
}

func TestFindByMessageIDMatchesOriginalAndOurs(t *testing.T) {
	e := newEnv(t)
	id, _, _ := e.s.SaveMessage(e.ctx, e.msg("<a@x>"), nil)
	for _, q := range []string{"<a@x>", "<our-<a@x>>"} {
		got, err := e.s.FindByMessageID(e.ctx, e.list.ID, q)
		if err != nil || got.ID != id {
			t.Errorf("%s: %+v %v", q, got, err)
		}
	}
	if _, err := e.s.FindByMessageID(e.ctx, e.list.ID, "<nope@x>"); !errors.Is(err, listcore.ErrNotFound) {
		t.Errorf("err = %v", err)
	}
}

func TestAncestorsAreOldestFirst(t *testing.T) {
	e := newEnv(t)
	m1 := e.msg("<1@x>")
	m1.Attachments = []listcore.Attachment{{Filename: "big.bin", Data: []byte("blob")}}
	id1, _, _ := e.s.SaveMessage(e.ctx, m1, nil)
	m2 := e.msg("<2@x>")
	m2.ParentID = id1
	id2, _, _ := e.s.SaveMessage(e.ctx, m2, nil)
	m3 := e.msg("<3@x>")
	m3.ParentID = id2
	id3, _, _ := e.s.SaveMessage(e.ctx, m3, nil)
	got, err := e.s.Ancestors(e.ctx, id3)
	if err != nil || len(got) != 2 || got[0].ID != id1 || got[1].ID != id2 {
		t.Fatalf("%+v %v", got, err)
	}
	for _, a := range got {
		if len(a.Attachments)+len(a.Inline) != 0 {
			t.Errorf("Ancestors loaded attachment blobs for %d", a.ID)
		}
	}
}

func TestClaimThenCompleteRemovesFromQueue(t *testing.T) {
	e := newEnv(t)
	e.s.SaveMessage(e.ctx, e.msg("<a@x>"), []int64{2})
	items, err := e.s.ClaimOutbox(e.ctx, 10)
	if err != nil || len(items) != 1 || items[0].Attempts != 1 || items[0].MemberID != 2 {
		t.Fatalf("%+v %v", items, err)
	}
	if again, _ := e.s.ClaimOutbox(e.ctx, 10); len(again) != 0 {
		t.Fatalf("claimed twice: %+v", again)
	}
	if err := e.s.CompleteOutbox(e.ctx, items[0], "prov-1"); err != nil {
		t.Fatal(err)
	}
	*e.now = e.now.Add(time.Hour)
	if again, _ := e.s.ClaimOutbox(e.ctx, 10); len(again) != 0 {
		t.Fatalf("completed item reclaimed: %+v", again)
	}
}

func TestClaimReclaimsStaleSending(t *testing.T) {
	e := newEnv(t)
	e.s.SaveMessage(e.ctx, e.msg("<a@x>"), []int64{2})
	e.s.ClaimOutbox(e.ctx, 10)
	*e.now = e.now.Add(4 * time.Minute)
	if got, _ := e.s.ClaimOutbox(e.ctx, 10); len(got) != 0 {
		t.Fatalf("reclaimed at 4 minutes: %+v", got)
	}
	*e.now = e.now.Add(2 * time.Minute)
	got, err := e.s.ClaimOutbox(e.ctx, 10)
	if err != nil || len(got) != 1 || got[0].Attempts != 2 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestFailOutboxBecomesTerminalAfterMaxAttempts(t *testing.T) {
	e := newEnv(t)
	e.s.SaveMessage(e.ctx, e.msg("<a@x>"), []int64{2})
	for i := 1; i <= listcore.MaxOutboxAttempts; i++ {
		items, err := e.s.ClaimOutbox(e.ctx, 10)
		if err != nil || len(items) != 1 || items[0].Attempts != i {
			t.Fatalf("attempt %d: %+v %v", i, items, err)
		}
		if err := e.s.FailOutbox(e.ctx, items[0], "boom"); err != nil {
			t.Fatal(err)
		}
		*e.now = e.now.Add(9 * time.Hour)
	}
	*e.now = e.now.Add(time.Hour)
	if got, _ := e.s.ClaimOutbox(e.ctx, 10); len(got) != 0 {
		t.Fatalf("terminal item claimed: %+v", got)
	}
}

func TestCountAcceptedCountsWindowAndSender(t *testing.T) {
	e := newEnv(t)
	save := func(orig string, sender int64, at time.Time, d listcore.Disposition) {
		m := e.msg(orig)
		m.SenderMemberID, m.ReceivedAt, m.Disposition = sender, at, d
		if _, _, err := e.s.SaveMessage(e.ctx, m, nil); err != nil {
			t.Fatal(err)
		}
	}
	save("<1@x>", 5, e.now.Add(-10*time.Minute), listcore.Accepted)
	save("<2@x>", 5, e.now.Add(-2*time.Hour), listcore.Accepted)
	save("<3@x>", 6, e.now.Add(-5*time.Minute), listcore.Accepted)
	save("<4@x>", 5, e.now.Add(-5*time.Minute), listcore.Held)
	since := e.now.Add(-time.Hour)
	if n, _ := e.s.CountAccepted(e.ctx, e.list.ID, 5, since); n != 1 {
		t.Errorf("sender 5 = %d", n)
	}
	if n, _ := e.s.CountAccepted(e.ctx, e.list.ID, 0, since); n != 2 {
		t.Errorf("list = %d", n)
	}
}

func TestActiveSubscribersExcludesInactive(t *testing.T) {
	e := newEnv(t)
	e.member(t, "a@x.example")
	b := e.member(t, "b@x.example")
	if _, err := e.s.db.ExecContext(e.ctx, `UPDATE subscriptions SET active=0 WHERE member_id=?`, b.Member.ID); err != nil {
		t.Fatal(err)
	}
	got, err := e.s.ActiveSubscribers(e.ctx, e.list.ID)
	if err != nil || len(got) != 1 || got[0].Member.Email != "a@x.example" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestListByIDRoundTrips(t *testing.T) {
	e := newEnv(t)
	got, err := e.s.ListByID(e.ctx, e.list.ID)
	if err != nil || !reflect.DeepEqual(got, e.list) {
		t.Fatalf("got %+v, %v want %+v", got, err, e.list)
	}
	if _, err := e.s.ListByID(e.ctx, 999); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestFailOutboxBacksOffBeforeRetry(t *testing.T) {
	e := newEnv(t)
	e.s.SaveMessage(e.ctx, e.msg("<a@x>"), []int64{2})
	items, _ := e.s.ClaimOutbox(e.ctx, 10)
	if err := e.s.FailOutbox(e.ctx, items[0], "503"); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.s.ClaimOutbox(e.ctx, 10); len(got) != 0 {
		t.Fatalf("retried with no backoff: %+v", got)
	}
	*e.now = e.now.Add(10 * time.Minute)
	if got, _ := e.s.ClaimOutbox(e.ctx, 10); len(got) != 1 {
		t.Fatalf("not retried after backoff: %+v", got)
	}
}

func TestStaleWorkerCannotUndoCompletedSend(t *testing.T) {
	e := newEnv(t)
	e.s.SaveMessage(e.ctx, e.msg("<a@x>"), []int64{2})
	a, _ := e.s.ClaimOutbox(e.ctx, 10)
	*e.now = e.now.Add(6 * time.Minute)
	b, _ := e.s.ClaimOutbox(e.ctx, 10)
	if len(b) != 1 {
		t.Fatalf("reclaim: %+v", b)
	}
	if err := e.s.CompleteOutbox(e.ctx, b[0], "p"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.FailOutbox(e.ctx, a[0], "late"); !errors.Is(err, listcore.ErrLostLease) {
		t.Fatalf("stale fail err = %v", err)
	}
	if err := e.s.CompleteOutbox(e.ctx, a[0], "p2"); !errors.Is(err, listcore.ErrLostLease) {
		t.Fatalf("stale complete err = %v", err)
	}
	*e.now = e.now.Add(time.Hour)
	if got, _ := e.s.ClaimOutbox(e.ctx, 10); len(got) != 0 {
		t.Fatalf("completed item came back: %+v", got)
	}
}

func TestCountAcceptedFromCountsByEmailCaseInsensitively(t *testing.T) {
	e := newEnv(t)
	for i, from := range []string{"Stranger@x.example", "stranger@x.example", "other@x.example"} {
		m := e.msg("<" + itoa(int64(i)) + "@x>")
		m.FromEmail = from
		e.s.SaveMessage(e.ctx, m, nil)
	}
	if n, err := e.s.CountAcceptedFrom(e.ctx, e.list.ID, "STRANGER@x.example", e.now.Add(-time.Hour)); err != nil || n != 2 {
		t.Fatalf("n=%d err=%v", n, err)
	}
}

func TestStoredHeadersRoundTrip(t *testing.T) {
	e := newEnv(t)
	m := e.msg("<h@x>")
	m.Headers = []listcore.Header{{Name: "Content-Language", Value: "en"}}
	id, _, _ := e.s.SaveMessage(e.ctx, m, nil)
	got, _ := e.s.MessageByID(e.ctx, id)
	if len(got.Headers) != 1 || got.Headers[0].Value != "en" {
		t.Fatalf("%+v", got.Headers)
	}
}

func TestAbandonOutboxIsTerminalImmediately(t *testing.T) {
	e := newEnv(t)
	e.s.SaveMessage(e.ctx, e.msg("<a@x>"), []int64{2})
	items, _ := e.s.ClaimOutbox(e.ctx, 10)
	if err := e.s.AbandonOutbox(e.ctx, items[0], "422 invalid to"); err != nil {
		t.Fatal(err)
	}
	*e.now = e.now.Add(24 * time.Hour)
	if got, _ := e.s.ClaimOutbox(e.ctx, 10); len(got) != 0 {
		t.Fatalf("abandoned item claimed again: %+v", got)
	}
	if err := e.s.AbandonOutbox(e.ctx, items[0], "again"); !errors.Is(err, listcore.ErrLostLease) {
		t.Fatalf("second abandon = %v, want ErrLostLease", err)
	}
}

func TestRecordProviderMessageIDThenFind(t *testing.T) {
	e := newEnv(t)
	id, _, _ := e.s.SaveMessage(e.ctx, e.msg("<a@x>"), []int64{2})
	items, _ := e.s.ClaimOutbox(e.ctx, 10)
	if err := e.s.CompleteOutbox(e.ctx, items[0], "prov-1"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.RecordProviderMessageID(e.ctx, "prov-1", "y@amazonses.com"); err != nil {
		t.Fatal(err)
	}
	got, err := e.s.FindByMessageID(e.ctx, e.list.ID, "<y@amazonses.com>")
	if err != nil || got.ID != id {
		t.Fatalf("find by provider id: %+v %v", got, err)
	}
	if err := e.s.RecordProviderMessageID(e.ctx, "no-such", "<z@amazonses.com>"); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("unknown provider id = %v, want ErrNotFound", err)
	}
}

func TestMailboxMessageIDs(t *testing.T) {
	e := newEnv(t)
	a, b := e.member(t, "a@members.example.org"), e.member(t, "b@members.example.org")
	m1 := e.msg("<m1@a>")
	m1.SenderMemberID = a.Member.ID
	id1, _, _ := e.s.SaveMessage(e.ctx, m1, []int64{b.Member.ID})
	m2 := e.msg("<m2@a>")
	m2.SenderMemberID = a.Member.ID
	id2, _, _ := e.s.SaveMessage(e.ctx, m2, nil)
	items, _ := e.s.ClaimOutbox(e.ctx, 10)
	e.s.CompleteOutbox(e.ctx, items[0], "prov-b1")
	e.s.RecordProviderMessageID(e.ctx, "prov-b1", "<b1@amazonses.com>")

	gotB, err := e.s.MailboxMessageIDs(e.ctx, b.Member.ID, []int64{id1, id2})
	if err != nil || len(gotB) != 1 || gotB[id1] != "<b1@amazonses.com>" {
		t.Fatalf("recipient mailbox = %v, %v (want only m1 -> provider id)", gotB, err)
	}
	gotA, _ := e.s.MailboxMessageIDs(e.ctx, a.Member.ID, []int64{id1, id2})
	if gotA[id1] != "<m1@a>" || gotA[id2] != "<m2@a>" {
		t.Fatalf("sender mailbox = %v, want original ids", gotA)
	}
}

func TestSuppressedMemberIsNotDeliveredToButStaysActive(t *testing.T) {
	e := newEnv(t)
	a := e.member(t, "a@members.example.org")
	e.member(t, "b@members.example.org")
	if err := e.s.SuppressMember(e.ctx, "A@Members.Example.org", "bounce"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SuppressMember(e.ctx, "a@members.example.org", "bounce"); err != nil {
		t.Fatalf("second suppress: %v", err)
	}
	act, _ := e.s.ActiveSubscribers(e.ctx, e.list.ID)
	if len(act) != 1 || act[0].Member.Email != "b@members.example.org" {
		t.Fatalf("delivery list = %+v", act)
	}
	byID, _ := e.s.SubscriberByMemberID(e.ctx, e.list.ID, a.Member.ID)
	byEmail, _ := e.s.Subscriber(e.ctx, e.list.ID, "a@members.example.org")
	for _, sub := range []listcore.Subscription{byID.Sub, byEmail.Sub} {
		if !sub.Suppressed || !sub.Active {
			t.Fatalf("a suppressed member is still a member (Active) but flagged Suppressed: %+v", sub)
		}
	}
}

func TestRetryScheduleSpansHalfADayInsideTheIdempotencyWindow(t *testing.T) {
	want := []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, time.Hour, 4 * time.Hour, 8 * time.Hour}
	var total time.Duration
	for i, w := range want {
		if got := backoff(i + 1); got != w {
			t.Errorf("backoff(%d) = %v, want %v", i+1, got, w)
		}
		total += w
	}
	if listcore.MaxOutboxAttempts != len(want)+1 {
		t.Errorf("MaxOutboxAttempts = %d, want %d", listcore.MaxOutboxAttempts, len(want)+1)
	}
	if total >= 24*time.Hour {
		t.Errorf("schedule %v outlives Resend's 24h idempotency retention", total)
	}
}

func TestOutboxLookupsUseIndexes(t *testing.T) {
	e := newEnv(t)
	for name, q := range map[string]string{
		"find by provider message id": sqlOutboxByProviderMessageID,
		"record provider message id":  sqlRecordProviderMessageID,
		"mailbox ids":                 sqlMailboxProviderIDs,
	} {
		args := strings.Count(q, "?")
		in := make([]any, args)
		for i := range in {
			in[i] = "x"
		}
		rows, err := e.s.db.QueryContext(e.ctx, "EXPLAIN QUERY PLAN "+q, in...)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for rows.Next() {
			var id, parent, unused int
			var detail string
			rows.Scan(&id, &parent, &unused, &detail)
			if strings.HasPrefix(detail, "SCAN outbox") {
				t.Errorf("%s does a full table scan: %s", name, detail)
			}
		}
		rows.Close()
	}
}
