package sqlite

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/grantstephens/parley/listcore"
)

// Instance settings live in a single key/value table: one deployment, one of
// each. The theme colour is the first; a custom stylesheet can join later
// without another migration.

// themeKeys are the theme's rows. The brand colour keeps the key it had when it
// was the only theme setting, so installations that chose one keep it.
var themeKeys = [6]string{"accent", "theme_neutrals", "theme_radius", "theme_font", "theme_header", "theme_scheme"}

// Theme returns the saved theme; fields never saved read as empty, which means
// their defaults.
func (s *Store) Theme(ctx context.Context) (listcore.Theme, error) {
	var t listcore.Theme
	rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM instance WHERE key = 'accent' OR key LIKE 'theme_%'`)
	if err != nil {
		return t, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return t, err
		}
		switch k {
		case themeKeys[0]:
			t.Accent = v
		case themeKeys[1]:
			t.Neutrals = v
		case themeKeys[2]:
			t.Radius = v
		case themeKeys[3]:
			t.Font = v
		case themeKeys[4]:
			t.Header = v
		case themeKeys[5]:
			t.Scheme = v
		}
	}
	return t, rows.Err()
}

// SetTheme saves the theme. An empty field is saved as empty (the default).
func (s *Store) SetTheme(ctx context.Context, t listcore.Theme) error {
	vals := [6]string{t.Accent, t.Neutrals, t.Radius, t.Font, t.Header, t.Scheme}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, k := range themeKeys {
		if _, err := tx.ExecContext(ctx, `INSERT INTO instance (key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, k, vals[i]); err != nil {
			return err
		}
	}
	return tx.Commit()
}

var homeKeys = [4]string{"home_title", "home_description", "home_heading", "home_intro"}

// Home returns the editable homepage text; unset fields read as empty, which
// the renderer replaces with the built-in wording.
func (s *Store) Home(ctx context.Context) (listcore.Home, error) {
	var h listcore.Home
	rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM instance WHERE key LIKE 'home_%'`)
	if err != nil {
		return h, err
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return h, err
		}
		m[k] = v
	}
	if err := rows.Err(); err != nil {
		return h, err
	}
	h.Title, h.Description, h.Heading, h.Intro = m[homeKeys[0]], m[homeKeys[1]], m[homeKeys[2]], m[homeKeys[3]]
	return h, nil
}

// SetHome saves the homepage text; empty fields clear back to the defaults.
func (s *Store) SetHome(ctx context.Context, h listcore.Home) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	values := [4]string{h.Title, h.Description, h.Heading, h.Intro}
	for i, k := range homeKeys {
		if _, err := tx.ExecContext(ctx, `INSERT INTO instance (key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, k, values[i]); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// assetKeys are the instance rows holding the uploaded brand images.
var assetKeys = map[string]string{"logo": "logo_asset", "favicon": "favicon_asset"}

func (s *Store) brandAsset(ctx context.Context, key string) (listcore.BrandAsset, error) {
	var v string
	if err := s.db.QueryRowContext(ctx, `SELECT value FROM instance WHERE key = ?`, key).Scan(&v); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return listcore.BrandAsset{}, nil
		}
		return listcore.BrandAsset{}, err
	}
	t, data, ok := strings.Cut(v, "\n")
	if !ok {
		return listcore.BrandAsset{}, nil
	}
	b, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return listcore.BrandAsset{}, fmt.Errorf("sqlite: stored %s is not base64: %w", key, err)
	}
	return listcore.BrandAsset{Type: t, Data: b}, nil
}

func (s *Store) setBrandAsset(ctx context.Context, key string, a listcore.BrandAsset) error {
	v := ""
	if a.Type != "" && len(a.Data) > 0 {
		v = a.Type + "\n" + base64.StdEncoding.EncodeToString(a.Data)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO instance (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, v)
	return err
}

// Logo returns the uploaded logo, unset (zero) when none was uploaded.
func (s *Store) Logo(ctx context.Context) (listcore.BrandAsset, error) {
	return s.brandAsset(ctx, assetKeys["logo"])
}

// HasLogo reports whether a logo is uploaded without loading the image.
func (s *Store) HasLogo(ctx context.Context) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT length(value) FROM instance WHERE key = ?`, assetKeys["logo"]).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return n > 0, err
}

// SetLogo saves the uploaded logo; empty Data clears it.
func (s *Store) SetLogo(ctx context.Context, a listcore.BrandAsset) error {
	return s.setBrandAsset(ctx, assetKeys["logo"], a)
}

// Favicon returns the uploaded favicon, unset when the built-in monogram is
// in use.
func (s *Store) Favicon(ctx context.Context) (listcore.BrandAsset, error) {
	return s.brandAsset(ctx, assetKeys["favicon"])
}

// SetFavicon saves the uploaded favicon; empty Data clears it.
func (s *Store) SetFavicon(ctx context.Context, a listcore.BrandAsset) error {
	return s.setBrandAsset(ctx, assetKeys["favicon"], a)
}

// Tracking returns the optional web analytics; zero ScriptURL means none.
func (s *Store) Tracking(ctx context.Context) (listcore.Tracking, error) {
	var t listcore.Tracking
	err := s.db.QueryRowContext(ctx, `SELECT value FROM instance WHERE key = 'tracking'`).Scan(&t.ScriptURL)
	if errors.Is(err, sql.ErrNoRows) {
		return t, nil
	}
	if err != nil {
		return t, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT value FROM instance WHERE key = 'tracking_id'`).Scan(&t.WebsiteID)
	if errors.Is(err, sql.ErrNoRows) {
		return t, nil
	}
	return t, err
}

// SetTracking saves the web analytics; an empty ScriptURL turns it off.
func (s *Store) SetTracking(ctx context.Context, t listcore.Tracking) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO instance (key, value) VALUES ('tracking', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, t.ScriptURL); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO instance (key, value) VALUES ('tracking_id', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, t.WebsiteID); err != nil {
		return err
	}
	return tx.Commit()
}

const webhookKey = "last_webhook_at"

// RecordWebhook saves when the provider last called the webhook validly.
func (s *Store) RecordWebhook(ctx context.Context, at time.Time) error {
	return s.SetInstanceTime(ctx, webhookKey, at)
}

// LastWebhook returns when the provider last called the webhook validly, or
// the zero time if it never has.
func (s *Store) LastWebhook(ctx context.Context) (time.Time, error) {
	return s.InstanceTime(ctx, webhookKey)
}

// SetInstanceTime saves a named moment in the instance settings.
func (s *Store) SetInstanceTime(ctx context.Context, key string, t time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO instance (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, strconv.FormatInt(t.Unix(), 10))
	return err
}

// InstanceTime reads a named moment, or the zero time if it was never set.
func (s *Store) InstanceTime(ctx context.Context, key string) (time.Time, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM instance WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return time.Time{}, nil
	}
	return time.Unix(n, 0), nil
}
