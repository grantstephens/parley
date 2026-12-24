package sqlite

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/grantstephens/parley/listcore"
)

func (e *env) save(t *testing.T, m listcore.StoredMessage, rcpt ...int64) int64 {
	t.Helper()
	id, _, err := e.s.SaveMessage(e.ctx, m, rcpt)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestSettingsRoundTripThroughAList(t *testing.T) {
	e := newEnv(t)
	l := e.list
	l.DigestHour, l.DigestWeekday, l.Timezone, l.HeldDays, l.ModerateFirstN = 18, 5, "Africa/Johannesburg", 10, 3
	l.AllowedModes = []listcore.DeliveryMode{listcore.ModeAll, listcore.ModeWeekly}
	l.QuoteTrimLive = true
	if err := e.s.UpdateList(e.ctx, l); err != nil {
		t.Fatal(err)
	}
	got, _ := e.s.ListByID(e.ctx, l.ID)
	if got.DigestHour != 18 || got.Timezone != "Africa/Johannesburg" || got.HeldDays != 10 || got.ModerateFirstN != 3 ||
		!got.QuoteTrimLive || !got.Allows(listcore.ModeWeekly) || got.Allows(listcore.ModeDaily) {
		t.Fatalf("%+v", got)
	}
	if all, err := e.s.Lists(e.ctx); err != nil || len(all) != 1 {
		t.Fatalf("%v %v", all, err)
	}
}

func TestSwitchingToADigestStartsAfterTheLatestPostAndKeepsTheCursorBetweenDigests(t *testing.T) {
	e := newEnv(t)
	sub := e.member(t, "a@x.example")
	id := e.save(t, e.msg("<1>"))
	if err := e.s.SetMode(e.ctx, e.list.ID, sub.Member.ID, listcore.ModeDaily); err != nil {
		t.Fatal(err)
	}
	got, _ := e.s.SubscriberByMemberID(e.ctx, e.list.ID, sub.Member.ID)
	if got.Sub.Mode != listcore.ModeDaily || got.Sub.DigestCursor != id {
		t.Fatalf("%+v", got.Sub)
	}
	id2 := e.save(t, e.msg("<2>"))
	e.s.AdvanceDigest(e.ctx, e.list.ID, sub.Member.ID, id2)
	e.s.SetMode(e.ctx, e.list.ID, sub.Member.ID, listcore.ModeWeekly)
	got, _ = e.s.SubscriberByMemberID(e.ctx, e.list.ID, sub.Member.ID)
	if got.Sub.DigestCursor != id2 {
		t.Fatalf("cursor moved on daily to weekly: %d", got.Sub.DigestCursor)
	}
	// The cursor never goes backwards.
	e.s.AdvanceDigest(e.ctx, e.list.ID, sub.Member.ID, 1)
	got, _ = e.s.SubscriberByMemberID(e.ctx, e.list.ID, sub.Member.ID)
	if got.Sub.DigestCursor != id2 {
		t.Fatal("cursor went backwards")
	}
	if err := e.s.SetMode(e.ctx, e.list.ID, 999, listcore.ModeAll); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestMessagesAfterReturnsAcceptedPostsUpToTheCutoffWithAttachmentNames(t *testing.T) {
	e := newEnv(t)
	m1 := e.msg("<1>")
	m1.Attachments = []listcore.Attachment{{Filename: "a.pdf", ContentType: "application/pdf", Data: []byte("12345")}}
	id1 := e.save(t, m1)
	held := e.msg("<2>")
	held.Disposition = listcore.Held
	e.save(t, held)
	late := e.msg("<3>")
	late.ReceivedAt = e.now.Add(time.Hour)
	e.save(t, late)
	got, err := e.s.MessagesAfter(e.ctx, e.list.ID, 0, *e.now)
	if err != nil || len(got) != 1 || got[0].ID != id1 {
		t.Fatalf("%+v %v", got, err)
	}
	if a := got[0].Attachments; len(a) != 1 || a[0].Filename != "a.pdf" || a[0].Size != 5 || a[0].Data != nil || a[0].ID == 0 {
		t.Fatalf("%+v", a)
	}
}

func TestRolesAndCanPost(t *testing.T) {
	e := newEnv(t)
	sub := e.member(t, "a@x.example")
	if err := e.s.SetRole(e.ctx, e.list.ID, sub.Member.ID, listcore.RoleModerator); err != nil {
		t.Fatal(err)
	}
	yes := true
	e.s.SetCanPost(e.ctx, e.list.ID, sub.Member.ID, &yes)
	got, _ := e.s.SubscriberByMemberID(e.ctx, e.list.ID, sub.Member.ID)
	if got.Sub.Role != listcore.RoleModerator || got.Sub.CanPost == nil || !*got.Sub.CanPost {
		t.Fatalf("%+v", got.Sub)
	}
	e.s.SetCanPost(e.ctx, e.list.ID, sub.Member.ID, nil)
	got, _ = e.s.SubscriberByMemberID(e.ctx, e.list.ID, sub.Member.ID)
	if got.Sub.CanPost != nil {
		t.Fatal("override not cleared")
	}
}

func TestHeldPostsCanBeReleasedDeletedAndPurged(t *testing.T) {
	e := newEnv(t)
	bob := e.member(t, "bob@x.example")
	mk := func(id string, age time.Duration) int64 {
		m := e.msg(id)
		m.Disposition, m.HoldReason, m.ReceivedAt = listcore.Held, "non_member", e.now.Add(-age)
		return e.save(t, m)
	}
	a, b, old := mk("<a>", time.Hour), mk("<b>", 2*time.Hour), mk("<old>", 40*24*time.Hour)
	held, err := e.s.HeldMessages(e.ctx, e.list.ID)
	if err != nil || len(held) != 3 || held[0].ID != a {
		t.Fatalf("%+v %v", held, err)
	}
	if n, _ := e.s.CountHeldSince(e.ctx, e.list.ID, e.now.Add(-90*time.Minute)); n != 1 {
		t.Fatalf("held since = %d", n)
	}
	if err := e.s.ReleaseHeld(e.ctx, a, []int64{bob.Member.ID}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.ReleaseHeld(e.ctx, a, nil); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("second release: %v", err)
	}
	items, _ := e.s.ClaimOutbox(e.ctx, 10)
	if len(items) != 1 || items[0].MessageID != a || items[0].MemberID != bob.Member.ID {
		t.Fatalf("outbox %+v", items)
	}
	if err := e.s.DeleteHeld(e.ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := e.s.DeleteHeld(e.ctx, a); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("an accepted post must not be deletable here: %v", err)
	}
	n, err := e.s.PurgeHeld(e.ctx, e.list.ID, e.now.Add(-30*24*time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("purged %d %v", n, err)
	}
	if _, err := e.s.MessageByID(e.ctx, old); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("old still there: %v", err)
	}
}

func TestDenyListIsCaseInsensitivePerList(t *testing.T) {
	e := newEnv(t)
	e.s.DenySender(e.ctx, e.list.ID, "Spam@Bad.example")
	if ok, _ := e.s.IsDenied(e.ctx, e.list.ID, "spam@bad.example"); !ok {
		t.Fatal("not denied")
	}
	if ok, _ := e.s.IsDenied(e.ctx, e.list.ID+1, "spam@bad.example"); ok {
		t.Fatal("denied on another list")
	}
}

func TestSessionsExpireAndTokensAreSingleUse(t *testing.T) {
	e := newEnv(t)
	sub := e.member(t, "a@x.example")
	x := listcore.Session{IDHash: "h1", CSRF: "c", MemberID: sub.Member.ID, CreatedAt: *e.now, ExpiresAt: e.now.Add(time.Hour)}
	if err := e.s.CreateSession(e.ctx, x); err != nil {
		t.Fatal(err)
	}
	got, m, err := e.s.SessionByHash(e.ctx, "h1")
	if err != nil || got.CSRF != "c" || m.Email != "a@x.example" {
		t.Fatalf("%+v %+v %v", got, m, err)
	}
	*e.now = e.now.Add(2 * time.Hour)
	if _, _, err := e.s.SessionByHash(e.ctx, "h1"); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("expired session: %v", err)
	}
	if err := e.s.PurgeExpired(e.ctx); err != nil {
		t.Fatal(err)
	}
	e.s.CreateSession(e.ctx, listcore.Session{IDHash: "h2", CSRF: "c", MemberID: sub.Member.ID, CreatedAt: *e.now, ExpiresAt: e.now.Add(time.Hour)})
	e.s.DeleteSession(e.ctx, "h2")
	if _, _, err := e.s.SessionByHash(e.ctx, "h2"); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatal("deleted session still valid")
	}
	if fresh, _ := e.s.UseToken(e.ctx, "t1", e.now.Add(time.Hour)); !fresh {
		t.Fatal("first use not fresh")
	}
	if fresh, _ := e.s.UseToken(e.ctx, "t1", e.now.Add(time.Hour)); fresh {
		t.Fatal("second use fresh")
	}
}

