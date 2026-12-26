package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/grantstephens/parley/listcore"
)

// ---- membership administration ----

func isDigest(m string) bool {
	return m == string(listcore.ModeDaily) || m == string(listcore.ModeWeekly)
}

func (s *Store) SetMode(ctx context.Context, listID, memberID int64, mode listcore.DeliveryMode) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var cur string
		if err := tx.QueryRowContext(ctx, `SELECT mode FROM subscriptions WHERE list_id=? AND member_id=?`, listID, memberID).Scan(&cur); err != nil {
			return notFound(err)
		}
		// Joining the digest from another mode starts after the latest post, so
		// nobody is sent a backlog they already read. Moving between daily and
		// weekly keeps the cursor, so nothing is lost or repeated.
		if isDigest(string(mode)) && !isDigest(cur) {
			_, err := tx.ExecContext(ctx, `UPDATE subscriptions SET mode=?,
				digest_cursor=(SELECT COALESCE(MAX(seq),0) FROM messages WHERE list_id=?)
				WHERE list_id=? AND member_id=?`, string(mode), listID, listID, memberID)
			return err
		}
		if isDigest(cur) && mode == listcore.ModeAll {
			// Posts that were waiting for the next digest go out now, or they
			// would be in neither: not sent live, and past the digest cursor.
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO outbox (id, message_id, member_id, state)
				SELECT m.id || '-' || ?, m.id, ?, 'pending' FROM messages m
				WHERE m.list_id=? AND m.disposition='accepted' AND COALESCE(m.sender_member_id,0) != ?
				AND m.seq > (SELECT digest_cursor FROM subscriptions WHERE list_id=? AND member_id=?)`,
				memberID, memberID, listID, memberID, listID, memberID); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE subscriptions SET mode=? WHERE list_id=? AND member_id=?`, string(mode), listID, memberID)
		return err
	})
}

func (s *Store) SetRole(ctx context.Context, listID, memberID int64, role listcore.Role) error {
	res, err := s.db.ExecContext(ctx, `UPDATE subscriptions SET role=? WHERE list_id=? AND member_id=?`, string(role), listID, memberID)
	return s.changed(ctx, res, err, listID, memberID)
}

func (s *Store) SetCanPost(ctx context.Context, listID, memberID int64, canPost *bool) error {
	var v any
	if canPost != nil {
		v = b2i(*canPost)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE subscriptions SET can_post=? WHERE list_id=? AND member_id=?`, v, listID, memberID)
	return s.changed(ctx, res, err, listID, memberID)
}

func (s *Store) MemberByEmail(ctx context.Context, email string) (listcore.Member, error) {
	var m listcore.Member
	var show int
	err := s.db.QueryRowContext(ctx, `SELECT id, email, display_name, show_address FROM members
		WHERE lower(email)=lower(?) OR id IN (SELECT member_id FROM alt_addresses WHERE email=?)`, email, email).
		Scan(&m.ID, &m.Email, &m.DisplayName, &show)
	m.ShowAddress = show != 0
	return m, notFound(err)
}

func (s *Store) Memberships(ctx context.Context, memberID int64) ([]listcore.Membership, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT list_id FROM subscriptions s JOIN lists l ON l.id=s.list_id
		WHERE s.member_id=? ORDER BY lower(l.name)`, memberID)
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
	var out []listcore.Membership
	for _, id := range ids {
		l, err := s.ListByID(ctx, id)
		if err != nil {
			return nil, err
		}
		sub, err := s.SubscriberByMemberID(ctx, id, memberID)
		if err != nil {
			return nil, err
		}
		out = append(out, listcore.Membership{List: l, Sub: sub})
	}
	return out, nil
}

