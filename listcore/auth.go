package listcore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"strings"
	"sync"
	"time"
)

// ErrForbidden means the person is signed in but may not do this. Pages show
// the same "not found" as for a list that does not exist.
var ErrForbidden = errors.New("listcore: not allowed")

// ErrNotSignedIn means there is no valid session.
var ErrNotSignedIn = errors.New("listcore: not signed in")

const (
	loginLifetime   = 15 * time.Minute
	altLifetime     = 48 * time.Hour
	SessionLifetime = 14 * 24 * time.Hour

	loginPerIPPerHour      = 10
	loginPerAddressPerHour = 3
)

// Level is how much a person may do on a list.
type Level int

const (
	LevelMember Level = iota + 1
	LevelModerator
	LevelOwner
)

// Auth is magic-link sign-in, sessions and who may do what. A sign-in link
// shows a button page on GET and signs in only on POST, so a mail scanner
// that opens links cannot use one; links are single-use and last 15 minutes;
// a link for an owner or moderator also needs the browser that asked for it.
type Auth struct {
	Store   Store
	Sender  Sender
	Signer  *Signer
	Limiter *Limiter
	Now     func() time.Time
	BaseURL string
	Log     *slog.Logger
	// Async sends the sign-in mail in the background so the response time
	// does not reveal whether the address belongs to a member.
	Async bool

	wg sync.WaitGroup
}

func (a *Auth) Wait() { a.wg.Wait() }

func (a *Auth) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *Auth) warn(msg string, args ...any) {
	if a.Log != nil {
		a.Log.Warn(msg, args...)
	}
}

func randomString(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // no entropy: nothing safe to do
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// NewBindCookie returns a fresh random browser-binding value for the handler
// to set as a cookie before calling RequestLogin.
func NewBindCookie() string { return randomString(24) }

// LoginRequest is the sign-in form. BindCookie is the value the handler just
// set in the visitor's browser.
type LoginRequest struct {
	Email, ClientIP, BindCookie string
}

// RequestLogin sends a sign-in link if the address belongs to a member with a
// live membership. It returns nothing: the page is the same either way.
func (a *Auth) RequestLogin(ctx context.Context, r LoginRequest) {
	ipOK := a.Limiter.Allow("login-ip:"+r.ClientIP, loginPerIPPerHour, time.Hour)
	email, ok := parseAddress(r.Email)
	if !ok || !ipOK || r.BindCookie == "" {
		return
	}
	if !a.Limiter.Allow("login-addr:"+strings.ToLower(email), loginPerAddressPerHour, time.Hour) {
		return
	}
	m, err := a.Store.MemberByEmail(ctx, email)
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			a.warn("login: lookup failed", "err", err)
		}
		return
	}
	from, staff, live, err := a.liveMembership(ctx, m.ID)
	if err != nil {
		a.warn("login: memberships failed", "err", err)
		return
	}
	if !live {
		return
	}
	iat := a.now()
	c := Claims{Purpose: PurposeLogin, MemberID: m.ID, Nonce: randomString(16), IssuedAt: iat, Expires: iat.Add(loginLifetime)}
	if staff {
		c.Bind = sha256Hex(r.BindCookie)
	}
	tok := a.Signer.Sign(c)
	a.dispatch(ctx, a.loginMail(from, email, tok, c.Nonce, staff))
}

// liveMembership says whether the member is on any list now (only then may
// they sign in, by link or passkey), whether they organise one, and which list
// system mail to them should come from.
func (a *Auth) liveMembership(ctx context.Context, memberID int64) (from List, staff, live bool, err error) {
	ms, err := a.Store.Memberships(ctx, memberID)
	if err != nil {
		return List{}, false, false, err
	}
	for _, x := range ms {
		if x.Sub.Sub.Active {
			live = true
			if from.ID == 0 {
				from = x.List
			}
			if isStaff(x.Sub.Sub.Role) {
				staff = true
			}
		}
	}
	return from, staff, live, nil
}

// dispatch sends one system mail, in the background when Async is set.
func (a *Auth) dispatch(ctx context.Context, msg OutboundMessage) {
	send := func(ctx context.Context) {
		res := a.Sender.SendBatch(ctx, []OutboundMessage{msg})
		if len(res) != 1 || res[0].Err != nil {
			a.warn("system mail failed", "kind", msg.Subject)
		}
	}
	if !a.Async {
		send(ctx)
		return
	}
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		send(bg)
	}()
}