func TestArchiveThreadSearchAndAttachments(t *testing.T) {
	e := newEnv(t)
	root := e.msg("<r>")
	root.Subject, root.Text = "Allotment water", "The tap by plot nine is leaking"
	root.Attachments = []listcore.Attachment{{Filename: "tap.jpg", ContentType: "image/jpeg", Data: []byte("jpgdata")}}
	rid := e.save(t, root)
	reply := e.msg("<c>")
	reply.ParentID, reply.Subject, reply.Text = rid, "Re: Allotment water", "I will bring a spanner"
	reply.ReceivedAt = e.now.Add(time.Minute)
	cid := e.save(t, reply)
	other := e.msg("<o>")
	other.Subject, other.Text = "Fete", "Cakes needed"
	e.save(t, other)
	held := e.msg("<h>")
	held.Disposition, held.Subject, held.Text = listcore.Held, "Held spanner", "spanner"
	e.save(t, held)

	idx, err := e.s.ArchiveIndex(e.ctx, e.list.ID, 0, 10)
	if err != nil || len(idx) != 3 || idx[0].HTML != "" || len([]rune(idx[0].Text)) > 1200 {
		t.Fatalf("%d %v", len(idx), err)
	}
	th, err := e.s.Thread(e.ctx, e.list.ID, cid)
	if err != nil || len(th) != 2 || th[0].ID != rid || th[1].ID != cid || th[0].Text == "" {
		t.Fatalf("%+v %v", th, err)
	}
	if _, err := e.s.Thread(e.ctx, e.list.ID+1, cid); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("other list: %v", err)
	}
	hits, err := e.s.SearchArchive(e.ctx, e.list.ID, "spann", 10)
	if err != nil || len(hits) != 1 || hits[0].ID != cid {
		t.Fatalf("spanner hits %+v %v (held must not appear)", hits, err)
	}
	for _, evil := range []string{`"`, `* OR 1`, `NEAR(`, `a" OR "b`, ``, `   `, strings.Repeat("x", 500)} {
		if _, err := e.s.SearchArchive(e.ctx, e.list.ID, evil, 10); err != nil {
			t.Errorf("query %q: %v", evil, err)
		}
	}
	a, err := e.s.AttachmentData(e.ctx, e.list.ID, rid, th[0].Attachments[0].ID)
	if err != nil || string(a.Data) != "jpgdata" {
		t.Fatalf("%+v %v", a, err)
	}
	if _, err := e.s.AttachmentData(e.ctx, e.list.ID, cid, th[0].Attachments[0].ID); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("wrong message: %v", err)
	}
}

