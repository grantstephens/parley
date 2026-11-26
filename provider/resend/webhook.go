package resend

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

var (
	ErrBadSignature   = errors.New("resend: bad webhook signature")
	ErrStaleTimestamp = errors.New("resend: webhook timestamp outside tolerance")
)

const tolerance = 5 * time.Minute

// Event is a verified webhook envelope. Data is the envelope's data object.
type Event struct {
	SvixID  string
	Type    string
	Created time.Time
	Data    json.RawMessage
}

// Verifier checks Svix signatures. It keeps no per-ID state: Resend retries
// reuse the Svix-Id with a fresh timestamp and signature and must pass, so
// replay protection is the timestamp window, and handlers are idempotent.
type Verifier struct {
	key []byte
	now func() time.Time
}

func NewVerifier(secret string, now func() time.Time) (*Verifier, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	if err != nil || len(key) == 0 {
		// An empty key would let anyone compute a valid signature: fail closed.
		return nil, errors.New("resend: webhook secret missing or not base64")
	}
	if now == nil {
		now = time.Now
	}
	return &Verifier{key: key, now: now}, nil
}

func (v *Verifier) Verify(h http.Header, body []byte) (Event, error) {
	id, tsStr, sigs := h.Get("Svix-Id"), h.Get("Svix-Timestamp"), h.Get("Svix-Signature")
	sec, err := strconv.ParseInt(tsStr, 10, 64)
	if id == "" || sigs == "" || err != nil {
		return Event{}, ErrBadSignature
	}
	mac := hmac.New(sha256.New, v.key)
	mac.Write([]byte(id + "." + tsStr + "."))
	mac.Write(body)
	want := mac.Sum(nil)
	ok := false
	for _, s := range strings.Fields(sigs) {
		ver, val, found := strings.Cut(s, ",")
		if !found || ver != "v1" {
			continue
		}
		if got, err := base64.StdEncoding.DecodeString(val); err == nil && hmac.Equal(got, want) {
			ok = true
		}
	}
	if !ok {
		return Event{}, ErrBadSignature
	}
	if d := v.now().Sub(time.Unix(sec, 0)); d > tolerance || d < -tolerance {
		return Event{}, ErrStaleTimestamp
	}
	var env struct {
		Type    string          `json:"type"`
		Created time.Time       `json:"created_at"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return Event{}, errors.New("resend: undecodable webhook body")
	}
	return Event{SvixID: id, Type: env.Type, Created: env.Created, Data: env.Data}, nil
}
