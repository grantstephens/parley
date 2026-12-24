package httpd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// turnstileField is the form field the Turnstile widget adds to the form.
const turnstileField = "cf-turnstile-response"

const (
	turnstileVerifyURL = "https://challenges.cloudflare.com/turnstile/v0/siteverify"
	turnstileScriptURL = "https://challenges.cloudflare.com/turnstile/v0/api.js"
)

// Turnstile checks Cloudflare Turnstile tokens on the public sign-up form, so
// a script cannot fill it with other people's addresses. The check happens
// here, on the address the form posts to, because a bot can post straight to
// it and skip any defence on the page that embeds the form.
type Turnstile struct {
	// Secret is the widget's secret key (PARLEY_TURNSTILE_SECRET).
	Secret string
	// VerifyURL (PARLEY_TURNSTILE_VERIFY_URL) and Client default to Cloudflare's
	// endpoint and a client with a short timeout.
	VerifyURL string
	Client    *http.Client
}

// Verify reports whether token passed the challenge. ip is the visitor's
// address, which Cloudflare uses as an extra signal; it may be empty.
//
// Anything short of a clear "success" is a refusal: no token, a rejected
// token, an unreachable Cloudflare or an unreadable answer. The error says
// which of the last two it was, so it can be logged; a token that is simply
// wrong is not an error.
func (t *Turnstile) Verify(ctx context.Context, token, ip string) (bool, error) {
	token = strings.TrimSpace(token)
	if token == "" || len(token) > 2048 {
		return false, nil
	}
	form := url.Values{"secret": {t.Secret}, "response": {token}}
	if ip != "" {
		form.Set("remoteip", ip)
	}
	endpoint := t.VerifyURL
	if endpoint == "" {
		endpoint = turnstileVerifyURL
	}
	client := t.Client
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return false, errors.New("turnstile: siteverify answered " + res.Status)
	}
	var out struct {
		Success bool     `json:"success"`
		Codes   []string `json:"error-codes"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&out); err != nil {
		return false, errors.New("turnstile: unreadable siteverify answer")
	}
	// A misconfigured secret is the one refusal the operator must hear about.
	for _, c := range out.Codes {
		if c == "invalid-input-secret" || c == "missing-input-secret" {
			return false, errors.New("turnstile: Cloudflare rejected PARLEY_TURNSTILE_SECRET (" + c + ")")
		}
	}
	return out.Success, nil
}
