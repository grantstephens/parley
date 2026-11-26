package resend

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)

const testSecret = "whsec_" + "c2VjcmV0LWtleS1mb3ItdGVzdHM=" // base64("secret-key-for-tests")

func signWith(secret, id string, ts time.Time, body string) string {
	key, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + strconv.FormatInt(ts.Unix(), 10) + "." + body))
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func hdr(id string, ts time.Time, sigs ...string) http.Header {
	h := http.Header{}
	h.Set("Svix-Id", id)
	h.Set("Svix-Timestamp", strconv.FormatInt(ts.Unix(), 10))
	h.Set("Svix-Signature", strings.Join(sigs, " "))
	return h
}

const envelope = `{"type":"email.received","created_at":"2026-11-26T12:00:00.000Z","data":{"email_id":"e1"}}`

func verifier(t *testing.T) *Verifier {
	t.Helper()
	v, err := NewVerifier(testSecret, func() time.Time { return testNow })
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestVerifyAcceptsValidSignature(t *testing.T) {
	ev, err := verifier(t).Verify(hdr("msg_1", testNow, signWith(testSecret, "msg_1", testNow, envelope)), []byte(envelope))
	if err != nil {
		t.Fatal(err)
	}
	if ev.SvixID != "msg_1" || ev.Type != "email.received" || string(ev.Data) != `{"email_id":"e1"}` ||
		!ev.Created.Equal(time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("%+v", ev)
	}
}

func TestVerifyAcceptsAnyOfSeveralSignatures(t *testing.T) {
	good := signWith(testSecret, "msg_1", testNow, envelope)
	h := hdr("msg_1", testNow, "v1,AAAA", "v2,ignored", good)
	if _, err := verifier(t).Verify(h, []byte(envelope)); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyRejectsTamperedBodyAndWrongSecret(t *testing.T) {
	sig := signWith(testSecret, "msg_1", testNow, envelope)
	if _, err := verifier(t).Verify(hdr("msg_1", testNow, sig), []byte(strings.Replace(envelope, "e1", "e2", 1))); !errors.Is(err, ErrBadSignature) {
		t.Errorf("tampered body: %v", err)
	}
	other := "whsec_" + base64.StdEncoding.EncodeToString([]byte("another-secret"))
	if _, err := verifier(t).Verify(hdr("msg_1", testNow, signWith(other, "msg_1", testNow, envelope)), []byte(envelope)); !errors.Is(err, ErrBadSignature) {
		t.Errorf("wrong secret: %v", err)
	}
	if _, err := verifier(t).Verify(hdr("msg_2", testNow, sig), []byte(envelope)); !errors.Is(err, ErrBadSignature) {
		t.Errorf("signature replayed under another id: %v", err)
	}
}

func TestVerifyRejectsStaleAndFutureTimestamps(t *testing.T) {
	for _, ts := range []time.Time{testNow.Add(-6 * time.Minute), testNow.Add(6 * time.Minute)} {
		h := hdr("msg_1", ts, signWith(testSecret, "msg_1", ts, envelope))
		if _, err := verifier(t).Verify(h, []byte(envelope)); !errors.Is(err, ErrStaleTimestamp) {
			t.Errorf("ts %v: %v", ts, err)
		}
	}
	ts := testNow.Add(-4 * time.Minute)
	if _, err := verifier(t).Verify(hdr("msg_1", ts, signWith(testSecret, "msg_1", ts, envelope)), []byte(envelope)); err != nil {
		t.Errorf("4 minutes old should pass: %v", err)
	}
}

func TestVerifyRejectsMissingHeaders(t *testing.T) {
	good := hdr("msg_1", testNow, signWith(testSecret, "msg_1", testNow, envelope))
	for _, name := range []string{"Svix-Id", "Svix-Timestamp", "Svix-Signature"} {
		h := good.Clone()
		h.Del(name)
		if _, err := verifier(t).Verify(h, []byte(envelope)); !errors.Is(err, ErrBadSignature) {
			t.Errorf("without %s: %v", name, err)
		}
	}
	h := good.Clone()
	h.Set("Svix-Timestamp", "not-a-number")
	if _, err := verifier(t).Verify(h, []byte(envelope)); !errors.Is(err, ErrBadSignature) {
		t.Errorf("bad timestamp: %v", err)
	}
}

func TestRetryWithSameSvixIDAndFreshSignatureIsAccepted(t *testing.T) {
	v := verifier(t)
	for i := 0; i < 2; i++ {
		ts := testNow.Add(time.Duration(i) * 5 * time.Second)
		if _, err := v.Verify(hdr("msg_1", ts, signWith(testSecret, "msg_1", ts, envelope)), []byte(envelope)); err != nil {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
}

func TestNewVerifierRejectsEmptyOrBrokenSecret(t *testing.T) {
	for _, s := range []string{"", "whsec_", "whsec_!!!not-base64!!!"} {
		if _, err := NewVerifier(s, nil); err == nil {
			t.Errorf("secret %q accepted", s)
		}
	}
}

func TestVerifyRejectsMalformedEnvelope(t *testing.T) {
	body := `not json`
	h := hdr("msg_1", testNow, signWith(testSecret, "msg_1", testNow, body))
	if _, err := verifier(t).Verify(h, []byte(body)); err == nil || errors.Is(err, ErrBadSignature) {
		t.Fatalf("want a decode error after a good signature, got %v", err)
	}
}
