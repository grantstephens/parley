package resend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/grantstephens/parley/listcore"
)

const fixtureDir = "../../testdata/resend/api/"

func fixture(t *testing.T, name string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(fixtureDir + name)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// inboundEnv is a fake Resend API plus a fake CDN, and a Decoder aimed at both.
type inboundEnv struct {
	t       *testing.T
	mu      sync.Mutex
	api     *httptest.Server
	cdn     *httptest.Server
	email   map[string]any
	atts    []map[string]any // the attachment list answer
	files   map[string][]byte
	apiReqs []string
	cdnAuth []string
	dec     *Decoder
}

func newInbound(t *testing.T, email map[string]any) *inboundEnv {
	e := &inboundEnv{t: t, email: email, files: map[string][]byte{}}
	e.cdn = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		e.cdnAuth = append(e.cdnAuth, r.Header.Get("Authorization"))
		b, ok := e.files[r.URL.Path]
		e.mu.Unlock()
		if !ok && r.URL.Path == "/raw" {
			b = rawFor(e.email)
		}
		w.Write(b)
	}))
	e.api = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		e.apiReqs = append(e.apiReqs, r.URL.RequestURI())
		e.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer re_testkey" || r.Header.Get("User-Agent") == "" {
			http.Error(w, "unauthorised", 401)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/attachments"):
			json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": e.atts})
		case strings.HasPrefix(r.URL.Path, "/emails/receiving/"):
			json.NewEncoder(w).Encode(e.email)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(e.api.Close)
	email["raw"] = map[string]any{"download_url": e.cdn.URL + "/raw", "expires_at": "2099-01-01T00:00:00Z"}
	t.Cleanup(e.cdn.Close)
	v, err := NewVerifier(testSecret, func() time.Time { return testNow })
	if err != nil {
		t.Fatal(err)
	}
	e.dec = NewDecoder(Config{APIKey: "re_testkey", BaseURL: e.api.URL, MaxAttachmentBytes: 8 << 20}, v)
	cdnHost := mustHost(e.cdn.URL)
	e.dec.allowURL = func(u *url.URL) bool { return u.Host == cdnHost }
	return e
}

// rawFor renders a fixture's headers object as a raw header block. The API
// returns repeated headers as a JSON-encoded string, so those are unpacked
// into repeated lines here, as they were in the real message.
func rawFor(email map[string]any) []byte {
	var b bytes.Buffer
	for k, v := range email["headers"].(map[string]any) {
		var vals []string
		switch x := v.(type) {
		case string:
			var arr []string
			if strings.HasPrefix(x, "[") && json.Unmarshal([]byte(x), &arr) == nil {
				vals = arr
			} else {
				vals = []string{x}
			}
		case []any:
			for _, y := range x {
				vals = append(vals, y.(string))
			}
		}
		for _, val := range vals {
			b.WriteString(k + ": " + val + "\r\n")
		}
	}
	b.WriteString("\r\nbody that must never be needed\r\n")
	return b.Bytes()
}

func mustHost(raw string) string { u, _ := url.Parse(raw); return u.Host }

func (e *inboundEnv) decode() ([]listcore.InboundMessage, error) {
	return e.dec.FromEvent(context.Background(), Event{Type: "email.received", Data: json.RawMessage(`{"email_id":"e1"}`)})
}

func (e *inboundEnv) mustDecode() []listcore.InboundMessage {
	e.t.Helper()
	ms, err := e.decode()
	if err != nil {
		e.t.Fatal(err)
	}
	if len(ms) == 0 {
		e.t.Fatal("no messages")
	}
	return ms
}

func TestDecodeForgedAuthResultsIsNotAligned(t *testing.T) {
	m := newInbound(t, fixture(t, "received-forged-auth-results.json")).mustDecode()[0]
	if m.AuthVerified {
		t.Error("a gray verdict must not be verified")
	}
	for _, h := range m.Headers {
		if strings.EqualFold(h.Name, "Authentication-Results") {
			t.Errorf("sender-supplied header leaked: %+v", h)
		}
	}
	if m.From.Address != "attacker@evil.example" || m.Subject != "r-exp1 forged authres" ||
		m.MessageID != "<smtp-spike-1795687424194128828@spike.invalid>" || m.Recipient != "test@flashflood.xyz" {
		t.Errorf("%+v", m)
	}
}

