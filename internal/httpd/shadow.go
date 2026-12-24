package httpd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// shadowField is the form field the shadow widget adds beside Turnstile's.
const shadowField = "detomate-response"

const (
	shadowCheckTimeout   = 1500 * time.Millisecond
	shadowOutcomeTimeout = 5 * time.Second
)

// shadowRunRe is the shape of a run id; anything else is not carried around.
var shadowRunRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Shadow asks a second, Turnstile-compatible checker (detomate) about each
// sign-up and tells it which ones turned out to be people, so its verdicts can
// be compared with reality. It never changes what a visitor sees: every
// failure is logged and ignored.
type Shadow struct {
	// URL is the service's base address, without a trailing slash
	// (PARLEY_SHADOW_URL). SiteKey is the public key for the embed snippet and
	// Secret the private one (PARLEY_SHADOW_SITEKEY, PARLEY_SHADOW_SECRET).
	URL, SiteKey, Secret string
	Log                  *slog.Logger

	wg sync.WaitGroup
}

// Wait blocks until outcome reports in flight have finished.
func (s *Shadow) Wait() { s.wg.Wait() }

func (s *Shadow) warn(msg string, args ...any) {
	if s.Log != nil {
		s.Log.Warn(msg, args...)
	}
}

// check submits the visitor's token, which may be empty, and returns the run id
// to report the outcome against, or "" when there is none.
func (s *Shadow) check(ctx context.Context, response string) string {
	ctx, cancel := context.WithTimeout(ctx, shadowCheckTimeout)
	defer cancel()
	var out struct {
		Success  bool     `json:"success"`
		Codes    []string `json:"error-codes"`
		Detomate struct {
			Run string `json:"run"`
		} `json:"detomate"`
	}
	err := s.post(ctx, "/turnstile/v0/siteverify", url.Values{"secret": {s.Secret}, "response": {response}}, &out)
	if err != nil {
		s.warn("sign-up: shadow check failed", "err", err)
		return ""
	}
	if !out.Success {
		s.warn("sign-up: shadow check refused the request", "codes", out.Codes)
	}
	if !shadowRunRe.MatchString(out.Detomate.Run) {
		return ""
	}
	return out.Detomate.Run
}

// confirmed reports, in the background, that the sign-up behind run was a real
// person's.
func (s *Shadow) confirmed(run string) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), shadowOutcomeTimeout)
		defer cancel()
		var out struct {
			Success bool     `json:"success"`
			Codes   []string `json:"error-codes"`
		}
		err := s.post(ctx, "/turnstile/v0/outcome", url.Values{"secret": {s.Secret}, "run": {run}, "outcome": {"real"}}, &out)
		if err != nil {
			s.warn("sign-up: shadow outcome failed", "err", err)
		} else if !out.Success {
			s.warn("sign-up: shadow outcome was not accepted", "codes", out.Codes)
		}
	}()
}

func (s *Shadow) post(ctx context.Context, path string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.URL+path, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errors.New("shadow: the service answered " + res.Status)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(out); err != nil {
		return errors.New("shadow: unreadable answer")
	}
	return nil
}
