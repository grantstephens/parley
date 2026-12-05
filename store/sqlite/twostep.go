package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/grantstephens/parley/listcore"
)

// SetTOTP starts (or restarts) setting up an authenticator app: the secret is
// saved unconfirmed and replaces any earlier unconfirmed one. A confirmed app
// is never replaced here: remove it first.
func (s *Store) SetTOTP(ctx context.Context, memberID int64, secret []byte) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO totp (member_id, secret, confirmed_at, last_step) VALUES (?,?,0,0)
		ON CONFLICT(member_id) DO UPDATE SET secret=excluded.secret, last_step=0 WHERE totp.confirmed_at=0`, memberID, secret)
	return err
}

func (s *Store) TOTP(ctx context.Context, memberID int64) (listcore.TOTPRecord, error) {
	var r listcore.TOTPRecord
	var confirmed int64
	err := s.db.QueryRowContext(ctx, `SELECT member_id, secret, confirmed_at, last_step FROM totp WHERE member_id=?`, memberID).
		Scan(&r.MemberID, &r.Secret, &confirmed, &r.LastStep)
	if errors.Is(err, sql.ErrNoRows) {
		return r, listcore.ErrNotFound
	}
	r.Confirmed = confirmed > 0
	return r, err
}

// ConfirmTOTP switches the app on once the person has proved it works. step
// is the code's time step, so that very code cannot be used again.
func (s *Store) ConfirmTOTP(ctx context.Context, memberID, step int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE totp SET confirmed_at=?, last_step=? WHERE member_id=? AND confirmed_at=0`,
		s.now().Unix(), step, memberID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return listcore.ErrNotFound
	}
	return nil
}

// UseTOTPStep records that a code for this time step was accepted, and says
// whether it was new: a step is good once, so a code seen over someone's
// shoulder cannot be replayed within its window.
func (s *Store) UseTOTPStep(ctx context.Context, memberID, step int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE totp SET last_step=? WHERE member_id=? AND confirmed_at>0 AND last_step<?`, step, memberID, step)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Store) DeleteTOTP(ctx context.Context, memberID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM totp WHERE member_id=?`, memberID)
	return err
}

// ReplaceRecoveryCodes swaps the member's whole set for these hashes.
func (s *Store) ReplaceRecoveryCodes(ctx context.Context, memberID int64, hashes []string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE member_id=?`, memberID); err != nil {
			return err
		}
		for _, h := range hashes {
			if _, err := tx.ExecContext(ctx, `INSERT INTO recovery_codes (member_id, code_hash) VALUES (?,?)`, memberID, h); err != nil {
				return err
			}
		}
		return nil
	})
}

// UseRecoveryCode spends the code with this hash, once.
func (s *Store) UseRecoveryCode(ctx context.Context, memberID int64, hash string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE recovery_codes SET used_at=? WHERE member_id=? AND code_hash=? AND used_at=0`,
		s.now().Unix(), memberID, hash)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Store) RecoveryCodesLeft(ctx context.Context, memberID int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM recovery_codes WHERE member_id=? AND used_at=0`, memberID).Scan(&n)
	return n, err
}

// TwoStepMembers are the members of the list who have a second step switched
// on: a confirmed authenticator app or at least one security key.
func (s *Store) TwoStepMembers(ctx context.Context, listID int64) (map[int64]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT s.member_id FROM subscriptions s WHERE s.list_id=? AND (
		EXISTS (SELECT 1 FROM totp t WHERE t.member_id=s.member_id AND t.confirmed_at>0) OR
		EXISTS (SELECT 1 FROM passkeys p WHERE p.member_id=s.member_id AND p.kind='security_key'))`, listID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// ResetTwoStep removes every second step a member has: the app, the security
// keys and the recovery codes. Passkeys are left alone.
func (s *Store) ResetTwoStep(ctx context.Context, memberID int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			`DELETE FROM totp WHERE member_id=?`,
			`DELETE FROM recovery_codes WHERE member_id=?`,
			`DELETE FROM passkeys WHERE member_id=? AND kind='security_key'`,
		} {
			if _, err := tx.ExecContext(ctx, q, memberID); err != nil {
				return err
			}
		}
		return nil
	})
}
