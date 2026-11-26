package listcore_test

import (
	"context"
	"errors"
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
		*g.now = g.now.Add(time.Hour)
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
		if m.InReplyTo != "<our-1@lists.example.org>" || len(m.References) == 0 || m.References[len(m.References)-1] != "<our-1@lists.example.org>" {
			t.Errorf("threading: %+v", m)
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