func TestImportAddsWithUnverifiedConsentAndNeverOverridesALeaver(t *testing.T) {
	e := newEnv(t)
	p := listcore.ImportParams{ListID: e.list.ID, Email: "new@x.example", Name: "New", Mode: listcore.ModeAll, RequestedAt: *e.now, ConfirmedAt: *e.now, Origin: "import"}
	out, sub, err := e.s.ImportMember(e.ctx, p)
	if err != nil || out != listcore.ImportAdded || !sub.Sub.Active || !sub.Sub.ConsentUnverified || sub.Sub.Method != listcore.MethodImport {
		t.Fatalf("%v %+v %v", out, sub.Sub, err)
	}
	if out, _, _ := e.s.ImportMember(e.ctx, p); out != listcore.ImportSkipped {
		t.Fatalf("repeat: %v", out)
	}
	e.s.Unsubscribe(e.ctx, e.list.ID, sub.Member.ID, listcore.ReasonMember)
	if out, _, _ := e.s.ImportMember(e.ctx, p); out != listcore.ImportSkipped {
		t.Fatalf("a file must not re-add someone who left: %v", out)
	}
	e.s.SuppressMember(e.ctx, "bounced@x.example", "hard bounce")
	p.Email = "bounced@x.example"
	if out, _, _ := e.s.ImportMember(e.ctx, p); out != listcore.ImportSkipped {
		t.Fatalf("suppressed: %v", out)
	}
}