func (s *Store) ImportMember(ctx context.Context, p listcore.ImportParams) (listcore.ImportOutcome, listcore.Subscriber, error) {
	var outcome listcore.ImportOutcome
	var memberID int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var one int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM suppressions WHERE email=?`, p.Email).Scan(&one); err == nil {
			outcome = listcore.ImportSkipped
			return nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		err := tx.QueryRowContext(ctx, `SELECT id FROM members WHERE lower(email)=lower(?)
			OR id IN (SELECT member_id FROM alt_addresses WHERE email=?)`, p.Email, p.Email).Scan(&memberID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			name := strings.TrimSpace(p.Name)
			res, err := tx.ExecContext(ctx, `INSERT INTO members (email, display_name, show_address) VALUES (?,?,0)`, p.Email, name)
			if err != nil {
				return err
			}
			memberID, _ = res.LastInsertId()
		case err != nil:
			return err
		}
		var status string
		err = tx.QueryRowContext(ctx, `SELECT status FROM subscriptions WHERE list_id=? AND member_id=?`, p.ListID, memberID).Scan(&status)
		exists := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		st, active := listcore.StatusActive, 1
		var conf any = p.ConfirmedAt.Unix()
		if p.Reconfirm {
			st, active, conf = listcore.StatusPendingConfirmation, 0, nil
		}
		if p.ConfirmedAt.IsZero() && !p.Reconfirm {
			conf = nil
		}
		role, mode := p.Role, p.Mode
		if role == "" {
			role = listcore.RoleMember
		}
		if exists {
			// A person who left is only ever brought back by their own sign-up, never by a file.
			outcome = listcore.ImportSkipped
			return nil
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO subscriptions
			(list_id, member_id, role, mode, active, status, requested_at, confirmed_at, method, source_origin, notice_version,
			 consent_unverified, digest_cursor)
			VALUES (?,?,?,?,?,?,?,?,'import',?,?,1,(SELECT COALESCE(MAX(seq),0) FROM messages WHERE list_id=?))`,
			p.ListID, memberID, role, mode, active, st, p.RequestedAt.Unix(), conf, p.Origin, p.NoticeVersion, p.ListID)
		outcome = listcore.ImportAdded
		return err
	})
	if err != nil {
		return "", listcore.Subscriber{}, err
	}
	if outcome == listcore.ImportSkipped || memberID == 0 {
		return outcome, listcore.Subscriber{}, nil
	}
	sub, err := s.SubscriberByMemberID(ctx, p.ListID, memberID)
	return outcome, sub, err
}

func (s *Store) ConfirmImported(ctx context.Context, listID, memberID int64, noticeVersion int) error {
	res, err := s.db.ExecContext(ctx, `UPDATE subscriptions SET status='active', active=1, confirmed_at=?, notice_version=?,
		consent_unverified=0, digest_cursor=(SELECT COALESCE(MAX(seq),0) FROM messages WHERE list_id=?)
		WHERE list_id=? AND member_id=? AND status='pending_confirmation'`,
		s.now().Unix(), noticeVersion, listID, listID, memberID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return listcore.ErrNotFound
	}
	return nil
}

// ---- sessions and single-use tokens ----

func (s *Store) CreateSession(ctx context.Context, x listcore.Session) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions (id_hash, member_id, csrf, created_at, expires_at) VALUES (?,?,?,?,?)`,
		x.IDHash, x.MemberID, x.CSRF, x.CreatedAt.Unix(), x.ExpiresAt.Unix())
	return err
}

func (s *Store) SessionByHash(ctx context.Context, hash string) (listcore.Session, listcore.Member, error) {
	var x listcore.Session
	var m listcore.Member
	var created, expires int64
	var show int
	err := s.db.QueryRowContext(ctx, `SELECT x.id_hash, x.member_id, x.csrf, x.created_at, x.expires_at,
		m.id, m.email, m.display_name, m.show_address
		FROM sessions x JOIN members m ON m.id=x.member_id WHERE x.id_hash=? AND x.expires_at > ?`, hash, s.now().Unix()).
		Scan(&x.IDHash, &x.MemberID, &x.CSRF, &created, &expires, &m.ID, &m.Email, &m.DisplayName, &show)
	x.CreatedAt, x.ExpiresAt = time.Unix(created, 0).UTC(), time.Unix(expires, 0).UTC()
	m.ShowAddress = show != 0
	return x, m, notFound(err)
}

func (s *Store) DeleteSession(ctx context.Context, hash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id_hash=?`, hash)
	return err
}

func (s *Store) UseToken(ctx context.Context, id string, expires time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO used_tokens (id, expires_at) VALUES (?,?)`, id, expires.Unix())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *Store) PurgeExpired(ctx context.Context) error {
	now := s.now().Unix()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, now); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM used_tokens WHERE expires_at <= ?`, now)
	return err
}

// ---- moderation ----

const messageLight = `SELECT id, list_id, COALESCE(parent_id,0), COALESCE(sender_member_id,0), original_message_id,
	our_message_id, from_email, from_name, subject, '', '', '[]', disposition, hold_reason, aligned, received_at, seq FROM messages`