func TestDecodeAllPassIsVerified(t *testing.T) {
	for _, name := range []string{"received-gmail-all-pass.json", "received-workspace-all-pass.json"} {
		email := fixture(t, "received-forged-auth-results.json")
		email["authentication"] = fixture(t, name)["authentication"]
		if !newInbound(t, email).mustDecode()[0].AuthVerified {
			t.Errorf("%s: all-pass verdict not verified", name)
		}
	}
}

func TestOnlyDMARCPassCountsAsVerified(t *testing.T) {
	for _, auth := range []any{
		nil,
		map[string]any{"spf": "pass", "dkim": "pass", "dmarc": "gray"},
		map[string]any{"spf": "pass", "dkim": "pass", "dmarc": "fail"},
		map[string]any{"spf": "pass", "dkim": "pass", "dmarc": "unknown"},
		map[string]any{"spf": "pass", "dkim": "pass", "dmarc": "processing_failed"},
	} {
		email := fixture(t, "received-forged-auth-results.json")
		email["authentication"] = auth
		if newInbound(t, email).mustDecode()[0].AuthVerified {
			t.Errorf("authentication %v was treated as verified", auth)
		}
	}
}

func TestDecodeKeepsDuplicateHeadersAndLongReferences(t *testing.T) {
	e := newInbound(t, fixture(t, "received-refs-and-duplicate-forged-ar.json"))
	raw, err := os.ReadFile(fixtureDir + "received-refs-and-duplicate-forged-ar.eml")
	if err != nil {
		t.Fatal(err)
	}
	e.files["/raw"] = raw
	m := e.mustDecode()[0]
	if len(m.References) != 60 || m.References[0] != "<rr0@spike.invalid>" || m.References[59] != "<rr59@spike.invalid>" {
		t.Errorf("references: %d %v", len(m.References), m.References[:2])
	}
	if m.InReplyTo != "<rr59@spike.invalid>" {
		t.Errorf("In-Reply-To = %q", m.InReplyTo)
	}
	for _, h := range m.Headers {
		switch strings.ToLower(h.Name) {
		case "authentication-results", "received-spf", "arc-authentication-results":
			t.Errorf("auth header leaked: %+v", h)
		}
	}
}

func TestDecodeRepeatedHeadersBecomeRepeatedEntries(t *testing.T) {
	email := fixture(t, "received-forged-auth-results.json")
	email["headers"].(map[string]any)["x-thing"] = []any{"one", "two"}
	var n int
	for _, h := range newInbound(t, email).mustDecode()[0].Headers {
		if h.Name == "X-Thing" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("X-Thing entries = %d, want 2", n)
	}
}

func TestDecodePlusAddress(t *testing.T) {
	if got := newInbound(t, fixture(t, "received-plus-address.json")).mustDecode()[0].Recipient; got != "test+join@flashflood.xyz" {
		t.Fatalf("Recipient = %q", got)
	}
}

func TestDecodeOneMessagePerReceivedForAddress(t *testing.T) {
	email := fixture(t, "received-forged-auth-results.json")
	email["received_for"] = []any{"one@lists.example.org", "two@lists.example.org"}
	ms := newInbound(t, email).mustDecode()
	if len(ms) != 2 || ms[0].Recipient != "one@lists.example.org" || ms[1].Recipient != "two@lists.example.org" || ms[0].MessageID != ms[1].MessageID {
		t.Fatalf("%+v", ms)
	}
}

func TestDecodeMultipleFromHeadersAreAmbiguous(t *testing.T) {
	email := fixture(t, "received-forged-auth-results.json")
	email["headers"].(map[string]any)["from"] = []any{"a@evil.example", "b@evil.example"}
	if !newInbound(t, email).mustDecode()[0].AmbiguousFrom {
		t.Fatal("two From headers must be ambiguous")
	}
	email = fixture(t, "received-forged-auth-results.json")
	email["headers"].(map[string]any)["from"] = "a@evil.example, b@evil.example"
	if !newInbound(t, email).mustDecode()[0].AmbiguousFrom {
		t.Fatal("two mailboxes in From must be ambiguous")
	}
}

