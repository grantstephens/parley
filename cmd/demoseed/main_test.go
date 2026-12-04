package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/grantstephens/parley/listcore"
	"github.com/grantstephens/parley/store/sqlite"
)

// The seed goes through the real pipeline, so it rots when the pipeline's
// rules change. This runs it and checks what a visitor would see.
func TestSeedBuildsTheDemoList(t *testing.T) {
	path := filepath.Join(t.TempDir(), "demo.db")
	var out bytes.Buffer
	if err := run(context.Background(), path, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "parley_session=") {
		t.Errorf("no session cookie printed: %s", out.String())
	}

	ctx := context.Background()
	st, err := sqlite.Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	l, err := st.ListBySlug(ctx, slug)
	if err != nil {
		t.Fatal(err)
	}
	subs, err := st.Members(ctx, l.ID)
	if err != nil || len(subs) != len(people) {
		t.Fatalf("members = %d, %v", len(subs), err)
	}
	if h, _ := st.Home(ctx); h.Title != listName {
		t.Errorf("homepage title = %q", h.Title)
	}
	if ok, _ := st.HasLogo(ctx); !ok {
		t.Error("no logo")
	}
	for _, s := range subs {
		if listcore.DisplayLabel(s.Member) != s.Member.DisplayName {
			t.Errorf("%s would not show under their own name", s.Member.Email)
		}
	}

	// Threads: the water butt thread has four replies and its root is the
	// first post; the two non-members are held, nothing is queued to send.
	var rootID int64
	for _, p := range posts {
		if p.key == "w1" {
			m, err := st.FindByMessageID(ctx, l.ID, "<w1@larkfield.example>")
			if err != nil {
				t.Fatal(err)
			}
			rootID = m.ID
		}
	}
	reply, err := st.FindByMessageID(ctx, l.ID, "<w5@larkfield.example>")
	if err != nil {
		t.Fatal(err)
	}
	anc, err := st.Ancestors(ctx, reply.ID)
	if err != nil || len(anc) == 0 || anc[0].ID != rootID {
		t.Fatalf("w5 does not thread under w1: %v %v", anc, err)
	}
	held, err := st.FindByMessageID(ctx, l.ID, "<h2@gardenstuff.example>")
	if err != nil || held.Disposition != listcore.Held {
		t.Fatalf("spam post: %+v %v", held, err)
	}
	if items, err := st.ClaimOutbox(ctx, 10); err != nil || len(items) != 0 {
		t.Errorf("the demo would send mail on first start: %d items, %v", len(items), err)
	}

	// Seeding twice must refuse rather than duplicate.
	if err := run(ctx, path, &out); err == nil || !strings.Contains(err.Error(), "already holds") {
		t.Errorf("second run: %v", err)
	}
}