// messageArchive is messageLight with the opening of the text, for the archive
// list's previews.
const messageArchive = `SELECT id, list_id, COALESCE(parent_id,0), COALESCE(sender_member_id,0), original_message_id,
	our_message_id, from_email, from_name, subject, substr(body_text, 1, 1200), '', '[]', disposition, hold_reason, aligned, received_at, seq FROM messages`

func (s *Store) lightMessages(ctx context.Context, q string, args ...any) ([]listcore.StoredMessage, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []listcore.StoredMessage
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// loadAttachmentMeta fills names and sizes without reading the blobs.
func (s *Store) loadAttachmentMeta(ctx context.Context, m *listcore.StoredMessage) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id, inline, filename, content_type, content_id, length(data) FROM attachments WHERE message_id=? ORDER BY id`, m.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var a listcore.Attachment
		var inline int
		if err := rows.Scan(&a.ID, &inline, &a.Filename, &a.ContentType, &a.ContentID, &a.Size); err != nil {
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

func (s *Store) withMeta(ctx context.Context, ms []listcore.StoredMessage) ([]listcore.StoredMessage, error) {
	for i := range ms {
		if err := s.loadAttachmentMeta(ctx, &ms[i]); err != nil {
			return nil, err
		}
	}
	return ms, nil
}

func (s *Store) HeldMessages(ctx context.Context, listID int64) ([]listcore.StoredMessage, error) {
	rows, err := s.db.QueryContext(ctx, messageSelect+` WHERE list_id=? AND disposition='held' ORDER BY received_at DESC, id DESC`, listID)
	if err != nil {
		return nil, err
	}
	var out []listcore.StoredMessage
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, m)
	}
	rows.Close()
	return s.withMeta(ctx, out)
}

func (s *Store) ReleaseHeld(ctx context.Context, messageID int64, recipients []int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE messages SET disposition='accepted', hold_reason='', seq=(SELECT COALESCE(MAX(seq),0)+1 FROM messages) WHERE id=? AND disposition='held'`, messageID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return listcore.ErrNotFound
		}
		for _, r := range recipients {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO outbox (id, message_id, member_id, state) VALUES (?,?,?,'pending')`,
				strconv.FormatInt(messageID, 10)+"-"+strconv.FormatInt(r, 10), messageID, r); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) deleteMessages(ctx context.Context, tx *sql.Tx, where string, args ...any) (int, error) {
	// Children thread to the nearest accepted ancestor, so a held post never has any.
	for _, q := range []string{
		`DELETE FROM attachments WHERE message_id IN (SELECT id FROM messages WHERE ` + where + `)`,
		`DELETE FROM outbox WHERE message_id IN (SELECT id FROM messages WHERE ` + where + `)`,
	} {
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return 0, err
		}
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM messages WHERE `+where, args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *Store) DeleteHeld(ctx context.Context, messageID int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		n, err := s.deleteMessages(ctx, tx, `id=? AND disposition='held'`, messageID)
		if err != nil {
			return err
		}
		if n == 0 {
			return listcore.ErrNotFound
		}
		return nil
	})
}

func (s *Store) PurgeHeld(ctx context.Context, listID int64, before time.Time) (int, error) {
	var n int
	err := s.tx(ctx, func(tx *sql.Tx) (err error) {
		n, err = s.deleteMessages(ctx, tx, `list_id=? AND disposition='held' AND received_at < ?`, listID, before.Unix())
		return err
	})
	return n, err
}

func (s *Store) DenySender(ctx context.Context, listID int64, email string) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO denied_senders (list_id, email, at) VALUES (?,?,?)`,
		listID, strings.TrimSpace(email), s.now().Unix())
	return err
}

// DeniedSenders are the list's blocked addresses, latest first.
func (s *Store) DeniedSenders(ctx context.Context, listID int64) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT email FROM denied_senders WHERE list_id=? ORDER BY at DESC, email`, listID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			return nil, err
		}
		out = append(out, email)
	}
	return out, rows.Err()
}

func (s *Store) AllowSender(ctx context.Context, listID int64, email string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM denied_senders WHERE list_id=? AND email=?`, listID, email)
	return err
}

func (s *Store) IsDenied(ctx context.Context, listID int64, email string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM denied_senders WHERE list_id=? AND email=?`, listID, email).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *Store) CountHeldSince(ctx context.Context, listID int64, since time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM messages WHERE list_id=? AND disposition='held' AND received_at > ?`,
		listID, since.Unix()).Scan(&n)
	return n, err
}

func (s *Store) SetModNotice(ctx context.Context, listID int64, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE lists SET last_mod_notice=? WHERE id=?`, at.Unix(), listID)
	return err
}

