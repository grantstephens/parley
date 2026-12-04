// Package sqlite implements listcore.Store on SQLite (modernc.org/sqlite, no CGO).
package sqlite

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/grantstephens/parley/listcore"
)

//go:embed schema.sql
var schema string

const leaseDuration = 5 * time.Minute

// schemaVersion is stored in PRAGMA user_version. The schema uses CREATE TABLE
// IF NOT EXISTS, so an older database upgrades in place by applying the parts
// it lacks; a database from a newer build is refused rather than half-used.
const schemaVersion = 2

type Store struct {
	db  *sql.DB
	now func() time.Time
}

var _ listcore.Store = (*Store)(nil)

// Open opens (creating if needed) the database at path. Pragmas live in the
// DSN so they apply to every pooled connection.
func Open(path string, now func() time.Time) (*Store, error) {
	if now == nil {
		now = time.Now
	}
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=secure_delete(1)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	if err := prepare(db); err != nil {
		db.Close()
		return nil, err
	}
	// The database holds every member's address and every post: keep it (and the
	// -wal/-shm files SQLite derives from its mode) to the service account.
	_ = os.Chmod(path, 0o600)
	return &Store{db: db, now: now}, nil
}

// prepare applies the schema to an empty database and checks the version of
// an existing one.
func prepare(db *sql.DB) error {
	var version, tables int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='lists'`).Scan(&tables); err != nil {
		return err
	}
	if tables > 0 && (version < 1 || version > schemaVersion) {
		return fmt.Errorf("sqlite: database has schema version %d, this build needs %d: delete it or migrate it", version, schemaVersion)
	}
	if tables == 0 && version != 0 && version != schemaVersion {
		return fmt.Errorf("sqlite: empty database has unexpected version %d: delete it or migrate it", version)
	}
	if _, err := db.Exec(schema); err != nil {
		return fmt.Errorf("sqlite: apply schema: %w", err)
	}
	if _, err := db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, schemaVersion)); err != nil {
		return err
	}
	return nil
}

func (s *Store) Close() error { return s.db.Close() }

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return listcore.ErrNotFound
	}
	return err
}

func (s *Store) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// ---- seeding ----

func (s *Store) CreateList(ctx context.Context, l listcore.List) (listcore.List, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO lists
		(slug, name, address, post_policy, non_member_policy, join_policy, default_mode, remote_images,
		 archive_public, max_attachment_bytes, max_inline_bytes, max_posts_per_sender_per_hour,
		 max_posts_per_list_per_hour, subject_tag, privacy_notice, notice_version,
		 digest_hour, digest_weekday, timezone, held_days, moderate_first_n, allowed_modes, quote_trim_live)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		l.Slug, l.Name, l.Address, l.PostPolicy, l.NonMemberPolicy, l.JoinPolicy, l.DefaultMode, l.RemoteImages,
		b2i(l.ArchivePublic), l.MaxAttachmentBytes, l.MaxInlineBytes, l.MaxPostsPerSenderPerHour,
		l.MaxPostsPerListPerHour, l.SubjectTag, l.PrivacyNotice, l.NoticeVersion,
		l.DigestHour, l.DigestWeekday, l.Timezone, l.HeldDays, l.ModerateFirstN, modesCSV(l.AllowedModes), b2i(l.QuoteTrimLive))
	if err != nil {
		return l, err
	}
	l.ID, err = res.LastInsertId()
	return l, err
}

func (s *Store) AddMember(ctx context.Context, listID int64, m listcore.Member, role listcore.Role, mode listcore.DeliveryMode) (listcore.Subscriber, error) {
	var sub listcore.Subscriber
	err := s.tx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT id FROM members WHERE lower(email)=lower(?) OR id IN (SELECT member_id FROM alt_addresses WHERE email=?)`, m.Email, m.Email).Scan(&m.ID)
		if errors.Is(err, sql.ErrNoRows) {
			res, err := tx.ExecContext(ctx, `INSERT INTO members (email, display_name, show_address) VALUES (?,?,?)`,
				m.Email, m.DisplayName, b2i(m.ShowAddress))
			if err != nil {
				return err
			}
			m.ID, _ = res.LastInsertId()
		} else if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO subscriptions (list_id, member_id, role, mode, active, status, method, digest_cursor)
			VALUES (?,?,?,?,1,'active','admin_added',(SELECT COALESCE(MAX(seq),0) FROM messages WHERE list_id=?))`,
			listID, m.ID, role, mode, listID); err != nil {
			return err
		}
		sub = listcore.Subscriber{Member: m, Sub: listcore.Subscription{ListID: listID, MemberID: m.ID, Role: role, Mode: mode, Active: true,
			Status: listcore.StatusActive, Method: listcore.MethodAdminAdded}}
		return nil
	})
	return sub, err
}

// ---- lists and subscribers ----

const listSelect = `SELECT id, slug, name, address, post_policy, non_member_policy, join_policy,
	default_mode, remote_images, archive_public, max_attachment_bytes, max_inline_bytes,
	max_posts_per_sender_per_hour, max_posts_per_list_per_hour, subject_tag, privacy_notice, notice_version,
	digest_hour, digest_weekday, timezone, held_days, moderate_first_n, allowed_modes, quote_trim_live, last_mod_notice FROM lists`

func (s *Store) oneList(ctx context.Context, where string, arg any) (listcore.List, error) {
	var l listcore.List
	l, err := scanList(s.db.QueryRowContext(ctx, listSelect+where, arg))
	return l, notFound(err)
}

func scanList(r scanner) (listcore.List, error) {
	var l listcore.List
	var archive, trim int
	var modes string
	var notice int64
	err := r.Scan(&l.ID, &l.Slug, &l.Name, &l.Address, &l.PostPolicy,
		&l.NonMemberPolicy, &l.JoinPolicy, &l.DefaultMode, &l.RemoteImages, &archive, &l.MaxAttachmentBytes,
		&l.MaxInlineBytes, &l.MaxPostsPerSenderPerHour, &l.MaxPostsPerListPerHour, &l.SubjectTag, &l.PrivacyNotice, &l.NoticeVersion,
		&l.DigestHour, &l.DigestWeekday, &l.Timezone, &l.HeldDays, &l.ModerateFirstN, &modes, &trim, &notice)
	l.ArchivePublic = archive != 0
	l.QuoteTrimLive = trim != 0
	l.LastModNotice = unixOrZero(sql.NullInt64{Int64: notice, Valid: notice != 0})
	for _, m := range strings.Split(modes, ",") {
		if m = strings.TrimSpace(m); m != "" {
			l.AllowedModes = append(l.AllowedModes, listcore.DeliveryMode(m))
		}
	}
	return l, err
}

func modesCSV(ms []listcore.DeliveryMode) string {
	var parts []string
	for _, m := range ms {
		parts = append(parts, string(m))
	}
	return strings.Join(parts, ",")
}

func (s *Store) Lists(ctx context.Context) ([]listcore.List, error) {
	rows, err := s.db.QueryContext(ctx, listSelect+` ORDER BY lower(name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []listcore.List
	for rows.Next() {
		l, err := scanList(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Store) ListByAddress(ctx context.Context, address string) (listcore.List, error) {
	return s.oneList(ctx, ` WHERE lower(address)=lower(?)`, address)
}

func (s *Store) ListBySlug(ctx context.Context, slug string) (listcore.List, error) {
	return s.oneList(ctx, ` WHERE slug=?`, slug)
}

func (s *Store) ListByID(ctx context.Context, id int64) (listcore.List, error) {
	return s.oneList(ctx, ` WHERE id=?`, id)
}

const subscriberSelect = `SELECT m.id, m.email, m.display_name, m.show_address,
	s.list_id, s.role, s.can_post, s.mode, s.active, (x.email IS NOT NULL),
	s.status, s.requested_at, s.confirmed_at, s.unsubscribed_at, s.approved_at, s.method,
	s.source_origin, s.notice_version, s.unsubscribe_reason, s.digest_cursor, s.consent_unverified
	FROM subscriptions s JOIN members m ON m.id = s.member_id
	LEFT JOIN suppressions x ON x.email = m.email`

func unixOrZero(n sql.NullInt64) time.Time {
	if !n.Valid {
		return time.Time{}
	}
	return time.Unix(n.Int64, 0).UTC()
}

type scanner interface{ Scan(...any) error }

func scanSubscriber(r scanner) (listcore.Subscriber, error) {
	var sub listcore.Subscriber
	var show, active, suppressed, unverified int
	var canPost, req, conf, unsub, appr sql.NullInt64
	err := r.Scan(&sub.Member.ID, &sub.Member.Email, &sub.Member.DisplayName, &show,
		&sub.Sub.ListID, &sub.Sub.Role, &canPost, &sub.Sub.Mode, &active, &suppressed,
		&sub.Sub.Status, &req, &conf, &unsub, &appr, &sub.Sub.Method,
		&sub.Sub.SourceOrigin, &sub.Sub.NoticeVersion, &sub.Sub.UnsubscribeReason, &sub.Sub.DigestCursor, &unverified)
	if err != nil {
		return sub, err
	}
	sub.Sub.RequestedAt, sub.Sub.ConfirmedAt = unixOrZero(req), unixOrZero(conf)
	sub.Sub.UnsubscribedAt, sub.Sub.ApprovedAt = unixOrZero(unsub), unixOrZero(appr)
	sub.Member.ShowAddress = show != 0
	sub.Sub.MemberID = sub.Member.ID
	sub.Sub.Active = active != 0
	sub.Sub.Suppressed = suppressed != 0
	sub.Sub.ConsentUnverified = unverified != 0
	if canPost.Valid {
		v := canPost.Int64 != 0
		sub.Sub.CanPost = &v
	}
	return sub, nil
}

func (s *Store) Subscriber(ctx context.Context, listID int64, email string) (listcore.Subscriber, error) {
	sub, err := scanSubscriber(s.db.QueryRowContext(ctx, subscriberSelect+` WHERE s.list_id=? AND (lower(m.email)=lower(?) OR m.id IN (SELECT member_id FROM alt_addresses WHERE email=?))`, listID, email, email))
	return sub, notFound(err)
}

func (s *Store) SubscriberByMemberID(ctx context.Context, listID, memberID int64) (listcore.Subscriber, error) {
	sub, err := scanSubscriber(s.db.QueryRowContext(ctx, subscriberSelect+` WHERE s.list_id=? AND s.member_id=?`, listID, memberID))
	return sub, notFound(err)
}

func (s *Store) MemberByID(ctx context.Context, id int64) (listcore.Member, error) {
	var m listcore.Member
	var show int
	err := s.db.QueryRowContext(ctx, `SELECT id, email, display_name, show_address FROM members WHERE id=?`, id).
		Scan(&m.ID, &m.Email, &m.DisplayName, &show)
	m.ShowAddress = show != 0
	return m, notFound(err)
}

func (s *Store) ActiveSubscribers(ctx context.Context, listID int64) ([]listcore.Subscriber, error) {
	rows, err := s.db.QueryContext(ctx, subscriberSelect+` WHERE s.list_id=? AND s.active=1 AND x.email IS NULL ORDER BY m.id`, listID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []listcore.Subscriber
	for rows.Next() {
		sub, err := scanSubscriber(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

// ---- messages ----

func (s *Store) SaveMessage(ctx context.Context, m listcore.StoredMessage, recipients []int64) (int64, bool, error) {
	var id int64
	var created bool
	hdrs, err := json.Marshal(m.Headers)
	if err != nil {
		return 0, false, err
	}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO messages
			(list_id, parent_id, sender_member_id, original_message_id, our_message_id, from_email, from_name,
			 subject, body_text, body_html, headers, disposition, hold_reason, aligned, received_at, seq)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?, CASE WHEN ?='accepted' THEN (SELECT COALESCE(MAX(seq),0)+1 FROM messages) ELSE 0 END)`,
			m.ListID, nullID(m.ParentID), nullID(m.SenderMemberID), m.OriginalMessageID, m.OurMessageID,
			m.FromEmail, m.FromName, m.Subject, m.Text, m.HTML, string(hdrs), m.Disposition, m.HoldReason, b2i(m.Aligned),
			m.ReceivedAt.Unix(), string(m.Disposition))
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		disp := m.Disposition
		if n == 1 {
			created = true
			id, _ = res.LastInsertId()
			for _, set := range []struct {
				inline bool
				list   []listcore.Attachment
			}{{false, m.Attachments}, {true, m.Inline}} {
				for _, a := range set.list {
					if _, err := tx.ExecContext(ctx, `INSERT INTO attachments (message_id, inline, filename, content_type, content_id, data)
						VALUES (?,?,?,?,?,?)`, id, b2i(set.inline), a.Filename, a.ContentType, a.ContentID, a.Data); err != nil {
						return err
					}
				}
			}
		} else if err := tx.QueryRowContext(ctx, `SELECT id, disposition FROM messages WHERE list_id=? AND original_message_id=?`,
			m.ListID, m.OriginalMessageID).Scan(&id, &disp); err != nil {
			return err
		}
		if disp != listcore.Accepted {
			return nil
		}
		for _, r := range recipients {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO outbox (id, message_id, member_id, state) VALUES (?,?,?,'pending')`,
				strconv.FormatInt(id, 10)+"-"+strconv.FormatInt(r, 10), id, r); err != nil {
				return err
			}
		}
		return nil
	})
	return id, created, err
}

const messageSelect = `SELECT id, list_id, COALESCE(parent_id,0), COALESCE(sender_member_id,0), original_message_id,
	our_message_id, from_email, from_name, subject, body_text, body_html, headers, disposition, hold_reason, aligned, received_at, seq
	FROM messages`

func scanMessage(r scanner) (listcore.StoredMessage, error) {
	var m listcore.StoredMessage
	var aligned int
	var ts int64
	var hdrs string
	err := r.Scan(&m.ID, &m.ListID, &m.ParentID, &m.SenderMemberID, &m.OriginalMessageID, &m.OurMessageID,
		&m.FromEmail, &m.FromName, &m.Subject, &m.Text, &m.HTML, &hdrs, &m.Disposition, &m.HoldReason, &aligned, &ts, &m.Seq)
	if err == nil && hdrs != "" {
		err = json.Unmarshal([]byte(hdrs), &m.Headers)
	}
	m.Aligned = aligned != 0
	m.ReceivedAt = time.Unix(ts, 0).UTC()
	return m, err
}

func (s *Store) loadAttachments(ctx context.Context, m *listcore.StoredMessage) error {
	rows, err := s.db.QueryContext(ctx, `SELECT inline, filename, content_type, content_id, data FROM attachments WHERE message_id=? ORDER BY id`, m.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var a listcore.Attachment
		var inline int
		if err := rows.Scan(&inline, &a.Filename, &a.ContentType, &a.ContentID, &a.Data); err != nil {
			return err
		}
		if inline != 0 {
			m.Inline = append(m.Inline, a)
		} else {
			m.Attachments = append(m.Attachments, a)
		}
	}
	return rows.Err()
}

func (s *Store) one(ctx context.Context, where string, args ...any) (listcore.StoredMessage, error) {
	m, err := scanMessage(s.db.QueryRowContext(ctx, messageSelect+where, args...))
	if err != nil {
		return m, notFound(err)
	}
	return m, s.loadAttachments(ctx, &m)
}

// The outbox lookups added for provider Message-IDs. They are constants so a
// test can ask SQLite for their query plans and fail on a full table scan.
const (
	sqlOutboxByProviderMessageID = `SELECT message_id FROM outbox WHERE provider_message_id=? AND provider_message_id != ''`
	sqlRecordProviderMessageID   = `UPDATE outbox SET provider_message_id=? WHERE provider_id=? AND provider_id != ''`
	sqlMailboxProviderIDs        = `SELECT message_id, provider_message_id FROM outbox
		WHERE member_id=? AND provider_message_id != '' AND message_id IN (?)`
)

func (s *Store) FindByMessageID(ctx context.Context, listID int64, id string) (listcore.StoredMessage, error) {
	return s.one(ctx, ` WHERE list_id=? AND (original_message_id=? OR our_message_id=? OR
		id IN (`+sqlOutboxByProviderMessageID+`)) ORDER BY id LIMIT 1`, listID, id, id, id)
}

func (s *Store) MessageByID(ctx context.Context, id int64) (listcore.StoredMessage, error) {
	return s.one(ctx, ` WHERE id=?`, id)
}

func (s *Store) Ancestors(ctx context.Context, messageID int64) ([]listcore.StoredMessage, error) {
	rows, err := s.db.QueryContext(ctx, `WITH RECURSIVE chain(id, parent_id, depth) AS (
		SELECT id, parent_id, 0 FROM messages WHERE id=?
		UNION ALL
		SELECT m.id, m.parent_id, c.depth+1 FROM messages m JOIN chain c ON m.id = c.parent_id WHERE c.depth < 1000
	) SELECT id FROM chain WHERE id != ? ORDER BY depth DESC`, messageID, messageID)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	// Ancestors are for threading only: no attachment blobs are loaded.
	var out []listcore.StoredMessage
	for _, id := range ids {
		m, err := scanMessage(s.db.QueryRowContext(ctx, messageSelect+` WHERE id=?`, id))
		if err != nil {
			return nil, notFound(err)
		}
		out = append(out, m)
	}
	return out, nil
}

func (s *Store) CountAccepted(ctx context.Context, listID, senderMemberID int64, since time.Time) (int, error) {
	q := `SELECT COUNT(*) FROM messages WHERE list_id=? AND disposition='accepted' AND received_at>=?`
	args := []any{listID, since.Unix()}
	if senderMemberID != 0 {
		q += ` AND sender_member_id=?`
		args = append(args, senderMemberID)
	}
	var n int
	err := s.db.QueryRowContext(ctx, q, args...).Scan(&n)
	return n, err
}

func (s *Store) CountAcceptedFrom(ctx context.Context, listID int64, email string, since time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE list_id=? AND disposition='accepted'
		AND lower(from_email)=lower(?) AND received_at>=?`, listID, email, since.Unix()).Scan(&n)
	return n, err
}

// ---- outbox ----

func (s *Store) ClaimOutbox(ctx context.Context, limit int) ([]listcore.OutboxItem, error) {
	var items []listcore.OutboxItem
	now := s.now().Unix()
	err := s.tx(ctx, func(tx *sql.Tx) error {
		// A stale lease on an item that has used all its attempts is terminal.
		if _, err := tx.ExecContext(ctx, `UPDATE outbox SET state='failed', last_error='lease expired after max attempts'
			WHERE state='sending' AND lease_until<=? AND attempts>=?`, now, listcore.MaxOutboxAttempts); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT id, message_id, member_id, attempts FROM outbox
			WHERE ((state='pending' AND lease_until<=?) OR (state='sending' AND lease_until<=?)) AND attempts<?
			ORDER BY message_id, member_id LIMIT ?`, now, now, listcore.MaxOutboxAttempts, limit)
		if err != nil {
			return err
		}
		for rows.Next() {
			var it listcore.OutboxItem
			if err := rows.Scan(&it.ID, &it.MessageID, &it.MemberID, &it.Attempts); err != nil {
				rows.Close()
				return err
			}
			items = append(items, it)
		}
		rows.Close()
		for i := range items {
			items[i].Attempts++
			if _, err := tx.ExecContext(ctx, `UPDATE outbox SET state='sending', lease_until=?, attempts=? WHERE id=?`,
				now+int64(leaseDuration/time.Second), items[i].Attempts, items[i].ID); err != nil {
				return err
			}
		}
		return nil
	})
	return items, err
}

