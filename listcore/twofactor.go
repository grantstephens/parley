package listcore

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
)

// Two-step sign-in is optional and personal: a member may add an authenticator
// app, a hardware security key, or both. Once they have one, the emailed link
// is only the first step; a code from the app (or a recovery code), or a touch
// of the key, finishes the sign-in. Recovery codes exist so a lost phone is an
// inconvenience, not a lockout. A passkey signs in on its own and skips the
// second step, because it is already two things: the device and its unlock.

var (
	// ErrSecondStepRefused is every way a second step can be wrong.
	ErrSecondStepRefused = errors.New("listcore: second step refused")
	// ErrSecondStepLocked means too many wrong tries: the sign-in must start again.
	ErrSecondStepLocked = errors.New("listcore: too many wrong codes")
	// ErrTwoStepAlreadyOn means the authenticator app is already set up.
	ErrTwoStepAlreadyOn = errors.New("listcore: the authenticator app is already set up")
)

const (
	secondStepLifetime     = 10 * time.Minute
	secondStepAttempts     = 5
	secondStepPerMemberPer = 10 // wrong or right tries per member per hour
	maxPendingSignIns      = 2000
)

// TwoStep says which second steps a member has.
type TwoStep struct {
	App          bool
	Keys         int
	RecoveryLeft int
}

// On reports whether signing in by link needs a second step.
func (t TwoStep) On() bool { return t.App || t.Keys > 0 }

// NeedsCodes is true when a second step is on but no recovery code is left.
func (t TwoStep) NeedsCodes() bool { return t.On() && t.RecoveryLeft == 0 }

// TwoFactor runs the second step: enrolment on My account, and the check
// between an emailed link and a session.
type TwoFactor struct {
	Store    Store
	Auth     *Auth
	Passkeys *Passkeys // nil: no security keys, only the app
	Limiter  *Limiter
	Now      func() time.Time
	Log      *slog.Logger
	// BaseURL names the issuer in the authenticator app.
	BaseURL string

	mu      sync.Mutex
	pending map[string]*pendingSignIn
}

type pendingSignIn struct {
	memberID int64
	expires  time.Time
	attempts int
}

// NewTwoFactor wires the service. passkeys may be nil.
func NewTwoFactor(store Store, auth *Auth, passkeys *Passkeys, limiter *Limiter, baseURL string) *TwoFactor {
	return &TwoFactor{Store: store, Auth: auth, Passkeys: passkeys, Limiter: limiter, BaseURL: baseURL, pending: map[string]*pendingSignIn{}}
}

func (t *TwoFactor) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

func (t *TwoFactor) warn(msg string, args ...any) {
	if t.Log != nil {
		t.Log.Warn(msg, args...)
	}
}

// KeysAvailable says whether security keys can be used on this site (they need
// the same https address as passkeys).
func (t *TwoFactor) KeysAvailable() bool { return t.Passkeys != nil }

// Status is what a member has switched on.
func (t *TwoFactor) Status(ctx context.Context, memberID int64) (TwoStep, error) {
	var s TwoStep
	rec, err := t.Store.TOTP(ctx, memberID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return s, err
	}
	s.App = err == nil && rec.Confirmed
	all, err := t.Store.Passkeys(ctx, memberID)
	if err != nil {
		return s, err
	}
	for _, k := range all {
		if k.Kind == KindSecurityKey {
			s.Keys++
		}
	}
	if s.RecoveryLeft, err = t.Store.RecoveryCodesLeft(ctx, memberID); err != nil {
		return s, err
	}
	return s, nil
}

// ---- between the emailed link and the session ----

// BeginSignIn holds a sign-in whose link was good but whose second step is
// still to come. The returned ref goes in a cookie, so only that browser can
// finish it.
func (t *TwoFactor) BeginSignIn(memberID int64) (string, error) {
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.pending) >= maxPendingSignIns {
		for k, v := range t.pending {
			if now.After(v.expires) {
				delete(t.pending, k)
			}
		}
		if len(t.pending) >= maxPendingSignIns {
			return "", ErrPasskeyBusy
		}
	}
	ref := randomString(24)
	t.pending[ref] = &pendingSignIn{memberID: memberID, expires: now.Add(secondStepLifetime)}
	return ref, nil
}

// Waiting returns who is mid-sign-in under this ref, or false.
func (t *TwoFactor) Waiting(ref string) (int64, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	p, ok := t.pending[ref]
	if !ok || t.now().After(p.expires) {
		delete(t.pending, ref)
		return 0, false
	}
	return p.memberID, true
}

