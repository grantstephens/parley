package sqlite

import (
	"context"
	"time"

	"github.com/grantstephens/parley/listcore"
)

// DeliveryReport summarises the outbox for one list (see listcore.DeliveryReport).
func (s *Store) DeliveryReport(ctx context.Context, listID int64, since time.Time) (listcore.DeliveryReport, error) {
	var r listcore.DeliveryReport
	var oldest, last int64
	if err := s.db.QueryRowContext(ctx, `SELECT count(*), COALESCE(sum(o.attempts > 0), 0), COALESCE(min(m.received_at), 0)
		FROM outbox o JOIN messages m ON m.id = o.message_id
		WHERE m.list_id = ? AND o.state IN ('pending', 'sending')`, listID).Scan(&r.Waiting, &r.Retrying, &oldest); err != nil {
		return r, err
	}
	if oldest > 0 {
		r.OldestWaiting = time.Unix(oldest, 0)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(max(o.finished_at), 0)
		FROM outbox o JOIN messages m ON m.id = o.message_id
		WHERE m.list_id = ? AND o.state = 'sent'`, listID).Scan(&last); err != nil {
		return r, err
	}
	if last > 0 {
		r.LastSent = time.Unix(last, 0)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT o.message_id, m.subject, count(*), max(o.attempts), max(o.last_error), max(o.finished_at)
		FROM outbox o JOIN messages m ON m.id = o.message_id
		WHERE m.list_id = ? AND o.state = 'failed' AND o.finished_at >= ?
		GROUP BY o.message_id ORDER BY max(o.finished_at) DESC, o.message_id DESC LIMIT 10`, listID, since.Unix())
	if err != nil {
		return r, err
	}
	defer rows.Close()
	for rows.Next() {
		var f listcore.DeliveryFailure
		var at int64
		if err := rows.Scan(&f.MessageID, &f.Subject, &f.Copies, &f.Attempts, &f.LastError, &at); err != nil {
			return r, err
		}
		f.At = time.Unix(at, 0)
		r.Failures = append(r.Failures, f)
	}
	if err := rows.Err(); err != nil {
		return r, err
	}
	r.FailedRecent, err = s.CountFailedSince(ctx, listID, since)
	return r, err
}

// CountFailedSince counts copies that failed for good after since.
func (s *Store) CountFailedSince(ctx context.Context, listID int64, since time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM outbox o JOIN messages m ON m.id = o.message_id
		WHERE m.list_id = ? AND o.state = 'failed' AND o.finished_at > ? AND o.finished_at > 0`, listID, since.Unix()).Scan(&n)
	return n, err
}

// RetryFailed puts one post's failed copies back in the queue, fresh, and
// returns how many. It acts only on a post of this list.
func (s *Store) RetryFailed(ctx context.Context, listID, messageID int64) (int, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE outbox SET state = 'pending', attempts = 0, lease_until = 0, last_error = '', finished_at = 0
		WHERE state = 'failed' AND message_id IN (SELECT id FROM messages WHERE id = ? AND list_id = ?)`, messageID, listID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// CountAwaitingApproval counts people waiting for approval to join the list
// (total), and how many of them asked after since (fresh).
func (s *Store) CountAwaitingApproval(ctx context.Context, listID int64, since time.Time) (total, fresh int, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT count(*), COALESCE(sum(COALESCE(requested_at, 0) > ?), 0) FROM subscriptions
		WHERE list_id = ? AND status = 'pending_approval'`, since.Unix(), listID).Scan(&total, &fresh)
	return
}
