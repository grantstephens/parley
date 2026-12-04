package resend

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"net/textproto"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/grantstephens/parley/listcore"
)

// ErrTooLarge means an inbound attachment is over Config.MaxAttachmentBytes.
var ErrTooLarge = errors.New("resend: attachment too large")

const (
	maxWebhookBody = 1 << 20
	eventReceived  = "email.received"
)

// Decoder turns an email.received webhook into listcore messages. The webhook
// carries metadata only, so the mail is fetched from the receiving API.
type Decoder struct {
	c  Config
	cl *client
	v  *Verifier
	dl *http.Client
	// allowURL decides which download URLs may be fetched; nil means
	// defaultAllowURL. Tests replace it to reach a local server.
	allowURL func(*url.URL) bool
}

var _ listcore.InboundDecoder = (*Decoder)(nil)

func NewDecoder(c Config, v *Verifier) *Decoder {
	c = c.withDefaults()
	d := &Decoder{c: c, cl: &client{c: c}, v: v, allowURL: c.AllowURL}
	d.dl = &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !d.allowed(req.URL) {
			return fmt.Errorf("resend: refusing redirect to %s", req.URL.Host)
		}
		return nil
	}}
	return d
}

func (d *Decoder) allowed(u *url.URL) bool {
	if d.allowURL != nil {
		return d.allowURL(u)
	}
	return defaultAllowURL(u)
}

// defaultAllowURL admits only https URLs on *.resend.app with no userinfo.
func defaultAllowURL(u *url.URL) bool {
	return u.Scheme == "https" && u.User == nil && strings.HasSuffix(u.Hostname(), ".resend.app")
}

type receivedEmail struct {
	From        string   `json:"from"`
	To          []string `json:"to"`
	Subject     string   `json:"subject"`
	MessageID   string   `json:"message_id"`
	Text        string   `json:"text"`
	HTML        *string  `json:"html"`
	ReceivedFor []string `json:"received_for"`
	Raw         *struct {
		DownloadURL string `json:"download_url"`
	} `json:"raw"`
	Auth *struct {
		DMARC string `json:"dmarc"`
	} `json:"authentication"`
	Attachments []struct {
		ID          string  `json:"id"`
		Filename    string  `json:"filename"`
		ContentType string  `json:"content_type"`
		ContentID   *string `json:"content_id"`
		Size        int64   `json:"size"`
	} `json:"attachments"`
}

func ids(values []string) []string {
	var out []string
	for _, v := range values {
		for _, f := range strings.Fields(v) {
			out = append(out, listcore.NormaliseMessageID(f))
		}
	}
	return out
}

// untrusted lists headers a sender controls that look like verdicts.
var untrusted = map[string]bool{"authentication-results": true, "received-spf": true, "arc-authentication-results": true}

func (d *Decoder) FromEvent(ctx context.Context, ev Event) ([]listcore.InboundMessage, error) {
	if ev.Type != eventReceived {
		return nil, fmt.Errorf("resend: %q is not an inbound event", ev.Type)
	}
	var data struct {
		EmailID string `json:"email_id"`
	}
	if err := json.Unmarshal(ev.Data, &data); err != nil || data.EmailID == "" {
		return nil, errors.New("resend: inbound event has no email_id")
	}
	var e receivedEmail
	if err := d.cl.do(ctx, "GET", "/emails/receiving/"+url.PathEscape(data.EmailID)+"?html_format=cid", nil, nil, &e); err != nil {
		return nil, err
	}

	base := listcore.InboundMessage{
		MessageID: e.MessageID, Subject: e.Subject, Text: e.Text,
		AuthVerified: e.Auth != nil && e.Auth.DMARC == "pass",
	}
	if e.HTML != nil {
		base.HTML = *e.HTML
	}
	if e.Raw == nil || e.Raw.DownloadURL == "" {
		return nil, errors.New("resend: received email has no raw message to read headers from")
	}
	hdr, malformed, err := d.rawHeaders(ctx, e.Raw.DownloadURL)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(hdr))
	for k := range hdr {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if untrusted[strings.ToLower(k)] {
			continue
		}
		for _, v := range hdr[k] {
			base.Headers = append(base.Headers, listcore.Header{Name: k, Value: v})
		}
	}
	base.References = ids(hdr["References"])
	if irt := ids(hdr["In-Reply-To"]); len(irt) > 0 {
		base.InReplyTo = irt[0]
	}
	if ct := hdr["Content-Type"]; len(ct) > 0 {
		base.ContentType = ct[0]
	}
	if rp := hdr["Return-Path"]; len(rp) > 0 {
		base.EnvelopeFrom = strings.Trim(strings.TrimSpace(rp[0]), "<>")
	}
	base.From, base.AmbiguousFrom = parseFrom(hdr["From"], e.From)
	// A malformed header block can hide a second From line from us that the
	// provider's authentication check saw; and a From that differs from the
	// provider's own parse was not the one that was authenticated.
	if malformed {
		base.AmbiguousFrom = true
	}
	if pa, err := mail.ParseAddress(e.From); err == nil && !strings.EqualFold(pa.Address, base.From.Address) {
		base.AmbiguousFrom = true
	}
	if base.EnvelopeFrom == "" {
		// Resend does not expose the SMTP envelope sender. An empty one reads
		// as a null-sender bounce downstream, so use the header From; true
		// bounces are still caught by their DSN markers and mailer-daemon From.
		base.EnvelopeFrom = base.From.Address
	}

	if err := d.attachments(ctx, data.EmailID, e, &base); err != nil {
		return nil, err
	}
	rcpts := e.ReceivedFor
	if len(rcpts) == 0 {
		rcpts = e.To
	}
	var out []listcore.InboundMessage
	for _, r := range rcpts {
		m := base
		m.Recipient = r
		out = append(out, m)
	}
	return out, nil
}