func withAttachment(t *testing.T, size int, contentID any) (*inboundEnv, []byte) {
	email := fixture(t, "received-20mb-attachment.json")
	e := newInbound(t, email)
	body := bytes.Repeat([]byte("x"), size)
	e.files["/att/blob"] = body
	a := email["attachments"].([]any)[0].(map[string]any)
	a["size"], a["content_id"] = size, contentID
	e.atts = []map[string]any{{"id": a["id"], "filename": "blob.bin", "download_url": e.cdn.URL + "/att/blob", "size": size}}
	return e, body
}

func TestDecodeAttachmentsFromDownloadURL(t *testing.T) {
	e, body := withAttachment(t, 5<<20, nil)
	m := e.mustDecode()[0]
	if len(m.Attachments) != 1 || m.Attachments[0].Filename != "blob.bin" || !bytes.Equal(m.Attachments[0].Data, body) ||
		m.Attachments[0].ContentType != "application/octet-stream" || len(m.Inline) != 0 {
		t.Fatalf("%+v", m.Attachments)
	}
	for _, a := range e.cdnAuth {
		if a != "" {
			t.Fatalf("the API key was sent to the CDN: %q", a)
		}
	}
}

func TestDecodeInlineImagesAreInline(t *testing.T) {
	e, _ := withAttachment(t, 1000, "<logo1>")
	m := e.mustDecode()[0]
	if len(m.Attachments) != 0 || len(m.Inline) != 1 || m.Inline[0].ContentID != "logo1" {
		t.Fatalf("attachments=%d inline=%+v", len(m.Attachments), m.Inline)
	}
}

func TestDecodeReadsOnlyTheHeaderBlockOfTheRawMessage(t *testing.T) {
	e := newInbound(t, fixture(t, "received-forged-auth-results.json"))
	e.files["/raw"] = append([]byte("From: a@evil.example\r\nSubject: x\r\n\r\n"), bytes.Repeat([]byte("z"), 5<<20)...)
	e.dec.c.MaxAttachmentBytes = 1000 // the body is larger than the attachment cap and must not matter
	if _, err := e.decode(); err != nil {
		t.Fatal(err)
	}
}

func TestDecodeHeaderValuesThatLookLikeJSONStayOneHeader(t *testing.T) {
	e := newInbound(t, fixture(t, "received-forged-auth-results.json"))
	e.files["/raw"] = []byte("From: a@evil.example\r\nX-Note: [\"a\",\"b\"]\r\n\r\n")
	var vals []string
	for _, h := range e.mustDecode()[0].Headers {
		if h.Name == "X-Note" {
			vals = append(vals, h.Value)
		}
	}
	if len(vals) != 1 || vals[0] != `["a","b"]` {
		t.Fatalf("X-Note = %q", vals)
	}
}

func TestDecodeEnvelopeFromFallsBackToTheFromAddress(t *testing.T) {
	// Resend's raw messages carry no Return-Path, so the envelope sender is
	// unknown; leaving it empty would make IsLoop drop every message as a
	// null-sender bounce.
	m := newInbound(t, fixture(t, "received-forged-auth-results.json")).mustDecode()[0]
	if m.EnvelopeFrom != "attacker@evil.example" {
		t.Fatalf("EnvelopeFrom = %q", m.EnvelopeFrom)
	}
	e := newInbound(t, fixture(t, "received-forged-auth-results.json"))
	e.files["/raw"] = []byte("From: a@evil.example\r\nReturn-Path: <real@bounce.example>\r\n\r\n")
	if got := e.mustDecode()[0].EnvelopeFrom; got != "real@bounce.example" {
		t.Fatalf("a Return-Path, when present, wins: %q", got)
	}
}

func TestDecodeRequestsCIDHTML(t *testing.T) {
	e := newInbound(t, fixture(t, "received-forged-auth-results.json"))
	e.mustDecode()
	if len(e.apiReqs) == 0 || !strings.Contains(e.apiReqs[0], "html_format=cid") {
		t.Fatalf("requests: %v", e.apiReqs)
	}
}