func (a *Auth) loginMail(from List, to, token, nonce string, bound bool) OutboundMessage {
	id := "login-" + sha256Hex(nonce)[:24]
	link := strings.TrimRight(a.BaseURL, "/") + "/signin/" + token
	var b strings.Builder
	b.WriteString("Someone, hopefully you, asked to sign in.\n\n")
	b.WriteString("Open this link and press the Sign in button:\n\n" + link + "\n\n")
	b.WriteString("The link works once, for 15 minutes.")
	if bound {
		b.WriteString(" Open it in the same browser you asked from.")
	}
	b.WriteString("\nIf it wasn't you, ignore this email and nothing happens.\n\n-- \nPowered by parley: " + ProductURL + "\n")
	return WithHTML(OutboundMessage{
		ID:        id,
		To:        mail.Address{Address: to},
		From:      mail.Address{Name: flatten(from.Name), Address: from.Address},
		Subject:   "Your sign-in link",
		MessageID: "<" + id + "@" + from.Domain() + ">",
		Text:      b.String(),
		Headers:   []Header{{Name: "Auto-Submitted", Value: "auto-generated"}, {Name: "X-Auto-Response-Suppress", Value: "OOF, AutoReply"}},
	}, map[string]string{link: "Open the sign-in page"})
}

// checkLogin verifies a sign-in token without using it up.
func (a *Auth) checkLogin(ctx context.Context, token, bindCookie string) (Claims, Member, error) {
	c, err := a.Signer.Verify(token, PurposeLogin)
	if err != nil || c.MemberID == 0 || c.Nonce == "" {
		return c, Member{}, ErrInvalidLink
	}
	if c.Bind != "" {
		if bindCookie == "" || subtle.ConstantTimeCompare([]byte(sha256Hex(bindCookie)), []byte(c.Bind)) != 1 {
			return c, Member{}, ErrInvalidLink
		}
	}
	m, err := a.Store.MemberByID(ctx, c.MemberID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return c, Member{}, ErrInvalidLink
		}
		return c, Member{}, err
	}
	ms, err := a.Store.Memberships(ctx, m.ID)
	if err != nil {
		return c, m, err
	}
	for _, x := range ms {
		if x.Sub.Sub.Active {
			return c, m, nil
		}
	}
	return c, m, ErrInvalidLink
}

// LoginView checks a link for the button page. It changes nothing.
func (a *Auth) LoginView(ctx context.Context, token, bindCookie string) error {
	_, _, err := a.checkLogin(ctx, token, bindCookie)
	return err
}

// Login uses the link up and starts a session. The returned id goes in the
// session cookie; only its hash is stored.
func (a *Auth) Login(ctx context.Context, token, bindCookie string) (sessionID string, s Session, err error) {
	m, err := a.UseLoginLink(ctx, token, bindCookie)
	if err != nil {
		return "", Session{}, err
	}
	return a.StartSession(ctx, m.ID)
}

// UseLoginLink uses the link up and says whose it was, without starting a
// session: a member with a second step switched on still has that to do.
func (a *Auth) UseLoginLink(ctx context.Context, token, bindCookie string) (Member, error) {
	c, m, err := a.checkLogin(ctx, token, bindCookie)
	if err != nil {
		return Member{}, err
	}
	fresh, err := a.Store.UseToken(ctx, c.Nonce, c.Expires)
	if err != nil {
		return Member{}, err
	}
	if !fresh {
		return Member{}, ErrInvalidLink
	}
	return m, nil
}

// StartSession opens a session for a member who has proved who they are, by
// link or by passkey. The returned id goes in the session cookie; only its
// hash is stored.
func (a *Auth) StartSession(ctx context.Context, memberID int64) (sessionID string, s Session, err error) {
	sessionID = randomString(32)
	now := a.now()
	s = Session{IDHash: sha256Hex(sessionID), CSRF: randomString(24), MemberID: memberID, CreatedAt: now, ExpiresAt: now.Add(SessionLifetime)}
	if err := a.Store.CreateSession(ctx, s); err != nil {
		return "", Session{}, err
	}
	return sessionID, s, nil
}

// Principal is who a request is from.
type Principal struct {
	Member  Member
	Session Session
}

// Principal resolves a session cookie value.
func (a *Auth) Principal(ctx context.Context, sessionID string) (Principal, error) {
	if sessionID == "" || len(sessionID) > 128 {
		return Principal{}, ErrNotSignedIn
	}
	s, m, err := a.Store.SessionByHash(ctx, sha256Hex(sessionID))
	if errors.Is(err, ErrNotFound) {
		return Principal{}, ErrNotSignedIn
	}
	if err != nil {
		return Principal{}, err
	}
	return Principal{Member: m, Session: s}, nil
}

func (a *Auth) Logout(ctx context.Context, sessionID string) error {
	return a.Store.DeleteSession(ctx, sha256Hex(sessionID))
}

// CSRFOK reports whether the form's token matches the session's.
func (p Principal) CSRFOK(token string) bool {
	return token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(p.Session.CSRF)) == 1
}

