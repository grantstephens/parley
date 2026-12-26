package listcore_test

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/grantstephens/parley/listcore"
	"github.com/grantstephens/parley/provider/fake"
)

func (f *fx) digester() (*listcore.Digester, *fake.Sender) {
	fk := fake.New()
	return &listcore.Digester{Store: f.st, Sender: fk, Links: f.p.Links, Now: func() time.Time { return *f.now }, BaseURL: "https://lists.example.org"}, fk
}

func TestLastSlotDailyAndWeeklyFollowTheListsLocalClock(t *testing.T) {
	l := listcore.NewList("a", "A", "a@x.example")
	l.Timezone, l.DigestHour, l.DigestWeekday = "Europe/London", 7, 1 // Monday
	at := func(s string) time.Time {
		x, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	// Winter: London is UTC. Wednesday 2 Dec 2026, 06:59 UTC is before the slot.
	if got := listcore.LastSlot(l, listcore.ModeDaily, at("2026-12-02T06:59:00Z")); !got.Equal(at("2026-12-01T07:00:00Z")) {
		t.Errorf("daily before slot: %v", got)
	}
	if got := listcore.LastSlot(l, listcore.ModeDaily, at("2026-12-02T07:00:00Z")); !got.Equal(at("2026-12-02T07:00:00Z")) {
		t.Errorf("daily at slot: %v", got)
	}
	if got := listcore.LastSlot(l, listcore.ModeWeekly, at("2026-12-02T12:00:00Z")); !got.Equal(at("2026-11-30T07:00:00Z")) {
		t.Errorf("weekly: %v", got)
	}
	// Monday before the hour belongs to the previous week.
	if got := listcore.LastSlot(l, listcore.ModeWeekly, at("2026-11-30T06:00:00Z")); !got.Equal(at("2026-11-23T07:00:00Z")) {
		t.Errorf("weekly before the hour: %v", got)
	}
	// Summer: 07:00 London is 06:00 UTC, not 07:00 UTC.
	if got := listcore.LastSlot(l, listcore.ModeDaily, at("2026-07-15T12:00:00Z")); !got.Equal(at("2026-07-15T06:00:00Z")) {
		t.Errorf("daily in BST: %v", got)
	}
	// A bad zone name falls back to UTC instead of panicking.
	l.Timezone = "Nowhere/Land"
	if got := listcore.LastSlot(l, listcore.ModeDaily, at("2026-12-02T12:00:00Z")); !got.Equal(at("2026-12-02T07:00:00Z")) {
		t.Errorf("bad zone: %v", got)
	}
}

func TestDigestIsSentOnceAtTheSlotWithIndexAndTrimmedQuotes(t *testing.T) {
	f := newFx(t) // Carol is a daily member; 26 Nov 12:00 is after the 07:00 slot
	f.p.Sender = fake.New()
	m := f.msg("jane@members.example.org", "<m1@x>")
	m.Subject = "Plot rota"
	m.Text = "I can do Friday.\n\nOn Mon, 23 Nov 2026 at 10:00, Bob <bob@x> wrote:\n> Who can cover?\n\n-- \nJane"
	*f.now = time.Date(2026, 11, 26, 6, 0, 0, 0, time.UTC) // received before the slot
	f.ingest(m)
	*f.now = time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)

	d, fk := f.digester()
	n, err := d.Run(f.ctx)
	if err != nil || n != 1 {
		t.Fatalf("sent %d %v", n, err)
	}
	sent := fk.Sent()
	if len(sent) != 1 || sent[0].To.Address != "carol@members.example.org" {
		t.Fatalf("%+v", sent)
	}
	body := sent[0].Text
	for _, want := range []string{"IN THIS DIGEST", "1. Plot rota (Jane Member)", "I can do Friday.", listcore.TrimmedMarker,
		"https://lists.example.org/lists/council/archive/", "https://lists.example.org/u/", "Unsubscribe:", "-- \nJane"} {
		if !strings.Contains(body, want) {
			t.Errorf("digest lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "Who can cover") {
		t.Error("quoted text was not trimmed")
	}
	if !strings.Contains(sent[0].Subject, "Daily digest: 1 message") {
		t.Errorf("subject %q", sent[0].Subject)
	}
	hdr := map[string]string{}
	for _, h := range sent[0].Headers {
		hdr[h.Name] = h.Value
	}
	if hdr["List-Unsubscribe-Post"] != "List-Unsubscribe=One-Click" || hdr["Precedence"] != "list" {
		t.Errorf("headers %+v", hdr)
	}
	// Running again, even after a restart, sends nothing: the cursor moved.
	if n, _ := d.Run(f.ctx); n != 0 {
		t.Errorf("second run sent %d", n)
	}
	if len(fk.Sent()) != 1 {
		t.Error("duplicate digest")
	}
}

func TestPostsAfterTheSlotWaitForTheNextDigest(t *testing.T) {
	f := newFx(t)
	f.ingest(f.msg("jane@members.example.org", "<m1@x>")) // received 12:00, slot was 07:00
	d, fk := f.digester()
	if n, _ := d.Run(f.ctx); n != 0 {
		t.Fatalf("sent %d before the next slot", n)
	}
	*f.now = time.Date(2026, 11, 27, 7, 0, 0, 0, time.UTC)
	if n, _ := d.Run(f.ctx); n != 1 || len(fk.Sent()) != 1 {
		t.Fatalf("sent %d at the next slot", n)
	}
}

func TestAFailedDigestIsRetriedAndNeverDuplicated(t *testing.T) {
	f := newFx(t)
	*f.now = time.Date(2026, 11, 26, 6, 0, 0, 0, time.UTC)
	f.ingest(f.msg("jane@members.example.org", "<m1@x>"))
	*f.now = time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	d, fk := f.digester()
	fk.FailNext(1)
	if n, _ := d.Run(f.ctx); n != 0 {
		t.Fatalf("sent %d during an outage", n)
	}
	if n, _ := d.Run(f.ctx); n != 1 {
		t.Fatalf("retry sent %d", n)
	}
	if n, _ := d.Run(f.ctx); n != 0 || len(fk.Sent()) != 1 {
		t.Fatalf("duplicate: %d", len(fk.Sent()))
	}
}

func TestDigestExcludesTheMembersOwnPostsAndOtherModes(t *testing.T) {
	f := newFx(t)
	*f.now = time.Date(2026, 11, 26, 6, 0, 0, 0, time.UTC)
	f.ingest(f.msg("carol@members.example.org", "<own@x>"))
	f.ingest(f.msg("jane@members.example.org", "<j@x>"))
	*f.now = time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	d, fk := f.digester()
	d.Run(f.ctx)
	sent := fk.Sent()
	if len(sent) != 1 || strings.Contains(sent[0].Text, "own@x") || strings.Count(sent[0].Text, "[") < 1 {
		t.Fatalf("%+v", sent)
	}
	if !strings.Contains(sent[0].Subject, "1 message") {
		t.Errorf("own post counted: %q", sent[0].Subject)
	}
	for _, s := range sent {
		if s.To.Address == "bob@members.example.org" {
			t.Error("an all-mode member got a digest")
		}
	}
}

func TestOnlyOwnPostsMeansNoDigestAndNoRepeatScan(t *testing.T) {
	f := newFx(t)
	*f.now = time.Date(2026, 11, 26, 6, 0, 0, 0, time.UTC)
	f.ingest(f.msg("carol@members.example.org", "<own@x>"))
	*f.now = time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	d, fk := f.digester()
	d.Run(f.ctx)
	if len(fk.Sent()) != 0 {
		t.Fatal("digest sent with nothing to read")
	}
	s, _ := f.st.SubscriberByMemberID(f.ctx, f.list.ID, f.carol.Member.ID)
	if s.Sub.DigestCursor == 0 {
		t.Error("cursor did not skip the member's own post")
	}
}

func TestSendNowIncludesPostsSinceTheLastSlot(t *testing.T) {
	f := newFx(t)
	f.ingest(f.msg("jane@members.example.org", "<m1@x>")) // 12:00, after the slot
	d, fk := f.digester()
	if n, err := d.SendNow(f.ctx, f.list.ID); err != nil || n != 1 || len(fk.Sent()) != 1 {
		t.Fatalf("%d %v", n, err)
	}
}

func TestDigestsRefuseToSendWithoutUnsubscribeLinks(t *testing.T) {
	f := newFx(t)
	d, _ := f.digester()
	d.Links = nil
	if _, err := d.Run(f.ctx); err == nil {
		t.Fatal("sent without links")
	}
}

func TestAPostApprovedAfterADigestStillReachesDigestMembers(t *testing.T) {
	f := newFx(t)
	*f.now = time.Date(2026, 11, 26, 6, 0, 0, 0, time.UTC)
	held := f.holdOne("<held@x>") // older id, held
	f.ingest(f.msg("jane@members.example.org", "<later@x>"))
	*f.now = time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	d, fk := f.digester()
	d.Run(f.ctx) // Carol's cursor moves past both ids
	mod, _ := f.moderator()
	if err := mod.Approve(f.ctx, f.list.ID, held.MessageID); err != nil {
		t.Fatal(err)
	}
	*f.now = time.Date(2026, 11, 27, 7, 0, 0, 0, time.UTC)
	if n, _ := d.Run(f.ctx); n != 1 {
		t.Fatalf("sent %d, want the approved post in the next digest", n)
	}
	last := fk.Sent()[len(fk.Sent())-1]
	if !strings.Contains(last.Text, "Hello") || strings.Count(last.Text, "\n[") != 1 {
		t.Fatalf("%s", last.Text)
	}
}

func TestSendNowAndTheScheduledRunNeverSendOverlappingDigests(t *testing.T) {
	f := newFx(t)
	*f.now = time.Date(2026, 11, 26, 6, 0, 0, 0, time.UTC)
	f.ingest(f.msg("jane@members.example.org", "<m1@x>"))
	*f.now = time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	d, fk := f.digester()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				d.Run(f.ctx)
			} else {
				d.SendNow(f.ctx, f.list.ID)
			}
		}(i)
	}
	wg.Wait()
	if n := len(fk.Sent()); n != 1 {
		t.Fatalf("%d digests for one post", n)
	}
}

