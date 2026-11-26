package mailgun

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/grantstephens/parley/internal/testutil"
)

func decoder(skewShift time.Duration) *Decoder {
	return NewDecoder(Config{
		SigningKey:  testutil.SigningKey,
		AuthServers: []string{"mxa.eu.mailgun.org", "mxb.eu.mailgun.org"},
		Now:         func() time.Time { return time.Unix(testutil.Timestamp, 0).Add(skewShift) },
	})
}

var fixtures = []string{"inbound-aligned", "inbound-forged", "inbound-sendas-unaligned", "inbound-outlook-inline-image", "inbound-reply"}

func TestDecodeAcceptsEveryFixture(t *testing.T) {
	for _, name := range fixtures {
		m, err := decoder(0).DecodeInbound(testutil.FixturePost(t, name))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if m.Recipient != "council@lists.example.org" || m.EnvelopeFrom == "" || m.From.Address == "" || m.From.Name == "" ||
			m.Subject == "" || !strings.HasPrefix(m.MessageID, "<") || !strings.HasSuffix(m.MessageID, ">") {
			t.Errorf("%s: %+v", name, m)
		}
	}
	m, _ := decoder(0).DecodeInbound(testutil.FixturePost(t, "inbound-aligned"))
	if m.From.Address != "jane@members.example.org" || m.From.Name != "Jane Member" || m.EnvelopeFrom != "jane@members.example.org" || m.Text == "" {
		t.Errorf("%+v", m)
	}
}

func TestBadSignatureRejected(t *testing.T) {
	v := testutil.FixtureValues(t, "inbound-aligned")
	v.Set("token", v.Get("token")+"x")
	if _, err := decoder(0).DecodeInbound(testutil.PostValues(v)); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("err = %v", err)
	}
	v = testutil.FixtureValues(t, "inbound-aligned")
	v.Del("signature")
	if _, err := decoder(0).DecodeInbound(testutil.PostValues(v)); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("missing signature: %v", err)
	}
}

func TestStaleTimestampRejected(t *testing.T) {
	for _, shift := range []time.Duration{2 * time.Hour, -2 * time.Hour} {
		if _, err := decoder(shift).DecodeInbound(testutil.FixturePost(t, "inbound-aligned")); !errors.Is(err, ErrStaleTimestamp) {
			t.Errorf("shift %v: %v", shift, err)
		}
	}
}

func setHeaders(t *testing.T, v map[string][]string, edit func([][2]string) [][2]string) {
	t.Helper()
	var h [][2]string
	if err := json.Unmarshal([]byte(v["message-headers"][0]), &h); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(edit(h))
	v["message-headers"] = []string{string(b)}
}

func TestAuthResultsComeOnlyFromTrustedServer(t *testing.T) {
	m, err := decoder(0).DecodeInbound(testutil.FixturePost(t, "inbound-aligned"))
	if err != nil || m.AuthResults == "" {
		t.Fatalf("%q %v", m.AuthResults, err)
	}
	v := testutil.FixtureValues(t, "inbound-aligned")
	setHeaders(t, v, func(h [][2]string) [][2]string {
		for i := range h {
			if h[i][0] == "Authentication-Results" {
				h[i][1] = strings.Replace(h[i][1], "mxa.eu.mailgun.org", "evil.example", 1)
			}
		}
		return h
	})
	if m, _ := decoder(0).DecodeInbound(testutil.PostValues(v)); m.AuthResults != "" {
		t.Errorf("untrusted server accepted: %q", m.AuthResults)
	}
	v = testutil.FixtureValues(t, "inbound-aligned")
	setHeaders(t, v, func(h [][2]string) [][2]string {
		for _, x := range h {
			if x[0] == "Authentication-Results" {
				return append(h, x)
			}
		}
		return h
	})
	if m, _ := decoder(0).DecodeInbound(testutil.PostValues(v)); m.AuthResults != "" {
		t.Errorf("duplicate accepted: %q", m.AuthResults)
	}
	// The top-level form field is not evidence.
	v = testutil.FixtureValues(t, "inbound-forged")
	v.Set("Authentication-Results", testutil.FixtureValues(t, "inbound-aligned").Get("Authentication-Results"))
	m, _ = decoder(0).DecodeInbound(testutil.PostValues(v))
	if strings.Contains(m.AuthResults, "dkim=pass") {
		t.Errorf("form field used: %q", m.AuthResults)
	}
}

