package listcore_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/grantstephens/parley/listcore"
	"github.com/grantstephens/parley/provider/fake"
)

func (f *fx) moderator() (*listcore.Moderator, *fake.Sender) {
	fk := fake.New()
	return &listcore.Moderator{Store: f.st, Sender: fk, Now: func() time.Time { return *f.now }, BaseURL: "https://lists.example.org"}, fk
}

func (f *fx) holdOne(id string) listcore.IngestResult {
	in := f.msg("jane@members.example.org", id)
	in.AuthResults = f.forged
	r := f.ingest(in)
	if r.Disposition != listcore.Held {
		f.t.Fatalf("not held: %+v", r)
	}
	return r
}

func TestApproveReleasesAHeldPostToLiveMembersExceptItsSender(t *testing.T) {
	f := newFx(t)
	r := f.holdOne("<h1@x>")
	mod, _ := f.moderator()
	if err := mod.Approve(f.ctx, f.list.ID, r.MessageID); err != nil {
		t.Fatal(err)
	}
	if n := f.claimCount(); n != 2 { // bob and dee; not jane (sender) nor carol (daily)
		t.Fatalf("outbox = %d", n)
	}
	if err := mod.Approve(f.ctx, f.list.ID, r.MessageID); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("approving twice: %v", err)
	}
	if err := mod.Approve(f.ctx, f.list.ID+1, r.MessageID); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("another list's moderator: %v", err)
	}
}

func TestRejectDeletesWithoutTellingAnyone(t *testing.T) {
	f := newFx(t)
	r := f.holdOne("<h1@x>")
	mod, fk := f.moderator()
	if err := mod.Reject(f.ctx, f.list.ID, r.MessageID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.MessageByID(f.ctx, r.MessageID); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("still there: %v", err)
	}
	if len(fk.Sent()) != 0 {
		t.Fatal("a rejection sent mail (backscatter)")
	}
	if err := mod.Reject(f.ctx, f.list.ID, r.MessageID); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("second reject: %v", err)
	}
}

func TestBlockDeniesTheSenderDeletesTheirHeldPostsAndDropsRepeats(t *testing.T) {
	f := newFx(t)
	a, b := f.holdOne("<h1@x>"), f.holdOne("<h2@x>")
	mod, _ := f.moderator()
	if err := mod.Block(f.ctx, f.list.ID, a.MessageID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.MessageByID(f.ctx, b.MessageID); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatal("the sender's other held post survived a block")
	}
	r := f.ingest(f.msg("JANE@members.example.org", "<again@x>"))
	if r.Disposition != listcore.Dropped || r.Reason != "denied" {
		t.Fatalf("%+v", r)
	}
}

func TestFirstPostsAreHeldUntilTheMemberHasEnoughApprovedOnes(t *testing.T) {
	f := newFx(t)
	l := f.list
	l.ModerateFirstN = 2
	if err := f.st.UpdateList(f.ctx, l); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"<1@x>", "<2@x>"} {
		r := f.ingest(f.msg("jane@members.example.org", id))
		if r.Disposition != listcore.Held || r.Reason != "first_posts" {
			t.Fatalf("post %d: %+v", i, r)
		}
		mod, _ := f.moderator()
		if err := mod.Approve(f.ctx, f.list.ID, r.MessageID); err != nil {
			t.Fatal(err)
		}
	}
	if r := f.ingest(f.msg("jane@members.example.org", "<3@x>")); r.Disposition != listcore.Accepted {
		t.Fatalf("third post: %+v", r)
	}
	// Moderators are exempt.
	if r := f.ingest(f.msg("dee@members.example.org", "<d@x>")); r.Disposition != listcore.Accepted {
		t.Fatalf("moderator: %+v", r)
	}
}

func TestModeratorsAreToldOncePerHourAboutNewHeldPosts(t *testing.T) {
	f := newFx(t)
	mod, fk := f.moderator()
	if n, _ := mod.Notify(f.ctx); n != 0 || len(fk.Sent()) != 0 {
		t.Fatal("notice with nothing held")
	}
	f.holdOne("<h1@x>")
	if n, err := mod.Notify(f.ctx); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	sent := fk.Sent()
	if len(sent) != 1 || sent[0].To.Address != "dee@members.example.org" {
		t.Fatalf("only the moderator is told: %+v", sent)
	}
	if !strings.Contains(sent[0].Text, "https://lists.example.org/admin/council/moderation") || !strings.Contains(sent[0].Text, "1 post waiting") {
		t.Errorf("%q", sent[0].Text)
	}
	*f.now = f.now.Add(10 * time.Minute)
	f.holdOne("<h2@x>")
	if n, _ := mod.Notify(f.ctx); n != 0 {
		t.Fatal("a second notice inside the hour")
	}
	*f.now = f.now.Add(time.Hour)
	if n, _ := mod.Notify(f.ctx); n != 1 || len(fk.Sent()) != 2 {
		t.Fatalf("batched notice after the hour: %d, sent %d", n, len(fk.Sent()))
	}
	if n, _ := mod.Notify(f.ctx); n != 0 {
		t.Fatal("notified again for the same posts")
	}
}

func TestAFailedNoticeIsRetried(t *testing.T) {
	f := newFx(t)
	f.holdOne("<h1@x>")
	mod, fk := f.moderator()
	fk.FailNext(1)
	if n, _ := mod.Notify(f.ctx); n != 0 {
		t.Fatal("recorded a notice that was not sent")
	}
	if n, _ := mod.Notify(f.ctx); n != 1 {
		t.Fatal("not retried")
	}
}

func TestHeldPostsExpireAfterTheListsHeldDays(t *testing.T) {
	f := newFx(t)
	r := f.holdOne("<h1@x>")
	mod, _ := f.moderator()
	*f.now = f.now.AddDate(0, 0, 29)
	if n, _ := mod.Purge(f.ctx); n != 0 {
		t.Fatalf("purged %d at 29 days", n)
	}
	*f.now = f.now.AddDate(0, 0, 2)
	if n, _ := mod.Purge(f.ctx); n != 1 {
		t.Fatalf("purged %d at 31 days", n)
	}
	if _, err := f.st.MessageByID(f.ctx, r.MessageID); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatal("still there")
	}
}