func (s *Store) CompleteOutbox(ctx context.Context, it listcore.OutboxItem, providerID string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE outbox SET state='sent', provider_id=?, last_error=''
		WHERE id=? AND state='sending' AND attempts=?`, providerID, it.ID, it.Attempts)
	return lostLease(res, err)
}

// retryDelays are the waits after attempts 1..6: 30s, 2m, 10m, 1h, 4h, 8h.
// They total 13h12m, so a mail that finally succeeds is still inside Resend's
// 24-hour idempotency window and cannot be sent twice.
var retryDelays = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, time.Hour, 4 * time.Hour, 8 * time.Hour}

func backoff(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	if attempts > len(retryDelays) {
		attempts = len(retryDelays)
	}
	return retryDelays[attempts-1]
}

func (s *Store) FailOutbox(ctx context.Context, it listcore.OutboxItem, reason string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE outbox SET last_error=?, lease_until=?,
		state = CASE WHEN attempts >= ? THEN 'failed' ELSE 'pending' END
		WHERE id=? AND state='sending' AND attempts=?`,
		strings.TrimSpace(reason), s.now().Add(backoff(it.Attempts)).Unix(), listcore.MaxOutboxAttempts, it.ID, it.Attempts)
	return lostLease(res, err)
}

func lostLease(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return listcore.ErrLostLease
	}
	return nil
}

