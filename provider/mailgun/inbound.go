// Package mailgun decodes Mailgun inbound webhooks into listcore messages.
package mailgun

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/grantstephens/parley/listcore"
)

var (
	ErrBadSignature   = errors.New("mailgun: bad webhook signature")
	ErrStaleTimestamp = errors.New("mailgun: stale webhook timestamp")
)

const (
	maxBody     = 26 << 20
	maxMemory   = 8 << 20
	defaultSkew = time.Hour // to be set once Mailgun's retry timing is observed in M1b
	synthDomain = "mailgun.invalid"
)

type Config struct {
	SigningKey  string
	AuthServers []string
	MaxSkew     time.Duration
	Now         func() time.Time
}

type Decoder struct{ c Config }

var _ listcore.InboundDecoder = (*Decoder)(nil)

func NewDecoder(c Config) *Decoder {
	if c.MaxSkew == 0 {
		c.MaxSkew = defaultSkew
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return &Decoder{c: c}
}

func (d *Decoder) verify(r *http.Request) error {
	ts, token, sig := r.PostFormValue("timestamp"), r.PostFormValue("token"), r.PostFormValue("signature")
	if ts == "" || token == "" || sig == "" {
		return ErrBadSignature
	}
	mac := hmac.New(sha256.New, []byte(d.c.SigningKey))
	mac.Write([]byte(ts + token))
	want := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(want), []byte(strings.ToLower(sig))) {
		return ErrBadSignature
	}
	secs, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return ErrBadSignature
	}
	skew := d.c.Now().Sub(time.Unix(secs, 0))
	if skew < 0 {
		skew = -skew
	}
	if skew > d.c.MaxSkew {
		return ErrStaleTimestamp
	}
	return nil
}

func firstHeader(h []listcore.Header, name string) (string, bool) {
	for _, x := range h {
		if strings.EqualFold(x.Name, name) {
			return x.Value, true
		}
	}
	return "", false
}

// DecodeInbound verifies the signature and freshness, then maps the post to
// an InboundMessage. Replay is neutralised by Message-ID idempotency in the
// pipeline, so there is no token cache.
func (d *Decoder) DecodeInbound(r *http.Request) (listcore.InboundMessage, error) {
	var m listcore.InboundMessage
	r.Body = http.MaxBytesReader(nil, r.Body, maxBody)
	if err := r.ParseMultipartForm(maxMemory); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		return m, fmt.Errorf("mailgun: read body: %w", err)
	}
	if err := d.verify(r); err != nil {
		return m, err
	}

	if raw := r.PostFormValue("message-headers"); raw != "" {
		var pairs [][]string
		if err := json.Unmarshal([]byte(raw), &pairs); err != nil {
			return m, fmt.Errorf("mailgun: message-headers: %w", err)
		}
		for _, p := range pairs {
			if len(p) == 2 {
				m.Headers = append(m.Headers, listcore.Header{Name: p[0], Value: p[1]})
			}
		}
	}

	m.Recipient = r.PostFormValue("recipient")
	m.EnvelopeFrom = r.PostFormValue("sender")
	if m.EnvelopeFrom == "" {
		m.EnvelopeFrom, _ = firstHeader(m.Headers, "X-Envelope-From")
	}
	m.Subject, _ = firstHeader(m.Headers, "Subject")
	if m.Subject == "" {
		m.Subject = r.PostFormValue("subject")
	}
	m.ContentType, _ = firstHeader(m.Headers, "Content-Type")

	// From comes from the headers, never from the form's convenience field.
	var froms []string
	for _, h := range m.Headers {
		if strings.EqualFold(h.Name, "From") {
			froms = append(froms, h.Value)
		}
	}
	m.AmbiguousFrom = len(froms) != 1
	for _, f := range froms {
		list, err := mail.ParseAddressList(f)
		if err != nil || len(list) != 1 {
			m.AmbiguousFrom = true
		}
		if err == nil && len(list) > 0 && m.From.Address == "" {
			m.From = *list[0]
		}
	}

	m.MessageID = listcore.NormaliseMessageID(headerOr(m.Headers, "Message-Id", r.PostFormValue("Message-Id")))
	if v, ok := firstHeader(m.Headers, "In-Reply-To"); ok {
		if ids := splitIDs(v); len(ids) > 0 {
			m.InReplyTo = ids[0]
		}
	}
	if v, ok := firstHeader(m.Headers, "References"); ok {
		m.References = splitIDs(v)
	}

	m.Text = firstNonEmpty(r.PostFormValue("body-plain"), r.PostFormValue("stripped-text"))
	m.HTML = firstNonEmpty(r.PostFormValue("body-html"), r.PostFormValue("stripped-html"))
	m.AuthResults = listcore.SelectTrustedAuthResults(m.Headers, d.c.AuthServers)

	if m.MessageID == "" {
		// Stable across redelivery so a retry of the same post still dedupes.
		date, _ := firstHeader(m.Headers, "Date")
		sum := sha256.Sum256([]byte(strings.Join([]string{m.From.Address, m.Subject, date, m.Text, m.HTML}, "\x00")))
		m.MessageID = "<synth-" + hex.EncodeToString(sum[:12]) + "@" + synthDomain + ">"
	}

	if err := d.files(r, &m); err != nil {
		return m, err
	}
	return m, nil
}

func (d *Decoder) files(r *http.Request, m *listcore.InboundMessage) error {
	if r.MultipartForm == nil {
		return nil
	}
	cidByPart := map[string]string{}
	if raw := r.PostFormValue("content-id-map"); raw != "" {
		var idmap map[string]string
		if err := json.Unmarshal([]byte(raw), &idmap); err != nil {
			return fmt.Errorf("mailgun: content-id-map: %w", err)
		}
		for cid, part := range idmap {
			cidByPart[part] = strings.Trim(strings.TrimSpace(cid), "<>")
		}
	}
	names := make([]string, 0, len(r.MultipartForm.File))
	for k := range r.MultipartForm.File {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		for _, fh := range r.MultipartForm.File[k] {
			f, err := fh.Open()
			if err != nil {
				return err
			}
			data, err := io.ReadAll(f)
			f.Close()
			if err != nil {
				return err
			}
			a := listcore.Attachment{
				Filename:    listcore.SafeFilename(fh.Filename),
				ContentType: fh.Header.Get("Content-Type"),
				Data:        data,
			}
			if cid, ok := cidByPart[k]; ok {
				a.ContentID = cid
				m.Inline = append(m.Inline, a)
			} else {
				m.Attachments = append(m.Attachments, a)
			}
		}
	}
	return nil
}

func headerOr(h []listcore.Header, name, fallback string) string {
	if v, ok := firstHeader(h, name); ok && strings.TrimSpace(v) != "" {
		return v
	}
	return fallback
}

func firstNonEmpty(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}

func splitIDs(v string) []string {
	var out []string
	for _, f := range strings.Fields(v) {
		if id := listcore.NormaliseMessageID(f); id != "" {
			out = append(out, id)
		}
	}
	return out
}
