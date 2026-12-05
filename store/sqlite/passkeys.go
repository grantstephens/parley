package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/grantstephens/parley/listcore"
)

func (s *Store) AddPasskey(ctx context.Context, p listcore.Passkey) (listcore.Passkey, error) {
	if p.Kind == "" {
		p.Kind = listcore.KindPasskey
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO passkeys (member_id, credential_id, name, credential, created_at, kind)
		VALUES (?,?,?,?,?,?)`, p.MemberID, p.CredentialID, p.Name, p.Credential, p.CreatedAt.Unix(), p.Kind)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return p, listcore.ErrPasskeyExists
		}
		return p, err
	}
	p.ID, _ = res.LastInsertId()
	return p, nil
}

const passkeySelect = `SELECT id, member_id, credential_id, name, credential, created_at, last_used_at, kind FROM passkeys`

func scanPasskey(sc interface{ Scan(...any) error }) (listcore.Passkey, error) {
	var p listcore.Passkey
	var created, used int64
	if err := sc.Scan(&p.ID, &p.MemberID, &p.CredentialID, &p.Name, &p.Credential, &created, &used, &p.Kind); err != nil {
		return p, err
	}
	p.CreatedAt = time.Unix(created, 0).UTC()
	if used > 0 {
		p.LastUsedAt = time.Unix(used, 0).UTC()
	}
	return p, nil
}

// Passkeys are a member's passkeys, oldest first.
func (s *Store) Passkeys(ctx context.Context, memberID int64) ([]listcore.Passkey, error) {
	rows, err := s.db.QueryContext(ctx, passkeySelect+` WHERE member_id=? ORDER BY id`, memberID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []listcore.Passkey
	for rows.Next() {
		p, err := scanPasskey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) PasskeyByCredentialID(ctx context.Context, credentialID []byte) (listcore.Passkey, error) {
	p, err := scanPasskey(s.db.QueryRowContext(ctx, passkeySelect+` WHERE credential_id=?`, credentialID))
	if errors.Is(err, sql.ErrNoRows) {
		return p, listcore.ErrNotFound
	}
	return p, err
}

func (s *Store) UpdatePasskey(ctx context.Context, id int64, credential []byte, usedAt time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE passkeys SET credential=?, last_used_at=? WHERE id=?`, credential, usedAt.Unix(), id)
	return err
}

func (s *Store) DeletePasskey(ctx context.Context, memberID, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM passkeys WHERE id=? AND member_id=?`, id, memberID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return listcore.ErrNotFound
	}
	return nil
}
