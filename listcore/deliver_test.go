package listcore_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/grantstephens/parley/listcore"
	"github.com/grantstephens/parley/provider/fake"
)

func (f *fx) withFake() *fake.Sender {
	s := fake.New()
	f.p.Sender = s
	return s
}

func (f *fx) deliver() int {
	f.t.Helper()
	n, err := f.p.Deliver(f.ctx, 100)
	if err != nil {
		f.t.Fatal(err)
	}
	return n
}

func TestDeliverSendsOneMessagePerRecipient(t *testing.T) {
	f := newFx(t)
	fk := f.withFake()
	f.ingest(f.msg("jane@members.example.org", "<m1@x>"))
	if n := f.deliver(); n != 2 {
		t.Fatalf("sent = %d", n)
	}
	sent := fk.Sent()
	if len(sent) != 2 || sent[0].MessageID != sent[1].MessageID || sent[0].MessageID != "<our-1@lists.example.org>" {
		t.Fatalf("%+v", sent)
	}
	got := map[string]bool{sent[0].To.Address: true, sent[1].To.Address: true}
	if !got["bob@members.example.org"] || !got["dee@members.example.org"] || len(got) != 2 {
		t.Errorf("recipients %v", got)
	}
	for _, m := range sent {
		if m.From.Name != "Jane Member via Council" {
			t.Errorf("From = %+v", m.From)
		}
		if !strings.Contains(m.Text, "https://lists.example.org/u/") {
			t.Errorf("links missing: %q", m.Text)
		}
	}
	if n := f.deliver(); n != 0 {
		t.Errorf("second deliver sent %d", n)
	}
}

func TestDeliverNonMemberSenderUsesNeutralLabel(t *testing.T) {
	f := newFx(t)
	fk := f.withFake()
	open := listcore.NewList("open", "Open", "open@lists.example.org")
	open.NonMemberPolicy = listcore.NonMemberAccept
	open, _ = f.st.CreateList(f.ctx, open)
	if _, err := f.st.AddMember(f.ctx, open.ID, listcore.Member{Email: "bob@members.example.org", DisplayName: "Bob"}, listcore.RoleMember, listcore.ModeAll); err != nil {
		t.Fatal(err)
	}
	in := f.msg("stranger@elsewhere.example", "<n1@x>")
	in.Recipient = open.Address
	in.From.Name = "Treasurer"
	in.AuthResults = strings.Replace(f.aligned, "members.example.org", "elsewhere.example", -1)
	if r := f.ingest(in); r.Disposition != listcore.Accepted || r.Queued != 1 {
		t.Fatalf("%+v", r)
	}
	f.deliver()
	sent := fk.Sent()
	if len(sent) != 1 {
		t.Fatalf("%+v", sent)
	}
	m := sent[0]
	if m.From.Name != "A member via Open" || strings.Contains(m.Text+m.From.String(), "stranger@") || strings.Contains(m.Text, "Treasurer") {
		t.Errorf("From=%+v text=%q", m.From, m.Text)
	}
}

// completeFailsOnce lets a send succeed and then loses the acknowledgement.
type completeFailsOnce struct {
	listcore.Store
	failed bool
}

func (s *completeFailsOnce) CompleteOutbox(ctx context.Context, it listcore.OutboxItem, providerID string) error {
	if !s.failed {
		s.failed = true
		return errors.New("simulated crash before recording send")
	}
	return s.Store.CompleteOutbox(ctx, it, providerID)
}

func TestDeliverSurvivesCrashWithoutDoubleSend(t *testing.T) {
	f := newFx(t)
	fk := f.withFake()
	f.ingest(f.msg("jane@members.example.org", "<m1@x>"))
	f.p.Store = &completeFailsOnce{Store: f.st}
	if _, err := f.p.Deliver(f.ctx, 100); err == nil {
		t.Fatal("expected the simulated crash to surface")
	}
	*f.now = f.now.Add(6 * time.Minute)
	f.deliver()
	f.deliver()
	sent := fk.Sent()
	if len(sent) != 2 {
		t.Fatalf("sent %d messages, want exactly one per recipient: %+v", len(sent), sent)
	}
}