func TestReconfirmImportStaysPendingUntilConfirmed(t *testing.T) {
	e := newEnv(t)
	p := listcore.ImportParams{ListID: e.list.ID, Email: "p@x.example", Mode: listcore.ModeDaily, Reconfirm: true, RequestedAt: *e.now}
	out, sub, err := e.s.ImportMember(e.ctx, p)
	if err != nil || out != listcore.ImportAdded || sub.Sub.Active || sub.Sub.Status != listcore.StatusPendingConfirmation {
		t.Fatalf("%v %+v %v", out, sub.Sub, err)
	}
	if subs, _ := e.s.ActiveSubscribers(e.ctx, e.list.ID); len(subs) != 0 {
		t.Fatal("pending member is active")
	}
	if err := e.s.ConfirmImported(e.ctx, e.list.ID, sub.Member.ID, 2); err != nil {
		t.Fatal(err)
	}
	got, _ := e.s.SubscriberByMemberID(e.ctx, e.list.ID, sub.Member.ID)
	if !got.Sub.Active || got.Sub.ConsentUnverified || got.Sub.NoticeVersion != 2 || got.Sub.ConfirmedAt.IsZero() {
		t.Fatalf("%+v", got.Sub)
	}
	if err := e.s.ConfirmImported(e.ctx, e.list.ID, sub.Member.ID, 2); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("second confirm: %v", err)
	}
}

func TestAlternateAddressesResolveToTheMemberAndCannotBeStolen(t *testing.T) {
	e := newEnv(t)
	a := e.member(t, "a@x.example")
	b := e.member(t, "b@x.example")
	if err := e.s.AddAlt(e.ctx, a.Member.ID, "alias@y.example"); err != nil {
		t.Fatal(err)
	}
	got, err := e.s.Subscriber(e.ctx, e.list.ID, "ALIAS@y.example")
	if err != nil || got.Member.ID != a.Member.ID {
		t.Fatalf("%+v %v", got, err)
	}
	if m, err := e.s.MemberByEmail(e.ctx, "alias@y.example"); err != nil || m.ID != a.Member.ID {
		t.Fatalf("%+v %v", m, err)
	}
	if err := e.s.AddAlt(e.ctx, b.Member.ID, "alias@y.example"); err == nil {
		t.Fatal("another member took the alias")
	}
	if err := e.s.AddAlt(e.ctx, b.Member.ID, "a@x.example"); err == nil {
		t.Fatal("took another member's primary address")
	}
	e.s.RemoveAlt(e.ctx, a.Member.ID, "alias@y.example")
	if _, err := e.s.Subscriber(e.ctx, e.list.ID, "alias@y.example"); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("after removal: %v", err)
	}
}