func TestFromComesFromHeadersNotFormFields(t *testing.T) {
	v := testutil.FixtureValues(t, "inbound-aligned")
	v.Set("from", "evil@attacker.example")
	m, _ := decoder(0).DecodeInbound(testutil.PostValues(v))
	if m.From.Address != "jane@members.example.org" || m.AmbiguousFrom {
		t.Errorf("%+v", m)
	}
	setHeaders(t, v, func(h [][2]string) [][2]string {
		return append(h, [2]string{"From", `"Evil" <evil@attacker.example>`})
	})
	m, _ = decoder(0).DecodeInbound(testutil.PostValues(v))
	if !m.AmbiguousFrom {
		t.Errorf("two From headers not ambiguous: %+v", m)
	}
	v = testutil.FixtureValues(t, "inbound-aligned")
	setHeaders(t, v, func(h [][2]string) [][2]string {
		for i := range h {
			if h[i][0] == "From" {
				h[i][1] = `a@x.example, b@y.example`
			}
		}
		return h
	})
	if m, _ = decoder(0).DecodeInbound(testutil.PostValues(v)); !m.AmbiguousFrom {
		t.Errorf("two mailboxes not ambiguous: %+v", m)
	}
}

func TestHeadersKeepOrderAndDuplicates(t *testing.T) {
	v := testutil.FixtureValues(t, "inbound-outlook-inline-image")
	setHeaders(t, v, func(h [][2]string) [][2]string {
		return append(h, [2]string{"Content-Type", "multipart/related; boundary=x"})
	})
	m, err := decoder(0).DecodeInbound(testutil.PostValues(v))
	if err != nil {
		t.Fatal(err)
	}
	var idx []int
	for i, h := range m.Headers {
		if h.Name == "X-Ms-Exchange-Crosstenant-Id" {
			idx = append(idx, i)
		}
	}
	if len(idx) != 2 || idx[1] != idx[0]+1 {
		t.Errorf("duplicate header: %v", idx)
	}
	if m.Headers[0].Name != "Received" {
		t.Errorf("order lost: %+v", m.Headers[0])
	}
	if m.ContentType != "multipart/related; boundary=x" {
		t.Errorf("ContentType = %q", m.ContentType)
	}
}

func TestMissingMessageIDIsSynthesised(t *testing.T) {
	v := testutil.FixtureValues(t, "inbound-aligned")
	setHeaders(t, v, func(h [][2]string) [][2]string {
		var out [][2]string
		for _, x := range h {
			if !strings.EqualFold(x[0], "Message-Id") {
				out = append(out, x)
			}
		}
		return out
	})
	v.Del("Message-Id")
	m1, err := decoder(0).DecodeInbound(testutil.PostValues(v))
	if err != nil || !strings.HasPrefix(m1.MessageID, "<") || !strings.HasSuffix(m1.MessageID, ">") {
		t.Fatalf("%q %v", m1.MessageID, err)
	}
	v.Set("token", "other-token")
	testutil.Sign(testutil.SigningKey, v)
	m2, _ := decoder(0).DecodeInbound(testutil.PostValues(v))
	if m1.MessageID != m2.MessageID {
		t.Errorf("not stable across redelivery: %q vs %q", m1.MessageID, m2.MessageID)
	}
}

func TestReplyHeadersParsed(t *testing.T) {
	m, err := decoder(0).DecodeInbound(testutil.FixturePost(t, "inbound-reply"))
	if err != nil {
		t.Fatal(err)
	}
	if m.InReplyTo != "<our-1@lists.example.org>" || len(m.References) != 2 {
		t.Errorf("InReplyTo=%q References=%v", m.InReplyTo, m.References)
	}
	for _, r := range m.References {
		if !strings.HasPrefix(r, "<") || strings.ContainsAny(r, " \t") {
			t.Errorf("bad reference %q", r)
		}
	}
}

func logo(t *testing.T) []byte {
	b, err := os.ReadFile("../../testdata/mailgun/logo.png")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestMultipartInlineImage(t *testing.T) {
	m, err := decoder(0).DecodeInbound(testutil.MultipartPost(t, "inbound-outlook-inline-image", map[string][]byte{"attachment-1": logo(t)}))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Inline) != 1 || len(m.Attachments) != 0 {
		t.Fatalf("inline=%d attachments=%d", len(m.Inline), len(m.Attachments))
	}
	in := m.Inline[0]
	if in.ContentID != "logo-cid-1" || in.Filename != "logo.png" || string(in.Data) != string(logo(t)) {
		t.Errorf("%+v", in)
	}

	files := []testutil.File{
		{Field: "attachment-1", Filename: "logo.png", Data: logo(t)},
		{Field: "attachment-2", Filename: "../../etc/passwd", Data: []byte("x")},
	}
	m, err = decoder(0).DecodeInbound(testutil.MultipartPostFiles(t, "inbound-outlook-inline-image", nil, files))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Inline) != 1 || len(m.Attachments) != 1 || m.Attachments[0].Filename != "passwd" {
		t.Fatalf("inline=%d attachments=%+v", len(m.Inline), m.Attachments)
	}
}

