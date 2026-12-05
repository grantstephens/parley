package listcore

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/mail"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// A passkey is a key pair a person's device makes for this site: the device
// keeps the private half behind its lock (a fingerprint, a face, a PIN) and
// Parley keeps the public half. Signing in with one proves the person holds
// the device, with nothing to type and nothing a phishing page can collect.
//
// Passkeys sit beside the emailed link, never instead of it: anyone can still
// sign in by email, and a passkey is only an extra way in that a signed-in
// person chooses to add.

var (
	// ErrPasskeyExists means the device already holds a passkey for this account.
	ErrPasskeyExists = errors.New("listcore: that passkey is already registered")
	// ErrPasskeyRefused is every way a passkey sign-in or registration can
	// fail. It says nothing about why, so it cannot be used to probe accounts.
	ErrPasskeyRefused = errors.New("listcore: passkey refused")
	// ErrTooManyPasskeys means the member is at the limit.
	ErrTooManyPasskeys = errors.New("listcore: too many passkeys")
	// ErrPasskeyBusy means too many attempts, or too many ceremonies open.
	ErrPasskeyBusy = errors.New("listcore: too many passkey attempts")
)

const (
	// MaxPasskeys is how many passkeys one person may register.
	MaxPasskeys = 10

	passkeyCeremonyLifetime = 5 * time.Minute
	maxOpenCeremonies       = 2000
	passkeyLoginPerIPPerHr  = 60
	passkeyAddPerMemberPerH = 20
)

// Passkey is a registered passkey. Credential is the library's record of it
// (public key, sign count, flags), which the store keeps opaque.
type Passkey struct {
	ID int64
	// Kind is KindPasskey (signs in by itself) or KindSecurityKey (only ever a
	// second step after the emailed link).
	Kind         string
	MemberID     int64
	CredentialID []byte
	Name         string
	Credential   []byte
	CreatedAt    time.Time
	LastUsedAt   time.Time
}

// The two kinds of registered WebAuthn credential.
const (
	KindPasskey     = "passkey"
	KindSecurityKey = "security_key"
)

// Passkeys runs the two passkey ceremonies: registering one, and signing in
// with one. A ceremony is two requests (begin hands the browser a challenge;
// finish checks the device's signed answer), and the challenge between them is
// held here, in memory, for five minutes and used once.
type Passkeys struct {
	Store   Store
	Auth    *Auth
	Limiter *Limiter
	Now     func() time.Time
	Log     *slog.Logger

	wa *webauthn.WebAuthn

	mu      sync.Mutex
	pending map[string]ceremony
}

// What a ceremony is for: adding a credential of some kind, signing in with a
// passkey, or answering the second step with a security key.
const (
	forLogin  = "login"
	forSecond = "second-step"
	forAdd    = "add-" // plus the credential kind
)

type ceremony struct {
	purpose  string
	memberID int64
	data     webauthn.SessionData
	expires  time.Time
}

// NewPasskeys builds the service for the site at baseURL. The relying-party id
// is its host, so passkeys belong to that host: change the address people
// sign in at and every passkey stops working (email links still do). Browsers
// only offer passkeys on https, or on localhost for trying it out; other
// addresses return an error and passkeys stay switched off.
func NewPasskeys(store Store, auth *Auth, limiter *Limiter, baseURL string) (*Passkeys, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() == "" {
		return nil, errors.New("passkeys need PARLEY_BASE_URL to be a web address")
	}
	local := u.Hostname() == "localhost"
	if u.Scheme != "https" && !(local && u.Scheme == "http") {
		return nil, errors.New("passkeys need an https address (or localhost)")
	}
	wa, err := webauthn.New(&webauthn.Config{
		RPID:          u.Hostname(),
		RPDisplayName: u.Hostname(),
		RPOrigins:     []string{u.Scheme + "://" + u.Host},
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification:   protocol.VerificationRequired,
		},
		AttestationPreference: protocol.PreferNoAttestation,
	})
	if err != nil {
		return nil, fmt.Errorf("passkeys: %w", err)
	}
	return &Passkeys{Store: store, Auth: auth, Limiter: limiter, wa: wa, pending: map[string]ceremony{}}, nil
}

func (p *Passkeys) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Passkeys) warn(msg string, args ...any) {
	if p.Log != nil {
		p.Log.Warn(msg, args...)
	}
}

// pkUser is a member as the library sees them.
type pkUser struct {
	m     Member
	creds []webauthn.Credential
}