func TestErasureAnonymisesEverywhereButKeepsTheText(t *testing.T) {
	e := newEnv(t)
	sub := e.member(t, "gone@x.example")
	other := e.member(t, "stay@x.example")
	e.s.AddAlt(e.ctx, sub.Member.ID, "gone2@y.example")
	m := e.msg("<gone@x.example>")
	m.FromEmail, m.FromName, m.SenderMemberID, m.Subject, m.Text = "gone@x.example", "Gone Person", sub.Member.ID, "Plot rules", "I think we should vote"
	id := e.save(t, m, other.Member.ID, sub.Member.ID)
	before := e.msg("<pre>")
	before.FromEmail, before.FromName, before.Subject, before.Text = "gone@x.example", "Gone", "Earlier", "earlier text"
	pre := e.save(t, before)
	e.s.CreateSession(e.ctx, listcore.Session{IDHash: "s", CSRF: "c", MemberID: sub.Member.ID, CreatedAt: *e.now, ExpiresAt: e.now.Add(time.Hour)})

	if err := e.s.EraseMember(e.ctx, sub.Member.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := e.s.MessageByID(e.ctx, id)
	if got.FromEmail != "" || got.FromName != "Former member" || strings.Contains(got.OriginalMessageID, "gone") || got.Text != "I think we should vote" || got.SenderMemberID != 0 {
		t.Fatalf("%+v", got)
	}
	if p, _ := e.s.MessageByID(e.ctx, pre); p.FromEmail != "" {
		t.Fatal("a post from before they joined kept their address")
	}
	mem, _ := e.s.MemberByID(e.ctx, sub.Member.ID)
	if strings.Contains(mem.Email, "gone") || mem.DisplayName != "Former member" {
		t.Fatalf("%+v", mem)
	}
	s2, _ := e.s.SubscriberByMemberID(e.ctx, e.list.ID, sub.Member.ID)
	if s2.Sub.Active || s2.Sub.UnsubscribeReason != listcore.ReasonErased {
		t.Fatalf("%+v", s2.Sub)
	}
	if _, _, err := e.s.SessionByHash(e.ctx, "s"); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatal("session survived erasure")
	}
	if _, err := e.s.MemberByEmail(e.ctx, "gone2@y.example"); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatal("alternate survived erasure")
	}
	items, _ := e.s.ClaimOutbox(e.ctx, 10)
	for _, it := range items {
		if it.MemberID == sub.Member.ID {
			t.Fatal("outbox row for an erased member")
		}
	}
	if hits, _ := e.s.SearchArchive(e.ctx, e.list.ID, "Gone", 10); len(hits) != 0 {
		t.Fatal("search index still has the name")
	}
}

func TestMemberDataAndMemberships(t *testing.T) {
	e := newEnv(t)
	sub := e.member(t, "a@x.example")
	m := e.msg("<1>")
	m.SenderMemberID = sub.Member.ID
	e.save(t, m)
	d, err := e.s.MemberData(e.ctx, sub.Member.ID)
	if err != nil || d.Member.Email != "a@x.example" || len(d.Memberships) != 1 || len(d.Posts) != 1 {
		t.Fatalf("%+v %v", d, err)
	}
}

func TestSuppressionsListAndUndo(t *testing.T) {
	e := newEnv(t)
	e.s.SuppressMember(e.ctx, "b@x.example", "hard bounce")
	got, err := e.s.Suppressions(e.ctx)
	if err != nil || len(got) != 1 || got[0].Reason != "hard bounce" {
		t.Fatalf("%+v %v", got, err)
	}
	e.s.Unsuppress(e.ctx, "B@x.example")
	if ok, _ := e.s.IsSuppressed(e.ctx, "b@x.example"); ok {
		t.Fatal("still suppressed")
	}
}