func TestDecodeRefusesForeignOrPlainHTTPDownloadURL(t *testing.T) {
	e, _ := withAttachment(t, 100, nil)
	e.dec.allowURL = nil // the real rule: https on *.resend.app only
	_, err := e.decode()
	if err == nil || errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want a refusal", err)
	}
	if len(e.cdnAuth) != 0 {
		t.Fatal("the CDN was contacted")
	}
	for u, want := range map[string]bool{
		"https://cdn.resend.app/x":             true,
		"https://a.b.resend.app/x":             true,
		"http://cdn.resend.app/x":              false,
		"https://resend.app.evil.com/":         false,
		"https://evilresend.app/":              false,
		"https://cdn.resend.app@evil.example/": false,
	} {
		pu, _ := url.Parse(u)
		if got := defaultAllowURL(pu); got != want {
			t.Errorf("defaultAllowURL(%s) = %v, want %v", u, got, want)
		}
	}
}

func TestDecodeRefusesRedirectOffHost(t *testing.T) {
	e, _ := withAttachment(t, 100, nil)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("secret")) }))
	defer other.Close()
	e.cdn.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/elsewhere", 302)
	})
	if _, err := e.decode(); err == nil {
		t.Fatal("a redirect to another host was followed")
	}
}

func TestDecodeTooLargeAttachment(t *testing.T) {
	e, _ := withAttachment(t, 100, nil)
	e.dec.c.MaxAttachmentBytes = 50
	if _, err := e.decode(); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("declared size over the cap: %v", err)
	}
	e, _ = withAttachment(t, 100, nil)
	e.dec.c.MaxAttachmentBytes = 50
	e.email["attachments"].([]any)[0].(map[string]any)["size"] = 10 // lies about its size
	if _, err := e.decode(); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("undeclared overrun: %v", err)
	}
}

func TestDecodeCapsTotalAttachmentBytes(t *testing.T) {
	email := fixture(t, "received-20mb-attachment.json")
	e := newInbound(t, email)
	e.dec.c.MaxTotalAttachmentBytes = 5 << 20
	var list []any
	var meta []map[string]any
	for i, name := range []string{"a.bin", "b.bin", "c.bin"} {
		path := "/att/" + name
		e.files[path] = bytes.Repeat([]byte("x"), 2<<20)
		id := "att-" + name
		list = append(list, map[string]any{"id": id, "filename": name, "content_type": "application/octet-stream", "content_id": nil, "size": 2 << 20})
		meta = append(meta, map[string]any{"id": id, "download_url": e.cdn.URL + path})
		_ = i
	}
	email["attachments"] = list
	e.atts = meta
	if _, err := e.decode(); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("6 MB of attachments under a 5 MB total cap: %v", err)
	}
}

func TestDecodeInboundRequiresValidSignature(t *testing.T) {
	e := newInbound(t, fixture(t, "received-forged-auth-results.json"))
	body := `{"type":"email.received","created_at":"2026-11-26T12:00:00Z","data":{"email_id":"e1","received_for":["test@flashflood.xyz"]}}`
	req := func(sig string) *http.Request {
		r := httptest.NewRequest("POST", "/webhooks/resend", strings.NewReader(body))
		r.Header = hdr("msg_1", testNow, sig)
		return r
	}
	if _, err := e.dec.DecodeInbound(req("v1,AAAA")); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("bad signature: %v", err)
	}
	if len(e.apiReqs) != 0 {
		t.Fatalf("the API was called before the signature checked out: %v", e.apiReqs)
	}
	m, err := e.dec.DecodeInbound(req(signWith(testSecret, "msg_1", testNow, body)))
	if err != nil || m.Recipient != "test@flashflood.xyz" {
		t.Fatalf("%+v %v", m, err)
	}
	notInbound := `{"type":"email.sent","created_at":"2026-11-26T12:00:00Z","data":{}}`
	r := httptest.NewRequest("POST", "/", strings.NewReader(notInbound))
	r.Header = hdr("msg_2", testNow, signWith(testSecret, "msg_2", testNow, notInbound))
	if _, err := e.dec.DecodeInbound(r); err == nil {
		t.Fatal("a non-inbound event decoded as mail")
	}
}

func TestDecodeFromThatDiffersFromTheAuthenticatedOneIsAmbiguous(t *testing.T) {
	email := fixture(t, "received-forged-auth-results.json")
	email["from"] = "someone-else@elsewhere.example"
	if !newInbound(t, email).mustDecode()[0].AmbiguousFrom {
		t.Fatal("a header From that is not the provider's From must be ambiguous")
	}
}