func (s *Store) AbandonOutbox(ctx context.Context, it listcore.OutboxItem, reason string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE outbox SET state='failed', last_error=?
		WHERE id=? AND state='sending' AND attempts=?`, strings.TrimSpace(reason), it.ID, it.Attempts)
	return lostLease(res, err)
}

func (s *Store) RecordProviderMessageID(ctx context.Context, providerID, messageID string) error {
	res, err := s.db.ExecContext(ctx, sqlRecordProviderMessageID,
		listcore.NormaliseMessageID(messageID), providerID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return listcore.ErrNotFound
	}
	return nil
}

func (s *Store) MailboxMessageIDs(ctx context.Context, memberID int64, messageIDs []int64) (map[int64]string, error) {
	out := map[int64]string{}
	if len(messageIDs) == 0 {
		return out, nil
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(messageIDs)), ",")
	args := func(extra int64) []any {
		a := []any{extra}
		for _, id := range messageIDs {
			a = append(a, id)
		}
		return a
	}
	collect := func(q string) error {
		rows, err := s.db.QueryContext(ctx, q, args(memberID)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var mid string
			if err := rows.Scan(&id, &mid); err != nil {
				return err
			}
			if _, ok := out[id]; !ok {
				out[id] = mid
			}
		}
		return rows.Err()
	}
	if err := collect(`SELECT id, original_message_id FROM messages WHERE sender_member_id=? AND id IN (` + marks + `)`); err != nil {
		return nil, err
	}
	if err := collect(strings.Replace(sqlMailboxProviderIDs, "IN (?)", "IN ("+marks+")", 1)); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) SuppressMember(ctx context.Context, email, reason string) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO suppressions (email, reason, at) VALUES (?, ?, ?)`,
		strings.TrimSpace(email), reason, s.now().Unix())
	return err
}

