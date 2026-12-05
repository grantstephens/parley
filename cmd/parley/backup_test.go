package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/grantstephens/parley/store/sqlite"
)

type fakeBackuper struct{ made []string }

func (f *fakeBackuper) Backup(_ context.Context, dest string) error {
	f.made = append(f.made, dest)
	return os.WriteFile(dest, []byte("db"), 0o600)
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestDailyBackupRunsOnceADayAndKeepsTheNewest(t *testing.T) {
	dir := t.TempDir()
	// A stranger's file in the directory must never be pruned.
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("keep me"), 0o600)
	os.WriteFile(filepath.Join(dir, "parley-old-thing.db"), []byte("not ours"), 0o600)
	f := &fakeBackuper{}
	start := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	for day := 0; day < 5; day++ {
		now := start.AddDate(0, 0, day)
		if err := runBackup(context.Background(), f, dir, 3, now, quiet()); err != nil {
			t.Fatal(err)
		}
		// Files get the clock's time as their age, as they would in real life.
		os.Chtimes(filepath.Join(dir, backupName(now)), now, now)
		// A restart an hour later must not make another.
		if err := runBackup(context.Background(), f, dir, 3, now.Add(time.Hour), quiet()); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.made) != 5 {
		t.Fatalf("made %d backups in 5 days, want 5: %v", len(f.made), f.made)
	}
	got, _ := backups(dir)
	want := []string{backupName(start.AddDate(0, 0, 2)), backupName(start.AddDate(0, 0, 3)), backupName(start.AddDate(0, 0, 4))}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("kept %v, want the newest three %v", got, want)
	}
	for _, name := range []string{"notes.txt", "parley-old-thing.db"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s was deleted", name)
		}
	}
}

func TestBackupKeepAcceptsOnlySensibleNumbers(t *testing.T) {
	if n, err := backupKeep(""); err != nil || n != 14 {
		t.Fatalf("default: %d %v", n, err)
	}
	if n, err := backupKeep(" 30 "); err != nil || n != 30 {
		t.Fatalf("30: %d %v", n, err)
	}
	for _, bad := range []string{"0", "-1", "many", "99999"} {
		if _, err := backupKeep(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestBackupCommandWritesACheckedCopy(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "parley.db")
	st, err := sqlite.Open(db, nil)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	env := map[string]string{"PARLEY_DB": db}
	get := func(k string) string { return env[k] }
	var out, errw bytes.Buffer
	if code := backupMain(nil, get, &out, &errw); code != 0 || !strings.Contains(out.String(), "passed its integrity check") {
		t.Fatalf("default backup: %d %s %s", code, out.String(), errw.String())
	}
	files, _ := backups(filepath.Join(dir, "backups"))
	if len(files) != 1 {
		t.Fatalf("expected one backup beside the database, got %v", files)
	}
	// To a named file, once; the second time it refuses.
	named := filepath.Join(dir, "mine.db")
	out.Reset()
	if code := backupMain([]string{named}, get, &out, &errw); code != 0 {
		t.Fatalf("named backup: %d %s", code, errw.String())
	}
	errw.Reset()
	if code := backupMain([]string{named}, get, &out, &errw); code == 0 || !strings.Contains(errw.String(), "already exists") {
		t.Fatalf("an existing file was overwritten: %d %s", code, errw.String())
	}
	if code := backupMain([]string{"a", "b"}, get, &out, &errw); code != 2 {
		t.Fatalf("usage: %d", code)
	}
}
