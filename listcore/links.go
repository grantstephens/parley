package listcore

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Purpose says what a signed link may be used for. It is part of the MAC, so a
// token minted for one purpose can never be replayed for another.
type Purpose string

const (
	PurposeConfirm Purpose = "confirm"
	PurposeUnsub   Purpose = "unsub"
	PurposeManage  Purpose = "manage"
	// PurposeLogin is a magic sign-in link; PurposeAlt confirms an alternate
	// address; PurposeReconfirm asks an imported member to confirm.
	PurposeLogin     Purpose = "login"
	PurposeAlt       Purpose = "alt"
	PurposeReconfirm Purpose = "reconfirm"
)

// Token errors are distinct so callers can log them; pages must show one
// generic message for all of them.
var (
	ErrTokenMalformed = errors.New("listcore: malformed link token")
	ErrTokenSignature = errors.New("listcore: bad link signature")
	ErrTokenPurpose   = errors.New("listcore: link token has the wrong purpose")
	ErrTokenExpired   = errors.New("listcore: link token expired")
)

const (
	confirmLifetime = 48 * time.Hour
	manageLifetime  = 90 * 24 * time.Hour
	maxTokenLen     = 1024
	minKeyLen       = 32
)

// Claims is what a link carries. Expires zero means it never expires.
type Claims struct {
	Purpose             Purpose
	ListID, MemberID    int64
	Email, Name, Origin string
	IssuedAt, Expires   time.Time
	// Nonce makes a token unique (and single-use where a store records it);
	// Bind ties a login link to the browser that asked for it.
	Nonce, Bind string
	// Run is the shadow check's id for a sign-up (confirm links only). It is
	// dropped when the token would be too long to verify with it.
	Run string
}

type payload struct {
	V   int    `json:"v"`
	P   string `json:"p"`
	L   int64  `json:"l,omitempty"`
	E   string `json:"e,omitempty"`
	M   int64  `json:"m,omitempty"`
	N   string `json:"n,omitempty"`
	O   string `json:"o,omitempty"`
	Iat int64  `json:"iat"`
	Exp int64  `json:"exp,omitempty"`
	J   string `json:"j,omitempty"`
	B   string `json:"b,omitempty"`
	R   string `json:"r,omitempty"`
}

// Signer mints and checks link tokens. Previous keys verify only, so the key
// can be rotated without killing links already sitting in members' mailboxes.
type Signer struct {
	key  []byte
	prev [][]byte
	now  func() time.Time
}

func NewSigner(key []byte, previous [][]byte, now func() time.Time) (*Signer, error) {
	if len(key) < minKeyLen {
		return nil, errors.New("listcore: link key must be at least 32 bytes")
	}
	for _, k := range previous {
		if len(k) < minKeyLen {
			return nil, errors.New("listcore: previous link key must be at least 32 bytes")
		}
	}
	if now == nil {
		now = time.Now
	}
	return &Signer{key: key, prev: previous, now: now}, nil
}

var b64 = base64.RawURLEncoding

func mac(key []byte, purpose, payloadB64 string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(purpose))
	h.Write([]byte{'|'})
	h.Write([]byte(payloadB64))
	return h.Sum(nil)
}

// Sign returns a token. IssuedAt defaults to now and Expires to the purpose's
// lifetime (48h confirm, 90d manage, none for unsub) when zero.
func (s *Signer) Sign(c Claims) string {
	if c.IssuedAt.IsZero() {
		c.IssuedAt = s.now()
	}
	if c.Expires.IsZero() {
		switch c.Purpose {
		case PurposeConfirm:
			c.Expires = c.IssuedAt.Add(confirmLifetime)
		case PurposeManage:
			c.Expires = c.IssuedAt.Add(manageLifetime)
		}
	}
	p := payload{V: 1, P: string(c.Purpose), L: c.ListID, E: c.Email, M: c.MemberID, N: c.Name, O: c.Origin, J: c.Nonce, B: c.Bind, R: c.Run, Iat: c.IssuedAt.Unix()}
	if !c.Expires.IsZero() {
		p.Exp = c.Expires.Unix()
	}
	raw, _ := json.Marshal(p)
	pb := b64.EncodeToString(raw)
	token := pb + "." + b64.EncodeToString(mac(s.key, string(c.Purpose), pb))
	if len(token) > maxTokenLen && c.Run != "" {
		c.Run = ""
		return s.Sign(c)
	}
	return token
}

// Verify checks signature, purpose and expiry, in that order.
func (s *Signer) Verify(token string, want Purpose) (Claims, error) {
	if token == "" || len(token) > maxTokenLen || strings.Count(token, ".") != 1 {
		return Claims{}, ErrTokenMalformed
	}
	pb, sb, _ := strings.Cut(token, ".")
	raw, err := b64.DecodeString(pb)
	if err != nil {
		return Claims{}, ErrTokenMalformed
	}
	sig, err := b64.DecodeString(sb)
	if err != nil {
		return Claims{}, ErrTokenMalformed
	}
	var p payload
	if err := json.Unmarshal(raw, &p); err != nil || p.V != 1 {
		return Claims{}, ErrTokenMalformed
	}
	ok := false
	for _, k := range append([][]byte{s.key}, s.prev...) {
		if hmac.Equal(sig, mac(k, p.P, pb)) {
			ok = true
			break
		}
	}
	if !ok {
		return Claims{}, ErrTokenSignature
	}
	if Purpose(p.P) != want {
		return Claims{}, ErrTokenPurpose
	}
	c := Claims{Purpose: want, ListID: p.L, MemberID: p.M, Email: p.E, Name: p.N, Origin: p.O, Nonce: p.J, Bind: p.B, Run: p.R, IssuedAt: time.Unix(p.Iat, 0).UTC()}
	if p.Exp != 0 {
		c.Expires = time.Unix(p.Exp, 0).UTC()
		if s.now().After(c.Expires) {
			return Claims{}, ErrTokenExpired
		}
	}
	return c, nil
}

// Links returns the function Pipeline.Links wants: signed unsubscribe and
// manage URLs for one subscriber.
func (s *Signer) Links(baseURL string) func(Subscriber) (string, string) {
	baseURL = strings.TrimRight(baseURL, "/")
	return func(sub Subscriber) (string, string) {
		c := Claims{ListID: sub.Sub.ListID, MemberID: sub.Member.ID}
		c.Purpose = PurposeUnsub
		u := s.Sign(c)
		c.Purpose = PurposeManage
		m := s.Sign(c)
		return baseURL + "/u/" + u, baseURL + "/m/" + m
	}
}
