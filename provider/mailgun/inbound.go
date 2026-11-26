// Package mailgun decodes Mailgun inbound webhooks into listcore messages.
package mailgun

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"mime"
	"net/http"
	"net/mail"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/grantstephens/parley/listcore"
)

var (
	ErrBadSignature   = errors.New("mailgun: bad webhook signature")
	ErrStaleTimestamp = errors.New("mailgun: stale webhook timestamp")
	// ErrTokenReused: the signature covers only timestamp+token, so a token
	// seen before with a different body is a forgery attempt.
	ErrTokenReused = errors.New("mailgun: webhook token reused with a different body")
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

type Decoder struct {
	c    Config
	mu   sync.Mutex
	seen map[string]seenToken
}

type seenToken struct {
	bodyHash string
	until    time.Time
}

var _ listcore.InboundDecoder = (*Decoder)(nil)

func NewDecoder(c Config) *Decoder {
	if c.MaxSkew == 0 {
		c.MaxSkew = defaultSkew
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return &Decoder{c: c, seen: map[string]seenToken{}}
}

func (d *Decoder) verify(r *http.Request) error {
	ts, token, sig := r.PostFormValue("timestamp"), r.PostFormValue("token"), r.PostFormValue("signature")
	// An empty key would let anyone compute a valid signature: fail closed.
	if d.c.SigningKey == "" || ts == "" || token == "" || sig == "" {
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
	// Go leaves spilled multipart temp files until the server cleans up; we
	// have read everything we need by the time we return.
	defer func() {
		if r.MultipartForm != nil {
			r.MultipartForm.RemoveAll()
		}
	}()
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
	// Raw encoded-words would show up in the archive and defeat subject tagging.
	if dec, err := new(mime.WordDecoder).DecodeHeader(m.Subject); err == nil {
		m.Subject = dec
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

	h := sha256.New()
	if err := d.files(r, &m, h); err != nil {
		return m, err
	}
	if m.MessageID == "" {
		m.MessageID = listcore.SynthesiseMessageID(m, synthDomain)
	}
	if err := d.checkToken(r, h); err != nil {
		return m, err
	}
	return m, nil
}

// checkToken remembers each verified token with a hash of its body for the
// skew window. Mailgun's retries resend the same body, so an identical repeat
// passes; a captured token carrying any other body is refused. Only tokens
// with a valid signature are stored, so the map cannot be grown by outsiders.
func (d *Decoder) checkToken(r *http.Request, files hash.Hash) error {
	h := sha256.New()
	keys := make([]string, 0, len(r.PostForm))
	for k := range r.PostForm {
		if k != "signature" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range r.PostForm[k] {
			fmt.Fprintf(h, "%d:%s=%d:%s\n", len(k), k, len(v), v)
		}
	}
	h.Write(files.Sum(nil))
	body := hex.EncodeToString(h.Sum(nil))
	now := d.c.Now()
	token := r.PostFormValue("token")

	d.mu.Lock()
	defer d.mu.Unlock()
	for k, v := range d.seen {
		if now.After(v.until) {
			delete(d.seen, k)
		}
	}
	if prev, ok := d.seen[token]; ok {
		if prev.bodyHash != body {
			return ErrTokenReused
		}
		return nil
	}
	d.seen[token] = seenToken{bodyHash: body, until: now.Add(2 * d.c.MaxSkew)}
	return nil
}

func (d *Decoder) files(r *http.Request, m *listcore.InboundMessage, h hash.Hash) error {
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
			fmt.Fprintf(h, "%s:%d:", k, len(data))
			h.Write(data)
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
