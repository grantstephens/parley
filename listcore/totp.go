package listcore

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// An authenticator app (Google Authenticator, Aegis, 1Password and the like)
// shows a six-digit code that changes every 30 seconds. It is RFC 6238 over
// RFC 4226 with SHA-1, six digits and a 30-second step: the one combination
// every app supports.

// TOTPRecord is a member's authenticator app. Confirmed is false while setup
// is still waiting for the first code.
type TOTPRecord struct {
	MemberID  int64
	Secret    []byte
	Confirmed bool
	// LastStep is the newest time step already accepted.
	LastStep int64
}

const (
	totpPeriod = 30
	totpDigits = 6
	// totpSkew is how many steps either side of now are accepted, for clocks
	// that are a little out.
	totpSkew = 1
)

// NewTOTPSecret makes a 160-bit secret, the size RFC 4226 recommends.
func NewTOTPSecret() []byte {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		panic(err) // no entropy: nothing safe to do
	}
	return b
}

// TOTPSecretText is the secret as the apps want it typed: base32, in groups.
func TOTPSecretText(secret []byte) string {
	s := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret)
	var parts []string
	for len(s) > 4 {
		parts, s = append(parts, s[:4]), s[4:]
	}
	return strings.Join(append(parts, s), " ")
}

// TOTPURI is what the QR code carries: the otpauth address apps scan.
func TOTPURI(issuer, account string, secret []byte) string {
	label := url.PathEscape(issuer + ":" + account)
	q := url.Values{}
	q.Set("secret", base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret))
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", fmt.Sprint(totpDigits))
	q.Set("period", fmt.Sprint(totpPeriod))
	return "otpauth://totp/" + label + "?" + q.Encode()
}

// totpStep is the time step a moment falls in.
func totpStep(t time.Time) int64 { return t.Unix() / totpPeriod }

// totpCode is the code for one time step (RFC 4226 section 5.3).
func totpCode(secret []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	mac := hmac.New(sha1.New, secret)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	n := (uint32(sum[off])&0x7f)<<24 | uint32(sum[off+1])<<16 | uint32(sum[off+2])<<8 | uint32(sum[off+3])
	var mod uint32 = 1
	for i := 0; i < totpDigits; i++ {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", totpDigits, n%mod)
}

// matchTOTP finds which time step, if any, the typed code is right for. Spaces
// and dashes are ignored. A step at or before lastStep is never accepted, so a
// code cannot be used twice. It does not touch the store.
func matchTOTP(secret []byte, typed string, now time.Time, lastStep int64) (int64, bool) {
	typed = strings.NewReplacer(" ", "", "-", "").Replace(typed)
	if len(typed) != totpDigits {
		return 0, false
	}
	cur := totpStep(now)
	found, ok := int64(0), false
	for step := cur - totpSkew; step <= cur+totpSkew; step++ {
		// Every candidate is compared, so the time taken does not say which.
		if subtle.ConstantTimeCompare([]byte(typed), []byte(totpCode(secret, step))) == 1 && step > lastStep {
			found, ok = step, true
		}
	}
	return found, ok
}

const recoveryCodeCount = 10

var recoveryAlphabet = base32.StdEncoding.WithPadding(base32.NoPadding)

// newRecoveryCodes makes a fresh set: 80 random bits each, shown as four
// groups of four. The text is what the person keeps; only hashes are stored.
func newRecoveryCodes() (codes, hashes []string) {
	for i := 0; i < recoveryCodeCount; i++ {
		b := make([]byte, 10)
		if _, err := rand.Read(b); err != nil {
			panic(err)
		}
		raw := strings.ToLower(recoveryAlphabet.EncodeToString(b)) // 16 characters
		codes = append(codes, raw[0:4]+"-"+raw[4:8]+"-"+raw[8:12]+"-"+raw[12:16])
		hashes = append(hashes, hashRecoveryCode(raw))
	}
	return codes, hashes
}

// normaliseRecoveryCode drops spacing, dashes and case, so a code can be typed
// the way it was read. It reports whether what is left could be a code.
func normaliseRecoveryCode(s string) (string, bool) {
	s = strings.ToLower(strings.NewReplacer(" ", "", "-", "").Replace(s))
	if len(s) != 16 {
		return "", false
	}
	for _, r := range s {
		if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyz234567", r) {
			return "", false
		}
	}
	return s, true
}

func hashRecoveryCode(normalised string) string {
	sum := sha256.Sum256([]byte("parley recovery code v1:" + normalised))
	return hex.EncodeToString(sum[:])
}
