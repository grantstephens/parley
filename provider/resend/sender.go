package resend

import (
	"context"
	"encoding/base64"
	"errors"
	"net/mail"
	"strings"
	"sync"
	"time"

	"github.com/grantstephens/parley/listcore"
)

// Sender sends one message per call with POST /emails and an Idempotency-Key
// equal to the outbox ID. It does not use /emails/batch: that endpoint's key
// covers the whole request, so a re-claimed outbox batched differently could
// send twice.
type Sender struct {
	cl   *client
	mu   sync.Mutex
	next time.Time
}

var _ listcore.Sender = (*Sender)(nil)

func NewSender(c Config) *Sender { return &Sender{cl: &client{c: c.withDefaults()}} }

func (s *Sender) Capabilities() listcore.Capabilities {
	return listcore.Capabilities{AuthVerdicts: true, BatchAttachments: true}
}

type attachment struct {
	Filename    string `json:"filename"`
	Content     string `json:"content"`
	ContentType string `json:"content_type,omitempty"`
	ContentID   string `json:"content_id,omitempty"`
}

type sendRequest struct {
	From        string            `json:"from"`
	To          []string          `json:"to"`
	ReplyTo     string            `json:"reply_to,omitempty"`
	Subject     string            `json:"subject"`
	Text        string            `json:"text,omitempty"`
	HTML        string            `json:"html,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Attachments []attachment      `json:"attachments,omitempty"`
}

func toRequest(m listcore.OutboundMessage) sendRequest {
	r := sendRequest{From: m.From.String(), To: []string{m.To.Address}, Subject: m.Subject, Text: m.Text, HTML: m.HTML,
		Headers: map[string]string{}}
	if m.ReplyTo != (mail.Address{}) {
		r.ReplyTo = m.ReplyTo.Address
	}
	for _, h := range m.Headers {
		// Resend replaces Message-ID whatever we send, so do not pretend.
		if !strings.EqualFold(h.Name, "Message-ID") {
			r.Headers[h.Name] = h.Value
		}
	}
	if m.InReplyTo != "" {
		r.Headers["In-Reply-To"] = m.InReplyTo
	}
	if len(m.References) > 0 {
		r.Headers["References"] = strings.Join(m.References, " ")
	}
	for _, a := range m.Attachments {
		r.Attachments = append(r.Attachments, attachment{Filename: a.Filename, Content: base64.StdEncoding.EncodeToString(a.Data), ContentType: a.ContentType})
	}
	for _, a := range m.Inline {
		r.Attachments = append(r.Attachments, attachment{Filename: a.Filename, Content: base64.StdEncoding.EncodeToString(a.Data), ContentType: a.ContentType, ContentID: a.ContentID})
	}
	return r
}

func (s *Sender) SendBatch(ctx context.Context, msgs []listcore.OutboundMessage) []listcore.SendResult {
	out := make([]listcore.SendResult, 0, len(msgs))
	var stopped error
	for _, m := range msgs {
		res := listcore.SendResult{ID: m.ID}
		if stopped != nil {
			res.Err = stopped
		} else if err := s.pace(ctx); err != nil {
			res.Err = err
		} else {
			res.ProviderID, res.Err = s.sendOne(ctx, m)
			var ae *APIError
			res.Permanent = res.Err != nil && errors.As(res.Err, &ae) && isPermanent(ae)
			if accountLevel(res.Err) {
				stopped = res.Err
			}
		}
		out = append(out, res)
	}
	return out
}

func (s *Sender) pace(ctx context.Context) error {
	s.mu.Lock()
	gap := time.Duration(float64(time.Second) / s.cl.c.RatePerSecond)
	now := time.Now()
	at := s.next
	if at.Before(now) {
		at = now
	}
	s.next = at.Add(gap)
	s.mu.Unlock()
	return sleep(ctx, time.Until(at))
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (s *Sender) sendOne(ctx context.Context, m listcore.OutboundMessage) (string, error) {
	var resp struct {
		ID string `json:"id"`
	}
	var err error
	for try := 0; ; try++ {
		err = s.cl.do(ctx, "POST", "/emails", map[string]string{"Idempotency-Key": m.ID}, toRequest(m), &resp)
		var ae *APIError
		if !errors.As(err, &ae) || ae.Status != 429 || isQuota(ae) || try >= s.cl.c.Retries {
			break
		}
		wait := ae.RetryAfter
		if wait == 0 {
			wait = time.Second
		}
		if serr := sleep(ctx, min(wait, 30*time.Second)); serr != nil {
			return "", serr
		}
	}
	if err != nil {
		return "", err
	}
	return resp.ID, nil
}

func isQuota(e *APIError) bool {
	return e.Name == "daily_quota_exceeded" || e.Name == "monthly_quota_exceeded"
}

// isPermanent: the provider rejected this message itself, so retrying cannot
// help. Only a malformed request (400, 422) or a changed body under a used
// idempotency key (409) qualifies. Everything else, 401 and 403 included
// (revoked key, lapsed domain verification), is a fault in our account or in
// Resend, not in the message, and a retry after it is fixed must still work.
func isPermanent(e *APIError) bool {
	switch e.Status {
	case 400, 422:
		return true
	case 409:
		return e.Name != "concurrent_idempotent_requests"
	}
	return false
}

// accountLevel errors affect every message equally, so the rest of the batch
// is not sent: there is no point hammering the API once per recipient.
func accountLevel(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && (ae.Status == 401 || ae.Status == 403)
}
