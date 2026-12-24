package listcore

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func testKey(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

func newTestSigner(t *testing.T, now *time.Time, prev ...[]byte) *Signer {
	t.Helper()
	s, err := NewSigner(testKey(1), prev, func() time.Time { return *now })
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestTokenRoundTripsEachPurpose(t *testing.T) {
	now := t0
	s := newTestSigner(t, &now)
	for _, p := range []Purpose{PurposeConfirm, PurposeUnsub, PurposeManage} {
		tok := s.Sign(Claims{Purpose: p, ListID: 7, MemberID: 9, Email: "a@b.example", Name: "Ann", Origin: "https://club.example.org"})
		got, err := s.Verify(tok, p)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		if got.Purpose != p || got.ListID != 7 || got.MemberID != 9 || got.Email != "a@b.example" || got.Name != "Ann" || got.Origin != "https://club.example.org" || !got.IssuedAt.Equal(t0) {
			t.Errorf("%s: %+v", p, got)
		}
	}
}

func TestTokenWrongPurposeIsRejected(t *testing.T) {
	now := t0
	s := newTestSigner(t, &now)
	tok := s.Sign(Claims{Purpose: PurposeUnsub, ListID: 1, MemberID: 2})
	if _, err := s.Verify(tok, PurposeManage); !errors.Is(err, ErrTokenPurpose) {
		t.Fatalf("err = %v", err)
	}
}

func TestTokenTamperingIsRejected(t *testing.T) {
	now := t0
	s := newTestSigner(t, &now)
	tok := s.Sign(Claims{Purpose: PurposeUnsub, ListID: 1, MemberID: 2})
	// Flip each character in turn: nothing may verify.
	for i := range tok {
		b := []byte(tok)
		if b[i] == 'A' {
			b[i] = 'B'
		} else {
			b[i] = 'A'
		}
		if string(b) == tok {
			continue
		}
		if _, err := s.Verify(string(b), PurposeUnsub); err == nil {
			t.Fatalf("tampered token at %d verified", i)
		}
	}
}

func TestTokenMalformedInputs(t *testing.T) {
	now := t0
	s := newTestSigner(t, &now)
	for _, tok := range []string{"", ".", "abc", "a.b", "!!!.???", strings.Repeat("a", 5000), "x.y.z"} {
		if _, err := s.Verify(tok, PurposeUnsub); !errors.Is(err, ErrTokenMalformed) && !errors.Is(err, ErrTokenSignature) {
			t.Errorf("%q: err = %v", tok, err)
		}
	}
	if _, err := s.Verify(strings.Repeat("a", 5000), PurposeUnsub); !errors.Is(err, ErrTokenMalformed) {
		t.Errorf("oversize err = %v", err)
	}
}

func TestTokenLifetimes(t *testing.T) {
	now := t0
	s := newTestSigner(t, &now)
	confirm := s.Sign(Claims{Purpose: PurposeConfirm, ListID: 1, Email: "a@b.example"})
	unsub := s.Sign(Claims{Purpose: PurposeUnsub, ListID: 1, MemberID: 2})
	manage := s.Sign(Claims{Purpose: PurposeManage, ListID: 1, MemberID: 2})

	now = t0.Add(48 * time.Hour)
	if _, err := s.Verify(confirm, PurposeConfirm); err != nil {
		t.Errorf("confirm at exactly 48h: %v", err)
	}
	now = t0.Add(48*time.Hour + time.Second)
	if _, err := s.Verify(confirm, PurposeConfirm); !errors.Is(err, ErrTokenExpired) {
		t.Errorf("confirm after 48h: %v", err)
	}
	now = t0.Add(91 * 24 * time.Hour)
	if _, err := s.Verify(manage, PurposeManage); !errors.Is(err, ErrTokenExpired) {
		t.Errorf("manage after 91d: %v", err)
	}
	now = t0.Add(10 * 365 * 24 * time.Hour)
	if _, err := s.Verify(unsub, PurposeUnsub); err != nil {
		t.Errorf("unsub after 10 years: %v", err)
	}
}

func TestPreviousKeyVerifiesButUnknownKeyDoesNot(t *testing.T) {
	now := t0
	old, _ := NewSigner(testKey(7), nil, func() time.Time { return now })
	tok := old.Sign(Claims{Purpose: PurposeUnsub, ListID: 1, MemberID: 2})

	rotated := newTestSigner(t, &now, testKey(7))
	if _, err := rotated.Verify(tok, PurposeUnsub); err != nil {
		t.Errorf("previous key: %v", err)
	}
	stranger := newTestSigner(t, &now, testKey(8))
	if _, err := stranger.Verify(tok, PurposeUnsub); !errors.Is(err, ErrTokenSignature) {
		t.Errorf("unknown key: %v", err)
	}
	// New tokens are always signed with the current key.
	fresh := rotated.Sign(Claims{Purpose: PurposeUnsub, ListID: 1, MemberID: 2})
	if _, err := old.Verify(fresh, PurposeUnsub); err == nil {
		t.Error("token signed with the new key verified under the old one")
	}
}

func TestSignerRejectsShortKeys(t *testing.T) {
	if _, err := NewSigner(make([]byte, 31), nil, nil); err == nil {
		t.Error("31-byte key accepted")
	}
	if _, err := NewSigner(testKey(1), [][]byte{make([]byte, 5)}, nil); err == nil {
		t.Error("short previous key accepted")
	}
}

func TestLinksVerifyForTheRightPurposes(t *testing.T) {
	now := t0
	s := newTestSigner(t, &now)
	unsub, manage := s.Links("https://lists.example.org")(Subscriber{
		Member: Member{ID: 9}, Sub: Subscription{ListID: 7},
	})
	if !strings.HasPrefix(unsub, "https://lists.example.org/u/") || !strings.HasPrefix(manage, "https://lists.example.org/m/") {
		t.Fatalf("%q %q", unsub, manage)
	}
	c, err := s.Verify(strings.TrimPrefix(unsub, "https://lists.example.org/u/"), PurposeUnsub)
	if err != nil || c.ListID != 7 || c.MemberID != 9 {
		t.Errorf("unsub: %+v %v", c, err)
	}
	c, err = s.Verify(strings.TrimPrefix(manage, "https://lists.example.org/m/"), PurposeManage)
	if err != nil || c.ListID != 7 || c.MemberID != 9 {
		t.Errorf("manage: %+v %v", c, err)
	}
}

// A shadow run id must never make a confirm link too long to open.
func TestSignDropsRunRatherThanOverflow(t *testing.T) {
	s, err := NewSigner(bytes.Repeat([]byte{1}, 32), nil, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	for n := 400; n < 700; n++ {
		c := Claims{Purpose: PurposeConfirm, Email: strings.Repeat("a", n)}
		if _, err := s.Verify(s.Sign(c), PurposeConfirm); err != nil {
			return // too long even without a run
		}
		c.Run = strings.Repeat("r", 64)
		if _, err := s.Verify(s.Sign(c), PurposeConfirm); err != nil {
			t.Fatalf("length %d: %v", n, err)
		}
	}
}
