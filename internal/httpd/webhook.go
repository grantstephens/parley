// Package httpd holds the HTTP surface: the Resend webhook and the public
// joining pages.
package httpd

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/grantstephens/parley/listcore"
	"github.com/grantstephens/parley/provider/resend"
)

const maxBody = 1 << 20

// sentGrace is how long an email.sent event for an unknown provider id is
// answered with 500 so Resend retries: it can beat CompleteOutbox.
const sentGrace = 2 * time.Minute

// Webhook serves POST /webhooks/resend. Status codes drive Resend's retries:
// 5xx means "try again", everything else means "do not".
type Webhook struct {
	V   *resend.Verifier
	D   *resend.Decoder
	P   *listcore.Pipeline
	Log *slog.Logger
	Now func() time.Time
}

func NewWebhookHandler(v *resend.Verifier, d *resend.Decoder, p *listcore.Pipeline, log *slog.Logger) http.Handler {
	return &Webhook{V: v, D: d, P: p, Log: log, Now: time.Now}
}

func (h *Webhook) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "too large", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "bad request", http.StatusBadRequest)
		}
		return
	}
	// Nothing is fetched or parsed beyond the envelope until this passes.
	ev, err := h.V.Verify(r.Header, body)
	switch {
	case errors.Is(err, resend.ErrBadSignature), errors.Is(err, resend.ErrStaleTimestamp):
		http.Error(w, "unauthorised", http.StatusUnauthorized)
		return
	case err != nil:
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	if ev.Type == "email.received" {
		h.received(w, r, ev)
		return
	}
	de, ok, err := resend.ParseDelivery(ev)
	if err != nil {
		h.Log.Warn("malformed delivery event", "type", ev.Type, "svix_id", ev.SvixID)
		w.WriteHeader(http.StatusOK) // retrying cannot fix a malformed event
		return
	}
	if !ok {
		w.WriteHeader(http.StatusOK)
		return
	}
	switch err := h.P.HandleDelivery(r.Context(), de); {
	case err == nil:
	case errors.Is(err, listcore.ErrNotFound):
		if h.Now().Sub(ev.Created) < sentGrace {
			http.Error(w, "not yet recorded", http.StatusInternalServerError)
			return
		}
		h.Log.Info("event for mail not sent through the outbox", "type", ev.Type, "provider_id", de.ProviderID)
	default:
		h.Log.Error("delivery event failed", "type", ev.Type, "svix_id", ev.SvixID, "err", err)
		http.Error(w, "error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// processTimeout bounds fetching and ingesting one inbound mail.
const processTimeout = 5 * time.Minute

func (h *Webhook) received(w http.ResponseWriter, r *http.Request, ev resend.Event) {
	// Svix hangs up on a slow endpoint, which cancels the request context. The
	// work is idempotent and the retry would be just as slow, so finish it on a
	// context that outlives the connection.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), processTimeout)
	defer cancel()
	msgs, err := h.D.FromEvent(ctx, ev)
	switch {
	case errors.Is(err, resend.ErrTooLarge):
		h.Log.Warn("inbound attachment over the download cap; message not ingested", "svix_id", ev.SvixID)
		w.WriteHeader(http.StatusOK)
		return
	case err != nil:
		h.Log.Error("fetching inbound mail failed", "svix_id", ev.SvixID, "err", err)
		http.Error(w, "error", http.StatusInternalServerError)
		return
	}
	for _, m := range msgs {
		res, err := h.P.Ingest(ctx, m)
		if err != nil {
			h.Log.Error("ingest failed", "svix_id", ev.SvixID, "err", err)
			http.Error(w, "error", http.StatusInternalServerError)
			return
		}
		h.Log.Info("inbound", "disposition", res.Disposition, "reason", res.Reason, "queued", res.Queued)
	}
	w.WriteHeader(http.StatusOK)
}