// ---- digests ----

func (s *Store) MessagesAfter(ctx context.Context, listID, afterID int64, upTo time.Time) ([]listcore.StoredMessage, error) {
	rows, err := s.db.QueryContext(ctx, messageSelect+` WHERE list_id=? AND disposition='accepted' AND seq > ?
		ORDER BY seq`, listID, afterID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []listcore.StoredMessage
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		// Stop, don't skip: a held post approved late has a higher seq than a
		// newer one, and returning it would move the cursor past that one.
		if m.ReceivedAt.After(upTo) {
			break
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return s.withMeta(ctx, out)
}

func (s *Store) AdvanceDigest(ctx context.Context, listID, memberID, cursor int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE subscriptions SET digest_cursor=MAX(digest_cursor, ?) WHERE list_id=? AND member_id=?`,
		cursor, listID, memberID)
	return err
}

// ---- archive ----

func (s *Store) ArchiveIndex(ctx context.Context, listID, before int64, limit int) ([]listcore.StoredMessage, error) {
	if before <= 0 {
		before = math.MaxInt64
	}
	return s.lightMessages(ctx, messageArchive+` WHERE list_id=? AND id < ? AND disposition='accepted' ORDER BY id DESC LIMIT ?`, listID, before, limit)
}

// ftsQuery turns free text into an AND of quoted prefix terms, so no user
// input can reach FTS5's own query syntax.
func ftsQuery(q string) string {
	var terms []string
	for _, f := range strings.Fields(q) {
		f = strings.Map(func(r rune) rune {
			if r == '"' || r == '*' || r == '\x00' {
				return -1
			}
			return r
		}, f)
		if f == "" {
			continue
		}
		if r := []rune(f); len(r) > 50 {
			f = string(r[:50])
		}
		terms = append(terms, `"`+f+`"*`)
		if len(terms) == 8 {
			break
		}
	}
	return strings.Join(terms, " ")
}

func (s *Store) SearchArchive(ctx context.Context, listID int64, query string, limit int) ([]listcore.StoredMessage, error) {
	q := ftsQuery(query)
	if q == "" {
		return nil, nil
	}
	return s.lightMessages(ctx, `SELECT m.id, m.list_id, COALESCE(m.parent_id,0), COALESCE(m.sender_member_id,0), m.original_message_id,
		m.our_message_id, m.from_email, m.from_name, m.subject, substr(m.body_text, 1, 1200), '', '[]', m.disposition, m.hold_reason, m.aligned, m.received_at, m.seq
		FROM messages_fts f JOIN messages m ON m.id=f.rowid
		WHERE messages_fts MATCH ? AND m.list_id=? AND m.disposition='accepted' ORDER BY rank LIMIT ?`, q, listID, limit)
}

func (s *Store) Thread(ctx context.Context, listID, messageID int64) ([]listcore.StoredMessage, error) {
	root := messageID
	for i := 0; i < 500; i++ {
		var parent sql.NullInt64
		err := s.db.QueryRowContext(ctx, `SELECT parent_id FROM messages WHERE id=? AND list_id=? AND disposition='accepted'`, root, listID).Scan(&parent)
		if err != nil {
			return nil, notFound(err)
		}
		if !parent.Valid {
			break
		}
		root = parent.Int64
	}
	rows, err := s.db.QueryContext(ctx, messageSelect+` WHERE list_id=? AND disposition='accepted' AND id IN (
		WITH RECURSIVE t(id) AS (SELECT ? UNION SELECT m.id FROM messages m JOIN t ON m.parent_id=t.id WHERE m.disposition='accepted')
		SELECT id FROM t) ORDER BY received_at, id`, listID, root)
	if err != nil {
		return nil, err
	}
	var out []listcore.StoredMessage
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, m)
	}
	rows.Close()
	return s.withMeta(ctx, out)
}

func (s *Store) AttachmentData(ctx context.Context, listID, messageID, attachmentID int64) (listcore.Attachment, error) {
	var a listcore.Attachment
	err := s.db.QueryRowContext(ctx, `SELECT a.id, a.filename, a.content_type, a.content_id, a.data FROM attachments a
		JOIN messages m ON m.id=a.message_id
		WHERE a.id=? AND a.message_id=? AND m.list_id=? AND m.disposition='accepted' AND a.inline=0`, attachmentID, messageID, listID).
		Scan(&a.ID, &a.Filename, &a.ContentType, &a.ContentID, &a.Data)
	a.Size = int64(len(a.Data))
	return a, notFound(err)
}

// ---- erasure, data access, alternates ----

func (s *Store) EraseMember(ctx context.Context, memberID int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var email string
		if err := tx.QueryRowContext(ctx, `SELECT email FROM members WHERE id=?`, memberID).Scan(&email); err != nil {
			return notFound(err)
		}
		var alts []string
		rows, err := tx.QueryContext(ctx, `SELECT email FROM alt_addresses WHERE member_id=?`, memberID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var a string
			if err := rows.Scan(&a); err != nil {
				rows.Close()
				return err
			}
			alts = append(alts, a)
		}
		rows.Close()
		addrs := append([]string{email}, alts...)
		for _, a := range addrs {
			// Posts sent from any of their addresses, including before they
			// joined: the sender fields and any Message-ID embedding the address go.
			if _, err := tx.ExecContext(ctx, `UPDATE messages SET from_email='', from_name='Former member',
				original_message_id='erased-' || id, sender_member_id=NULL
				WHERE sender_member_id=? OR lower(from_email)=lower(?)`, memberID, a); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM denied_senders WHERE email=?`, a); err != nil {
				return err
			}
		}
		for _, q := range []string{
			`DELETE FROM outbox WHERE member_id=?`,
			`DELETE FROM alt_addresses WHERE member_id=?`,
			`DELETE FROM sessions WHERE member_id=?`,
			`DELETE FROM passkeys WHERE member_id=?`,
			`DELETE FROM totp WHERE member_id=?`,
			`DELETE FROM recovery_codes WHERE member_id=?`,
			`UPDATE subscriptions SET status='unsubscribed', active=0, source_origin='', consent_unverified=0,
				unsubscribed_at=COALESCE(unsubscribed_at, strftime('%s','now')), unsubscribe_reason='erased' WHERE member_id=?`,
		} {
			if _, err := tx.ExecContext(ctx, q, memberID); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE members SET email=?, display_name='Former member', show_address=0 WHERE id=?`,
			fmt.Sprintf("erased-%d@erased.invalid", memberID), memberID)
		return err
	})
}

func (s *Store) MemberData(ctx context.Context, memberID int64) (listcore.MemberData, error) {
	var d listcore.MemberData
	m, err := s.MemberByID(ctx, memberID)
	if err != nil {
		return d, err
	}
	d.Member = m
	if d.Alternates, err = s.Alts(ctx, memberID); err != nil {
		return d, err
	}
	if d.Memberships, err = s.Memberships(ctx, memberID); err != nil {
		return d, err
	}
	if d.Passkeys, err = s.Passkeys(ctx, memberID); err != nil {
		return d, err
	}
	rows, err := s.db.QueryContext(ctx, messageSelect+` WHERE sender_member_id=? ORDER BY id`, memberID)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		p, err := scanMessage(rows)
		if err != nil {
			return d, err
		}
		d.Posts = append(d.Posts, p)
	}
	return d, rows.Err()
}

func (s *Store) AddAlt(ctx context.Context, memberID int64, email string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var one int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM members WHERE lower(email)=lower(?) AND id != ?
			UNION SELECT 1 FROM alt_addresses WHERE email=? AND member_id != ?`, email, memberID, email, memberID).Scan(&one)
		if err == nil {
			return errors.New("sqlite: that address belongs to another member")
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO alt_addresses (email, member_id, confirmed_at) VALUES (?,?,?)`,
			email, memberID, s.now().Unix())
		return err
	})
}

func (s *Store) Alts(ctx context.Context, memberID int64) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT email FROM alt_addresses WHERE member_id=? ORDER BY email`, memberID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) RemoveAlt(ctx context.Context, memberID int64, email string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM alt_addresses WHERE member_id=? AND email=?`, memberID, email)
	return err
}

// ---- suppressions ----

func (s *Store) Suppressions(ctx context.Context) ([]listcore.Suppression, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT email, reason, at FROM suppressions ORDER BY at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []listcore.Suppression
	for rows.Next() {
		var x listcore.Suppression
		var at int64
		if err := rows.Scan(&x.Email, &x.Reason, &at); err != nil {
			return nil, err
		}
		x.At = time.Unix(at, 0).UTC()
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) Unsuppress(ctx context.Context, email string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM suppressions WHERE email=?`, email)
	return err
}