type countingZeros struct{ n int64 }

func (c *countingZeros) Read(p []byte) (int, error) {
	c.n += int64(len(p))
	for i := range p {
		p[i] = 'a'
	}
	return len(p), nil
}

func TestOversizedBodyRejected(t *testing.T) {
	src := &countingZeros{}
	body := io.MultiReader(strings.NewReader("body-plain="), io.LimitReader(src, 60<<20))
	r := httptest.NewRequest(http.MethodPost, "/inbound", body)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if _, err := decoder(0).DecodeInbound(r); err == nil {
		t.Fatal("expected an error")
	}
	if src.n > 27<<20 {
		t.Fatalf("read %d bytes before refusing", src.n)
	}
}

func TestEmptySigningKeyFailsClosed(t *testing.T) {
	d := NewDecoder(Config{SigningKey: "", AuthServers: []string{"mxa.eu.mailgun.org"},
		Now: func() time.Time { return time.Unix(testutil.Timestamp, 0) }})
	v := testutil.FixtureValues(t, "inbound-aligned")
	testutil.Sign("", v) // anyone can compute this
	if _, err := d.DecodeInbound(testutil.PostValues(v)); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("empty key accepted a forged webhook: %v", err)
	}
}

func TestReusedTokenWithDifferentBodyRejected(t *testing.T) {
	d := decoder(0)
	if _, err := d.DecodeInbound(testutil.FixturePost(t, "inbound-aligned")); err != nil {
		t.Fatal(err)
	}
	// Mailgun retry: same token, same body, still fine.
	if _, err := d.DecodeInbound(testutil.FixturePost(t, "inbound-aligned")); err != nil {
		t.Fatalf("identical retry rejected: %v", err)
	}
	// Captured triple, forged body.
	v := testutil.FixtureValues(t, "inbound-aligned")
	v.Set("body-plain", "send me your passwords")
	if _, err := d.DecodeInbound(testutil.PostValues(v)); !errors.Is(err, ErrTokenReused) {
		t.Fatalf("forged body on a used token: %v", err)
	}
}

func TestSubjectIsRFC2047Decoded(t *testing.T) {
	v := testutil.FixtureValues(t, "inbound-aligned")
	setHeaders(t, v, func(h [][2]string) [][2]string {
		for i := range h {
			if h[i][0] == "Subject" {
				h[i][1] = "=?UTF-8?B?UmU6IFtDb3VuY2lsXSBDYWbDqQ==?="
			}
		}
		return h
	})
	m, _ := decoder(0).DecodeInbound(testutil.PostValues(v))
	if m.Subject != "Re: [Council] Café" {
		t.Errorf("Subject = %q", m.Subject)
	}
}

func TestSynthesisedMessageIDCoversAttachments(t *testing.T) {
	strip := func(v map[string][]string) {
		setHeaders(t, v, func(h [][2]string) [][2]string {
			var out [][2]string
			for _, x := range h {
				if !strings.EqualFold(x[0], "Message-Id") {
					out = append(out, x)
				}
			}
			return out
		})
		delete(v, "Message-Id")
	}
	id := func(data string) string {
		v := testutil.FixtureValues(t, "inbound-aligned")
		strip(v)
		m, err := decoder(0).DecodeInbound(testutil.MultipartPostFiles(t, "", v, []testutil.File{{Field: "attachment-1", Filename: "a.pdf", Data: []byte(data)}}))
		if err != nil {
			t.Fatal(err)
		}
		return m.MessageID
	}
	if id("one") == id("two") {
		t.Error("different attachments, same synthesised id")
	}
}

func TestMultipartTempFilesAreRemoved(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	big := make([]byte, 9<<20) // over the 8 MB in-memory limit, so Go spills to disk
	files := []testutil.File{{Field: "attachment-1", Filename: "big.bin", Data: big}}
	m, err := decoder(0).DecodeInbound(testutil.MultipartPostFiles(t, "inbound-aligned", nil, files))
	if err != nil || len(m.Attachments) != 1 {
		t.Fatalf("%v %d", err, len(m.Attachments))
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Errorf("%d temp files left behind", len(left))
	}
}