// try counts one attempt against the sign-in and the member, and reports
// whether another is allowed. Past the limit the sign-in is dropped.
func (t *TwoFactor) try(ref string) (memberID int64, err error) {
	t.mu.Lock()
	p, ok := t.pending[ref]
	if !ok || t.now().After(p.expires) {
		delete(t.pending, ref)
		t.mu.Unlock()
		return 0, ErrSecondStepRefused
	}
	p.attempts++
	if p.attempts > secondStepAttempts {
		delete(t.pending, ref)
		t.mu.Unlock()
		return 0, ErrSecondStepLocked
	}
	memberID = p.memberID
	t.mu.Unlock()
	if !t.Limiter.Allow("second-step:"+strconv.FormatInt(memberID, 10), secondStepPerMemberPer, time.Hour) {
		return 0, ErrSecondStepLocked
	}
	return memberID, nil
}

func (t *TwoFactor) finish(ctx context.Context, ref string, memberID int64) (string, Session, error) {
	t.mu.Lock()
	delete(t.pending, ref)
	t.mu.Unlock()
	return t.Auth.StartSession(ctx, memberID)
}

// VerifyCode checks what the person typed: a six-digit code from the app, or a
// recovery code. A good one starts the session.
func (t *TwoFactor) VerifyCode(ctx context.Context, ref, typed string) (sessionID string, s Session, err error) {
	memberID, err := t.try(ref)
	if err != nil {
		return "", Session{}, err
	}
	ok, usedRecovery := false, false
	if rec, err := t.Store.TOTP(ctx, memberID); err == nil && rec.Confirmed {
		if step, good := matchTOTP(rec.Secret, typed, t.now(), rec.LastStep); good {
			// UseTOTPStep is the one place a step is spent, so two requests
			// carrying the same code cannot both pass.
			if fresh, err := t.Store.UseTOTPStep(ctx, memberID, step); err != nil {
				return "", Session{}, err
			} else {
				ok = fresh
			}
		}
	} else if err != nil && !errors.Is(err, ErrNotFound) {
		return "", Session{}, err
	}
	if !ok {
		if code, looksRight := normaliseRecoveryCode(typed); looksRight {
			if used, err := t.Store.UseRecoveryCode(ctx, memberID, hashRecoveryCode(code)); err != nil {
				return "", Session{}, err
			} else {
				ok, usedRecovery = used, used
			}
		}
	}
	if !ok {
		return "", Session{}, ErrSecondStepRefused
	}
	if usedRecovery {
		if m, err := t.Store.MemberByID(ctx, memberID); err == nil {
			left, _ := t.Store.RecoveryCodesLeft(ctx, memberID)
			t.notify(ctx, m, "A recovery code was used to sign in",
				"A recovery code was used to sign in to your account. "+codesLeftText(left),
				"If it wasn't you, sign in and turn your two-step sign-in off and on again to make new codes, and tell an organiser.")
		}
	}
	return t.finish(ctx, ref, memberID)
}

func codesLeftText(n int) string {
	switch n {
	case 0:
		return "You have no recovery codes left."
	case 1:
		return "You have 1 recovery code left."
	}
	return "You have " + strconv.Itoa(n) + " recovery codes left."
}

// SecurityKeyChallenge starts the key check for a sign-in in progress.
func (t *TwoFactor) SecurityKeyChallenge(ctx context.Context, ref string) (keyRef string, options *protocol.CredentialAssertion, err error) {
	memberID, ok := t.Waiting(ref)
	if !ok || t.Passkeys == nil {
		return "", nil, ErrSecondStepRefused
	}
	m, err := t.Store.MemberByID(ctx, memberID)
	if err != nil {
		return "", nil, err
	}
	keyRef, options, err = t.Passkeys.BeginSecondStep(ctx, m)
	if errors.Is(err, ErrPasskeyRefused) {
		return "", nil, ErrSecondStepRefused
	}
	return keyRef, options, err
}

// FinishSecurityKey checks the key's answer and, if good, starts the session.
func (t *TwoFactor) FinishSecurityKey(ctx context.Context, ref, keyRef string, body io.Reader) (string, Session, error) {
	memberID, err := t.try(ref)
	if err != nil {
		return "", Session{}, err
	}
	m, err := t.Store.MemberByID(ctx, memberID)
	if err != nil {
		return "", Session{}, err
	}
	if t.Passkeys == nil {
		return "", Session{}, ErrSecondStepRefused
	}
	if err := t.Passkeys.FinishSecondStep(ctx, m, keyRef, body); err != nil {
		if errors.Is(err, ErrPasskeyRefused) {
			return "", Session{}, ErrSecondStepRefused
		}
		return "", Session{}, err
	}
	return t.finish(ctx, ref, memberID)
}

// ---- turning it on and off ----

func (t *TwoFactor) issuer() string {
	if u, err := url.Parse(t.BaseURL); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return "Parley"
}