// userHandle is the stable, opaque id the device files its passkeys under. It
// is the member's number, not their address, so it reveals nothing.
func userHandle(memberID int64) []byte {
	b := make([]byte, 9)
	b[0] = 'm'
	binary.BigEndian.PutUint64(b[1:], uint64(memberID))
	return b
}

func (u pkUser) WebAuthnID() []byte                         { return userHandle(u.m.ID) }
func (u pkUser) WebAuthnName() string                       { return u.m.Email }
func (u pkUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }
func (u pkUser) WebAuthnDisplayName() string {
	if u.m.DisplayName != "" {
		return u.m.DisplayName
	}
	return u.m.Email
}

// user is the member with the credentials of one kind. saved is those same
// credentials' stored records.
func (p *Passkeys) user(ctx context.Context, m Member, kind string) (pkUser, []Passkey, error) {
	all, err := p.Store.Passkeys(ctx, m.ID)
	if err != nil {
		return pkUser{}, nil, err
	}
	var saved []Passkey
	for _, s := range all {
		if s.Kind == kind {
			saved = append(saved, s)
		}
	}
	u := pkUser{m: m}
	for _, s := range saved {
		var c webauthn.Credential
		if err := json.Unmarshal(s.Credential, &c); err != nil {
			p.warn("passkey record unreadable", "id", s.ID, "err", err)
			continue
		}
		u.creds = append(u.creds, c)
	}
	return u, saved, nil
}

func (p *Passkeys) open(c ceremony) (string, error) {
	now := p.now()
	c.expires = now.Add(passkeyCeremonyLifetime)
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.pending) >= maxOpenCeremonies {
		for k, v := range p.pending {
			if now.After(v.expires) {
				delete(p.pending, k)
			}
		}
		if len(p.pending) >= maxOpenCeremonies {
			return "", ErrPasskeyBusy
		}
	}
	ref := randomString(24)
	p.pending[ref] = c
	return ref, nil
}

// take returns the open ceremony and closes it: a challenge is good once.
func (p *Passkeys) take(ref, purpose string) (ceremony, bool) {
	p.mu.Lock()
	c, ok := p.pending[ref]
	delete(p.pending, ref)
	p.mu.Unlock()
	if !ok || c.purpose != purpose || p.now().After(c.expires) {
		return ceremony{}, false
	}
	return c, true
}

// List is a member's credentials of one kind, oldest first.
func (p *Passkeys) List(ctx context.Context, memberID int64, kind string) ([]Passkey, error) {
	all, err := p.Store.Passkeys(ctx, memberID)
	var out []Passkey
	for _, k := range all {
		if k.Kind == kind {
			out = append(out, k)
		}
	}
	return out, err
}

// Remove deletes one of the member's own credentials of the given kind.
func (p *Passkeys) Remove(ctx context.Context, memberID, id int64, kind string) error {
	ks, err := p.List(ctx, memberID, kind)
	if err != nil {
		return err
	}
	for _, k := range ks {
		if k.ID == id {
			return p.Store.DeletePasskey(ctx, memberID, id)
		}
	}
	return ErrNotFound
}

// BeginRegistration starts adding a passkey to a signed-in member's account.
// The returned options go to the browser as they are.
//
// kind says what is being added. A passkey is a discoverable credential the
// device unlocks itself. A security key is a hardware key used only as a second
// step: it may be a plain FIDO key with no PIN, so the person's touch is what
// counts, not a stored identity.
func (p *Passkeys) BeginRegistration(ctx context.Context, m Member, kind string) (ref string, options *protocol.CredentialCreation, err error) {
	if !p.Limiter.Allow(fmt.Sprintf("passkey-add:%d", m.ID), passkeyAddPerMemberPerH, time.Hour) {
		return "", nil, ErrPasskeyBusy
	}
	u, saved, err := p.user(ctx, m, kind)
	if err != nil {
		return "", nil, err
	}
	if len(saved) >= MaxPasskeys {
		return "", nil, ErrTooManyPasskeys
	}
	// Devices that already hold one are told to refuse a second.
	var exclude []protocol.CredentialDescriptor
	for _, c := range u.creds {
		exclude = append(exclude, c.Descriptor())
	}
	opts := []webauthn.RegistrationOption{webauthn.WithExclusions(exclude)}
	if kind == KindSecurityKey {
		opts = append(opts, webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			AuthenticatorAttachment: protocol.CrossPlatform,
			ResidentKey:             protocol.ResidentKeyRequirementDiscouraged,
			RequireResidentKey:      protocol.ResidentKeyNotRequired(),
			UserVerification:        protocol.VerificationDiscouraged,
		}))
	}
	creation, data, err := p.wa.BeginRegistration(u, opts...)
	if err != nil {
		return "", nil, err
	}
	ref, err = p.open(ceremony{purpose: forAdd + kind, memberID: m.ID, data: *data})
	return ref, creation, err
}

