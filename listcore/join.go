package listcore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"strings"
	"sync"
	"time"
	"unicode"
)

// ErrInvalidLink covers every way a link can be unusable (malformed, forged,
// expired, wrong purpose, or no longer allowed). Pages show one generic
// message for all of them so a link reveals nothing.
var ErrInvalidLink = errors.New("listcore: this link is not valid or has expired")

const (
	maxAddressLen = 254
	maxNameLen    = 100
	maxOriginLen  = 200

	perIPPerHour      = 10
	perAddressPerHour = 3
	perListPerDay     = 100
)

type JoinResult int

const (
	// JoinCheckEmail is the one answer given to anyone who got past the form:
	// it is identical whether or not a mail was sent.
	JoinCheckEmail JoinResult = iota + 1
	// JoinInvalid: the address is not an address, or consent was not given.
	JoinInvalid
	// JoinClosed: the list takes no public sign-ups (or does not exist).
	JoinClosed
)

type JoinRequest struct {
	Slug, Email, Name string
	Consent           bool
	Honeypot          string
	Origin, ClientIP  string
}

type ConfirmResult int

const (
	ConfirmJoined ConfirmResult = iota + 1
	ConfirmPending
	ConfirmAlready
)

type ConfirmView struct {
	List  List
	Email string
}

type UnsubView struct {
	List  List
	Email string
}

type ManageView struct {
	List   List
	Member Member
	Mode   DeliveryMode
}

// Joiner runs the public joining flow: request, confirm, leave, manage. It
// stores nothing about a person until they press Confirm.
type Joiner struct {
	Store   Store
	Sender  Sender
	Signer  *Signer
	Limiter *Limiter
	Now     func() time.Time
	BaseURL string
	Log     *slog.Logger
	// Async sends confirmation mail in the background. Without it a new
	// address makes the visitor wait on the mail provider and a known one does
	// not, and that difference in response time reveals who is on the list.
	// Servers set it; tests leave it off so sends are visible immediately.
	Async bool

	wg sync.WaitGroup
}

// Wait blocks until background confirmation sends have finished (for a clean
// shutdown and for tests).
func (j *Joiner) Wait() { j.wg.Wait() }

func (j *Joiner) now() time.Time {
	if j.Now != nil {
		return j.Now()
	}
	return time.Now()
}

func (j *Joiner) warn(msg string, args ...any) {
	if j.Log != nil {
		j.Log.Warn(msg, args...)
	}
}

// OpensToPublic reports whether the list takes sign-ups from the public form:
// it must be open or approval-based, and show a privacy notice.
func OpensToPublic(l List) bool {
	return (l.JoinPolicy == JoinOpen || l.JoinPolicy == JoinApproval) && strings.TrimSpace(l.PrivacyNotice) != ""
}

// cleanName drops control characters (so a name cannot inject a header or
// break a log line), collapses whitespace and caps the length.
func cleanName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\r' || r == '\n' || r == '\t':
			b.WriteRune(' ')
		case unicode.IsControl(r):
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	if r := []rune(out); len(r) > maxNameLen {
		out = string(r[:maxNameLen])
	}
	return out
}

// parseAddress accepts only a bare address: no display name, no comments, no
// control characters.
func parseAddress(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > maxAddressLen || strings.ContainsAny(s, "\r\n\x00<>\" ,;") {
		return "", false
	}
	a, err := mail.ParseAddress(s)
	if err != nil || a.Name != "" || a.Address != s {
		return "", false
	}
	if i := strings.LastIndexByte(s, '@'); i < 1 || !strings.Contains(s[i+1:], ".") {
		return "", false
	}
	return s, true
}

