package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A migration brings a database from version-1 to version. Steps run in order,
// each in its own transaction, and user_version is raised inside it, so a step
// that fails leaves the database at the version it was at.
//
// To change the schema: raise schemaVersion, edit schema.sql to describe the new
// whole (that is what a fresh database gets), and add a migration here that
// turns the previous version into it. Never edit a migration that has shipped.
type migration struct {
	version int
	name    string
	up      func(tx *sql.Tx) error
}

var migrations = []migration{
	{2, "instance settings table", func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS instance (key TEXT PRIMARY KEY, value TEXT NOT NULL)`)
		return err
	}},
	{3, "search no longer indexes the sender's header name", func(tx *sql.Tx) error {
		// The index held the From header's name, so a search for someone's real
		// name found posts shown under their alias. Rebuild it without that
		// column; the posts themselves are untouched.
		for _, stmt := range []string{
			`DROP TRIGGER IF EXISTS messages_ai`,
			`DROP TRIGGER IF EXISTS messages_ad`,
			`DROP TRIGGER IF EXISTS messages_au`,
			`DROP TABLE IF EXISTS messages_fts`,
			`CREATE VIRTUAL TABLE messages_fts USING fts5(subject, body, content='messages', content_rowid='id')`,
			`CREATE TRIGGER messages_ai AFTER INSERT ON messages BEGIN
				INSERT INTO messages_fts(rowid, subject, body) VALUES (new.id, new.subject, new.body_text);
			END`,
			`CREATE TRIGGER messages_ad AFTER DELETE ON messages BEGIN
				INSERT INTO messages_fts(messages_fts, rowid, subject, body) VALUES ('delete', old.id, old.subject, old.body_text);
			END`,
			`CREATE TRIGGER messages_au AFTER UPDATE OF subject, body_text ON messages BEGIN
				INSERT INTO messages_fts(messages_fts, rowid, subject, body) VALUES ('delete', old.id, old.subject, old.body_text);
				INSERT INTO messages_fts(rowid, subject, body) VALUES (new.id, new.subject, new.body_text);
			END`,
			// Not FTS5's own 'rebuild': the index column is called body but the
			// messages column is body_text, so it cannot read its content table.
			`INSERT INTO messages_fts(rowid, subject, body) SELECT id, subject, body_text FROM messages`,
		} {
			if _, err := tx.Exec(stmt); err != nil {
				return err
			}
		}
		return nil
	}},
	{4, "when each delivery finished", func(tx *sql.Tx) error {
		// The delivery check shows when the last post went out and what has
		// failed lately, so each outbox row now records when it finished.
		_, err := tx.Exec(`ALTER TABLE outbox ADD COLUMN finished_at INTEGER NOT NULL DEFAULT 0`)
		return err
	}},
	{5, "passkeys", func(tx *sql.Tx) error {
		for _, stmt := range []string{
			`CREATE TABLE IF NOT EXISTS passkeys (
				id INTEGER PRIMARY KEY,
				member_id INTEGER NOT NULL REFERENCES members(id),
				credential_id BLOB NOT NULL UNIQUE,
				name TEXT NOT NULL,
				credential BLOB NOT NULL,
				created_at INTEGER NOT NULL,
				last_used_at INTEGER NOT NULL DEFAULT 0
			)`,
			`CREATE INDEX IF NOT EXISTS passkeys_member ON passkeys (member_id)`,
		} {
			if _, err := tx.Exec(stmt); err != nil {
				return err
			}
		}
		return nil
	}},
	{6, "two-step sign-in", func(tx *sql.Tx) error {
		for _, stmt := range []string{
			`ALTER TABLE passkeys ADD COLUMN kind TEXT NOT NULL DEFAULT 'passkey'`,
			`CREATE TABLE IF NOT EXISTS totp (
				member_id INTEGER PRIMARY KEY REFERENCES members(id),
				secret BLOB NOT NULL,
				confirmed_at INTEGER NOT NULL DEFAULT 0,
				last_step INTEGER NOT NULL DEFAULT 0
			)`,
			`CREATE TABLE IF NOT EXISTS recovery_codes (
				id INTEGER PRIMARY KEY,
				member_id INTEGER NOT NULL REFERENCES members(id),
				code_hash TEXT NOT NULL,
				used_at INTEGER NOT NULL DEFAULT 0
			)`,
			`CREATE INDEX IF NOT EXISTS recovery_codes_member ON recovery_codes (member_id)`,
		} {
			if _, err := tx.Exec(stmt); err != nil {
				return err
			}
		}
		return nil
	}},
}

// prepare builds a new database from schema.sql, or brings an existing one up
// to schemaVersion. Before it changes an existing database it keeps a copy next
// to it, so an upgrade that goes wrong can be undone by putting the copy back.
func prepare(db *sql.DB, path string) error {
	var version, tables int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='lists'`).Scan(&tables); err != nil {
		return err
	}
	switch {
	case tables == 0 && version != 0 && version != schemaVersion:
		return fmt.Errorf("sqlite: empty database has unexpected version %d: delete it or restore a backup", version)
	case tables == 0:
		if _, err := db.Exec(schema); err != nil {
			return fmt.Errorf("sqlite: apply schema: %w", err)
		}
		_, err := db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, schemaVersion))
		return err
	case version > schemaVersion:
		return fmt.Errorf("sqlite: database has schema version %d, but this build only knows up to %d: it was made by a newer Parley, so run that version, or restore a backup made before the upgrade", version, schemaVersion)
	case version < 1:
		return fmt.Errorf("sqlite: database has no schema version: it was not made by a released Parley, so restore a backup or start with a new database")
	case version == schemaVersion:
		return nil
	}
	if path != "" && path != ":memory:" {
		keep, err := keepBeforeUpgrade(db, path, version)
		if err != nil {
			return fmt.Errorf("sqlite: could not keep a copy before upgrading (%v): nothing was changed", err)
		}
		slog.Info("upgrading the database; a copy of it as it was is kept", "copy", keep, "from_version", version, "to_version", schemaVersion)
	}
	for _, m := range migrations {
		if m.version <= version {
			continue
		}
		if err := migrateTo(db, m); err != nil {
			return fmt.Errorf("sqlite: upgrading to version %d (%s) failed and was undone: %w", m.version, m.name, err)
		}
	}
	return nil
}