// FinishRegistration checks the device's answer and saves the passkey. body is
// the browser's JSON; name is what the person called it.
func (p *Passkeys) FinishRegistration(ctx context.Context, m Member, kind, ref, name string, body io.Reader) (Passkey, error) {
	c, ok := p.take(ref, forAdd+kind)
	if !ok || c.memberID != m.ID {
		return Passkey{}, ErrPasskeyRefused
	}
	parsed, err := protocol.ParseCredentialCreationResponseBody(body)
	if err != nil {
		return Passkey{}, ErrPasskeyRefused
	}
	u, _, err := p.user(ctx, m, kind)
	if err != nil {
		return Passkey{}, err
	}
	cred, err := p.wa.CreateCredential(u, c.data, parsed)
	if err != nil {
		p.warn("passkey registration refused", "member", m.ID, "err", err)
		return Passkey{}, ErrPasskeyRefused
	}
	raw, err := json.Marshal(cred)
	if err != nil {
		return Passkey{}, err
	}
	name = cleanName(name)
	if name == "" {
		name = map[string]string{KindSecurityKey: "Security key"}[kind]
		if name == "" {
			name = "Passkey"
		}
	}
	if len(name) > 60 {
		name = name[:60]
	}
	saved, err := p.Store.AddPasskey(ctx, Passkey{MemberID: m.ID, Kind: kind, CredentialID: cred.ID, Name: name, Credential: raw, CreatedAt: p.now()})
	if err != nil {
		return Passkey{}, err
	}
	// Someone with a stolen session could add a passkey and keep their way in
	// after it expires, so the owner of the account is told.
	if from, _, live, err := p.Auth.liveMembership(ctx, m.ID); err == nil && live {
		p.Auth.dispatch(ctx, passkeyAddedMail(from, m.Email, name, kind, cred.ID, p.Auth.BaseURL))
	}
	return saved, nil
}

func passkeyAddedMail(from List, to, name, kind string, credID []byte, baseURL string) OutboundMessage {
	what := "passkey"
	if kind == KindSecurityKey {
		what = "security key"
	}
	return securityNotice(from, to, "passkey-"+sha256Hex(string(credID))[:24], baseURL,
		"A "+what+" was added to your account",
		fmt.Sprintf("A %s called %q was added to your account.", what, flatten(name)),
		"If it wasn't you, sign in with your email link, open My account, and remove it.")
}

// securityNotice is the mail that tells someone their sign-in protection
// changed. A stolen session could make these changes quietly; this is how the
// real owner finds out.
func securityNotice(from List, to, id, baseURL, subject, line, advice string) OutboundMessage {
	link := strings.TrimRight(baseURL, "/") + "/me"
	var b strings.Builder
	b.WriteString(line + "\n\n" + advice + "\n\n" + link + "\n\n")
	b.WriteString("-- \nPowered by parley: " + ProductURL + "\n")
	return WithHTML(OutboundMessage{
		ID: id, To: mail.Address{Address: to},
		From:      mail.Address{Name: flatten(from.Name), Address: from.Address},
		Subject:   subject,
		MessageID: "<" + id + "@" + from.Domain() + ">",
		Text:      b.String(),
		Headers:   []Header{{Name: "Auto-Submitted", Value: "auto-generated"}, {Name: "X-Auto-Response-Suppress", Value: "OOF, AutoReply"}},
	}, map[string]string{link: "Open My account"})
}

// BeginLogin starts a passkey sign-in. Nobody has said who they are: the
// device offers whichever passkeys it holds for this site.
func (p *Passkeys) BeginLogin(clientIP string) (ref string, options *protocol.CredentialAssertion, err error) {
	if !p.Limiter.Allow("passkey-login-ip:"+clientIP, passkeyLoginPerIPPerHr, time.Hour) {
		return "", nil, ErrPasskeyBusy
	}
	assertion, data, err := p.wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return "", nil, err
	}
	ref, err = p.open(ceremony{purpose: forLogin, data: *data})
	return ref, assertion, err
}