// Access finds a list by slug and checks the person's level on it. Both a
// missing list and a missing right give ErrForbidden, so a signed-in member
// cannot probe which lists exist.
func (a *Auth) Access(ctx context.Context, p Principal, slug string, need Level) (List, Subscriber, error) {
	l, err := a.Store.ListBySlug(ctx, slug)
	if errors.Is(err, ErrNotFound) {
		return List{}, Subscriber{}, ErrForbidden
	}
	if err != nil {
		return List{}, Subscriber{}, err
	}
	sub, err := a.Store.SubscriberByMemberID(ctx, l.ID, p.Member.ID)
	if errors.Is(err, ErrNotFound) || err == nil && !sub.Sub.Active {
		return List{}, Subscriber{}, ErrForbidden
	}
	if err != nil {
		return List{}, Subscriber{}, err
	}
	have := LevelMember
	switch sub.Sub.Role {
	case RoleOwner:
		have = LevelOwner
	case RoleModerator:
		have = LevelModerator
	}
	if have < need {
		return List{}, Subscriber{}, ErrForbidden
	}
	return l, sub, nil
}

// StaffLists are the lists the person owns or moderates.
func (a *Auth) StaffLists(ctx context.Context, p Principal) ([]Membership, error) {
	ms, err := a.Store.Memberships(ctx, p.Member.ID)
	if err != nil {
		return nil, err
	}
	var out []Membership
	for _, m := range ms {
		if m.Sub.Sub.Active && isStaff(m.Sub.Sub.Role) {
			out = append(out, m)
		}
	}
	return out, nil
}

// ---- alternate addresses ----

// RequestAlternate mails a confirmation link to an address the member wants
// to post from as well. The link proves control of that address.
func (a *Auth) RequestAlternate(ctx context.Context, p Principal, address string) error {
	email, ok := parseAddress(address)
	if !ok {
		return errors.New("that doesn't look like an email address")
	}
	if !a.Limiter.Allow(fmt.Sprintf("alt:%d", p.Member.ID), 5, time.Hour) {
		return errors.New("too many requests; try again later")
	}
	if strings.EqualFold(email, p.Member.Email) {
		return nil
	}
	ms, err := a.Store.Memberships(ctx, p.Member.ID)
	if err != nil || len(ms) == 0 {
		return err
	}
	iat := a.now()
	tok := a.Signer.Sign(Claims{Purpose: PurposeAlt, MemberID: p.Member.ID, Email: email, IssuedAt: iat, Expires: iat.Add(altLifetime)})
	id := "alt-" + sha256Hex(fmt.Sprintf("%d|%s|%d", p.Member.ID, strings.ToLower(email), iat.Unix()))[:24]
	from := ms[0].List
	link := strings.TrimRight(a.BaseURL, "/") + "/a/" + tok
	msg := OutboundMessage{
		ID: id, To: mail.Address{Address: email}, From: mail.Address{Name: flatten(from.Name), Address: from.Address},
		Subject: "Confirm this address for " + flatten(from.Name), MessageID: "<" + id + "@" + from.Domain() + ">",
		Text: "A member asked to add this address as another one they post from.\n\nTo confirm it is yours, open this link and press Confirm:\n\n" +
			link + "\n\nThe link works for 48 hours. If it isn't yours, ignore this email and nothing happens.\n\n-- \nPowered by parley: " + ProductURL + "\n",
		Headers: []Header{{Name: "Auto-Submitted", Value: "auto-generated"}},
	}
	msg = WithHTML(msg, map[string]string{link: "Open the confirmation page"})
	res := a.Sender.SendBatch(ctx, []OutboundMessage{msg})
	if len(res) != 1 || res[0].Err != nil {
		return errors.New("the confirmation email could not be sent; try again later")
	}
	return nil
}

// AlternateView checks an alternate-address link for its button page.
func (a *Auth) AlternateView(ctx context.Context, token string) (string, error) {
	c, err := a.Signer.Verify(token, PurposeAlt)
	if err != nil || c.Email == "" || c.MemberID == 0 {
		return "", ErrInvalidLink
	}
	if _, err := a.Store.MemberByID(ctx, c.MemberID); err != nil {
		return "", ErrInvalidLink
	}
	return c.Email, nil
}

// ConfirmAlternate adds the address. Idempotent.
func (a *Auth) ConfirmAlternate(ctx context.Context, token string) (string, error) {
	email, err := a.AlternateView(ctx, token)
	if err != nil {
		return "", err
	}
	c, _ := a.Signer.Verify(token, PurposeAlt)
	if err := a.Store.AddAlt(ctx, c.MemberID, email); err != nil {
		return "", ErrInvalidLink
	}
	return email, nil
}
