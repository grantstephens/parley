// Package resend implements listcore's Sender and inbound decoding on top of
// Resend's HTTP API and Svix-signed webhooks.
package resend

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultBaseURL   = "https://api.resend.com"
	defaultUserAgent = "parley/0" // Resend answers 403 to requests with no User-Agent
	maxResponse      = 64 << 20
)

type Config struct {
	APIKey, BaseURL, UserAgent string
	HTTPClient                 *http.Client
	// RatePerSecond paces sends; Resend allows 10 a second per team (default 8).
	RatePerSecond float64
	// Retries is how many times a 429 is retried inside one send (default 3).
	Retries int
	// MaxAttachmentBytes caps one downloaded inbound attachment (default 25 MB).
	MaxAttachmentBytes int64
	// MaxTotalAttachmentBytes caps all attachments of one inbound mail together
	// (default 40 MB).
	MaxTotalAttachmentBytes int64
	// AllowURL overrides which download URLs the inbound decoder may fetch.
	// Production leaves it nil (https on *.resend.app only); tests point it
	// at a local server.
	AllowURL func(*url.URL) bool
}

func (c Config) withDefaults() Config {
	if c.BaseURL == "" {
		c.BaseURL = defaultBaseURL
	}
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	if c.UserAgent == "" {
		c.UserAgent = defaultUserAgent
	}
	if c.HTTPClient == nil {
		c.HTTPClient = &http.Client{Timeout: 60 * time.Second}
	}
	if c.RatePerSecond <= 0 {
		c.RatePerSecond = 8
	}
	if c.Retries <= 0 {
		c.Retries = 3
	}
	if c.MaxAttachmentBytes <= 0 {
		c.MaxAttachmentBytes = 25 << 20
	}
	if c.MaxTotalAttachmentBytes <= 0 {
		c.MaxTotalAttachmentBytes = 40 << 20
	}
	return c
}

// APIError is a non-2xx answer from the API. Its text never contains the key.
type APIError struct {
	Status     int
	Name       string
	Message    string
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	return fmt.Sprintf("resend: %d %s: %s", e.Status, e.Name, e.Message)
}

type client struct{ c Config }

// do calls the API. body is JSON-encoded when non-nil; the JSON answer is
// decoded into out when non-nil. The API key is sent only to BaseURL.
func (cl *client) do(ctx context.Context, method, path string, hdr map[string]string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, cl.c.BaseURL+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+cl.c.APIKey)
	req.Header.Set("User-Agent", cl.c.UserAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := cl.c.HTTPClient.Do(req)
	if err != nil {
		return cl.redact(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if err != nil {
		return cl.redact(err)
	}
	if resp.StatusCode >= 300 {
		ae := &APIError{Status: resp.StatusCode}
		var e struct{ Name, Message string }
		if json.Unmarshal(raw, &e) == nil {
			ae.Name, ae.Message = e.Name, e.Message
		}
		if ae.Message == "" {
			ae.Message = http.StatusText(resp.StatusCode)
		}
		ae.Name, ae.Message = cl.scrub(ae.Name), cl.scrub(ae.Message)
		if s, err := strconv.ParseFloat(resp.Header.Get("Retry-After"), 64); err == nil && s >= 0 {
			ae.RetryAfter = time.Duration(s * float64(time.Second))
		}
		return ae
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("resend: undecodable response: %w", err)
		}
	}
	return nil
}

func (cl *client) scrub(s string) string {
	if cl.c.APIKey == "" {
		return s
	}
	return strings.ReplaceAll(s, cl.c.APIKey, "[redacted]")
}

func (cl *client) redact(err error) error { return fmt.Errorf("%s", cl.scrub(err.Error())) }