func TestDeliverRetriesFailedSendsThenGivesUp(t *testing.T) {
	f := newFx(t)
	fk := f.withFake()
	f.ingest(f.msg("jane@members.example.org", "<m1@x>"))
	fk.FailNext(1)
	if n := f.deliver(); n != 1 {
		t.Fatalf("first deliver sent %d (one of two fails)", n)
	}
	if n := f.deliver(); n != 0 {
		t.Fatalf("retried before backoff elapsed, sent %d", n)
	}
	*f.now = f.now.Add(10 * time.Minute)
	if n := f.deliver(); n != 1 {
		t.Fatalf("retry sent %d", n)
	}
	if len(fk.Sent()) != 2 {
		t.Fatalf("sent = %d", len(fk.Sent()))
	}

	g := newFx(t)
	gk := g.withFake()
	g.ingest(g.msg("jane@members.example.org", "<m1@x>"))
	gk.FailNext(1000)
	for i := 0; i < listcore.MaxOutboxAttempts; i++ {
		g.deliver()
		*g.now = g.now.Add(9 * time.Hour)
	}
	gk.FailNext(0)
	*g.now = g.now.Add(time.Hour)
	if n := g.deliver(); n != 0 || len(gk.Sent()) != 0 {
		t.Fatalf("terminal item was sent: n=%d sent=%d", n, len(gk.Sent()))
	}
}

func TestDeliverThreadsReply(t *testing.T) {
	f := newFx(t)
	fk := f.withFake()
	f.ingest(f.msg("jane@members.example.org", "<orig-1@members.example.org>"))
	reply := f.msg("bob@members.example.org", "<orig-2@members.example.org>")
	reply.InReplyTo = "<our-1@lists.example.org>"
	f.ingest(reply)
	f.deliver()
	var found int
	for _, m := range fk.Sent() {
		if m.MessageID != "<our-2@lists.example.org>" {
			continue
		}
		found++
		// Jane wrote the parent, so her mailbox holds her own original ID;
		// everyone else has no recorded copy ID yet and falls back to ours.
		want := "<our-1@lists.example.org>"
		if m.To.Address == "jane@members.example.org" {
			want = "<orig-1@members.example.org>"
		}
		if m.InReplyTo != want || len(m.References) == 0 || m.References[len(m.References)-1] != want {
			t.Errorf("threading for %s: %+v (want %s)", m.To.Address, m, want)
		}
	}
	if found == 0 {
		t.Fatal("reply not delivered")
	}
}

// countingStore counts the heavy loads Deliver makes.
type countingStore struct {
	listcore.Store
	messages, ancestors, lists int
}

func (s *countingStore) MessageByID(ctx context.Context, id int64) (listcore.StoredMessage, error) {
	s.messages++
	return s.Store.MessageByID(ctx, id)
}
func (s *countingStore) Ancestors(ctx context.Context, id int64) ([]listcore.StoredMessage, error) {
	s.ancestors++
	return s.Store.Ancestors(ctx, id)
}
func (s *countingStore) ListByID(ctx context.Context, id int64) (listcore.List, error) {
	s.lists++
	return s.Store.ListByID(ctx, id)
}

func TestDeliverLoadsEachMessageOncePerRun(t *testing.T) {
	f := newFx(t)
	f.withFake()
	f.ingest(f.msg("jane@members.example.org", "<orig-1@members.example.org>"))
	reply := f.msg("bob@members.example.org", "<orig-2@members.example.org>")
	reply.InReplyTo = "<our-1@lists.example.org>"
	f.ingest(reply)
	cs := &countingStore{Store: f.st}
	f.p.Store = cs
	if n := f.deliver(); n != 4 { // 2 recipients for the first post, 2 for the reply
		t.Fatalf("sent %d", n)
	}
	// Two messages, 2 recipients each: one load per message, not per recipient.
	if cs.messages > 2 || cs.ancestors > 1 || cs.lists > 2 {
		t.Fatalf("loads: messages=%d ancestors=%d lists=%d", cs.messages, cs.ancestors, cs.lists)
	}
}

