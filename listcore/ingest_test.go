package listcore_test

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/grantstephens/parley/listcore"
	"github.com/grantstephens/parley/store/sqlite"
)

type fx struct {
	t                     *testing.T
	ctx                   context.Context
	st                    *sqlite.Store
	p                     *listcore.Pipeline
	list                  listcore.List
	jane, bob, dee, carol listcore.Subscriber
	now                   *time.Time
	n                     int
	aligned, forged       string
}

func fixtureAuth(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../testdata/mailgun/" + name + ".form")
	if err != nil {
		t.Fatal(err)
	}
	q, err := url.ParseQuery(string(b))
	if err != nil {
		t.Fatal(err)
	}
	return q.Get("Authentication-Results")
}

func newFx(t *testing.T) *fx {
	t.Helper()
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "t.db"), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &fx{t: t, ctx: context.Background(), st: st, now: &now,
		aligned: fixtureAuth(t, "inbound-aligned"), forged: fixtureAuth(t, "inbound-forged")}
	f.list, err = st.CreateList(f.ctx, listcore.NewList("council", "Council", "council@lists.example.org"))
	if err != nil {
		t.Fatal(err)
	}
	add := func(email, name string, role listcore.Role, mode listcore.DeliveryMode) listcore.Subscriber {
		s, err := st.AddMember(f.ctx, f.list.ID, listcore.Member{Email: email, DisplayName: name}, role, mode)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	f.jane = add("jane@members.example.org", "Jane Member", listcore.RoleMember, listcore.ModeAll)
	f.bob = add("bob@members.example.org", "Bob", listcore.RoleMember, listcore.ModeAll)
	f.dee = add("dee@members.example.org", "Dee", listcore.RoleModerator, listcore.ModeAll)
	f.carol = add("carol@members.example.org", "Carol", listcore.RoleMember, listcore.ModeDaily)
	f.p = &listcore.Pipeline{
		Store: st,
		Now:   func() time.Time { return now },
		NewID: func() string { f.n++; return fmt.Sprintf("our-%d", f.n) },
		Links: func(s listcore.Subscriber) (string, string) {
			return fmt.Sprintf("https://lists.example.org/u/%d", s.Member.ID), fmt.Sprintf("https://lists.example.org/m/%d", s.Member.ID)
		},
	}
	return f
}

func (f *fx) msg(from, id string) listcore.InboundMessage {
	return listcore.InboundMessage{
		Recipient: f.list.Address, EnvelopeFrom: from, From: mail.Address{Name: "X", Address: from},
		Subject: "Hello", MessageID: id, ContentType: "text/plain", Text: "body", AuthResults: f.aligned,
	}
}