// RequestJoin handles the public form. Everything past validation answers
// JoinCheckEmail, whether or not a mail was sent.
func (j *Joiner) RequestJoin(ctx context.Context, r JoinRequest) JoinResult {
	l, err := j.Store.ListBySlug(ctx, r.Slug)
	if err != nil || !OpensToPublic(l) {
		return JoinClosed
	}
	ipOK := j.Limiter.Allow("ip:"+r.ClientIP, perIPPerHour, time.Hour)
	if r.Honeypot != "" {
		return JoinCheckEmail
	}
	email, ok := parseAddress(r.Email)
	if !ok || !r.Consent {
		return JoinInvalid
	}
	if !ipOK {
		return JoinCheckEmail
	}
	key := strings.ToLower(email)
	if !j.Limiter.Allow("addr:"+key, perAddressPerHour, time.Hour) {
		return JoinCheckEmail
	}
	if sub, err := j.Store.Subscriber(ctx, l.ID, email); err == nil && sub.Sub.Status == StatusActive {
		return JoinCheckEmail
	} else if err != nil && !errors.Is(err, ErrNotFound) {
		j.warn("join: lookup failed", "err", err)
		return JoinCheckEmail
	}
	if sup, err := j.Store.IsSuppressed(ctx, email); err != nil || sup {
		return JoinCheckEmail
	}
	if !j.Limiter.Allow(fmt.Sprintf("list:%d", l.ID), perListPerDay, 24*time.Hour) {
		j.warn("join: confirmation budget for the day is used up", "list", l.Slug)
		return JoinCheckEmail
	}
	origin := r.Origin
	if len(origin) > maxOriginLen {
		origin = ""
	}
	iat := j.now()
	tok := j.Signer.Sign(Claims{Purpose: PurposeConfirm, ListID: l.ID, Email: email, Name: cleanName(r.Name), Origin: origin, IssuedAt: iat})
	msg := j.confirmationMail(l, email, tok, iat)
	send := func(ctx context.Context) {
		res := j.Sender.SendBatch(ctx, []OutboundMessage{msg})
		if len(res) != 1 || res[0].Err != nil {
			var cause error
			if len(res) == 1 {
				cause = res[0].Err
			}
			j.warn("join: confirmation mail failed", "list", l.Slug, "err", cause)
		}
	}
	if !j.Async {
		send(ctx)
		return JoinCheckEmail
	}
	j.wg.Add(1)
	go func() {
		defer j.wg.Done()
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		send(bg)
	}()
	return JoinCheckEmail
}

func (j *Joiner) confirmationMail(l List, email, token string, iat time.Time) OutboundMessage {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d|%s|%d", l.ID, strings.ToLower(email), iat.Unix())))
	id := "confirm-" + hex.EncodeToString(sum[:])[:24]
	link := strings.TrimRight(j.BaseURL, "/") + "/c/" + token
	var b strings.Builder
	fmt.Fprintf(&b, "Someone, hopefully you, asked to join %s with this address.\n\n", flatten(l.Name))
	fmt.Fprintf(&b, "To confirm, open this link and press the Confirm button:\n\n%s\n\n", link)
	b.WriteString("The link works for 48 hours. If it wasn't you, ignore this email and nothing happens.\n\n-- \nPowered by parley: " + ProductURL + "\n")
	return WithHTML(OutboundMessage{
		ID:        id,
		To:        mail.Address{Address: email},
		From:      mail.Address{Name: flatten(l.Name), Address: l.Address},
		Subject:   "Confirm your subscription to " + flatten(l.Name),
		MessageID: "<" + id + "@" + l.Domain() + ">",
		Text:      b.String(),
		Headers:   []Header{{Name: "Auto-Submitted", Value: "auto-generated"}},
	}, map[string]string{link: "Open the confirmation page"})
}

// checkConfirm verifies a confirm token and that joining is still allowed.
func (j *Joiner) checkConfirm(ctx context.Context, token string) (Claims, List, error) {
	c, err := j.Signer.Verify(token, PurposeConfirm)
	if err != nil || c.Email == "" {
		return c, List{}, ErrInvalidLink
	}
	l, err := j.Store.ListByID(ctx, c.ListID)
	if err != nil || !OpensToPublic(l) {
		return c, l, ErrInvalidLink
	}
	if sup, err := j.Store.IsSuppressed(ctx, c.Email); err != nil || sup {
		return c, l, ErrInvalidLink
	}
	if sub, err := j.Store.Subscriber(ctx, l.ID, c.Email); err == nil &&
		sub.Sub.Status == StatusUnsubscribed && sub.Sub.UnsubscribedAt.After(c.IssuedAt) {
		return c, l, ErrInvalidLink
	}
	return c, l, nil
}

// ConfirmView is what the confirm page shows. It changes nothing.
func (j *Joiner) ConfirmView(ctx context.Context, token string) (ConfirmView, error) {
	c, l, err := j.checkConfirm(ctx, token)
	if err != nil {
		return ConfirmView{}, err
	}
	return ConfirmView{List: l, Email: c.Email}, nil
}