func TestDeliverFailsWithoutLinks(t *testing.T) {
	f := newFx(t)
	fk := f.withFake()
	f.p.Links = nil
	f.ingest(f.msg("jane@members.example.org", "<m1@x>"))
	if _, err := f.p.Deliver(f.ctx, 100); err != nil {
		t.Fatal(err)
	}
	if len(fk.Sent()) != 0 {
		t.Fatalf("sent mail with empty unsubscribe links: %+v", fk.Sent()[0].Headers)
	}
}

func TestDeliverCopiesOnlyAllowlistedHeaders(t *testing.T) {
	f := newFx(t)
	fk := f.withFake()
	in := f.msg("jane@members.example.org", "<m1@x>")
	in.Headers = []listcore.Header{{Name: "Content-Language", Value: "en-GB"}, {Name: "Received", Value: "from evil"}, {Name: "X-Originating-IP", Value: "1.2.3.4"}}
	f.ingest(in)
	f.deliver()
	for _, m := range fk.Sent() {
		var lang, leaked bool
		for _, h := range m.Headers {
			switch strings.ToLower(h.Name) {
			case "content-language":
				lang = h.Value == "en-GB"
			case "received", "x-originating-ip":
				leaked = true
			}
		}
		if !lang || leaked {
			t.Errorf("headers = %+v", m.Headers)
		}
	}
}

func TestReplyIsThreadedAgainstEachRecipientsOwnCopy(t *testing.T) {
	f := newFx(t)
	fk := f.withFake()
	f.ingest(f.msg("jane@members.example.org", "<orig-1@members.example.org>"))
	f.deliver()
	// The provider replaced our Message-ID; each recipient's copy has its own.
	copyID := map[string]string{}
	for i, m := range fk.Sent() {
		id := "<p-" + strings.Split(m.To.Address, "@")[0] + "@amazonses.example>"
		copyID[m.To.Address] = id
		if err := f.p.HandleDelivery(f.ctx, listcore.DeliveryEvent{Kind: listcore.EventSent,
			ProviderID: "fake-" + string(rune('1'+i)), MessageID: id}); err != nil {
			t.Fatal(err)
		}
	}
	reply := f.msg("bob@members.example.org", "<orig-2@members.example.org>")
	reply.InReplyTo = copyID["bob@members.example.org"] // Bob replied to the copy he holds
	if r := f.ingest(reply); r.Disposition != listcore.Accepted {
		t.Fatalf("%+v", r)
	}
	f.deliver()
	got := map[string]listcore.OutboundMessage{}
	for _, m := range fk.Sent() {
		if m.MessageID == "<our-2@lists.example.org>" {
			got[m.To.Address] = m
		}
	}
	if len(got) != 2 {
		t.Fatalf("reply recipients = %d, want jane and dee: %+v", len(got), got)
	}
	if m := got["jane@members.example.org"]; m.InReplyTo != "<orig-1@members.example.org>" {
		t.Errorf("jane (author of the parent) In-Reply-To = %q", m.InReplyTo)
	}
	if m := got["dee@members.example.org"]; m.InReplyTo != copyID["dee@members.example.org"] ||
		m.References[len(m.References)-1] != copyID["dee@members.example.org"] {
		t.Errorf("dee In-Reply-To = %q refs %v, want her own copy %q", m.InReplyTo, m.References, copyID["dee@members.example.org"])
	}
}

func TestThreadingFallsBackToOurIDWhenMailboxIDUnknown(t *testing.T) {
	f := newFx(t)
	fk := f.withFake()
	f.ingest(f.msg("jane@members.example.org", "<orig-1@members.example.org>"))
	f.deliver()
	reply := f.msg("bob@members.example.org", "<orig-2@members.example.org>")
	reply.InReplyTo = "<our-1@lists.example.org>"
	f.ingest(reply)
	f.deliver()
	for _, m := range fk.Sent() {
		if m.MessageID == "<our-2@lists.example.org>" && m.To.Address == "dee@members.example.org" {
			if m.InReplyTo != "<our-1@lists.example.org>" {
				t.Fatalf("fallback In-Reply-To = %q", m.InReplyTo)
			}
			return
		}
	}
	t.Fatal("dee did not get the reply")
}