// ---- joining, leaving and administration ----

func (s *Store) ConfirmJoin(ctx context.Context, c listcore.ConfirmParams) (listcore.JoinOutcome, listcore.Subscriber, error) {
	if c.Policy != listcore.JoinOpen && c.Policy != listcore.JoinApproval {
		return listcore.JoinRefused, listcore.Subscriber{}, nil
	}
	now := s.now().Unix()
	var out listcore.JoinOutcome
	var memberID int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var one int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM suppressions WHERE email=?`, c.Email).Scan(&one)
		if err == nil {
			out = listcore.JoinRefused
			return nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		var name string
		err = tx.QueryRowContext(ctx, `SELECT id, display_name FROM members WHERE lower(email)=lower(?) OR id IN (SELECT member_id FROM alt_addresses WHERE email=?)`, c.Email, c.Email).Scan(&memberID, &name)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			name = strings.TrimSpace(c.Name)
			res, err := tx.ExecContext(ctx, `INSERT INTO members (email, display_name, show_address) VALUES (?,?,0)`, c.Email, name)
			if err != nil {
				return err
			}
			memberID, _ = res.LastInsertId()
		case err != nil:
			return err
		case name == "" && strings.TrimSpace(c.Name) != "":
			if _, err := tx.ExecContext(ctx, `UPDATE members SET display_name=? WHERE id=?`, strings.TrimSpace(c.Name), memberID); err != nil {
				return err
			}
		}

		var status string
		var unsubAt sql.NullInt64
		err = tx.QueryRowContext(ctx, `SELECT status, unsubscribed_at FROM subscriptions WHERE list_id=? AND member_id=?`,
			c.ListID, memberID).Scan(&status, &unsubAt)
		exists := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if exists {
			switch listcore.SubStatus(status) {
			case listcore.StatusActive:
				out = listcore.JoinAlreadyActive
				return nil
			case listcore.StatusPendingApproval:
				out = listcore.JoinPendingApproval
				return nil
			}
			if unsubAt.Valid && unsubAt.Int64 > c.RequestedAt.Unix() {
				out = listcore.JoinRefused
				return nil
			}
		}

		newStatus, active := listcore.StatusActive, 1
		out = listcore.JoinActivated
		if c.Policy == listcore.JoinApproval {
			newStatus, active, out = listcore.StatusPendingApproval, 0, listcore.JoinPendingApproval
		}
		if exists {
			// Rejoining is a fresh membership: an owner or moderator who was
			// removed (or left) must not get the role back through the public form.
			_, err = tx.ExecContext(ctx, `UPDATE subscriptions SET status=?, active=?, requested_at=?, confirmed_at=?,
				unsubscribed_at=NULL, approved_at=NULL, method='web_form', source_origin=?, notice_version=?, unsubscribe_reason='',
				role='member', can_post=NULL
				WHERE list_id=? AND member_id=?`,
				newStatus, active, c.RequestedAt.Unix(), now, c.Origin, c.NoticeVersion, c.ListID, memberID)
			return err
		}
		var mode string
		if err := tx.QueryRowContext(ctx, `SELECT default_mode FROM lists WHERE id=?`, c.ListID).Scan(&mode); err != nil {
			return notFound(err)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO subscriptions
			(list_id, member_id, role, mode, active, status, requested_at, confirmed_at, method, source_origin, notice_version, digest_cursor)
			VALUES (?,?,?,?,?,?,?,?,'web_form',?,?,(SELECT COALESCE(MAX(seq),0) FROM messages WHERE list_id=?))`,
			c.ListID, memberID, listcore.RoleMember, mode, active, newStatus, c.RequestedAt.Unix(), now, c.Origin, c.NoticeVersion, c.ListID)
		return err
	})
	if err != nil {
		return 0, listcore.Subscriber{}, err
	}
	if out == listcore.JoinRefused || memberID == 0 {
		return out, listcore.Subscriber{}, nil
	}
	sub, err := s.SubscriberByMemberID(ctx, c.ListID, memberID)
	return out, sub, err
}

