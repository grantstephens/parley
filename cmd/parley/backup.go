package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/grantstephens/parley/store/sqlite"
)

// A backup is a consistent copy of the whole database, made by SQLite itself
// while the server runs and checked before it is kept. It holds every member's
// address and every post, so it is written readable by the service account only.

const (
	backupPrefix   = "parley-"
	backupSuffix   = ".db"
	defaultKeep    = 14
	backupInterval = 23 * time.Hour
)

// backuper is what a backup needs of the store.
type backuper interface {
	Backup(ctx context.Context, dest string) error
}

func backupName(t time.Time) string {
	return backupPrefix + t.UTC().Format("20060102-150405") + backupSuffix
}

// backups lists the backup files in dir, oldest first. Only names this program
// makes are touched: anything else in the directory is left alone.
func backups(dir string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, e := range ents {
		n := e.Name()
		if !e.IsDir() && strings.HasPrefix(n, backupPrefix) && strings.HasSuffix(n, backupSuffix) && len(n) == len(backupName(time.Time{})) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out, nil
}

// runBackup makes the daily backup when the newest one is older than a day
// (so a restart does not pile up copies), then keeps the newest `keep`.
func runBackup(ctx context.Context, st backuper, dir string, keep int, now time.Time, log *slog.Logger) error {
	have, err := backups(dir)
	if err != nil {
		return err
	}
	if len(have) > 0 {
		if fi, err := os.Stat(filepath.Join(dir, have[len(have)-1])); err == nil && now.Sub(fi.ModTime()) < backupInterval {
			return nil
		}
	}
	dest := filepath.Join(dir, backupName(now))
	if err := st.Backup(ctx, dest); err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	log.Info("backup made", "file", dest)
	have, err = backups(dir)
	if err != nil {
		return err
	}
	for len(have) > keep {
		if err := os.Remove(filepath.Join(dir, have[0])); err != nil {
			return err
		}
		have = have[1:]
	}
	return nil
}

// backupKeep reads PARLEY_BACKUP_KEEP: how many daily backups to keep.
func backupKeep(v string) (int, error) {
	if strings.TrimSpace(v) == "" {
		return defaultKeep, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 1 || n > 3650 {
		return 0, fmt.Errorf("PARLEY_BACKUP_KEEP must be a whole number from 1 to 3650")
	}
	return n, nil
}

// backupMain is `parley backup [file]`: one backup now, to the named file, or
// into PARLEY_BACKUP_DIR (beside the database when that is not set).
func backupMain(args []string, get func(string) string, out, errw io.Writer) int {
	dbPath := get("PARLEY_DB")
	if dbPath == "" {
		dbPath = "parley.db"
	}
	if len(args) > 1 {
		fmt.Fprintln(errw, "usage: parley backup [file]")
		return 2
	}
	dest := ""
	if len(args) == 1 {
		dest = args[0]
	} else {
		dir := get("PARLEY_BACKUP_DIR")
		if dir == "" {
			dir = filepath.Join(filepath.Dir(dbPath), "backups")
		}
		dest = filepath.Join(dir, backupName(time.Now()))
	}
	st, err := sqlite.Open(dbPath, time.Now)
	if err != nil {
		fmt.Fprintln(errw, "parley:", err)
		return 1
	}
	defer st.Close()
	if err := st.Backup(context.Background(), dest); err != nil {
		fmt.Fprintln(errw, "parley: backup failed:", err)
		return 1
	}
	size := int64(0)
	if fi, err := os.Stat(dest); err == nil {
		size = fi.Size()
	}
	fmt.Fprintf(out, "backed up to %s (%d bytes); the copy passed its integrity check\n", dest, size)
	return 0
}