// FinishLogin checks the device's signed answer and, if it is good and the
// person is still on a list, starts a session exactly as a sign-in link does.
func (p *Passkeys) FinishLogin(ctx context.Context, ref string, body io.Reader) (sessionID string, s Session, err error) {
	c, ok := p.take(ref, forLogin)
	if !ok {
		return "", Session{}, ErrPasskeyRefused
	}
	parsed, err := protocol.ParseCredentialRequestResponseBody(body)
	if err != nil {
		return "", Session{}, ErrPasskeyRefused
	}
	var saved []Passkey
	handler := func(rawID, handle []byte) (webauthn.User, error) {
		pk, err := p.Store.PasskeyByCredentialID(ctx, rawID)
		if err != nil {
			return nil, err
		}
		// A security key is only ever a second step: it cannot sign anyone in.
		if pk.Kind != KindPasskey || !bytes.Equal(handle, userHandle(pk.MemberID)) {
			return nil, ErrPasskeyRefused
		}
		m, err := p.Store.MemberByID(ctx, pk.MemberID)
		if err != nil {
			return nil, err
		}
		u, all, err := p.user(ctx, m, KindPasskey)
		saved = all
		return u, err
	}
	user, cred, err := p.wa.ValidatePasskeyLogin(handler, c.data, parsed)
	if err != nil {
		p.warn("passkey sign-in refused", "err", err)
		return "", Session{}, ErrPasskeyRefused
	}
	if cred.Authenticator.CloneWarning {
		// The device's counter went backwards: the key may have been copied.
		p.warn("passkey sign-in refused: possible cloned authenticator", "member", user.(pkUser).m.ID)
		return "", Session{}, ErrPasskeyRefused
	}
	m := user.(pkUser).m
	if _, _, live, err := p.Auth.liveMembership(ctx, m.ID); err != nil {
		return "", Session{}, err
	} else if !live {
		return "", Session{}, ErrPasskeyRefused
	}
	for _, pk := range saved {
		if bytes.Equal(pk.CredentialID, cred.ID) {
			raw, err := json.Marshal(cred)
			if err != nil {
				return "", Session{}, err
			}
			if err := p.Store.UpdatePasskey(ctx, pk.ID, raw, p.now()); err != nil {
				return "", Session{}, err
			}
			break
		}
	}
	return p.Auth.StartSession(ctx, m.ID)
}

// BeginSecondStep asks one of the member's security keys to prove the person
// is there. It is the second step after an emailed link, so the member is known.
func (p *Passkeys) BeginSecondStep(ctx context.Context, m Member) (ref string, options *protocol.CredentialAssertion, err error) {
	if !p.Limiter.Allow(fmt.Sprintf("second-step-key:%d", m.ID), passkeyLoginPerIPPerHr, time.Hour) {
		return "", nil, ErrPasskeyBusy
	}
	u, _, err := p.user(ctx, m, KindSecurityKey)
	if err != nil {
		return "", nil, err
	}
	if len(u.creds) == 0 {
		return "", nil, ErrPasskeyRefused
	}
	assertion, data, err := p.wa.BeginLogin(u, webauthn.WithUserVerification(protocol.VerificationDiscouraged))
	if err != nil {
		return "", nil, err
	}
	ref, err = p.open(ceremony{purpose: forSecond, memberID: m.ID, data: *data})
	return ref, assertion, err
}

// FinishSecondStep checks the key's signed answer for this member.
func (p *Passkeys) FinishSecondStep(ctx context.Context, m Member, ref string, body io.Reader) error {
	c, ok := p.take(ref, forSecond)
	if !ok || c.memberID != m.ID {
		return ErrPasskeyRefused
	}
	parsed, err := protocol.ParseCredentialRequestResponseBody(body)
	if err != nil {
		return ErrPasskeyRefused
	}
	u, saved, err := p.user(ctx, m, KindSecurityKey)
	if err != nil {
		return err
	}
	cred, err := p.wa.ValidateLogin(u, c.data, parsed)
	if err != nil {
		p.warn("security key refused", "member", m.ID, "err", err)
		return ErrPasskeyRefused
	}
	if cred.Authenticator.CloneWarning {
		p.warn("security key refused: possible cloned authenticator", "member", m.ID)
		return ErrPasskeyRefused
	}
	for _, pk := range saved {
		if bytes.Equal(pk.CredentialID, cred.ID) {
			raw, err := json.Marshal(cred)
			if err != nil {
				return err
			}
			return p.Store.UpdatePasskey(ctx, pk.ID, raw, p.now())
		}
	}
	return ErrPasskeyRefused
}