func TestApprovingAnOlderPostDoesNotSkipPostsStillWaitingForTheirSlot(t *testing.T) {
	f := newFx(t)
	*f.now = time.Date(2026, 11, 26, 6, 0, 0, 0, time.UTC)
	held := f.holdOne("<held@x>")
	*f.now = time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC) // after the 07:00 slot
	m := f.msg("jane@members.example.org", "<later@x>")
	m.Subject = "After the slot"
	f.ingest(m)
	mod, _ := f.moderator()
	if err := mod.Approve(f.ctx, f.list.ID, held.MessageID); err != nil {
		t.Fatal(err)
	}
	d, fk := f.digester()
	if _, err := d.Run(f.ctx); err != nil {
		t.Fatal(err)
	}
	*f.now = time.Date(2026, 11, 27, 7, 0, 0, 0, time.UTC)
	if _, err := d.Run(f.ctx); err != nil {
		t.Fatal(err)
	}
	var all string
	for _, s := range fk.Sent() {
		all += s.Text
	}
	for _, want := range []string{"Hello", "After the slot"} {
		if !strings.Contains(all, want) {
			t.Errorf("no digest carried %q:\n%s", want, all)
		}
	}
}

func TestADigestMemberWhoRejoinsIsNotSentWhatWasPostedWhileAway(t *testing.T) {
	f := newFx(t)
	if err := f.st.Unsubscribe(f.ctx, f.list.ID, f.carol.Member.ID, listcore.ReasonMember); err != nil {
		t.Fatal(err)
	}
	f.ingest(f.msg("jane@members.example.org", "<away@x>"))
	out, _, err := f.st.ConfirmJoin(f.ctx, listcore.ConfirmParams{ListID: f.list.ID, Email: f.carol.Member.Email,
		Policy: listcore.JoinOpen, RequestedAt: *f.now})
	if err != nil || out != listcore.JoinActivated {
		t.Fatalf("rejoin: %v %v", out, err)
	}
	*f.now = time.Date(2026, 11, 27, 7, 0, 0, 0, time.UTC)
	d, fk := f.digester()
	if n, err := d.Run(f.ctx); err != nil || n != 0 {
		t.Fatalf("sent %d %v: %+v", n, err, fk.Sent())
	}
}

func TestAnImportedDigestMemberGetsTheNextPostEvenWithPostsHeld(t *testing.T) {
	f := newFx(t)
	f.holdOne("<held1@x>")
	f.holdOne("<held2@x>")
	if _, _, err := f.st.ImportMember(f.ctx, listcore.ImportParams{ListID: f.list.ID, Email: "eve@members.example.org",
		Mode: listcore.ModeDaily, RequestedAt: *f.now, ConfirmedAt: *f.now}); err != nil {
		t.Fatal(err)
	}
	f.ingest(f.msg("jane@members.example.org", "<next@x>"))
	*f.now = time.Date(2026, 11, 27, 7, 0, 0, 0, time.UTC)
	d, fk := f.digester()
	if _, err := d.Run(f.ctx); err != nil {
		t.Fatal(err)
	}
	for _, s := range fk.Sent() {
		if s.To.Address == "eve@members.example.org" {
			return
		}
	}
	t.Fatalf("the imported member got no digest: %+v", fk.Sent())
}
