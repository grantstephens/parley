package main

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/grantstephens/parley/listcore"
	"github.com/grantstephens/parley/store/sqlite"
)

func bootstrapEnv(t *testing.T) (*sqlite.Store, *bytes.Buffer, *slog.Logger) {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "b.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	var logs bytes.Buffer
	return st, &logs, slog.New(slog.NewTextHandler(&logs, nil))
}

func TestAFreshInstallGetsItsListAndOwner(t *testing.T) {
	st, _, log := bootstrapEnv(t)
	ctx := context.Background()
	c := config{ListName: "main", ListPrefix: "allotment list", ListAddress: "list@lists.example.org", OwnerEmail: "boss@example.org", OwnerName: "Bea Boss"}
	if err := bootstrapList(ctx, st, c, log); err != nil {
		t.Fatal(err)
	}
	l, err := st.ListBySlug(ctx, defaultSlug)
	if err != nil || l.Name != "main" || l.SubjectTag != "allotment list" || l.Address != "list@lists.example.org" {
		t.Fatalf("%+v %v", l, err)
	}
	if l.JoinPolicy != listcore.JoinInviteOnly {
		t.Errorf("a new list must start closed, got %s", l.JoinPolicy)
	}
	s, err := st.Subscriber(ctx, l.ID, "boss@example.org")
	if err != nil || s.Sub.Role != listcore.RoleOwner || s.Member.DisplayName != "Bea Boss" || !s.Sub.Active {
		t.Fatalf("owner: %+v %v", s, err)
	}
}

func TestBootstrapLeavesAnExistingInstallationAlone(t *testing.T) {
	st, _, log := bootstrapEnv(t)
	ctx := context.Background()
	if _, err := st.CreateList(ctx, listcore.NewList("club", "The Club", "club@lists.example.org")); err != nil {
		t.Fatal(err)
	}
	c := config{ListName: "Other", ListAddress: "list@lists.example.org", OwnerEmail: "boss@example.org"}
	for i := 0; i < 2; i++ { // and a restart
		if err := bootstrapList(ctx, st, c, log); err != nil {
			t.Fatal(err)
		}
	}
	lists, _ := st.Lists(ctx)
	if len(lists) != 1 || lists[0].Slug != "club" {
		t.Fatalf("lists = %+v", lists)
	}
}

func TestBootstrapWithoutAnOwnerSaysHowToAddOne(t *testing.T) {
	st, logs, log := bootstrapEnv(t)
	ctx := context.Background()
	if err := bootstrapList(ctx, st, config{ListName: "L", ListAddress: "list@lists.example.org"}, log); err != nil {
		t.Fatal(err)
	}
	if lists, _ := st.Lists(ctx); len(lists) != 1 {
		t.Fatalf("no list was made: %v", lists)
	}
	if !strings.Contains(logs.String(), "PARLEY_OWNER_EMAIL") || !strings.Contains(logs.String(), "member add main") {
		t.Errorf("no guidance logged: %s", logs.String())
	}
}