// StartApp begins setting up an authenticator app. It returns the secret as
// the person types it and the otpauth address for the QR code. Visiting again
// before confirming shows the same secret, so a page left open still works.
func (t *TwoFactor) StartApp(ctx context.Context, m Member) (secretText, uri string, err error) {
	rec, err := t.Store.TOTP(ctx, m.ID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return "", "", err
	}
	if err == nil && rec.Confirmed {
		return "", "", ErrTwoStepAlreadyOn
	}
	secret := rec.Secret
	if errors.Is(err, ErrNotFound) || len(secret) == 0 {
		secret = NewTOTPSecret()
		if err := t.Store.SetTOTP(ctx, m.ID, secret); err != nil {
			return "", "", err
		}
	}
	return TOTPSecretText(secret), TOTPURI(t.issuer(), m.Email, secret), nil
}

// ConfirmApp switches the app on once the first code is right. When this is
// the person's first second step they have no recovery codes yet, so a set is
// made and returned, to be shown once.
func (t *TwoFactor) ConfirmApp(ctx context.Context, m Member, typed string) (recovery []string, err error) {
	if !t.Limiter.Allow("second-step-setup:"+strconv.FormatInt(m.ID, 10), secondStepPerMemberPer, time.Hour) {
		return nil, ErrSecondStepLocked
	}
	rec, err := t.Store.TOTP(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	if rec.Confirmed {
		return nil, ErrTwoStepAlreadyOn
	}
	step, ok := matchTOTP(rec.Secret, typed, t.now(), 0)
	if !ok {
		return nil, ErrSecondStepRefused
	}
	if err := t.Store.ConfirmTOTP(ctx, m.ID, step); err != nil {
		return nil, err
	}
	if left, err := t.Store.RecoveryCodesLeft(ctx, m.ID); err == nil && left == 0 {
		if recovery, err = t.NewRecoveryCodes(ctx, m, false); err != nil {
			return nil, err
		}
	}
	t.notify(ctx, m, "Two-step sign-in was turned on", "An authenticator app was added to your account, so signing in by email link now also asks for a code.",
		"If it wasn't you, sign in and remove it, and tell an organiser.")
	return recovery, nil
}

// RemoveApp turns the authenticator app off. When it was the last second step,
// the recovery codes go with it.
func (t *TwoFactor) RemoveApp(ctx context.Context, m Member) error {
	if err := t.Store.DeleteTOTP(ctx, m.ID); err != nil {
		return err
	}
	return t.afterRemoval(ctx, m, "The authenticator app was removed from your account.")
}

// RemoveKey deletes one of the member's security keys.
func (t *TwoFactor) RemoveKey(ctx context.Context, m Member, id int64) error {
	if t.Passkeys == nil {
		return ErrNotFound
	}
	if err := t.Passkeys.Remove(ctx, m.ID, id, KindSecurityKey); err != nil {
		return err
	}
	return t.afterRemoval(ctx, m, "A security key was removed from your account.")
}

func (t *TwoFactor) afterRemoval(ctx context.Context, m Member, line string) error {
	st, err := t.Status(ctx, m.ID)
	if err != nil {
		return err
	}
	advice := "If it wasn't you, sign in and check My account, and tell an organiser."
	if !st.On() {
		if err := t.Store.ReplaceRecoveryCodes(ctx, m.ID, nil); err != nil {
			return err
		}
		line += " Two-step sign-in is now off."
	}
	t.notify(ctx, m, "Your two-step sign-in changed", line, advice)
	return nil
}

// NewRecoveryCodes makes a fresh set of ten, replacing any old ones, and
// returns them to be shown once. Only their hashes are kept.
func (t *TwoFactor) NewRecoveryCodes(ctx context.Context, m Member, announce bool) ([]string, error) {
	st, err := t.Status(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	if !st.On() {
		return nil, ErrNotFound
	}
	codes, hashes := newRecoveryCodes()
	if err := t.Store.ReplaceRecoveryCodes(ctx, m.ID, hashes); err != nil {
		return nil, err
	}
	if announce {
		t.notify(ctx, m, "New recovery codes were made", "A new set of recovery codes was made for your account, and the old ones stopped working.",
			"If it wasn't you, sign in and check My account, and tell an organiser.")
	}
	return codes, nil
}

// Reset removes every second step from someone's account, for when they have
// lost their phone and their recovery codes. Only an owner may ask for it, and
// the person is told.
func (t *TwoFactor) Reset(ctx context.Context, m Member) error {
	if err := t.Store.ResetTwoStep(ctx, m.ID); err != nil {
		return err
	}
	t.notify(ctx, m, "Your two-step sign-in was reset", "An organiser reset the two-step sign-in on your account, so your emailed link now signs you in on its own.",
		"Add it again from My account when you are ready. If you didn't ask for this, tell an organiser.")
	return nil
}

func (t *TwoFactor) notify(ctx context.Context, m Member, subject, line, advice string) {
	from, _, live, err := t.Auth.liveMembership(ctx, m.ID)
	if err != nil || !live {
		return
	}
	t.Auth.dispatch(ctx, securityNotice(from, m.Email, "twostep-"+randomString(12), t.Auth.BaseURL, subject, line, advice))
}