func TestSuppressedMemberIsSkippedAtDeliver(t *testing.T) {
	f := newFx(t)
	fk := f.withFake()
	f.ingest(f.msg("jane@members.example.org", "<m1@x>"))
	if err := f.st.SuppressMember(f.ctx, f.dee.Member.Email, "bounce"); err != nil {
		t.Fatal(err)
	}
	if n := f.deliver(); n != 1 || len(fk.Sent()) != 1 {
		t.Fatalf("delivered %d, sent %d; want only Bob", n, len(fk.Sent()))
	}
	for _, m := range fk.Sent() {
		if m.To.Address == f.dee.Member.Email {
			t.Fatal("sent to a suppressed member")
		}
	}
	*f.now = f.now.Add(time.Hour)
	if f.claimCount() != 0 {
		t.Fatal("the skipped row was left queued")
	}
}

func TestDeliverAbandonsPermanentErrors(t *testing.T) {
	f := newFx(t)
	fk := f.withFake()
	f.ingest(f.msg("jane@members.example.org", "<m1@x>"))
	fk.FailNextPermanent(1)
	if n := f.deliver(); n != 1 {
		t.Fatalf("first deliver sent %d (one of two fails permanently)", n)
	}
	*f.now = f.now.Add(24 * time.Hour)
	if n := f.deliver(); n != 0 || len(fk.Sent()) != 1 {
		t.Fatalf("permanent failure was retried: n=%d sent=%d", n, len(fk.Sent()))
	}
}

func TestHandleDeliveryIsIdempotent(t *testing.T) {
	f := newFx(t)
	f.withFake()
	f.ingest(f.msg("jane@members.example.org", "<m1@x>"))
	f.deliver()
	sent := listcore.DeliveryEvent{Kind: listcore.EventSent, ProviderID: "fake-1", MessageID: "<a@amazonses.example>"}
	for i := 0; i < 2; i++ {
		if err := f.p.HandleDelivery(f.ctx, sent); err != nil {
			t.Fatalf("EventSent #%d: %v", i, err)
		}
	}
	if err := f.p.HandleDelivery(f.ctx, listcore.DeliveryEvent{Kind: listcore.EventSent, ProviderID: "nope"}); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("unknown provider id = %v, want ErrNotFound", err)
	}
	bounce := listcore.DeliveryEvent{Kind: listcore.EventBounced, Recipient: "Bob@Members.Example.org", Permanent: true}
	soft := listcore.DeliveryEvent{Kind: listcore.EventBounced, Recipient: "dee@members.example.org"}
	for i := 0; i < 2; i++ {
		if err := f.p.HandleDelivery(f.ctx, bounce); err != nil {
			t.Fatal(err)
		}
		if err := f.p.HandleDelivery(f.ctx, soft); err != nil {
			t.Fatal(err)
		}
	}
	act, _ := f.st.ActiveSubscribers(f.ctx, f.list.ID)
	for _, s := range act {
		if s.Member.ID == f.bob.Member.ID {
			t.Fatal("hard-bounced member still active")
		}
	}
	if sub, _ := f.st.SubscriberByMemberID(f.ctx, f.list.ID, f.dee.Member.ID); !sub.Sub.Active {
		t.Fatal("a soft bounce suppressed a member")
	}
}

func TestSuppressedMemberCanStillPost(t *testing.T) {
	f := newFx(t)
	f.withFake()
	if err := f.st.SuppressMember(f.ctx, f.jane.Member.Email, "hard bounce"); err != nil {
		t.Fatal(err)
	}
	if r := f.ingest(f.msg("jane@members.example.org", "<s1@x>")); r.Disposition != listcore.Accepted {
		t.Fatalf("a bounced member's post was %+v; suppression stops delivery to them, not their right to post", r)
	}
}

// orderStore and orderSender record whether each send is acknowledged before
// the next one starts.
type orderLog struct{ events []string }

