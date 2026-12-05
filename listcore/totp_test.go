package listcore

import (
	"strings"
	"testing"
	"time"
)

// RFC 6238 appendix B, SHA-1, secret "12345678901234567890". The RFC lists
// eight-digit codes; ours are the last six digits of the same values.
func TestTOTPMatchesRFC6238(t *testing.T) {
	secret := []byte("12345678901234567890")
	for _, c := range []struct {
		unix int64
		want string
	}{
		{59, "287082"}, {1111111109, "081804"}, {1111111111, "050471"},
		{1234567890, "005924"}, {2000000000, "279037"}, {20000000000, "353130"},
	} {
		if got := totpCode(secret, c.unix/30); got != c.want {
			t.Errorf("T=%d: got %s, want %s", c.unix, got, c.want)
		}
	}
}

func TestTOTPAcceptsOneStepOfClockDriftAndNeverTheSameStepTwice(t *testing.T) {
	secret := []byte("12345678901234567890")
	now := time.Unix(1234567890, 0)
	cur := totpStep(now)
	for _, c := range []struct {
		name string
		step int64
		ok   bool
	}{
		{"this step", cur, true}, {"the one before", cur - 1, true}, {"the one after", cur + 1, true},
		{"two steps back", cur - 2, false}, {"two steps ahead", cur + 2, false},
	} {
		_, ok := matchTOTP(secret, totpCode(secret, c.step), now, 0)
		if ok != c.ok {
			t.Errorf("%s: accepted=%v, want %v", c.name, ok, c.ok)
		}
	}
	step, ok := matchTOTP(secret, totpCode(secret, cur), now, 0)
	if !ok || step != cur {
		t.Fatalf("step = %d %v", step, ok)
	}
	// Once that step is spent it is not accepted again, nor any older one.
	if _, ok := matchTOTP(secret, totpCode(secret, cur), now, cur); ok {
		t.Error("a code was accepted twice")
	}
	if _, ok := matchTOTP(secret, totpCode(secret, cur-1), now, cur); ok {
		t.Error("an older step was accepted after a newer one was used")
	}
	// Spaces and dashes in what was typed do not matter; wrong length or letters do.
	spaced := totpCode(secret, cur)
	spaced = spaced[:3] + " " + spaced[3:]
	if _, ok := matchTOTP(secret, spaced, now, 0); !ok {
		t.Error("a code typed with a space was refused")
	}
	for _, bad := range []string{"", "12345", "1234567", "abcdef", "000000"} {
		if _, ok := matchTOTP(secret, bad, now, 0); ok && bad != totpCode(secret, cur) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestTOTPProvisioningURIIsWhatAppsExpect(t *testing.T) {
	u := TOTPURI("lists.example.org", "a.b+c@example.org", []byte("12345678901234567890"))
	for _, want := range []string{"otpauth://totp/lists.example.org:a.b+c@example.org?", "secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ",
		"issuer=lists.example.org", "algorithm=SHA1", "digits=6", "period=30"} {
		if !strings.Contains(u, want) {
			t.Errorf("URI lacks %q: %s", want, u)
		}
	}
	if got := TOTPSecretText([]byte("12345678901234567890")); got != "GEZD GNBV GY3T QOJQ GEZD GNBV GY3T QOJQ" {
		t.Errorf("typed secret = %q", got)
	}
}

func TestRecoveryCodesAreLongDistinctAndOnlyHashedForStorage(t *testing.T) {
	codes, hashes := newRecoveryCodes()
	if len(codes) != 10 || len(hashes) != 10 {
		t.Fatalf("%d codes, %d hashes", len(codes), len(hashes))
	}
	seen := map[string]bool{}
	for i, c := range codes {
		if len(c) != 19 || strings.Count(c, "-") != 3 {
			t.Fatalf("code %q is not four groups of four", c)
		}
		n, ok := normaliseRecoveryCode(c)
		if !ok || hashRecoveryCode(n) != hashes[i] {
			t.Fatalf("code %q does not hash to its stored value", c)
		}
		if strings.Contains(hashes[i], strings.ReplaceAll(c, "-", "")) || seen[c] {
			t.Fatalf("code %q leaked into its hash or repeats", c)
		}
		seen[c] = true
	}
	// Typed any which way, a code still reads as itself.
	n1, _ := normaliseRecoveryCode(codes[0])
	n2, ok := normaliseRecoveryCode(" " + strings.ToUpper(codes[0]) + " ")
	if !ok || n1 != n2 {
		t.Error("case and spaces should not matter")
	}
	for _, bad := range []string{"", "abcd-efgh", "0000-0000-0000-0000", "abcd-efgh-ijkl-mnop-qrst"} {
		if _, ok := normaliseRecoveryCode(bad); ok {
			t.Errorf("%q read as a code", bad)
		}
	}
}
