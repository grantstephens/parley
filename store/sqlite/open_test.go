package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"os"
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
	if err == nil || !strings.Contains(err.Error(), "newer Parley") {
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
	if _, err := raw.Exec(`PRAGMA user_version = 1; DROP TABLE instance; ALTER TABLE outbox DROP COLUMN finished_at; DROP TABLE passkeys;`); err != nil {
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

// A database made before search stopped indexing the sender's header name is
// brought forward: nothing is lost, the old index is gone, and a copy of the
// database as it was is kept beside it.
func TestOpenMigratesV2SearchAndKeepsACopy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v2.db")
	e := newEnvAt(t, path)
	m := e.msg("<real@x>")
	m.Subject, m.FromName, m.Text = "Water butts", "Rowena Realname", "order by Friday"
	e.save(t, m)
	e.s.Close()

	// Turn it back into a v2 database: the old index with the name column.
	raw, _ := sql.Open("sqlite", "file:"+path)
	for _, stmt := range []string{
		`DROP TRIGGER messages_ai`, `DROP TRIGGER messages_ad`, `DROP TRIGGER messages_au`, `DROP TABLE messages_fts`,
		`CREATE VIRTUAL TABLE messages_fts USING fts5(subject, body, from_name, content='messages', content_rowid='id')`,
		`INSERT INTO messages_fts(rowid, subject, body, from_name) SELECT id, subject, body_text, from_name FROM messages`,
		`ALTER TABLE outbox DROP COLUMN finished_at`,
		`DROP TABLE passkeys`,
		`PRAGMA user_version = 2`,
	} {
		if _, err := raw.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	var n int
	raw.QueryRow(`SELECT count(*) FROM messages_fts WHERE messages_fts MATCH 'Rowena'`).Scan(&n)
	if n != 1 {
		t.Fatalf("setup: the old index should find the header name, found %d", n)
	}
	raw.Close()

	st, err := Open(path, nil)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	defer st.Close()
	byName, _ := st.SearchArchive(context.Background(), e.list.ID, "Rowena", 10)
	bySubject, _ := st.SearchArchive(context.Background(), e.list.ID, "butts", 10)
	byBody, _ := st.SearchArchive(context.Background(), e.list.ID, "Friday", 10)
	if len(byName) != 0 || len(bySubject) != 1 || len(byBody) != 1 {
		t.Fatalf("after the upgrade: header name finds %d (want 0), subject %d, body %d (want 1 each)", len(byName), len(bySubject), len(byBody))
	}
	// New posts are indexed, and the copy exists and is the old database.
	e2 := &env{s: st, ctx: e.ctx, list: e.list, now: e.now}
	m2 := e2.msg("<later@x>")
	m2.Subject, m2.Text = "Gate code", "unique-word-zebra"
	e2.save(t, m2)
	if got, _ := st.SearchArchive(context.Background(), e.list.ID, "zebra", 10); len(got) != 1 {
		t.Fatalf("a post made after the upgrade is not searchable: %d", len(got))
	}
	bak := path + ".before-upgrade-from-v2.bak"
	cp, err := sql.Open("sqlite", "file:"+bak+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer cp.Close()
	var v int
	if err := cp.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v != 2 {
		t.Fatalf("the kept copy is at version %d (%v), want the old 2", v, err)
	}
	if fi, err := os.Stat(bak); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the kept copy is missing or readable by others: %v %v", fi, err)
	}
}

func TestAFailedMigrationStepChangesNothing(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "x.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	boom := errors.New("boom")
	err = migrateTo(st.db, migration{version: schemaVersion + 1, name: "broken", up: func(tx *sql.Tx) error {
		if _, err := tx.Exec(`CREATE TABLE half_done (x)`); err != nil {
			return err
		}
		return boom
	}})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	var v, n int
	st.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	st.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name='half_done'`).Scan(&n)
	if v != schemaVersion || n != 0 {
		t.Fatalf("a failed step left version %d and %d stray tables", v, n)
	}
}

func TestMigrationsAreNumberedInOrderUpToTheSchemaVersion(t *testing.T) {
	prev := 1
	for _, m := range migrations {
		if m.version != prev+1 {
			t.Fatalf("migration %q is version %d after %d", m.name, m.version, prev)
		}
		prev = m.version
	}
	if prev != schemaVersion {
		t.Fatalf("migrations stop at %d but the schema is version %d: add the missing step", prev, schemaVersion)
	}
}

func TestBackupIsAConsistentCheckedCopyAndNeverOverwrites(t *testing.T) {
	e := newEnv(t)
	e.member(t, "kept@x.example")
	dest := filepath.Join(t.TempDir(), "sub", "copy.db")
	if err := e.s.Backup(e.ctx, dest); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(dest); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("copy: %v %v", fi, err)
	}
	// The copy opens as a full Parley database holding the same data.
	cp, err := Open(dest, nil)
	if err != nil {
		t.Fatalf("the copy does not open: %v", err)
	}
	defer cp.Close()
	if sub, err := cp.Subscriber(e.ctx, e.list.ID, "kept@x.example"); err != nil || !sub.Sub.Active {
		t.Fatalf("the copy lacks the member: %+v %v", sub, err)
	}
	// A second backup to the same name is refused, so a restore can never be
	// silently replaced by a newer copy.
	if err := e.s.Backup(e.ctx, dest); err == nil {
		t.Fatal("an existing backup was overwritten")
	}
}

func TestOpenAddsTheDeliveryTimeToAnOldOutbox(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v3.db")
	e := newEnvAt(t, path)
	r := e.member(t, "r@x.example")
	e.save(t, e.msg("<o@x>"), r.Member.ID)
	e.s.Close()
	raw, _ := sql.Open("sqlite", "file:"+path)
	if _, err := raw.Exec(`ALTER TABLE outbox DROP COLUMN finished_at; DROP TABLE passkeys; PRAGMA user_version = 3;`); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	st, err := Open(path, nil)
	if err != nil {
		t.Fatalf("upgrade from v3: %v", err)
	}
	defer st.Close()
	var n int
	if err := st.db.QueryRow(`SELECT count(*) FROM outbox WHERE finished_at = 0`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("the column is missing after the upgrade, or the queued copy was lost: %d %v", n, err)
	}
}

func TestOpenAddsPasskeysToAnOlderDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v4.db")
	e := newEnvAt(t, path)
	e.member(t, "keep@x.example")
	e.s.Close()
	raw, _ := sql.Open("sqlite", "file:"+path)
	if _, err := raw.Exec(`DROP TABLE passkeys; PRAGMA user_version = 4;`); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	st, err := Open(path, nil)
	if err != nil {
		t.Fatalf("upgrade from v4: %v", err)
	}
	defer st.Close()
	m, _ := st.MemberByEmail(context.Background(), "keep@x.example")
	if _, err := st.AddPasskey(context.Background(), listcore.Passkey{MemberID: m.ID, CredentialID: []byte("c"), Name: "n", Credential: []byte("{}"), CreatedAt: time.Now()}); err != nil {
		t.Fatalf("the passkeys table is missing after the upgrade: %v", err)
	}
}

func TestOpenAddsTwoStepToAnOlderDatabaseAndKeepsExistingPasskeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v5.db")
	e := newEnvAt(t, path)
	m := e.member(t, "p@x.example")
	if _, err := e.s.AddPasskey(context.Background(), listcore.Passkey{MemberID: m.Member.ID, CredentialID: []byte("c"), Name: "phone", Credential: []byte("{}"), CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	e.s.Close()
	raw, _ := sql.Open("sqlite", "file:"+path)
	if _, err := raw.Exec(`DROP TABLE totp; DROP TABLE recovery_codes; ALTER TABLE passkeys DROP COLUMN kind; PRAGMA user_version = 5;`); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	st, err := Open(path, nil)
	if err != nil {
		t.Fatalf("upgrade from v5: %v", err)
	}
	defer st.Close()
	ps, err := st.Passkeys(context.Background(), m.Member.ID)
	if err != nil || len(ps) != 1 || ps[0].Kind != listcore.KindPasskey {
		t.Fatalf("an existing passkey must stay a passkey: %+v %v", ps, err)
	}
	if err := st.SetTOTP(context.Background(), m.Member.ID, []byte("s")); err != nil {
		t.Fatalf("totp table missing: %v", err)
	}
	if err := st.ReplaceRecoveryCodes(context.Background(), m.Member.ID, []string{"h"}); err != nil {
		t.Fatalf("recovery_codes table missing: %v", err)
	}
}