func TestAnAlternateAddressIsNeverTurnedIntoASecondMember(t *testing.T) {
	e := newEnv(t)
	a := e.member(t, "anne@home.example")
	e.s.AddAlt(e.ctx, a.Member.ID, "anne@work.example")
	other, _ := e.s.CreateList(e.ctx, listcore.NewList("b", "B", "b@lists.example.org"))
	sub, err := e.s.AddMember(e.ctx, other.ID, listcore.Member{Email: "anne@work.example", DisplayName: "Anne"}, listcore.RoleMember, listcore.ModeAll)
	if err != nil || sub.Member.ID != a.Member.ID {
		t.Fatalf("AddMember made a second member: %+v %v", sub.Member, err)
	}
	third, _ := e.s.CreateList(e.ctx, listcore.NewList("c", "C", "c@lists.example.org"))
	out, s2, err := e.s.ConfirmJoin(e.ctx, listcore.ConfirmParams{ListID: third.ID, Email: "anne@work.example", RequestedAt: *e.now, Policy: listcore.JoinOpen})
	if err != nil || out != listcore.JoinActivated || s2.Member.ID != a.Member.ID {
		t.Fatalf("ConfirmJoin: %v %+v %v", out, s2.Member, err)
	}
	if m, _ := e.s.MemberByEmail(e.ctx, "anne@work.example"); m.ID != a.Member.ID {
		t.Fatal("sign-in at the alternate no longer reaches the original account")
	}
}

func TestImportNeverBringsBackSomeoneWhoLeftEvenWhenAskingForConfirmation(t *testing.T) {
	e := newEnv(t)
	sub := e.member(t, "gone@x.example")
	e.s.Unsubscribe(e.ctx, e.list.ID, sub.Member.ID, listcore.ReasonMember)
	out, _, _ := e.s.ImportMember(e.ctx, listcore.ImportParams{ListID: e.list.ID, Email: "gone@x.example", Reconfirm: true, RequestedAt: *e.now})
	if out != listcore.ImportSkipped {
		t.Fatalf("%v", out)
	}
	got, _ := e.s.SubscriberByMemberID(e.ctx, e.list.ID, sub.Member.ID)
	if got.Sub.Status != listcore.StatusUnsubscribed {
		t.Fatalf("%v", got.Sub.Status)
	}
}

func TestSwitchingFromADigestToLiveMailQueuesThePostsThatWereWaiting(t *testing.T) {
	e := newEnv(t)
	sub := e.member(t, "a@x.example")
	e.s.SetMode(e.ctx, e.list.ID, sub.Member.ID, listcore.ModeWeekly)
	m1 := e.save(t, e.msg("<1>"))
	m2 := e.msg("<2>")
	m2.SenderMemberID = sub.Member.ID // their own post is not sent back
	e.save(t, m2)
	e.save(t, e.msg("<3>"))
	if err := e.s.SetMode(e.ctx, e.list.ID, sub.Member.ID, listcore.ModeAll); err != nil {
		t.Fatal(err)
	}
	items, _ := e.s.ClaimOutbox(e.ctx, 10)
	if len(items) != 2 || items[0].MessageID != m1 {
		t.Fatalf("outbox %+v", items)
	}
	// Switching again does not duplicate: the outbox ids are the live ones.
	e.s.SetMode(e.ctx, e.list.ID, sub.Member.ID, listcore.ModeWeekly)
	e.s.SetMode(e.ctx, e.list.ID, sub.Member.ID, listcore.ModeAll)
	if got, _ := e.s.ClaimOutbox(e.ctx, 10); len(got) != 0 {
		t.Fatalf("a second switch queued %d more", len(got))
	}
}