// changed turns an UPDATE's result into ErrNotFound when no membership exists
// and nil when it exists but needed no change.
func (s *Store) changed(ctx context.Context, res sql.Result, err error, listID, memberID int64) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	var one int
	return notFound(s.db.QueryRowContext(ctx, `SELECT 1 FROM subscriptions WHERE list_id=? AND member_id=?`, listID, memberID).Scan(&one))
}

func (s *Store) Unsubscribe(ctx context.Context, listID, memberID int64, reason listcore.UnsubReason) error {
	res, err := s.db.ExecContext(ctx, `UPDATE subscriptions SET status='unsubscribed', active=0, unsubscribed_at=?, unsubscribe_reason=?
		WHERE list_id=? AND member_id=? AND status != 'unsubscribed'`, s.now().Unix(), string(reason), listID, memberID)
	return s.changed(ctx, res, err, listID, memberID)
}

func (s *Store) ApproveMember(ctx context.Context, listID, memberID int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE subscriptions SET status='active', active=1, approved_at=?
		WHERE list_id=? AND member_id=? AND status='pending_approval'`, s.now().Unix(), listID, memberID)
	return s.changed(ctx, res, err, listID, memberID)
}

func (s *Store) RemoveMember(ctx context.Context, listID, memberID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM subscriptions WHERE list_id=? AND member_id=?`, listID, memberID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return listcore.ErrNotFound
	}
	return nil
}