func migrateTo(db *sql.DB, m migration) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := m.up(tx); err != nil {
		return err
	}
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, m.version)); err != nil {
		return err
	}
	return tx.Commit()
}

// keepBeforeUpgrade writes a consistent copy of the database beside it, named
// for the version it holds, and returns its path. A copy of the same name is
// never overwritten: a second attempt gets a time stamp.
func keepBeforeUpgrade(db *sql.DB, path string, version int) (string, error) {
	base := fmt.Sprintf("%s.before-upgrade-from-v%d", path, version)
	dest := base + ".bak"
	if _, err := os.Stat(dest); err == nil {
		dest = base + "-" + time.Now().UTC().Format("20060102T150405") + ".bak"
	}
	if err := VacuumInto(db, dest); err != nil {
		return "", err
	}
	return dest, nil
}

// VacuumInto writes a consistent, compacted copy of the open database to dest,
// which must not exist. It is safe while the database is in use.
func VacuumInto(db *sql.DB, dest string) error {
	if _, err := os.Stat(dest); err == nil {
		return fmt.Errorf("%s already exists", dest)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	// VACUUM INTO takes a literal, not a parameter.
	if _, err := db.Exec(`VACUUM INTO '` + strings.ReplaceAll(dest, `'`, `''`) + `'`); err != nil {
		return err
	}
	return os.Chmod(dest, 0o600)
}

// Backup writes a consistent copy of the database to dest (which must not
// exist) and checks the copy: SQLite's own integrity check must pass and it
// must carry this build's schema version. A copy that fails either is removed.
// It is safe while the server is running.
func (s *Store) Backup(ctx context.Context, dest string) error {
	if err := VacuumInto(s.db, dest); err != nil {
		return err
	}
	if err := verifyCopy(ctx, dest); err != nil {
		os.Remove(dest)
		return fmt.Errorf("the copy did not pass its check and was removed: %w", err)
	}
	return nil
}

func verifyCopy(ctx context.Context, path string) error {
	cp, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return err
	}
	defer cp.Close()
	var res string
	if err := cp.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&res); err != nil {
		return err
	}
	if res != "ok" {
		return fmt.Errorf("integrity check: %s", res)
	}
	var v int
	if err := cp.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	if v != schemaVersion {
		return fmt.Errorf("copy has schema version %d, want %d", v, schemaVersion)
	}
	return nil
}