func parseFrom(headerFrom []string, fallback string) (mail.Address, bool) {
	ambiguous := len(headerFrom) > 1
	if len(headerFrom) > 0 {
		if list, err := mail.ParseAddressList(headerFrom[0]); err == nil && len(list) > 0 {
			return *list[0], ambiguous || len(list) > 1
		}
	}
	if a, err := mail.ParseAddress(fallback); err == nil {
		return *a, ambiguous
	}
	return mail.Address{Address: fallback}, ambiguous
}

func (d *Decoder) attachments(ctx context.Context, emailID string, e receivedEmail, m *listcore.InboundMessage) error {
	if len(e.Attachments) == 0 {
		return nil
	}
	var list struct {
		Data []struct {
			ID          string `json:"id"`
			DownloadURL string `json:"download_url"`
		} `json:"data"`
	}
	if err := d.cl.do(ctx, "GET", "/emails/receiving/"+url.PathEscape(emailID)+"/attachments", nil, nil, &list); err != nil {
		return err
	}
	urls := map[string]string{}
	for _, a := range list.Data {
		urls[a.ID] = a.DownloadURL
	}
	var total int64
	for _, a := range e.Attachments {
		if a.Size > d.c.MaxAttachmentBytes || total+a.Size > d.c.MaxTotalAttachmentBytes {
			return ErrTooLarge
		}
		data, err := d.download(ctx, urls[a.ID])
		if err != nil {
			return err
		}
		if total += int64(len(data)); total > d.c.MaxTotalAttachmentBytes {
			return ErrTooLarge
		}
		att := listcore.Attachment{Filename: a.Filename, ContentType: a.ContentType, Data: data}
		if a.ContentID != nil && *a.ContentID != "" {
			att.ContentID = strings.Trim(*a.ContentID, "<>")
			m.Inline = append(m.Inline, att)
		} else {
			m.Attachments = append(m.Attachments, att)
		}
	}
	return nil
}

// rawHeaders streams a raw message and parses only its header block (at most
// 1 MiB), so a 25 MB attachment is never pulled just to read From.
func (d *Decoder) rawHeaders(ctx context.Context, raw string) (h textproto.MIMEHeader, malformed bool, err error) {
	body, closeFn, err := d.open(ctx, raw)
	if err != nil {
		return nil, false, err
	}
	defer closeFn()
	h, err = textproto.NewReader(bufio.NewReader(io.LimitReader(body, 1<<20))).ReadMIMEHeader()
	if len(h) == 0 && err != nil {
		return nil, false, fmt.Errorf("resend: unreadable raw message: %w", err)
	}
	// ReadMIMEHeader returns what it read before a bad line, with an error.
	return h, err != nil, nil
}

// download fetches a signed CDN URL. It sends no credentials: the URL carries
// its own signature, and the API key must never leave the API host.
func (d *Decoder) download(ctx context.Context, raw string) ([]byte, error) {
	body, closeFn, err := d.open(ctx, raw)
	if err != nil {
		return nil, err
	}
	defer closeFn()
	b, err := io.ReadAll(io.LimitReader(body, d.c.MaxAttachmentBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > d.c.MaxAttachmentBytes {
		return nil, ErrTooLarge
	}
	return b, nil
}

func (d *Decoder) open(ctx context.Context, raw string) (io.Reader, func(), error) {
	u, err := url.Parse(raw)
	if err != nil || !d.allowed(u) {
		return nil, nil, errors.New("resend: refusing to download from an unexpected URL")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", d.c.UserAgent)
	resp, err := d.dl.Do(req)
	if err != nil {
		// The URL carries its own signature; it must not reach the logs.
		var ue *url.Error
		if errors.As(err, &ue) {
			return nil, nil, fmt.Errorf("resend: download failed: %w", ue.Err)
		}
		return nil, nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, nil, fmt.Errorf("resend: download returned %d", resp.StatusCode)
	}
	return resp.Body, func() { resp.Body.Close() }, nil
}

// DecodeInbound verifies a webhook request and decodes the first message it
// announces. Servers that also handle other event types use Verifier and
// FromEvent directly.
func (d *Decoder) DecodeInbound(r *http.Request) (listcore.InboundMessage, error) {
	if d.v == nil {
		return listcore.InboundMessage{}, errors.New("resend: decoder has no verifier")
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBody+1))
	if err != nil || len(body) > maxWebhookBody {
		return listcore.InboundMessage{}, errors.New("resend: webhook body unreadable or too large")
	}
	ev, err := d.v.Verify(r.Header, body)
	if err != nil {
		return listcore.InboundMessage{}, err
	}
	ms, err := d.FromEvent(r.Context(), ev)
	if err != nil {
		return listcore.InboundMessage{}, err
	}
	if len(ms) == 0 {
		return listcore.InboundMessage{}, errors.New("resend: inbound event names no recipient")
	}
	return ms[0], nil
}