func (s *Store) Members(ctx context.Context, listID int64) ([]listcore.Subscriber, error) {
	rows, err := s.db.QueryContext(ctx, subscriberSelect+` WHERE s.list_id=?
		ORDER BY (s.status IN ('pending_approval','pending_confirmation')) DESC, lower(m.email)`, listID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []listcore.Subscriber
	for rows.Next() {
		sub, err := scanSubscriber(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

func (s *Store) SetProfile(ctx context.Context, memberID int64, name string, showAddress bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE members SET display_name=?, show_address=? WHERE id=?`, name, b2i(showAddress), memberID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return listcore.ErrNotFound
	}
	return nil
}

func (s *Store) IsSuppressed(ctx context.Context, email string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM suppressions WHERE email=?`, email).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *Store) UpdateList(ctx context.Context, l listcore.List) error {
	res, err := s.db.ExecContext(ctx, `UPDATE lists SET name=?, address=?, post_policy=?, non_member_policy=?, join_policy=?, default_mode=?,
		remote_images=?, archive_public=?, subject_tag=?, privacy_notice=?, notice_version=?,
		digest_hour=?, digest_weekday=?, timezone=?, held_days=?, moderate_first_n=?, allowed_modes=?, quote_trim_live=?,
		max_attachment_bytes=?, max_posts_per_sender_per_hour=?, max_posts_per_list_per_hour=? WHERE id=?`,
		l.Name, l.Address, l.PostPolicy, l.NonMemberPolicy, l.JoinPolicy, l.DefaultMode, l.RemoteImages, b2i(l.ArchivePublic),
		l.SubjectTag, l.PrivacyNotice, l.NoticeVersion,
		l.DigestHour, l.DigestWeekday, l.Timezone, l.HeldDays, l.ModerateFirstN, modesCSV(l.AllowedModes), b2i(l.QuoteTrimLive),
		l.MaxAttachmentBytes, l.MaxPostsPerSenderPerHour, l.MaxPostsPerListPerHour, l.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return listcore.ErrNotFound
	}
	return nil
}