func (f *fx) ingest(m listcore.InboundMessage) listcore.IngestResult {
	f.t.Helper()
	r, err := f.p.Ingest(f.ctx, m)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

func (f *fx) claimCount() int {
	items, err := f.st.ClaimOutbox(f.ctx, 1000)
	if err != nil {
		f.t.Fatal(err)
	}
	return len(items)
}

func TestIngestAcceptedQueuesAllModeSubscribersExceptSender(t *testing.T) {
	f := newFx(t)
	r := f.ingest(f.msg("jane@members.example.org", "<m1@members.example.org>"))
	if r.Disposition != listcore.Accepted || r.Queued != 2 {
		t.Fatalf("%+v", r)
	}
	m, err := f.st.MessageByID(f.ctx, r.MessageID)
	if err != nil || m.OurMessageID != "<our-1@lists.example.org>" || m.SenderMemberID != f.jane.Member.ID || !m.Aligned {
		t.Fatalf("%+v %v", m, err)
	}
	if n := f.claimCount(); n != 2 {
		t.Fatalf("outbox = %d", n)
	}
}

func TestIngestForgedIsHeldAndNothingQueued(t *testing.T) {
	f := newFx(t)
	in := f.msg("jane@members.example.org", "<m1@x>")
	in.AuthResults = f.forged
	r := f.ingest(in)
	if r.Disposition != listcore.Held || r.Reason != "auth_failed" || r.Queued != 0 || r.MessageID == 0 {
		t.Fatalf("%+v", r)
	}
	m, _ := f.st.MessageByID(f.ctx, r.MessageID)
	if m.Disposition != listcore.Held || m.HoldReason != "auth_failed" {
		t.Fatalf("%+v", m)
	}
	if f.claimCount() != 0 {
		t.Fatal("held message queued")
	}
}

func TestIngestNonMemberPolicies(t *testing.T) {
	f := newFx(t)
	r := f.ingest(f.msg("stranger@elsewhere.example", "<s1@x>"))
	if r.Disposition != listcore.Rejected || r.MessageID != 0 {
		t.Fatalf("reject: %+v", r)
	}
	if _, err := f.st.FindByMessageID(f.ctx, f.list.ID, "<s1@x>"); err != listcore.ErrNotFound {
		t.Fatalf("rejected message stored: %v", err)
	}
	hold := listcore.NewList("hold", "Hold", "hold@lists.example.org")
	hold.NonMemberPolicy = listcore.NonMemberHold
	hold, _ = f.st.CreateList(f.ctx, hold)
	in := f.msg("stranger@elsewhere.example", "<s2@x>")
	in.Recipient = hold.Address
	r = f.ingest(in)
	if r.Disposition != listcore.Held || r.Reason != "non_member" || r.MessageID == 0 || r.Queued != 0 {
		t.Fatalf("hold: %+v", r)
	}
}

func TestIngestAmbiguousFromIsHeld(t *testing.T) {
	f := newFx(t)
	in := f.msg("jane@members.example.org", "<a1@x>")
	in.AmbiguousFrom = true
	if r := f.ingest(in); r.Disposition != listcore.Held || r.Reason != "ambiguous_from" {
		t.Fatalf("%+v", r)
	}
}

func TestIngestDuplicateMessageIDIsIgnored(t *testing.T) {
	f := newFx(t)
	in := f.msg("jane@members.example.org", "<d1@x>")
	first := f.ingest(in)
	second := f.ingest(in)
	if first.Disposition != listcore.Accepted || second.Disposition != listcore.Duplicate || second.Queued != 0 {
		t.Fatalf("%+v %+v", first, second)
	}
	if n := f.claimCount(); n != 2 {
		t.Fatalf("outbox = %d, want 2", n)
	}
	// No Message-ID: the synthesised one is a hash of content and attachments,
	// so a redelivery dedupes and different posts do not collide.
	e1 := f.ingest(f.msg("jane@members.example.org", ""))
	e2 := f.ingest(f.msg("jane@members.example.org", ""))
	if e1.Disposition != listcore.Accepted || e2.Disposition != listcore.Duplicate {
		t.Fatalf("identical id-less posts: %+v %+v", e1, e2)
	}
	other := f.msg("jane@members.example.org", "")
	other.Text = "different body"
	withAtt := f.msg("jane@members.example.org", "")
	withAtt.Attachments = []listcore.Attachment{{Filename: "a.pdf", Data: []byte("one")}}
	withAtt2 := f.msg("jane@members.example.org", "")
	withAtt2.Attachments = []listcore.Attachment{{Filename: "a.pdf", Data: []byte("two")}}
	seen := map[int64]bool{e1.MessageID: true}
	for i, m := range []listcore.InboundMessage{other, withAtt, withAtt2} {
		r := f.ingest(m)
		if r.Disposition != listcore.Accepted || seen[r.MessageID] {
			t.Errorf("variant %d collided: %+v", i, r)
		}
		seen[r.MessageID] = true
	}
	m, _ := f.st.MessageByID(f.ctx, e1.MessageID)
	if !strings.HasPrefix(m.OriginalMessageID, "<") || !strings.HasSuffix(m.OriginalMessageID, ">") {
		t.Errorf("synthesised id %q", m.OriginalMessageID)
	}
}

// A responder that sends no automation header is held for a moderator, not
// posted to the group and not silently lost; releasing it posts it.
func TestIngestAutomaticSubjectIsHeldNotPosted(t *testing.T) {
	f := newFx(t)
	m := f.msg("jane@members.example.org", "<ooo@x>")
	m.Subject = "Automatic reply: Allotment gate code"
	r := f.ingest(m)
	if r.Disposition != listcore.Held || r.Reason != "looks_automatic" || r.MessageID == 0 {
		t.Fatalf("%+v", r)
	}
	mod, _ := f.moderator()
	if err := mod.Approve(f.ctx, f.list.ID, r.MessageID); err != nil {
		t.Fatalf("a moderator could not release it: %v", err)
	}
	if r := f.ingest(f.msg("jane@members.example.org", "<real@x>")); r.Disposition != listcore.Accepted {
		t.Fatalf("an ordinary post was held: %+v", r)
	}
}

func TestIngestLoopIsDropped(t *testing.T) {
	f := newFx(t)
	hdr := func(n, v string) listcore.InboundMessage {
		m := f.msg("jane@members.example.org", fmt.Sprintf("<l-%s@x>", n))
		m.Headers = []listcore.Header{{Name: n, Value: v}}
		return m
	}
	rows := map[string]listcore.InboundMessage{
		"auto": hdr("Auto-Submitted", "auto-replied"),
		"bulk": hdr("Precedence", "bulk"),
		"dsn": func() listcore.InboundMessage {
			m := f.msg("jane@members.example.org", "<l-dsn@x>")
			m.ContentType = "multipart/report"
			return m
		}(),
		"null": f.msg("", "<l-null@x>"),
		"own":  f.msg("council@lists.example.org", "<l-own@x>"),
	}
	for name, m := range rows {
		if r := f.ingest(m); r.Disposition != listcore.Dropped || r.MessageID != 0 {
			t.Errorf("%s: %+v", name, r)
		}
		if _, err := f.st.FindByMessageID(f.ctx, f.list.ID, m.MessageID); m.MessageID != "" && err != listcore.ErrNotFound {
			t.Errorf("%s stored", name)
		}
	}
	if f.n != 0 {
		t.Errorf("dropped messages consumed %d ids", f.n)
	}
}

func TestIngestSenderLookupIsCaseInsensitive(t *testing.T) {
	f := newFx(t)
	if r := f.ingest(f.msg("JANE@Members.Example.ORG", "<c1@x>")); r.Disposition != listcore.Accepted {
		t.Fatalf("%+v", r)
	}
}

func TestIngestHoldsOversizedAndBlockedAttachments(t *testing.T) {
	f := newFx(t)
	big := f.msg("jane@members.example.org", "<b1@x>")
	big.Attachments = []listcore.Attachment{{Filename: "big.pdf", Data: make([]byte, f.list.MaxAttachmentBytes+1)}}
	if r := f.ingest(big); r.Disposition != listcore.Held || r.Reason != "attachment_too_large" || r.MessageID == 0 {
		t.Fatalf("big: %+v", r)
	}
	exe := f.msg("jane@members.example.org", "<b2@x>")
	exe.Attachments = []listcore.Attachment{{Filename: "setup.EXE", Data: []byte("MZ")}}
	if r := f.ingest(exe); r.Disposition != listcore.Held || r.Reason != "blocked_attachment_type" {
		t.Fatalf("exe: %+v", r)
	}
}

func TestIngestRateLimits(t *testing.T) {
	f := newFx(t)
	for i := 1; i <= 10; i++ {
		if r := f.ingest(f.msg("jane@members.example.org", fmt.Sprintf("<j%d@x>", i))); r.Disposition != listcore.Accepted {
			t.Fatalf("post %d: %+v", i, r)
		}
	}
	if r := f.ingest(f.msg("jane@members.example.org", "<j11@x>")); r.Disposition != listcore.Held || r.Reason != "rate_limited" {
		t.Fatalf("11th: %+v", r)
	}
	// Held posts do not count; other senders fill the list to 30.
	for _, who := range []string{"bob", "dee"} {
		for i := 1; i <= 10; i++ {
			if r := f.ingest(f.msg(who+"@members.example.org", fmt.Sprintf("<%s%d@x>", who, i))); r.Disposition != listcore.Accepted {
				t.Fatalf("%s %d: %+v", who, i, r)
			}
		}
	}
	if r := f.ingest(f.msg("carol@members.example.org", "<carol1@x>")); r.Disposition != listcore.Held || r.Reason != "rate_limited" {
		t.Fatalf("31st: %+v", r)
	}
	*f.now = f.now.Add(2 * time.Hour)
	if r := f.ingest(f.msg("jane@members.example.org", "<j12@x>")); r.Disposition != listcore.Accepted {
		t.Fatalf("after window: %+v", r)
	}
}

func exifJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(1, 1, color.RGBA{255, 0, 0, 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	payload := append([]byte("Exif\x00\x00"), []byte("GPS 51.5,-0.12")...)
	seg := append([]byte{0xFF, 0xE1, byte((len(payload) + 2) >> 8), byte(len(payload) + 2)}, payload...)
	return append(append(append([]byte{}, raw[:2]...), seg...), raw[2:]...)
}

func TestIngestSanitisesStructurallyAndGeneratesText(t *testing.T) {
	f := newFx(t)
	in := f.msg("jane@members.example.org", "<h1@x>")
	in.Text = ""
	in.HTML = `<p>hi</p><script>alert(1)</script><img src="https://t.example/p.gif"><img src="cid:logo"><img src="cid:bad">`
	in.Inline = []listcore.Attachment{
		{Filename: "logo.jpg", ContentType: "image/jpeg", ContentID: "logo", Data: exifJPEG(t)},
		{Filename: "bad.svg", ContentType: "image/png", ContentID: "bad", Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)},
	}
	r := f.ingest(in)
	if r.Disposition != listcore.Accepted {
		t.Fatalf("%+v", r)
	}
	m, _ := f.st.MessageByID(f.ctx, r.MessageID)
	if strings.Contains(m.HTML, "<script") {
		t.Errorf("script kept: %s", m.HTML)
	}
	if !strings.Contains(m.HTML, "t.example/p.gif") || !strings.Contains(m.HTML, "cid:logo") || strings.Contains(m.HTML, "cid:bad") {
		t.Errorf("image handling: %s", m.HTML)
	}
	if !strings.Contains(m.Text, "hi") {
		t.Errorf("text = %q", m.Text)
	}
	if len(m.Inline) != 1 || m.Inline[0].ContentID != "logo" || bytes.Contains(m.Inline[0].Data, []byte("Exif")) {
		t.Errorf("inline = %+v", m.Inline)
	}
}

func TestIngestReplyThreadsToParent(t *testing.T) {
	f := newFx(t)
	first := f.ingest(f.msg("jane@members.example.org", "<orig-1@members.example.org>"))
	reply := f.msg("bob@members.example.org", "<orig-2@members.example.org>")
	reply.InReplyTo = "<our-1@lists.example.org>"
	r2 := f.ingest(reply)
	if m, _ := f.st.MessageByID(f.ctx, r2.MessageID); m.ParentID != first.MessageID {
		t.Errorf("by our id: parent = %d, want %d", m.ParentID, first.MessageID)
	}
	reply3 := f.msg("dee@members.example.org", "<orig-3@members.example.org>")
	reply3.References = []string{"<orig-1@members.example.org>"}
	r3 := f.ingest(reply3)
	if m, _ := f.st.MessageByID(f.ctx, r3.MessageID); m.ParentID != first.MessageID {
		t.Errorf("by original id: parent = %d, want %d", m.ParentID, first.MessageID)
	}
}

func TestIngestHeldPostDropsBlockedAttachmentsAndOversizedInline(t *testing.T) {
	f := newFx(t)
	in := f.msg("jane@members.example.org", "<h9@x>")
	in.AuthResults = f.forged // held for auth_failed
	in.Attachments = []listcore.Attachment{{Filename: "setup.exe", Data: []byte("MZ")}, {Filename: "ok.pdf", Data: []byte("%PDF")}}
	in.Inline = []listcore.Attachment{{Filename: "p.jpg", ContentID: "p", Data: append(exifJPEG(t), make([]byte, f.list.MaxInlineBytes+1)...)}}
	r := f.ingest(in)
	if r.Disposition != listcore.Held || r.Reason != "auth_failed" {
		t.Fatalf("%+v", r)
	}
	m, _ := f.st.MessageByID(f.ctx, r.MessageID)
	if len(m.Attachments) != 1 || m.Attachments[0].Filename != "ok.pdf" {
		t.Errorf("attachments = %+v", m.Attachments)
	}
	if len(m.Inline) != 0 {
		t.Errorf("oversized inline was decoded and stored: %d", len(m.Inline))
	}
}

func TestIngestRateLimitsNonMembersPerSender(t *testing.T) {
	f := newFx(t)
	open := listcore.NewList("open", "Open", "open@lists.example.org")
	open.NonMemberPolicy = listcore.NonMemberAccept
	open, _ = f.st.CreateList(f.ctx, open)
	auth := strings.Replace(f.aligned, "members.example.org", "elsewhere.example", -1)
	post := func(from string, i int) listcore.IngestResult {
		m := f.msg(from, fmt.Sprintf("<%s-%d@x>", strings.Split(from, "@")[0], i))
		m.Recipient, m.AuthResults = open.Address, auth
		return f.ingest(m)
	}
	for i := 1; i <= 10; i++ {
		if r := post("stranger@elsewhere.example", i); r.Disposition != listcore.Accepted {
			t.Fatalf("post %d: %+v", i, r)
		}
	}
	if r := post("stranger@elsewhere.example", 11); r.Disposition != listcore.Held || r.Reason != "rate_limited" {
		t.Fatalf("11th: %+v", r)
	}
	if r := post("other@elsewhere.example", 1); r.Disposition != listcore.Accepted {
		t.Fatalf("a different non-member is not limited: %+v", r)
	}
}

func TestIngestRateLimitHoldsUnderConcurrency(t *testing.T) {
	f := newFx(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	accepted := 0
	for i := 0; i < 25; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r, err := f.p.Ingest(f.ctx, f.msg("jane@members.example.org", fmt.Sprintf("<cc%d@x>", i)))
			if err != nil {
				t.Error(err)
				return
			}
			if r.Disposition == listcore.Accepted {
				mu.Lock()
				accepted++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if accepted != 10 {
		t.Fatalf("accepted %d, limit is 10", accepted)
	}
}

func TestIngestThreadsPastHeldMessages(t *testing.T) {
	f := newFx(t)
	a := f.ingest(f.msg("jane@members.example.org", "<a@x>"))
	held := f.msg("bob@members.example.org", "<b@x>")
	held.InReplyTo = "<our-1@lists.example.org>"
	held.AuthResults = f.forged
	b := f.ingest(held)
	if b.Disposition != listcore.Held {
		t.Fatalf("%+v", b)
	}
	c := f.msg("dee@members.example.org", "<c@x>")
	c.InReplyTo = "<our-2@lists.example.org>" // the held message's id: recipients never saw it
	rc := f.ingest(c)
	if m, _ := f.st.MessageByID(f.ctx, rc.MessageID); m.ParentID != a.MessageID {
		t.Errorf("parent = %d, want the accepted ancestor %d", m.ParentID, a.MessageID)
	}
}

func TestIngestTrustsProviderVerifiedAuth(t *testing.T) {
	f := newFx(t)
	in := f.msg("jane@members.example.org", "<v1@x>")
	in.AuthResults = ""
	in.AuthVerified = true
	if r := f.ingest(in); r.Disposition != listcore.Accepted {
		t.Fatalf("verified: %+v", r)
	}
	in = f.msg("jane@members.example.org", "<v2@x>")
	in.AuthResults = ""
	if r := f.ingest(in); r.Disposition != listcore.Held {
		t.Fatalf("unverified with no auth results: %+v, want held", r)
	}
}