type orderStore struct {
	listcore.Store
	log *orderLog
}

func (s *orderStore) CompleteOutbox(ctx context.Context, it listcore.OutboxItem, pid string) error {
	s.log.events = append(s.log.events, "C")
	return s.Store.CompleteOutbox(ctx, it, pid)
}

type orderSender struct {
	listcore.Sender
	log *orderLog
}

func (s *orderSender) SendBatch(ctx context.Context, m []listcore.OutboundMessage) []listcore.SendResult {
	s.log.events = append(s.log.events, fmt.Sprintf("S%d", len(m)))
	return s.Sender.SendBatch(ctx, m)
}

func TestDeliverAcknowledgesEachChunkBeforeSendingTheNext(t *testing.T) {
	f := newFx(t)
	log := &orderLog{}
	f.p.Sender = &orderSender{Sender: fake.New(), log: log}
	f.p.Store = &orderStore{Store: f.st, log: log}
	for i := 0; i < 20; i++ {
		if _, err := f.st.AddMember(f.ctx, f.list.ID, listcore.Member{Email: fmt.Sprintf("m%d@members.example.org", i), DisplayName: "M"}, listcore.RoleMember, listcore.ModeAll); err != nil {
			t.Fatal(err)
		}
	}
	f.ingest(f.msg("jane@members.example.org", "<big@x>"))
	f.deliver()
	sent, acked := 0, 0
	for _, e := range log.events {
		if e == "C" {
			acked++
			continue
		}
		var n int
		fmt.Sscanf(e, "S%d", &n)
		if n > 8 {
			t.Fatalf("a send of %d messages; chunks are 8 so a reply to the first recipient can thread quickly", n)
		}
		if acked != sent {
			t.Fatalf("started a send with %d of %d earlier sends still unacknowledged: %v", sent-acked, sent, log.events)
		}
		sent += n
	}
	if sent != 22 || acked != 22 {
		t.Fatalf("sent %d acked %d, want 22 each: %v", sent, acked, log.events)
	}
}

func TestDeliverLogsEverySendFailure(t *testing.T) {
	f := newFx(t)
	fk := f.withFake()
	var buf bytes.Buffer
	f.p.Log = slog.New(slog.NewTextHandler(&buf, nil))
	f.ingest(f.msg("jane@members.example.org", "<m1@x>"))
	fk.FailNext(1)
	f.deliver()
	out := buf.String()
	if !strings.Contains(out, "send failed") || !strings.Contains(out, "simulated send failure") || !strings.Contains(out, "outbox_id=") {
		t.Fatalf("failure not logged with its reason and item id: %q", out)
	}
}

func TestDeliverSkipsMemberWhoUnsubscribedAfterQueueing(t *testing.T) {
	f := newFx(t)
	fk := f.withFake()
	f.ingest(f.msg("jane@members.example.org", "<m1@x>"))
	if err := f.st.Unsubscribe(f.ctx, f.list.ID, f.bob.Member.ID, listcore.ReasonOneClick); err != nil {
		t.Fatal(err)
	}
	f.deliver()
	for _, m := range fk.Sent() {
		if m.To.Address == "bob@members.example.org" {
			t.Fatalf("sent to someone who left: %+v", m.To)
		}
	}
	if len(fk.Sent()) == 0 {
		t.Fatal("nobody was sent anything")
	}
	if n := f.deliver(); n != 0 {
		t.Errorf("leftover work after delivery: %d", n)
	}
}

func TestOutboundCarriesOnlyTheHTTPSUnsubscribeHeader(t *testing.T) {
	f := newFx(t)
	fk := f.withFake()
	f.ingest(f.msg("jane@members.example.org", "<m1@x>"))
	f.deliver()
	for _, m := range fk.Sent() {
		for _, h := range m.Headers {
			if h.Name == "List-Unsubscribe" && (strings.Contains(h.Value, "mailto:") || !strings.HasPrefix(h.Value, "<https://")) {
				t.Errorf("List-Unsubscribe = %q", h.Value)
			}
		}
	}
}
