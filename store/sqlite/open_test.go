package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/grantstephens/parley/listcore"
)

func TestOpenRefusesOldDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`CREATE TABLE lists (id INTEGER PRIMARY KEY, slug TEXT); PRAGMA user_version = 99;`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	_, err = Open(path, nil)
	if err == nil || !strings.Contains(err.Error(), "migrate") {
		t.Fatalf("err = %v", err)
	}
}

func TestOpenRefusesUnversionedDatabaseWithTables(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m1.db")
	raw, _ := sql.Open("sqlite", "file:"+path)
	if _, err := raw.Exec(`CREATE TABLE lists (id INTEGER PRIMARY KEY, slug TEXT)`); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	if _, err := Open(path, nil); err == nil {
		t.Fatal("an M1-era database was accepted")
	}
}

func TestOpenSetsVersionAndReopens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.db")
	s, err := Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v != schemaVersion {
		t.Fatalf("version = %d, %v", v, err)
	}
	s.Close()
	s, err = Open(path, nil)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	s.Close()
}

func TestOpenUpgradesAV1DatabaseInPlace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v1.db")
	st, err := Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetTheme(context.Background(), listcore.Theme{Accent: "#aabbcc"}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	// Wind it back to v1, as a binary from before the instance table left it.
	raw, _ := sql.Open("sqlite", "file:"+path)
	if _, err := raw.Exec(`PRAGMA user_version = 1; DROP TABLE instance;`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	st, err = Open(path, nil)
	if err != nil {
		t.Fatalf("a v1 database must upgrade in place: %v", err)
	}
	defer st.Close()
	if err := st.SetHome(context.Background(), listcore.Home{Title: "Upgraded"}); err != nil {
		t.Fatal(err)
	}
	h, err := st.Home(context.Background())
	if err != nil || h.Title != "Upgraded" {
		t.Fatalf("instance settings after upgrade: %+v %v", h, err)
	}
	var v int
	if err := st.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v != schemaVersion {
		t.Fatalf("version = %d, %v", v, err)
	}
}

func TestAddMemberRecordsAdminAdded(t *testing.T) {
	e := newEnv(t)
	sub := e.member(t, "jane@members.example.org")
	got, err := e.s.Subscriber(e.ctx, e.list.ID, "jane@members.example.org")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []listcore.Subscriber{sub, got} {
		if s.Sub.Method != listcore.MethodAdminAdded || s.Sub.Status != listcore.StatusActive || !s.Sub.Active || !s.Sub.ConfirmedAt.IsZero() {
			t.Errorf("%+v", s.Sub)
		}
	}
}

func TestListBySlug(t *testing.T) {
	e := newEnv(t)
	got, err := e.s.ListBySlug(e.ctx, "council")
	if err != nil || got.ID != e.list.ID {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := e.s.ListBySlug(e.ctx, "Council"); !errors.Is(err, listcore.ErrNotFound) {
		t.Errorf("slug lookup is not case-sensitive: %v", err)
	}
	if _, err := e.s.ListBySlug(e.ctx, "nope"); !errors.Is(err, listcore.ErrNotFound) {
		t.Errorf("err = %v", err)
	}
}

func TestListRoundTripsNotice(t *testing.T) {
	e := newEnv(t)
	l := listcore.NewList("notice", "Notice", "notice@lists.example.org")
	l.PrivacyNotice, l.NoticeVersion = "We keep your address to send list mail.", 3
	l, err := e.s.CreateList(e.ctx, l)
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.s.ListByID(e.ctx, l.ID)
	if err != nil || got.PrivacyNotice != l.PrivacyNotice || got.NoticeVersion != 3 {
		t.Fatalf("%+v %v", got, err)
	}
}

var _ = time.Now

func TestWebhookCallIsRemembered(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "w.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if got, err := st.LastWebhook(context.Background()); err != nil || !got.IsZero() {
		t.Fatalf("before any call: %v %v", got, err)
	}
	at := time.Date(2026, 12, 4, 9, 30, 0, 0, time.UTC)
	if err := st.RecordWebhook(context.Background(), at); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.LastWebhook(context.Background()); !got.Equal(at) {
		t.Errorf("got %v, want %v", got, at)
	}
}