// Confirm completes the double opt-in. It is idempotent.
func (j *Joiner) Confirm(ctx context.Context, token string) (ConfirmResult, List, error) {
	c, l, err := j.checkConfirm(ctx, token)
	if err != nil {
		return 0, List{}, err
	}
	out, _, err := j.Store.ConfirmJoin(ctx, ConfirmParams{
		ListID: l.ID, Email: c.Email, Name: c.Name, RequestedAt: c.IssuedAt,
		Policy: l.JoinPolicy, Origin: c.Origin, NoticeVersion: l.NoticeVersion,
	})
	if err != nil {
		return 0, l, err
	}
	switch out {
	case JoinActivated:
		return ConfirmJoined, l, nil
	case JoinPendingApproval:
		return ConfirmPending, l, nil
	case JoinAlreadyActive:
		return ConfirmAlready, l, nil
	}
	return 0, l, ErrInvalidLink
}

// subscriberFor resolves a member-bound token to the subscriber and list.
func (j *Joiner) subscriberFor(ctx context.Context, token string, p Purpose) (Subscriber, List, error) {
	c, err := j.Signer.Verify(token, p)
	if err != nil {
		return Subscriber{}, List{}, ErrInvalidLink
	}
	sub, err := j.Store.SubscriberByMemberID(ctx, c.ListID, c.MemberID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return Subscriber{}, List{}, ErrInvalidLink
		}
		return Subscriber{}, List{}, err
	}
	l, err := j.Store.ListByID(ctx, c.ListID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return Subscriber{}, List{}, ErrInvalidLink
		}
		return Subscriber{}, List{}, err
	}
	return sub, l, nil
}

func (j *Joiner) UnsubView(ctx context.Context, token string) (UnsubView, error) {
	sub, l, err := j.subscriberFor(ctx, token, PurposeUnsub)
	if err != nil {
		return UnsubView{}, err
	}
	return UnsubView{List: l, Email: sub.Member.Email}, nil
}

// Unsubscribe ends the membership. Idempotent: a second press, or a mail
// client's one-click retry, succeeds without changing the record.
func (j *Joiner) Unsubscribe(ctx context.Context, token string, reason UnsubReason) (List, error) {
	sub, l, err := j.subscriberFor(ctx, token, PurposeUnsub)
	if err != nil {
		return List{}, err
	}
	if err := MayLeave(ctx, j.Store, sub); err != nil {
		return l, err
	}
	if err := j.Store.Unsubscribe(ctx, l.ID, sub.Member.ID, reason); err != nil {
		return l, err
	}
	return l, nil
}

func (j *Joiner) ManageView(ctx context.Context, token string) (ManageView, error) {
	sub, l, err := j.subscriberFor(ctx, token, PurposeManage)
	if err != nil {
		return ManageView{}, err
	}
	return ManageView{List: l, Member: sub.Member, Mode: sub.Sub.Mode}, nil
}

// SaveProfile changes the member-level name and address visibility. An empty
// name is kept empty: other members then see a neutral label, never the
// address or part of it. A name that presents as a role is refused.
func (j *Joiner) SaveProfile(ctx context.Context, token, name string, showAddress bool) error {
	sub, _, err := j.subscriberFor(ctx, token, PurposeManage)
	if err != nil {
		return err
	}
	name = cleanName(name)
	if ReservedName(name) {
		return ErrNameNotAllowed
	}
	return j.Store.SetProfile(ctx, sub.Member.ID, name, showAddress)
}

// ErrNameNotAllowed means a display name presents as a role such as Moderator.
var ErrNameNotAllowed = errors.New("listcore: that name can't be used")

// SaveMode changes how the member gets this list's email. A mode the list
// does not allow is refused; the member's current mode is always accepted so
// saving the form unchanged never fails.
func (j *Joiner) SaveMode(ctx context.Context, token string, mode DeliveryMode) error {
	sub, l, err := j.subscriberFor(ctx, token, PurposeManage)
	if err != nil {
		return err
	}
	if mode == sub.Sub.Mode {
		return nil
	}
	if !l.Allows(mode) {
		return ErrModeNotAllowed
	}
	return j.Store.SetMode(ctx, l.ID, sub.Member.ID, mode)
}

// ErrModeNotAllowed means the list's organisers have not allowed that mode.
var ErrModeNotAllowed = errors.New("listcore: that delivery mode is not available on this list")
