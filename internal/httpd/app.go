package httpd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/grantstephens/parley/listcore"
)

// App is everything the signed-in pages need: the member area, the admin and
// the archive. Site mounts it when it is set.
type App struct {
	Auth   *listcore.Auth
	Admin  *listcore.Admin
	Mod    *listcore.Moderator
	Digest *listcore.Digester
	Joiner *listcore.Joiner
	Store  listcore.Store
	// Resolver and DNS drive the email setup check; nil Resolver uses the system's.
	Resolver listcore.Resolver
	DNS      listcore.DNSExpect
	// Setup says how this deployment is configured (never a secret's value),
	// and Account, when set, asks the mail provider about the API key and
	// domain. Both feed the connection checks on the Email setup page.
	Setup   listcore.SetupInfo
	Account listcore.AccountChecker
	// Passkeys, when set, offers signing in with a passkey beside the emailed
	// link. Nil leaves the pages exactly as they were, with no script.
	Passkeys *listcore.Passkeys
	// TwoFactor, when set, lets members add a second step (an authenticator
	// app, security keys) that signing in by emailed link then asks for.
	TwoFactor *listcore.TwoFactor
	BaseURL   string
	Log       *slog.Logger
}

const (
	maxImportBytes = 2 << 20
	archiveLimit   = 300
)

// now is the app's clock: the admin's when it has one, so the delivery window
// on the setup page agrees with the times stored under that clock.
func (s *site) now() time.Time {
	if s.App.Admin != nil && s.App.Admin.Now != nil {
		return s.App.Admin.Now()
	}
	return time.Now()
}

func (s *site) secureCookies() bool {
	return strings.HasPrefix(strings.ToLower(s.App.BaseURL), "https://")
}

func (s *site) cookieName(base string) string {
	if s.secureCookies() {
		return "__Host-" + base
	}
	return base
}

func (s *site) setCookie(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(name), Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: s.secureCookies(), SameSite: http.SameSiteLaxMode})
}

func (s *site) cookie(r *http.Request, name string) string {
	c, err := r.Cookie(s.cookieName(name))
	if err != nil {
		return ""
	}
	return c.Value
}

func (s *site) registerApp(mux *http.ServeMux) {
	mux.HandleFunc("GET /signin", s.signinPage)
	mux.HandleFunc("POST /signin", s.signinPost)
	mux.HandleFunc("GET /signin/sent", s.signinSent)
	mux.HandleFunc("GET /signin/{token}", s.signinToken)
	mux.HandleFunc("POST /signin/{token}", s.signinConsume)
	mux.HandleFunc("POST /signout", s.signedIn(s.signout))
	mux.HandleFunc("GET /r/{token}", s.reconfirmPage)
	mux.HandleFunc("POST /r/{token}", s.reconfirm)
	mux.HandleFunc("GET /a/{token}", s.altPage)
	mux.HandleFunc("POST /a/{token}", s.altConfirm)

	mux.HandleFunc("GET /me", s.signedIn(s.mePage))
	mux.HandleFunc("POST /me/lists/{slug}/mode", s.signedIn(s.meMode))
	mux.HandleFunc("POST /me/lists/{slug}/leave", s.signedIn(s.meLeave))
	mux.HandleFunc("POST /me/profile", s.signedIn(s.meProfile))
	mux.HandleFunc("GET /static/passkeys.js", s.passkeysScript)
	s.registerTwoStep(mux)
	mux.HandleFunc("POST /passkeys/login/begin", s.passkeyLoginBegin)
	mux.HandleFunc("POST /passkeys/login/finish", s.passkeyLoginFinish)
	mux.HandleFunc("POST /me/passkeys/begin", s.signedInJSON(s.passkeyAddBegin))
	mux.HandleFunc("POST /me/passkeys/finish", s.signedInJSON(s.passkeyAddFinish))
	mux.HandleFunc("GET /me/passkeys/{id}/remove/confirm", s.signedIn(s.passkeyRemoveConfirm))
	mux.HandleFunc("POST /me/passkeys/{id}/remove", s.signedIn(s.passkeyRemove))
	mux.HandleFunc("POST /me/alt", s.signedIn(s.meAlt))
	mux.HandleFunc("POST /me/alt/remove", s.signedIn(s.meAltRemove))
	mux.HandleFunc("GET /me/data", s.signedIn(s.meData))

	mux.HandleFunc("GET /lists/{slug}/archive", s.archiveIndex)
	mux.HandleFunc("GET /lists/{slug}/archive/files/{mid}/{aid}", s.archiveFile)
	mux.HandleFunc("GET /lists/{slug}/archive/{id}", s.archiveThread)

	mux.HandleFunc("GET /admin", s.signedIn(s.adminHome))
	mux.HandleFunc("GET /admin/{slug}", s.signedIn(s.staff(listcore.LevelModerator, s.adminRoot)))
	mux.HandleFunc("GET /admin/{slug}/members", s.signedIn(s.staff(listcore.LevelModerator, s.membersPage)))
	mux.HandleFunc("GET /admin/{slug}/members.csv", s.signedIn(s.staff(listcore.LevelOwner, s.membersCSV)))
	mux.HandleFunc("POST /admin/{slug}/members/add", s.signedIn(s.staff(listcore.LevelModerator, s.memberAdd)))
	mux.HandleFunc("POST /admin/{slug}/members/{id}/{action}", s.signedIn(s.staff(listcore.LevelModerator, s.memberAction)))
	mux.HandleFunc("GET /admin/{slug}/members/{id}/{action}/confirm", s.signedIn(s.staff(listcore.LevelModerator, s.memberConfirm)))
	mux.HandleFunc("GET /admin/{slug}/members/{id}/data", s.signedIn(s.staff(listcore.LevelOwner, s.memberData)))
	mux.HandleFunc("GET /admin/{slug}/import/example.csv", s.signedIn(s.staff(listcore.LevelOwner, s.importExample)))
	mux.HandleFunc("GET /admin/{slug}/moderation", s.signedIn(s.staff(listcore.LevelModerator, s.moderationPage)))
	mux.HandleFunc("POST /admin/{slug}/moderation/{id}/{action}", s.signedIn(s.staff(listcore.LevelModerator, s.moderationAction)))
	mux.HandleFunc("POST /admin/{slug}/moderation/unblock", s.signedIn(s.staff(listcore.LevelModerator, s.unblockSender)))
	mux.HandleFunc("GET /admin/{slug}/import", s.signedIn(s.staff(listcore.LevelOwner, s.importPage)))
	mux.HandleFunc("POST /admin/{slug}/import", s.signedIn(s.staff(listcore.LevelOwner, s.importPost)))
	mux.HandleFunc("GET /admin/{slug}/settings", s.signedIn(s.staff(listcore.LevelOwner, s.settingsPage)))
	mux.HandleFunc("POST /admin/{slug}/settings", s.signedIn(s.staff(listcore.LevelOwner, s.settingsPost)))
	mux.HandleFunc("GET /admin/{slug}/setup", s.signedIn(s.staff(listcore.LevelOwner, s.setupPage)))
	mux.HandleFunc("POST /admin/{slug}/digest/send", s.signedIn(s.staff(listcore.LevelModerator, s.digestSend)))
	mux.HandleFunc("GET /admin/{slug}/dns", s.signedIn(s.staff(listcore.LevelOwner, s.dnsPage)))
	mux.HandleFunc("POST /admin/{slug}/delivery/{id}/retry", s.signedIn(s.staff(listcore.LevelOwner, s.retryDelivery)))
}

// ---- plumbing ----

type signedHandler func(w http.ResponseWriter, r *http.Request, p listcore.Principal)

// signedIn resolves the session or sends the visitor to the sign-in page. For
// a POST it also demands the session's CSRF token and a same-origin request.
func (s *site) signedIn(next signedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, err := s.App.Auth.Principal(r.Context(), s.cookie(r, "parley_session"))
		if errors.Is(err, listcore.ErrNotSignedIn) {
			secure(w.Header(), csp)
			http.Redirect(w, r, "/signin", http.StatusSeeOther)
			return
		}
		if err != nil {
			s.logf("session", "err", err)
			s.serverError(w)
			return
		}
		if r.Method == http.MethodPost {
			if !sameOrigin(r) {
				s.expired(w)
				return
			}
			if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
				r.Body = http.MaxBytesReader(w, r.Body, maxImportBytes+(64<<10))
				if err := r.ParseMultipartForm(1 << 20); err != nil {
					s.tooBig(w, err)
					return
				}
			} else if !s.form(w, r) {
				return
			}
			if !p.CSRFOK(r.PostFormValue("csrf")) {
				s.expired(w)
				return
			}
		}
		next(w, r, p)
	}
}

// sameOrigin rejects cross-site form posts using the headers browsers set.
func sameOrigin(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
	default:
		return false
	}
	if o := r.Header.Get("Origin"); o != "" && o != "null" {
		return strings.HasSuffix(o, "://"+r.Host)
	}
	return true
}

func (s *site) expired(w http.ResponseWriter) {
	secure(w.Header(), csp)
	http.Error(w, "This page has expired. Go back, reload it and try again.", http.StatusForbidden)
}

func (s *site) serverError(w http.ResponseWriter) {
	secure(w.Header(), csp)
	http.Error(w, "Something went wrong. Please try again in a minute.", http.StatusInternalServerError)
}

func (s *site) tooBig(w http.ResponseWriter, err error) {
	secure(w.Header(), csp)
	var tb *http.MaxBytesError
	if errors.As(err, &tb) {
		http.Error(w, "That file is too large.", http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(w, "That request could not be read.", http.StatusBadRequest)
}

func (s *site) notFound(w http.ResponseWriter) { s.r.page(w, http.StatusNotFound, "invalid", Page{}) }

type staffHandler func(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber)

// staff checks the person's level on the list in the path. A missing list and
// a missing right look the same.
func (s *site) staff(need listcore.Level, next staffHandler) signedHandler {
	return func(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
		l, me, err := s.App.Auth.Access(r.Context(), p, r.PathValue("slug"), need)
		if errors.Is(err, listcore.ErrForbidden) {
			s.notFound(w)
			return
		}
		if err != nil {
			s.logf("access", "err", err)
			s.serverError(w)
			return
		}
		next(w, r, p, l, me)
	}
}

func (s *site) page(p listcore.Principal, l listcore.List, nav []NavItem, d any) AppPage {
	m := p.Member
	return AppPage{Member: &m, CSRF: p.Session.CSRF, List: l, Nav: nav, D: d}
}

func (s *site) adminNav(l listcore.List, me listcore.Subscriber, current string) []NavItem {
	var items []NavItem
	admin := func(label, path, key, icon string) NavItem {
		return NavItem{Label: label, Href: "/admin/" + l.Slug + "/" + path, Current: current == key, Icon: icon, Admin: true}
	}
	if me.Sub.Role != listcore.RoleMember {
		items = append(items, admin("Members", "members", "members", "users"), admin("Held posts", "moderation", "moderation", "held"))
	}
	if me.Sub.Role == listcore.RoleOwner {
		items = append(items,
			admin("Import", "import", "import", "import"),
			admin("Settings", "settings", "settings", "settings"),
			admin("Email setup", "dns", "dns", "email"))
	}
	items = append(items,
		NavItem{Label: "Archive", Href: "/lists/" + l.Slug + "/archive", Current: current == "archive", Icon: "archive"},
		NavItem{Label: "My account", Href: "/me", Current: current == "me", Icon: "user"})
	return items
}

// signedInNav is the menu for pages that are not admin pages (the archive, My
// account): the same one the admin pages show, so the tabs never disappear
// when you move between them. A page tied to no list (l is the zero List) uses
// the person's own list: the one they run, else the first they belong to.
func (s *site) signedInNav(ctx context.Context, p listcore.Principal, l listcore.List, current string) []NavItem {
	var sub listcore.Subscriber
	if l.ID != 0 {
		if got, err := s.App.Store.SubscriberByMemberID(ctx, l.ID, p.Member.ID); err == nil {
			sub = got
		}
	} else {
		ms, _ := s.App.Store.Memberships(ctx, p.Member.ID)
		best := -1
		for i, m := range ms {
			switch {
			case !m.Sub.Sub.Active:
			case best < 0, m.Sub.Sub.Role != listcore.RoleMember && ms[best].Sub.Sub.Role == listcore.RoleMember:
				best = i
			}
		}
		if best < 0 {
			return []NavItem{{Label: "My account", Href: "/me", Current: current == "me", Icon: "user"}}
		}
		l, sub = ms[best].List, ms[best].Sub
	}
	if !sub.Sub.Active {
		return []NavItem{{Label: "My account", Href: "/me", Current: current == "me", Icon: "user"}}
	}
	return s.adminNav(l, sub, current)
}

func (s *site) back(w http.ResponseWriter, r *http.Request, to string) {
	secure(w.Header(), csp)
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// ---- sign-in ----

func (s *site) signinPage(w http.ResponseWriter, r *http.Request) {
	s.r.page(w, http.StatusOK, "signin", Page{OwnScript: s.App.Passkeys != nil, Passkeys: s.App.Passkeys != nil})
}
func (s *site) signinSent(w http.ResponseWriter, r *http.Request) {
	s.r.page(w, http.StatusOK, "signinsent", Page{})
}

func (s *site) signinPost(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		s.expired(w)
		return
	}
	if !s.form(w, r) {
		return
	}
	bind := listcore.NewBindCookie()
	s.setCookie(w, "parley_bind", bind, 15*60)
	s.App.Auth.RequestLogin(r.Context(), listcore.LoginRequest{
		Email: r.PostFormValue("email"), ClientIP: clientIP(r, s.TrustHeader), BindCookie: bind})
	s.back(w, r, "/signin/sent")
}

func (s *site) signinToken(w http.ResponseWriter, r *http.Request) {
	if err := s.App.Auth.LoginView(r.Context(), r.PathValue("token"), s.cookie(r, "parley_bind")); err != nil {
		s.fail(w, err, "login view")
		return
	}
	s.r.page(w, http.StatusOK, "signinbutton", Page{NoTracking: true})
}

func (s *site) signinConsume(w http.ResponseWriter, r *http.Request) {
	m, err := s.App.Auth.UseLoginLink(r.Context(), r.PathValue("token"), s.cookie(r, "parley_bind"))
	if err != nil {
		s.fail(w, err, "login")
		return
	}
	s.setCookie(w, "parley_bind", "", -1)
	// A member with a second step still has it to do: the link was only the first.
	if tf := s.App.TwoFactor; tf != nil {
		st, err := tf.Status(r.Context(), m.ID)
		if err != nil {
			s.fail(w, err, "two-step status")
			return
		}
		if st.On() {
			ref, err := tf.BeginSignIn(m.ID)
			if err != nil {
				s.fail(w, err, "two-step begin")
				return
			}
			s.setCookie(w, "parley_2fa", ref, int((10 * time.Minute).Seconds()))
			s.back(w, r, "/signin/2fa")
			return
		}
	}
	id, sess, err := s.App.Auth.StartSession(r.Context(), m.ID)
	if err != nil {
		s.fail(w, err, "login")
		return
	}
	s.startedSession(w, r, id, sess)
}

// startedSession sets the session cookie and sends the person where their
// role belongs: the admin for organisers, My account for everyone else.
func (s *site) startedSession(w http.ResponseWriter, r *http.Request, id string, sess listcore.Session) {
	s.setCookie(w, "parley_session", id, int(listcore.SessionLifetime.Seconds()))
	s.back(w, r, s.landing(r, sess))
}

func (s *site) landing(r *http.Request, sess listcore.Session) string {
	if staff, err := s.App.Auth.StaffLists(r.Context(), listcore.Principal{Member: listcore.Member{ID: sess.MemberID}}); err == nil && len(staff) > 0 {
		return "/admin"
	}
	return "/me"
}

func (s *site) signout(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	s.App.Auth.Logout(r.Context(), s.cookie(r, "parley_session"))
	s.setCookie(w, "parley_session", "", -1)
	s.back(w, r, "/signin")
}

// ---- imported members and alternate addresses (public, token pages) ----

func (s *site) reconfirmPage(w http.ResponseWriter, r *http.Request) {
	v, err := s.App.Joiner.ReconfirmView(r.Context(), r.PathValue("token"))
	if err != nil {
		s.fail(w, err, "reconfirm view")
		return
	}
	s.r.page(w, http.StatusOK, "confirm", Page{List: v.List, Email: v.Email, Paras: paragraphs(v.List.PrivacyNotice), NoTracking: true})
}

func (s *site) reconfirm(w http.ResponseWriter, r *http.Request) {
	res, l, err := s.App.Joiner.Reconfirm(r.Context(), r.PathValue("token"))
	if err != nil {
		s.fail(w, err, "reconfirm")
		return
	}
	state := "joined"
	if res == listcore.ConfirmAlready {
		state = "already"
	}
	s.r.page(w, http.StatusOK, "confirmed", Page{List: l, State: state, NoTracking: true})
}

func (s *site) altPage(w http.ResponseWriter, r *http.Request) {
	email, err := s.App.Auth.AlternateView(r.Context(), r.PathValue("token"))
	if err != nil {
		s.fail(w, err, "alt view")
		return
	}
	s.r.page(w, http.StatusOK, "alt", Page{Email: email, NoTracking: true})
}

func (s *site) altConfirm(w http.ResponseWriter, r *http.Request) {
	email, err := s.App.Auth.ConfirmAlternate(r.Context(), r.PathValue("token"))
	if err != nil {
		s.fail(w, err, "alt confirm")
		return
	}
	s.r.page(w, http.StatusOK, "alted", Page{Email: email, NoTracking: true})
}

// ---- member area ----

type modeOption struct{ Value, Label string }

var modeLabels = map[listcore.DeliveryMode]string{
	listcore.ModeAll: "Every message as it arrives", listcore.ModeDaily: "One daily digest",
	listcore.ModeWeekly: "One weekly digest", listcore.ModeWebOnly: "No email: I'll read the archive",
}

func modeLabel(m listcore.DeliveryMode) string {
	if l, ok := modeLabels[m]; ok {
		return l
	}
	return string(m)
}

type meList struct {
	Slug, Name, Mode, ArchiveURL string
	Active, Pending, Suppressed  bool
	Modes                        []modeOption
}

type meView struct {
	Lists []meList
	Alts  []string
	// PasskeysOn says passkeys are available on this site; Passkeys are the
	// member's own.
	PasskeysOn bool
	Passkeys   []passkeyRow
	// TwoStepOn says a second step can be added here; TwoStep says this
	// member has one.
	TwoStepOn, TwoStep bool
}

func (s *site) mePage(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	s.renderMe(w, r, p, http.StatusOK, "", "")
}

func (s *site) renderMe(w http.ResponseWriter, r *http.Request, p listcore.Principal, status int, notice, problem string) {
	ctx := r.Context()
	ms, err := s.App.Store.Memberships(ctx, p.Member.ID)
	if err != nil {
		s.logf("me", "err", err)
		s.serverError(w)
		return
	}
	// The session holds the member as it was at sign-in; show it as it is now.
	if m, err := s.App.Store.MemberByID(ctx, p.Member.ID); err == nil {
		p.Member = m
	}
	var v meView
	for _, m := range ms {
		st := m.Sub.Sub.Status
		if st == listcore.StatusUnsubscribed {
			continue
		}
		ml := meList{Slug: m.List.Slug, Name: m.List.Name, Mode: string(m.Sub.Sub.Mode), Active: m.Sub.Sub.Active,
			Pending: st == listcore.StatusPendingApproval || st == listcore.StatusPendingConfirmation, Suppressed: m.Sub.Sub.Suppressed}
		for _, mode := range []listcore.DeliveryMode{listcore.ModeAll, listcore.ModeDaily, listcore.ModeWeekly, listcore.ModeWebOnly} {
			if m.List.Allows(mode) || mode == m.Sub.Sub.Mode {
				ml.Modes = append(ml.Modes, modeOption{string(mode), modeLabel(mode)})
			}
		}
		if ml.Active {
			ml.ArchiveURL = "/lists/" + m.List.Slug + "/archive"
		}
		v.Lists = append(v.Lists, ml)
	}
	v.Alts, _ = s.App.Store.Alts(ctx, p.Member.ID)
	if s.App.Passkeys != nil {
		v.PasskeysOn = true
		v.Passkeys = s.passkeyRows(ctx, p.Member.ID)
	}
	if tf := s.App.TwoFactor; tf != nil {
		v.TwoStepOn = true
		if st, err := tf.Status(ctx, p.Member.ID); err == nil {
			v.TwoStep = st.On()
		}
	}
	pg := s.page(p, listcore.List{}, s.meNav(r.Context(), p, "me"), v)
	pg.OwnScript = v.PasskeysOn
	pg.Notice, pg.Err = notice, problem
	s.r.app(w, status, "me", pg)
}

func (s *site) meNav(ctx context.Context, p listcore.Principal, current string) []NavItem {
	return s.signedInNav(ctx, p, listcore.List{}, current)
}

func (s *site) memberList(w http.ResponseWriter, r *http.Request, p listcore.Principal) (listcore.List, bool) {
	l, _, err := s.App.Auth.Access(r.Context(), p, r.PathValue("slug"), listcore.LevelMember)
	if err != nil {
		s.notFound(w)
		return l, false
	}
	return l, true
}

func (s *site) meMode(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	l, ok := s.memberList(w, r, p)
	if !ok {
		return
	}
	mode := listcore.DeliveryMode(r.PostFormValue("mode"))
	sub, err := s.App.Store.SubscriberByMemberID(r.Context(), l.ID, p.Member.ID)
	if err != nil {
		s.notFound(w)
		return
	}
	if !l.Allows(mode) && mode != sub.Sub.Mode {
		s.renderMe(w, r, p, http.StatusBadRequest, "", "That choice isn't available on "+l.Name+".")
		return
	}
	if err := s.App.Store.SetMode(r.Context(), l.ID, p.Member.ID, mode); err != nil {
		s.logf("set mode", "err", err)
		s.serverError(w)
		return
	}
	s.renderMe(w, r, p, http.StatusOK, "Saved", "")
}

func (s *site) meLeave(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	l, ok := s.memberList(w, r, p)
	if !ok {
		return
	}
	if me, err := s.App.Store.SubscriberByMemberID(r.Context(), l.ID, p.Member.ID); err == nil {
		if err := listcore.MayLeave(r.Context(), s.App.Store, me); errors.Is(err, listcore.ErrLastOwner) {
			s.renderMe(w, r, p, http.StatusBadRequest, "", "You're the only owner of "+l.Name+". Make someone else an owner first, then you can leave.")
			return
		}
	}
	if err := s.App.Store.Unsubscribe(r.Context(), l.ID, p.Member.ID, listcore.ReasonMember); err != nil {
		s.logf("leave", "err", err)
		s.serverError(w)
		return
	}
	s.renderMe(w, r, p, http.StatusOK, "You've left "+l.Name, "")
}

func (s *site) meProfile(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	name := listcore.CleanName(r.PostFormValue("name"))
	if listcore.ReservedName(name) {
		s.renderMe(w, r, p, http.StatusBadRequest, "", "That name can't be used. Please use your own name.")
		return
	}
	if err := s.App.Store.SetProfile(r.Context(), p.Member.ID, name, r.PostFormValue("show_address") != ""); err != nil {
		s.logf("profile", "err", err)
		s.serverError(w)
		return
	}
	s.renderMe(w, r, p, http.StatusOK, "Saved", "")
}

func (s *site) meAlt(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	if err := s.App.Auth.RequestAlternate(r.Context(), p, r.PostFormValue("address")); err != nil {
		s.renderMe(w, r, p, http.StatusBadRequest, "", capitalise(err.Error())+".")
		return
	}
	s.renderMe(w, r, p, http.StatusOK, "Confirmation sent: open the link in that inbox", "")
}

func capitalise(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func (s *site) meAltRemove(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	addr, _ := listcore.ParseAddress(r.PostFormValue("address"))
	if addr != "" {
		s.App.Store.RemoveAlt(r.Context(), p.Member.ID, addr)
	}
	s.renderMe(w, r, p, http.StatusOK, "Removed", "")
}

func (s *site) meData(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	b, err := s.App.Admin.MemberJSON(r.Context(), p.Member.ID)
	if err != nil {
		s.serverError(w)
		return
	}
	s.download(w, "application/json", "my-data.json", b)
}

// download sends a file that must save, never render: fixed type, attachment
// disposition, no sniffing, and a CSP that would stop a page running anyway.
func (s *site) download(w http.ResponseWriter, ctype, name string, b []byte) {
	secure(w.Header(), csp)
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", listcore.SafeFilename(name)))
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.Write(b)
}

// ---- archive ----

type threadRow struct {
	ID           int64
	Subject, Who string
	// Preview is the opening of the first post, for the archive list.
	Preview string
	When    string
	Replies int
	latest  int64
}

type archiveView struct {
	Query   string
	Threads []threadRow
	// Before is the message id this page stops short of (0: the newest page),
	// and Older the one the next page does (0: there is none).
	Before, Older int64
}

type fileView struct {
	ID, MessageID int64
	Name, Size    string
}

type msgView struct {
	ID       int64
	Who      string
	When     string
	Segments []listcore.Segment
	Files    []fileView
}

type threadView struct {
	Subject  string
	Messages []msgView
}

// archiveAccess lets anyone in to a public archive and only members to a
// members-only one; everyone else sees "not found".
func (s *site) archiveAccess(w http.ResponseWriter, r *http.Request) (l listcore.List, p *listcore.Principal, ok bool) {
	l, err := s.App.Store.ListBySlug(r.Context(), r.PathValue("slug"))
	if err != nil {
		s.notFound(w)
		return l, nil, false
	}
	pr, err := s.App.Auth.Principal(r.Context(), s.cookie(r, "parley_session"))
	if err == nil {
		if _, _, aerr := s.App.Auth.Access(r.Context(), pr, l.Slug, listcore.LevelMember); aerr == nil {
			return l, &pr, true
		}
	}
	if l.ArchivePublic {
		return l, nil, true
	}
	if errors.Is(err, listcore.ErrNotSignedIn) {
		s.back(w, r, "/signin")
		return l, nil, false
	}
	s.notFound(w)
	return l, nil, false
}

func (s *site) archiveNav(ctx context.Context, l listcore.List, p *listcore.Principal) []NavItem {
	if p == nil {
		return []NavItem{{Label: "Archive", Href: "/lists/" + l.Slug + "/archive", Current: true, Icon: "archive"}}
	}
	return s.signedInNav(ctx, *p, l, "archive")
}

func (s *site) archivePage(ctx context.Context, l listcore.List, p *listcore.Principal, d any, description string) AppPage {
	pg := AppPage{List: l, Nav: s.archiveNav(ctx, l, p), Index: l.ArchivePublic, Description: description, D: d}
	if p != nil {
		m := p.Member
		pg.Member, pg.CSRF = &m, p.Session.CSRF
	}
	return pg
}

func (s *site) archiveIndex(w http.ResponseWriter, r *http.Request) {
	l, p, ok := s.archiveAccess(w, r)
	if !ok {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if rs := []rune(q); len(rs) > 200 {
		q = string(rs[:200])
	}
	v := archiveView{Query: q}
	var msgs []listcore.StoredMessage
	var err error
	if q != "" {
		msgs, err = s.App.Store.SearchArchive(r.Context(), l.ID, q, 100)
	} else {
		if id, perr := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64); perr == nil && id > 0 {
			v.Before = id
		}
		// One more than a page says whether there is an older one.
		msgs, err = s.App.Store.ArchiveIndex(r.Context(), l.ID, v.Before, archiveLimit+1)
		if len(msgs) > archiveLimit {
			msgs = msgs[:archiveLimit]
			v.Older = msgs[archiveLimit-1].ID
		}
	}
	if err != nil {
		s.logf("archive", "err", err)
		s.serverError(w)
		return
	}
	loc := l.Location()
	if q != "" {
		for _, m := range msgs {
			v.Threads = append(v.Threads, threadRow{ID: m.ID, Subject: subjectOf(m), Who: s.who(r.Context(), m, p != nil), Preview: previewOf(m), When: m.ReceivedAt.In(loc).Format("2 Jan 2006")})
		}
	} else {
		byID := map[int64]listcore.StoredMessage{}
		for _, m := range msgs {
			byID[m.ID] = m
		}
		root := func(m listcore.StoredMessage) listcore.StoredMessage {
			for i := 0; i < 100 && m.ParentID != 0; i++ {
				parent, ok := byID[m.ParentID]
				if !ok {
					break
				}
				m = parent
			}
			return m
		}
		rows := map[int64]*threadRow{}
		for _, m := range msgs {
			rt := root(m)
			row, ok := rows[rt.ID]
			if !ok {
				row = &threadRow{ID: rt.ID, Subject: subjectOf(rt), Who: s.who(r.Context(), rt, p != nil), Preview: previewOf(rt), When: rt.ReceivedAt.In(loc).Format("2 Jan 2006")}
				rows[rt.ID] = row
			}
			if rt.ID != m.ID {
				row.Replies++
			}
			if m.ID > row.latest {
				row.latest = m.ID
			}
		}
		for _, row := range rows {
			v.Threads = append(v.Threads, *row)
		}
		sort.Slice(v.Threads, func(i, j int) bool { return v.Threads[i].latest > v.Threads[j].latest })
	}
	pg := s.archivePage(r.Context(), l, p, v, "Archive of "+strings.TrimSpace(l.Name)+": read and search past discussions.")
	// Search results are an unbounded set of near-duplicate pages: only the
	// newest page of the plain archive index is worth indexing.
	pg.Index = pg.Index && q == "" && v.Before == 0
	s.r.app(w, http.StatusOK, "archive_index", pg)
}

// previewOf is the opening words of a post for the archive list.
func previewOf(m listcore.StoredMessage) string {
	body := m.Text
	if strings.TrimSpace(body) == "" && m.HTML != "" {
		body = listcore.PlainFromHTML(m.HTML)
	}
	return previewText(body, 180)
}

func subjectOf(m listcore.StoredMessage) string {
	if s := strings.TrimSpace(m.Subject); s != "" {
		return s
	}
	return "(no subject)"
}

// who is the sender's public label: their display name, or a neutral one. An
// address appears only for members who chose to show it, and only to members.
func (s *site) who(ctx context.Context, m listcore.StoredMessage, signedIn bool) string {
	if m.SenderMemberID == 0 {
		return "A member"
	}
	mem, err := s.App.Store.MemberByID(ctx, m.SenderMemberID)
	if err != nil {
		return "Former member"
	}
	label := listcore.DisplayLabel(mem)
	if mem.ShowAddress && signedIn {
		label += " <" + mem.Email + ">"
	}
	return label
}

func (s *site) archiveThread(w http.ResponseWriter, r *http.Request) {
	l, p, ok := s.archiveAccess(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.notFound(w)
		return
	}
	msgs, err := s.App.Store.Thread(r.Context(), l.ID, id)
	if errors.Is(err, listcore.ErrNotFound) || err == nil && len(msgs) == 0 {
		s.notFound(w)
		return
	}
	if err != nil {
		s.logf("thread", "err", err)
		s.serverError(w)
		return
	}
	loc := l.Location()
	v := threadView{Subject: subjectOf(msgs[0])}
	for _, m := range msgs {
		body := m.Text
		if strings.TrimSpace(body) == "" && m.HTML != "" {
			body = listcore.PlainFromHTML(m.HTML)
		}
		body = listcore.ScrubLinks(body)
		mv := msgView{ID: m.ID, Who: s.who(r.Context(), m, p != nil), When: m.ReceivedAt.In(loc).Format("Mon 2 Jan 2006, 15:04"), Segments: listcore.SplitQuotes(body)}
		for _, a := range m.Attachments {
			mv.Files = append(mv.Files, fileView{ID: a.ID, MessageID: m.ID, Name: listcore.SafeFilename(a.Filename), Size: humanBytes(a.Size)})
		}
		v.Messages = append(v.Messages, mv)
	}
	s.r.app(w, http.StatusOK, "archive_thread", s.archivePage(r.Context(), l, p, v, threadExcerpt(v)))
}

// threadExcerpt is the thread page's search snippet: the subject and the
// first few words of the opening message, quotes folded away.
func threadExcerpt(v threadView) string {
	subject := strings.TrimSpace(v.Subject)
	var body string
	for _, m := range v.Messages {
		for _, seg := range m.Segments {
			if !seg.Quoted && strings.TrimSpace(seg.Text) != "" {
				body = strings.Join(strings.Fields(seg.Text), " ")
				break
			}
		}
		if body != "" {
			break
		}
	}
	out := subject
	if body != "" {
		rs := []rune(body)
		if len(rs) > 155 {
			rs = rs[:155]
			out += " — " + strings.TrimSpace(string(rs)) + "…"
		} else {
			out += " — " + body
		}
	}
	return out
}
func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}

func (s *site) archiveFile(w http.ResponseWriter, r *http.Request) {
	l, _, ok := s.archiveAccess(w, r)
	if !ok {
		return
	}
	mid, e1 := strconv.ParseInt(r.PathValue("mid"), 10, 64)
	aid, e2 := strconv.ParseInt(r.PathValue("aid"), 10, 64)
	if e1 != nil || e2 != nil {
		s.notFound(w)
		return
	}
	a, err := s.App.Store.AttachmentData(r.Context(), l.ID, mid, aid)
	if err != nil {
		s.notFound(w)
		return
	}
	// The sender chose the declared type, so it is never served: a fixed type
	// and a forced download mean a file cannot render as a page on our origin.
	s.download(w, "application/octet-stream", a.Filename, a.Data)
}

// ---- admin: home, members ----

// adminHome sends staff to their list's admin. The web app manages one list
// for now: there is no list picker and no way to create a list here (the model
// holds several; the command line can create more). With more than one
// staff list this goes to the first.
func (s *site) adminHome(w http.ResponseWriter, r *http.Request, p listcore.Principal) {
	staff, err := s.App.Auth.StaffLists(r.Context(), p)
	if err != nil {
		s.serverError(w)
		return
	}
	if len(staff) == 0 {
		s.notFound(w)
		return
	}
	s.back(w, r, "/admin/"+staff[0].List.Slug+"/members")
}

func (s *site) adminRoot(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber) {
	s.back(w, r, "/admin/"+l.Slug+"/members")
}

type memberRow struct {
	ID                                      int64
	Name, Email, Role, Mode                 string
	NeedsApproval, NeedsConfirm, Suppressed bool
	IsStaff, Left, Unverified               bool
	// ModeValue is the delivery mode itself (Mode is its label); CanManage says
	// whether the signed-in organiser may change this person.
	ModeValue string
	CanManage bool
	// TwoStep: the person has a second step on, which an owner may reset.
	TwoStep bool
	// ShowEmail puts the address under the name. Addresses are hidden by
	// default; they show for people who have no name (the address is all there
	// is to go by) and for rows that need an organiser's attention.
	ShowEmail bool
}

// todoItem is one thing an organiser has not done yet after setting up.
type todoItem struct{ Text, Href string }

type membersView struct {
	// Todo nudges away from the placeholders a fresh installation starts with.
	Todo    []todoItem
	Rows    []memberRow
	Active  int
	IsOwner bool
	Roles   []string
	// Modes are the delivery modes an organiser can set for a member, and
	// DefaultMode the one the add form starts on (the list's default).
	Modes       []modeOption
	DefaultMode listcore.DeliveryMode
	// ShowAddresses is the page-wide switch (?addresses=1): the table is
	// plain names until an organiser asks to see everyone's address.
	ShowAddresses bool
}

func (s *site) membersPage(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber) {
	s.renderMembers(w, r, p, l, me, http.StatusOK, "", "")
}

func (s *site) renderMembers(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber, status int, notice, problem string) {
	subs, err := s.App.Store.Members(r.Context(), l.ID)
	if err != nil {
		s.logf("members", "err", err)
		s.serverError(w)
		return
	}
	v := membersView{IsOwner: me.Sub.Role == listcore.RoleOwner, Roles: []string{"member", "moderator", "owner"}, DefaultMode: l.DefaultMode,
		ShowAddresses: r.URL.Query().Get("addresses") == "1"}
	if me.Sub.Role == listcore.RoleOwner && (l.Name == listcore.DefaultListName || l.SubjectTag == listcore.DefaultListName) {
		v.Todo = append(v.Todo, todoItem{"Give your list its own name and subject prefix. They still say “" + listcore.DefaultListName + "”, and members will see that.", "/admin/" + l.Slug + "/settings"})
	}
	if me.Member.DisplayName == "" {
		v.Todo = append(v.Todo, todoItem{"Add your name, so your posts don't show as “A member”.", "/me"})
	}
	for _, m := range []listcore.DeliveryMode{listcore.ModeAll, listcore.ModeDaily, listcore.ModeWeekly, listcore.ModeWebOnly} {
		v.Modes = append(v.Modes, modeOption{Value: string(m), Label: modeLabel(m)})
	}
	twoStep, _ := s.App.Store.TwoStepMembers(r.Context(), l.ID)
	var attention, rest []memberRow
	for _, x := range subs {
		row := memberRow{ID: x.Member.ID, ModeValue: string(x.Sub.Mode), CanManage: mayManage(me, x), TwoStep: twoStep[x.Member.ID], Name: x.Member.DisplayName, Email: x.Member.Email, Role: string(x.Sub.Role), Mode: modeLabel(x.Sub.Mode),
			NeedsApproval: x.Sub.Status == listcore.StatusPendingApproval, NeedsConfirm: x.Sub.Status == listcore.StatusPendingConfirmation,
			Suppressed: x.Sub.Suppressed && x.Sub.Active, IsStaff: x.Sub.Role != listcore.RoleMember, Left: x.Sub.Status == listcore.StatusUnsubscribed,
			Unverified: x.Sub.ConsentUnverified && x.Sub.Active}
		if x.Sub.Active {
			v.Active++
		}
		needsAttention := row.NeedsApproval || row.NeedsConfirm || row.Suppressed
		row.ShowEmail = v.ShowAddresses || needsAttention
		if needsAttention {
			attention = append(attention, row)
		} else {
			rest = append(rest, row)
		}
	}
	v.Rows = append(attention, rest...)
	pg := s.page(p, l, s.adminNav(l, me, "members"), v)
	pg.Notice, pg.Err = notice, problem
	s.r.app(w, status, "admin_members", pg)
}

func (s *site) memberID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil
}

// mayManage says whether the actor may act on the target: owners on anyone,
// moderators only on plain members.
func mayManage(actor, target listcore.Subscriber) bool {
	if actor.Sub.Role == listcore.RoleOwner {
		return true
	}
	return target.Sub.Role == listcore.RoleMember && target.Member.ID != actor.Member.ID
}

// confirmView is the "are you sure" page shown before a destructive member
// action. It is an ordinary page rather than a pop-up: Parley serves no
// JavaScript, and a page works everywhere and leaves the choice undoable by
// going back.
type confirmView struct {
	ID                                           int64
	Name, Email, Action, Heading, Detail, Button string
}

// memberConfirm shows the confirmation for removing or erasing a member. The
// POST it leads to checks the same rules again; these checks only keep people
// from being offered something they will be refused.
func (s *site) memberConfirm(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber) {
	id, ok := s.memberID(r)
	if !ok {
		s.notFound(w)
		return
	}
	target, err := s.App.Store.SubscriberByMemberID(r.Context(), l.ID, id)
	if err != nil {
		s.notFound(w)
		return
	}
	who := target.Member.DisplayName
	if who == "" {
		who = target.Member.Email
	}
	v := confirmView{ID: id, Name: who, Email: target.Member.Email, Action: r.PathValue("action")}
	switch v.Action {
	case "remove":
		if !mayManage(me, target) || target.Member.ID == me.Member.ID {
			s.renderMembers(w, r, p, l, me, http.StatusBadRequest, "", "You can't remove that person.")
			return
		}
		v.Heading = "Remove " + who + "?"
		v.Detail = "They stop getting email from this list. Their consent record and what they posted stay, and they can join again later."
		v.Button = "Yes, remove"
	case "reset2fa":
		if me.Sub.Role != listcore.RoleOwner || target.Member.ID == me.Member.ID {
			s.renderMembers(w, r, p, l, me, http.StatusBadRequest, "", "Only an owner can reset someone else's two-step sign-in. Reset your own from My account.")
			return
		}
		v.Heading = "Reset two-step sign-in for " + who + "?"
		v.Detail = "Their authenticator app, security keys and recovery codes are removed, so their emailed link signs them in on its own until they set it up again. We email them to say so. Only do this when you are sure it is them asking: for instance, they have lost their phone and their recovery codes."
		v.Button = "Yes, reset it"
	case "erase":
		if me.Sub.Role != listcore.RoleOwner {
			s.renderMembers(w, r, p, l, me, http.StatusBadRequest, "", "Only an owner can erase someone.")
			return
		}
		v.Heading = "Erase " + who + "?"
		v.Detail = "Their name and email address are removed from their records and from everything they posted. Their posts stay in the archive under \"Former member\". This can't be undone."
		v.Button = "Yes, erase"
	default:
		s.notFound(w)
		return
	}
	s.r.app(w, http.StatusOK, "admin_confirm", s.page(p, l, s.adminNav(l, me, "members"), v))
}

func (s *site) memberAction(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber) {
	id, ok := s.memberID(r)
	if !ok {
		s.notFound(w)
		return
	}
	ctx := r.Context()
	target, err := s.App.Store.SubscriberByMemberID(ctx, l.ID, id)
	if err != nil {
		s.notFound(w)
		return
	}
	fail := func(msg string) { s.renderMembers(w, r, p, l, me, http.StatusBadRequest, "", msg) }
	done := func(msg string) { s.renderMembers(w, r, p, l, me, http.StatusOK, msg, "") }
	switch r.PathValue("action") {
	case "approve":
		if !mayManage(me, target) {
			fail("You can't change that person.")
			return
		}
		notified, err := s.App.Admin.Approve(ctx, l, id)
		switch {
		case errors.Is(err, listcore.ErrNotFound):
			fail("They aren't waiting for approval.")
		case err != nil:
			s.logf("approve", "err", err)
			s.serverError(w)
		case !notified:
			done("Approved. The email telling them failed, so let them know yourself.")
		default:
			done("Approved and told")
		}
	case "resend":
		if !mayManage(me, target) {
			fail("You can't change that person.")
			return
		}
		switch err := s.App.Admin.SendReconfirmation(ctx, l, id); {
		case errors.Is(err, listcore.ErrNotFound):
			fail("They aren't waiting to confirm.")
		case errors.Is(err, listcore.ErrResendTooSoon):
			fail("A confirmation went to them less than an hour ago. Try again later.")
		case errors.Is(err, listcore.ErrNotSent):
			fail("The email could not be sent. Try again in a minute.")
		case err != nil:
			s.logf("resend", "err", err)
			s.serverError(w)
		default:
			done("Confirmation email sent")
		}
	case "reset2fa":
		if me.Sub.Role != listcore.RoleOwner || target.Member.ID == me.Member.ID || s.App.TwoFactor == nil {
			fail("Only an owner can reset someone else's two-step sign-in.")
			return
		}
		if err := s.App.TwoFactor.Reset(ctx, target.Member); err != nil {
			s.logf("reset two-step", "err", err)
			s.serverError(w)
			return
		}
		done("Two-step sign-in reset. They have been emailed.")
	case "remove":
		if !mayManage(me, target) || target.Member.ID == me.Member.ID {
			fail("You can't remove that person.")
			return
		}
		if target.Sub.Role == listcore.RoleOwner && s.ownerCount(ctx, l) <= 1 {
			fail("A list needs an owner. Make someone else the owner first.")
			return
		}
		if err := s.App.Store.Unsubscribe(ctx, l.ID, id, listcore.ReasonAdmin); err != nil && !errors.Is(err, listcore.ErrNotFound) {
			s.serverError(w)
			return
		}
		done("Removed")
	case "mode":
		if !mayManage(me, target) || target.Sub.Status == listcore.StatusUnsubscribed {
			fail("You can't change that person.")
			return
		}
		mode, ok := organiserMode(r.PostFormValue("mode"))
		if !ok {
			fail("That isn't a way of getting email.")
			return
		}
		if err := s.App.Store.SetMode(ctx, l.ID, id, mode); err != nil {
			s.serverError(w)
			return
		}
		done("Saved. They now get: " + strings.ToLower(modeLabel(mode)) + ".")
	case "role":
		if me.Sub.Role != listcore.RoleOwner {
			fail("Only an owner can change roles.")
			return
		}
		role := listcore.Role(r.PostFormValue("role"))
		if role != listcore.RoleMember && role != listcore.RoleModerator && role != listcore.RoleOwner {
			fail("That isn't a role.")
			return
		}
		if target.Sub.Role == listcore.RoleOwner && role != listcore.RoleOwner && s.ownerCount(ctx, l) <= 1 {
			fail("A list needs an owner. Make someone else the owner first.")
			return
		}
		if err := s.App.Store.SetRole(ctx, l.ID, id, role); err != nil {
			s.serverError(w)
			return
		}
		done("Saved")
	case "unsuppress":
		if me.Sub.Role != listcore.RoleOwner {
			fail("Only an owner can restart delivery to a paused address.")
			return
		}
		if sups, err := s.App.Store.Suppressions(ctx); err == nil {
			for _, x := range sups {
				if strings.EqualFold(x.Email, target.Member.Email) && x.Reason == "complaint" {
					fail("That person marked a message as spam, so delivery stays off. Ask them to rejoin from the sign-up form if they want back in.")
					return
				}
			}
		}
		if err := s.App.Store.Unsuppress(ctx, target.Member.Email); err != nil {
			s.serverError(w)
			return
		}
		done("Delivery to them will be tried again. If it bounces again they'll be paused again.")
	case "erase":
		if me.Sub.Role != listcore.RoleOwner {
			fail("Only an owner can erase someone.")
			return
		}
		if r.PostFormValue("confirm") != "yes" {
			fail("Erasing can't be undone: use the Erase button on the members page and confirm.")
			return
		}
		if err := s.App.Admin.EraseMember(ctx, id); err != nil {
			fail(capitalise(err.Error()) + ".")
			return
		}
		done("Erased. Their name and address are gone; what they wrote stays under \"Former member\".")
	default:
		s.notFound(w)
	}
}

func (s *site) ownerCount(ctx context.Context, l listcore.List) int {
	subs, err := s.App.Store.Members(ctx, l.ID)
	if err != nil {
		return 0
	}
	n := 0
	for _, x := range subs {
		if x.Sub.Role == listcore.RoleOwner && x.Sub.Active {
			n++
		}
	}
	return n
}

func (s *site) memberAdd(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber) {
	email, ok := listcore.ParseAddress(r.PostFormValue("email"))
	if !ok {
		s.renderMembers(w, r, p, l, me, http.StatusBadRequest, "", "That doesn't look like an email address.")
		return
	}
	name := listcore.CleanName(r.PostFormValue("name"))
	mode, ok := organiserMode(r.PostFormValue("mode"))
	if !ok {
		mode = l.DefaultMode
	}
	if _, err := s.App.Store.AddMember(r.Context(), l.ID, listcore.Member{Email: email, DisplayName: name}, listcore.RoleMember, mode); err != nil {
		s.renderMembers(w, r, p, l, me, http.StatusBadRequest, "", "They already have a record on this list. If they left, they can rejoin from your sign-up form.")
		return
	}
	s.renderMembers(w, r, p, l, me, http.StatusOK, "Added "+email+". Gets email: "+strings.ToLower(modeLabel(mode))+".", "")
}

// organiserMode reads a delivery mode an organiser chose. Organisers may pick
// any mode, including ones the list does not offer members themselves.
func organiserMode(v string) (listcore.DeliveryMode, bool) {
	switch m := listcore.DeliveryMode(v); m {
	case listcore.ModeAll, listcore.ModeDaily, listcore.ModeWeekly, listcore.ModeWebOnly:
		return m, true
	}
	return "", false
}

func (s *site) memberData(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber) {
	id, ok := s.memberID(r)
	if !ok {
		s.notFound(w)
		return
	}
	if _, err := s.App.Store.SubscriberByMemberID(r.Context(), l.ID, id); err != nil {
		s.notFound(w)
		return
	}
	b, err := s.App.Admin.MemberJSONForList(r.Context(), l.ID, id)
	if err != nil {
		s.serverError(w)
		return
	}
	s.download(w, "application/json", "member-data.json", b)
}

func (s *site) membersCSV(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber) {
	var b strings.Builder
	if err := s.App.Admin.ExportCSV(r.Context(), l, &b); err != nil {
		s.serverError(w)
		return
	}
	s.download(w, "text/csv; charset=utf-8", l.Slug+"-members.csv", []byte(b.String()))
}

// ---- admin: moderation ----

type heldRow struct {
	ID                                   int64
	Subject, Reason, From, When, Preview string
	Attachments                          string
	CanBlock                             bool
}

type moderationView struct {
	Held    []heldRow
	Blocked []string
}

var holdReasons = map[string]string{
	"non_member": "not a member", "auth_failed": "sender not verified", "not_permitted": "not allowed to post",
	"rate_limited": "too many posts", "first_posts": "new member's first posts", "attachment_too_large": "attachment too big",
	"blocked_attachment_type": "blocked file type", "inline_too_large": "images too big", "ambiguous_from": "unclear sender",
	"looks_automatic": "looks like an automatic reply",
}

func (s *site) moderationPage(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber) {
	s.renderModeration(w, r, p, l, me, http.StatusOK, "", "")
}

func (s *site) renderModeration(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber, status int, notice, problem string) {
	held, err := s.App.Store.HeldMessages(r.Context(), l.ID)
	if err != nil {
		s.logf("held", "err", err)
		s.serverError(w)
		return
	}
	var v moderationView
	if v.Blocked, err = s.App.Store.DeniedSenders(r.Context(), l.ID); err != nil {
		s.logf("blocked", "err", err)
		s.serverError(w)
		return
	}
	loc := l.Location()
	for _, m := range held {
		reason := holdReasons[m.HoldReason]
		if reason == "" {
			reason = m.HoldReason
		}
		from := m.FromEmail
		if n := strings.TrimSpace(m.FromName); n != "" {
			from = n + " <" + m.FromEmail + ">"
		}
		text := m.Text
		if strings.TrimSpace(text) == "" && m.HTML != "" {
			text = listcore.PlainFromHTML(m.HTML)
		}
		preview := strings.TrimSpace(listcore.TrimQuotes(text))
		if rs := []rune(preview); len(rs) > 400 {
			preview = string(rs[:400]) + "…"
		}
		row := heldRow{CanBlock: m.HoldReason != "auth_failed" && m.HoldReason != "ambiguous_from", ID: m.ID, Subject: subjectOf(m), Reason: reason, From: from, When: m.ReceivedAt.In(loc).Format("Mon 2 Jan, 15:04"), Preview: preview}
		if n := len(m.Attachments); n > 0 {
			row.Attachments = fmt.Sprintf("%d attachment%s", n, map[bool]string{true: "", false: "s"}[n == 1])
		}
		v.Held = append(v.Held, row)
	}
	pg := s.page(p, l, s.adminNav(l, me, "moderation"), v)
	pg.Notice, pg.Err = notice, problem
	s.r.app(w, status, "admin_moderation", pg)
}

func (s *site) moderationAction(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber) {
	id, ok := s.memberID(r)
	if !ok {
		s.notFound(w)
		return
	}
	ctx := r.Context()
	var err error
	var done string
	switch r.PathValue("action") {
	case "approve":
		err, done = s.App.Mod.Approve(ctx, l.ID, id), "Approved: it's on its way to the list"
	case "reject":
		err, done = s.App.Mod.Reject(ctx, l.ID, id), "Rejected and deleted"
	case "block":
		err, done = s.App.Mod.Block(ctx, l.ID, id), "Rejected, and that sender is blocked from now on"
	default:
		s.notFound(w)
		return
	}
	switch {
	case errors.Is(err, listcore.ErrCannotBlock):
		s.renderModeration(w, r, p, l, me, http.StatusBadRequest, "", "That sender wasn't verified, so the address may be a forgery of a real member. Reject the post instead.")
	case errors.Is(err, listcore.ErrNotFound):
		s.renderModeration(w, r, p, l, me, http.StatusOK, "", "Someone else already dealt with that post.")
	case err != nil:
		s.logf("moderate", "err", err)
		s.serverError(w)
	default:
		s.renderModeration(w, r, p, l, me, http.StatusOK, done, "")
	}
}

func (s *site) unblockSender(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber) {
	if err := s.App.Store.AllowSender(r.Context(), l.ID, r.PostFormValue("email")); err != nil {
		s.logf("unblock", "err", err)
		s.serverError(w)
		return
	}
	s.renderModeration(w, r, p, l, me, http.StatusOK, "Unblocked: their posts reach the list's usual checks again", "")
}

// ---- admin: import ----

type importView struct {
	Max     int
	Report  *listcore.ImportReport
	Mailed  int
	Example string
}

// importExample serves the sample CSV the import page offers.
func (s *site) importExample(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber) {
	secure(w.Header(), csp)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="parley-members-example.csv"`)
	io.WriteString(w, listcore.ImportExampleCSV)
}

func (s *site) importPage(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber) {
	s.r.app(w, http.StatusOK, "admin_import", s.page(p, l, s.adminNav(l, me, "import"), importView{Example: listcore.ImportExampleCSV, Max: listcore.MaxImportRows}))
}

func (s *site) importPost(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber) {
	view := func(status int, v importView, problem string) {
		pg := s.page(p, l, s.adminNav(l, me, "import"), v)
		pg.Err = problem
		s.r.app(w, status, "admin_import", pg)
	}
	f, _, err := r.FormFile("file")
	if err != nil {
		view(http.StatusBadRequest, importView{Example: listcore.ImportExampleCSV, Max: listcore.MaxImportRows}, "Choose a CSV file first.")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxImportBytes+1))
	if err != nil || len(data) > maxImportBytes {
		view(http.StatusRequestEntityTooLarge, importView{Example: listcore.ImportExampleCSV, Max: listcore.MaxImportRows}, "That file is too large. Split it into smaller ones.")
		return
	}
	reconfirm := r.PostFormValue("reconfirm") != ""
	rep, err := s.App.Admin.ImportCSV(r.Context(), l, strings.NewReader(string(data)), listcore.ImportOptions{Reconfirm: reconfirm})
	if err != nil {
		view(http.StatusBadRequest, importView{Example: listcore.ImportExampleCSV, Max: listcore.MaxImportRows}, capitalise(err.Error())+".")
		return
	}
	v := importView{Example: listcore.ImportExampleCSV, Max: listcore.MaxImportRows, Report: &rep}
	if reconfirm {
		v.Mailed = s.sendReconfirmations(r.Context(), l)
	}
	view(http.StatusOK, v, "")
}

// sendReconfirmations mails everyone still waiting to confirm. A closed browser
// tab or a proxy timeout must not stop it halfway, so it outlives the request.
func (s *site) sendReconfirmations(ctx context.Context, l listcore.List) int {
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer cancel()
	n, err := s.App.Admin.SendReconfirmations(bg, l)
	if err != nil {
		s.logf("reconfirm", "err", err)
	}
	return n
}

// ---- admin: settings, digests, DNS ----

type choice struct {
	Value, Label string
	Selected     bool
}

type settingsView struct {
	F                                                                      listcore.List
	AttachmentMB                                                           int64
	Joins, Posts, NonMembers, DefaultModes, AllowedModes, Weekdays, Images []choice
	Snippet                                                                string
	// SignupOn and SignupNote say whether the saved list takes public sign-ups,
	// and if not why, so a form that shows the "not taking sign-ups" page is
	// explained.
	SignupOn   bool
	SignupNote string
	// Site is the instance-wide look of the place, on the same page.
	Site setupView
}

func pick(cur string, opts ...string) []choice {
	var out []choice
	for i := 0; i+1 < len(opts); i += 2 {
		out = append(out, choice{Value: opts[i], Label: opts[i+1], Selected: opts[i] == cur})
	}
	return out
}

// settingsView builds the page for the values shown (l) and says what the saved
// list (saved) does, which differs after a save that was refused.
func (s *site) settingsView(l, saved listcore.List) settingsView {
	v := settingsView{F: l, AttachmentMB: l.MaxAttachmentBytes >> 20, Site: s.setupView()}
	switch {
	case listcore.OpensToPublic(saved):
		v.SignupOn, v.SignupNote = true, "The form is on."
	case saved.JoinPolicy != listcore.JoinOpen && saved.JoinPolicy != listcore.JoinApproval:
		v.SignupNote = "The form is off: joining is set to invite only, so visitors see \"This list isn't taking sign-ups\". Choose \"Anyone can ask\" or \"Anyone can join\" under Joining and save."
	default:
		v.SignupNote = "The form is off: the list has no privacy notice, so visitors see \"This list isn't taking sign-ups\". Write one under Privacy notice and save."
	}
	v.Joins = pick(string(l.JoinPolicy), "invite_only", "Invite only: the sign-up form is off", "approval", "Anyone can ask; an organiser approves", "open", "Anyone can join after confirming their email")
	v.Posts = pick(string(l.PostPolicy), "any_member", "Any member", "approved_posters", "Only members you've allowed", "moderators_only", "Only moderators and owners (announcements)")
	v.NonMembers = pick(string(l.NonMemberPolicy), "reject", "Rejected", "hold", "Held for a moderator", "accept", "Accepted if the sender is verified")
	v.DefaultModes = pick(string(l.DefaultMode), "all", modeLabel("all"), "daily", modeLabel("daily"), "weekly", modeLabel("weekly"), "web_only", modeLabel("web_only"))
	for _, m := range []listcore.DeliveryMode{listcore.ModeAll, listcore.ModeDaily, listcore.ModeWeekly, listcore.ModeWebOnly} {
		v.AllowedModes = append(v.AllowedModes, choice{Value: string(m), Label: modeLabel(m), Selected: l.Allows(m)})
	}
	v.Weekdays = pick(strconv.Itoa(l.DigestWeekday), "1", "Monday", "2", "Tuesday", "3", "Wednesday", "4", "Thursday", "5", "Friday", "6", "Saturday", "0", "Sunday")
	v.Images = pick(string(l.RemoteImages), "block", "Blocked (recommended)", "allow", "Allowed")
	base := strings.TrimRight(s.App.BaseURL, "/")
	v.Snippet = embedSnippet(base, l.Slug, s.Turnstile != nil, s.TurnstileSiteKey, s.TurnstileScriptURL, s.Shadow)
	return v
}

// embedSnippet is the copy-paste sign-up form shown in the admin. When the
// Turnstile check is on, it carries the widget too: the form is refused without
// the token the widget adds, and the widget needs JavaScript. A shadow check
// adds its own invisible widget, which the form does not depend on.
func embedSnippet(base, slug string, turnstile bool, siteKey, scriptURL string, shadow *Shadow) string {
	var widget, scripts string
	if turnstile {
		if siteKey == "" {
			siteKey = "YOUR_TURNSTILE_SITE_KEY"
		}
		if scriptURL == "" {
			scriptURL = turnstileScriptURL
		}
		widget = fmt.Sprintf("  <div class=\"cf-turnstile\" data-sitekey=\"%s\"></div>\n", siteKey)
		scripts = fmt.Sprintf("\n<script src=\"%s\" async defer></script>", scriptURL)
	}
	if shadow != nil {
		widget += fmt.Sprintf("  <div class=\"detomate\" data-sitekey=\"%s\"></div>\n", shadow.SiteKey)
		scripts += fmt.Sprintf("\n<script src=\"%s/turnstile/v0/api.js?mode=alongside\" async defer></script>", shadow.URL)
	}
	return fmt.Sprintf(`<form method="post" action="%s/lists/%s/subscribe">
  <label>Email <input type="email" name="email" required></label>
  <label>Name <input type="text" name="name"></label>
  <label><input type="checkbox" name="consent" value="1" required> I agree to the privacy notice</label>
  <input type="text" name="website" tabindex="-1" autocomplete="off" hidden>
%s  <button type="submit">Join</button>
</form>%s`, base, slug, widget, scripts)
}

func (s *site) settingsPage(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber) {
	pg := s.page(p, l, s.adminNav(l, me, "settings"), s.settingsView(l, l))
	s.r.app(w, http.StatusOK, "admin_settings", pg)
}

// setupView is the whole Setup page: the instance-wide look of the place —
// theme, homepage, logo, favicon and analytics — not any list's rules.
type setupView struct {
	// Accent is the effective brand colour, prefilled in the custom picker;
	// CustomAccent is true when it is not one of the presets.
	Accent       string
	CustomAccent bool
	Presets      []presetView
	ThemeGroups  []themeGroup
	// Home is the stored homepage text (empty fields mean the built-in wording).
	Home listcore.Home
	// Tracking is the optional analytics configuration.
	Tracking listcore.Tracking
}

type presetView struct {
	Name, Hex, Class string
	Checked          bool
}

type choiceView struct {
	Value, Label, Hint string
	Checked            bool
}

// themeGroup is one radio group of the theme: its form field and its options.
type themeGroup struct {
	Name, Title, Hint string
	Choices           []choiceView
}

// themeFields are the theme's radio groups, in page order.
var themeFields = []struct {
	name, title, hint string
	choices           []listcore.ThemeChoice
	get               func(listcore.Theme) string
	set               func(*listcore.Theme, string)
}{
	{"theme_neutrals", "Background tone", "Tinted gives the page and cards a trace of your brand colour; neutral keeps them plain grey.",
		listcore.ThemeNeutrals, func(t listcore.Theme) string { return t.Neutrals }, func(t *listcore.Theme, v string) { t.Neutrals = v }},
	{"theme_radius", "Corners", "",
		listcore.ThemeRadii, func(t listcore.Theme) string { return t.Radius }, func(t *listcore.Theme, v string) { t.Radius = v }},
	{"theme_font", "Typeface", "System fonts only: nothing is downloaded, so pages stay fast and private.",
		listcore.ThemeFonts, func(t listcore.Theme) string { return t.Font }, func(t *listcore.Theme, v string) { t.Font = v }},
	{"theme_header", "Top bar", "",
		listcore.ThemeHeaders, func(t listcore.Theme) string { return t.Header }, func(t *listcore.Theme, v string) { t.Header = v }},
	{"theme_scheme", "Light and dark", "Auto follows each visitor's device, and they can switch in the footer.",
		listcore.ThemeSchemes, func(t listcore.Theme) string { return t.Scheme }, func(t *listcore.Theme, v string) { t.Scheme = v }},
}

func (s *site) setupView() setupView {
	t := s.theme(context.Background())
	home, err := s.App.Store.Home(context.Background())
	if err != nil {
		s.logf("home", "err", err)
	}
	track, err := s.App.Store.Tracking(context.Background())
	if err != nil {
		s.logf("tracking", "err", err)
	}
	v := setupView{Accent: t.Accent, CustomAccent: true, Home: home, Tracking: track}
	for i, p := range listcore.AccentPresets {
		on := strings.EqualFold(p.Hex, t.Accent)
		v.CustomAccent = v.CustomAccent && !on
		v.Presets = append(v.Presets, presetView{Name: p.Name, Hex: p.Hex, Class: "sw-" + strconv.Itoa(i), Checked: on})
	}
	for _, f := range themeFields {
		g := themeGroup{Name: f.name, Title: f.title, Hint: f.hint}
		cur := f.get(t)
		for _, c := range f.choices {
			g.Choices = append(g.Choices, choiceView{Value: c.Value, Label: c.Label, Hint: c.Hint, Checked: c.Value == cur})
		}
		v.ThemeGroups = append(v.ThemeGroups, g)
	}
	return v
}

// themeForm reads the theme part of the Setup form on top of the current one.
// ok is false, with a message, when a value is not one the form offers.
func themeForm(r *http.Request, cur listcore.Theme) (next listcore.Theme, msg string) {
	next = cur
	if v := r.PostFormValue("accent_preset"); v != "" {
		raw := v
		if v == "custom" {
			raw = r.PostFormValue("accent")
		} else {
			known := false
			for _, p := range listcore.AccentPresets {
				known = known || strings.EqualFold(p.Hex, v)
			}
			if !known {
				return cur, "Choose one of the colours offered, or a custom colour."
			}
		}
		a, err := listcore.ParseAccent(raw)
		if err != nil {
			return cur, "The brand colour must be a hex value like #c8402a."
		}
		next.Accent = a
	}
	for _, f := range themeFields {
		if !r.PostForm.Has(f.name) {
			continue
		}
		v := r.PostFormValue(f.name)
		known := false
		for _, c := range f.choices {
			known = known || c.Value == v
		}
		if !known {
			return cur, "Choose one of the options offered for " + strings.ToLower(f.title) + "."
		}
		f.set(&next, v)
	}
	return next, ""
}

// setupPage is where the Setup tab used to be: the site's look now lives on
// the Settings page, and old links and bookmarks land there.
func (s *site) setupPage(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber) {
	s.back(w, r, "/admin/"+l.Slug+"/settings#look")
}

// siteChanges is the instance-wide part of the Settings form (the site's look,
// homepage, logo, favicon and analytics), parsed and checked but not yet saved.
// Each part is present only when the form carried its fields, so a partial post
// changes nothing it did not mention.
type siteChanges struct {
	cur, next           listcore.Theme
	home                listcore.Home
	setHome             bool
	logo, favicon       listcore.BrandAsset
	logoAct, faviconAct brandAction
	track               listcore.Tracking
	setTracking         bool
}

// parseSite reads and validates the site part of the form. A non-empty message
// means something was refused and nothing should be saved.
func (s *site) parseSite(r *http.Request) (siteChanges, string) {
	var ch siteChanges
	ch.cur = s.theme(r.Context())
	var msg string
	if ch.next, msg = themeForm(r, ch.cur); msg != "" {
		return ch, msg
	}
	if ch.setHome = r.PostForm.Has("home_title"); ch.setHome {
		var ok bool
		if ch.home, ok = homeForm(r); !ok {
			return ch, "The homepage text is too long: title 100, description 300, heading 150, intro 2000 characters at most."
		}
	}
	var err error
	if ch.logo, ch.logoAct, err = formBrand(r, "logo", maxLogoDim); err != nil {
		return ch, "The logo must be a PNG, JPEG, GIF, WebP or SVG image of at most 2 MB."
	}
	if ch.favicon, ch.faviconAct, err = formBrand(r, "favicon", maxFaviconDim); err != nil {
		return ch, "The favicon must be a PNG, JPEG, GIF, WebP or SVG image of at most 2 MB."
	}
	if ch.setTracking = r.PostForm.Has("tracking_url"); ch.setTracking {
		if u := strings.TrimSpace(r.PostFormValue("tracking_url")); u != "" {
			if trackingHost(u) == "" {
				return ch, "The analytics script must be a full https:// address, like https://umami.example.org/script.js."
			}
			ch.track.ScriptURL = u
			ch.track.WebsiteID = strings.TrimSpace(r.PostFormValue("tracking_id"))
			if len(ch.track.WebsiteID) > 100 {
				return ch, "The analytics website id is too long (100 characters at most)."
			}
		}
	}
	return ch, ""
}

// applySite saves what parseSite accepted.
func (s *site) applySite(ctx context.Context, ch siteChanges) error {
	if ch.next != ch.cur {
		// Only what changed is written: the form always submits every field,
		// and a save that did not touch the colour must not pin it in the
		// database, which would silently shadow PARLEY_ACCENT.
		stored, err := s.App.Store.Theme(ctx)
		if err != nil {
			return err
		}
		if ch.next.Accent != ch.cur.Accent {
			stored.Accent = ch.next.Accent
		}
		for _, f := range themeFields {
			if f.get(ch.next) != f.get(ch.cur) {
				f.set(&stored, f.get(ch.next))
			}
		}
		if err := s.App.Store.SetTheme(ctx, stored); err != nil {
			return err
		}
	}
	if ch.setHome {
		if err := s.App.Store.SetHome(ctx, ch.home); err != nil {
			return err
		}
	}
	if ch.logoAct != brandKeep {
		a := listcore.BrandAsset{}
		if ch.logoAct == brandSet {
			a = ch.logo
		}
		if err := s.App.Store.SetLogo(ctx, a); err != nil {
			return err
		}
	}
	if ch.faviconAct != brandKeep {
		a := listcore.BrandAsset{}
		if ch.faviconAct == brandSet {
			a = ch.favicon
		}
		if err := s.App.Store.SetFavicon(ctx, a); err != nil {
			return err
		}
	}
	if ch.setTracking {
		if err := s.App.Store.SetTracking(ctx, ch.track); err != nil {
			return err
		}
	}
	return nil
}

func atoi(r *http.Request, name string, def, min, max int) (int, bool) {
	v := strings.TrimSpace(r.PostFormValue(name))
	if v == "" {
		return def, true
	}
	n, err := strconv.Atoi(v)
	return n, err == nil && n >= min && n <= max
}

// homeLimits caps the editable homepage text; every field is optional.
var homeLimits = [4]int{100, 300, 150, 2000}

// homeForm reads the four homepage fields; ok is false when any is too long.
func homeForm(r *http.Request) (listcore.Home, bool) {
	raw := [4]string{r.PostFormValue("home_title"), r.PostFormValue("home_description"),
		r.PostFormValue("home_heading"), r.PostFormValue("home_intro")}
	var h listcore.Home
	for i, v := range raw {
		v = strings.TrimSpace(strings.ReplaceAll(v, "\r\n", "\n"))
		if utf8.RuneCountInString(v) > homeLimits[i] {
			return h, false
		}
		switch i {
		case 0:
			h.Title = v
		case 1:
			h.Description = v
		case 2:
			h.Heading = v
		case 3:
			h.Intro = v
		}
	}
	return h, true
}

// parseList reads and validates the list part of the Settings form on top of
// the saved list. A non-empty message means something was refused.
func (s *site) parseList(r *http.Request, l listcore.List) (listcore.List, string) {
	n := l
	if name := listcore.CleanName(r.PostFormValue("name")); name != "" {
		n.Name = name
	} else {
		return l, "The list needs a name."
	}
	if r.PostForm.Has("address") {
		addr, ok := listcore.ParseAddress(strings.TrimSpace(r.PostFormValue("address")))
		if !ok {
			return l, "That doesn't look like an email address."
		}
		n.Address = addr
	}
	n.JoinPolicy = listcore.JoinPolicy(r.PostFormValue("join_policy"))
	n.PostPolicy = listcore.PostPolicy(r.PostFormValue("post_policy"))
	n.NonMemberPolicy = listcore.NonMemberPolicy(r.PostFormValue("non_member_policy"))
	n.DefaultMode = listcore.DeliveryMode(r.PostFormValue("default_mode"))
	n.RemoteImages = listcore.RemoteImages(r.PostFormValue("remote_images"))
	switch n.JoinPolicy {
	case listcore.JoinOpen, listcore.JoinApproval, listcore.JoinInviteOnly:
	default:
		return l, "Choose how people join."
	}
	switch n.PostPolicy {
	case listcore.PostAnyMember, listcore.PostApprovedPosters, listcore.PostModeratorsOnly:
	default:
		return l, "Choose who can post."
	}
	switch n.NonMemberPolicy {
	case listcore.NonMemberReject, listcore.NonMemberHold, listcore.NonMemberAccept:
	default:
		return l, "Choose what happens to posts from non-members."
	}
	switch n.RemoteImages {
	case listcore.RemoteImagesBlock, listcore.RemoteImagesAllow:
	default:
		return l, "Choose how to treat remote images."
	}
	n.AllowedModes = nil
	for _, m := range r.PostForm["allowed"] {
		switch dm := listcore.DeliveryMode(m); dm {
		case listcore.ModeAll, listcore.ModeDaily, listcore.ModeWeekly, listcore.ModeWebOnly:
			n.AllowedModes = append(n.AllowedModes, dm)
		}
	}
	if !n.Allows(n.DefaultMode) {
		return l, "The mode for new members must be one members are allowed to choose."
	}
	notice := strings.TrimSpace(strings.ReplaceAll(r.PostFormValue("privacy_notice"), "\r\n", "\n"))
	if len(notice) > 4000 {
		return l, "The privacy notice is too long (4000 characters at most)."
	}
	if notice != strings.TrimSpace(l.PrivacyNotice) {
		n.PrivacyNotice = notice
		n.NoticeVersion = l.NoticeVersion + 1
	}
	if (n.JoinPolicy == listcore.JoinOpen || n.JoinPolicy == listcore.JoinApproval) && strings.TrimSpace(n.PrivacyNotice) == "" {
		return l, "Write a privacy notice before opening the list to sign-ups: people must see it before they confirm."
	}
	if _, err := time.LoadLocation(strings.TrimSpace(r.PostFormValue("timezone"))); err != nil || strings.TrimSpace(r.PostFormValue("timezone")) == "" {
		return l, "That isn't a timezone name. Try something like Europe/London."
	}
	n.Timezone = strings.TrimSpace(r.PostFormValue("timezone"))
	var ok bool
	if n.DigestHour, ok = atoi(r, "digest_hour", l.DigestHour, 0, 23); !ok {
		return l, "The digest hour is 0 to 23."
	}
	if n.DigestWeekday, ok = atoi(r, "digest_weekday", l.DigestWeekday, 0, 6); !ok {
		return l, "Choose a day for the weekly digest."
	}
	if n.HeldDays, ok = atoi(r, "held_days", l.HeldDays, 1, 365); !ok {
		return l, "Held posts are kept for 1 to 365 days."
	}
	if n.ModerateFirstN, ok = atoi(r, "moderate_first_n", l.ModerateFirstN, 0, 100); !ok {
		return l, "Holding first posts: 0 to 100."
	}
	mb, ok := atoi(r, "max_attachment_mb", int(l.MaxAttachmentBytes>>20), 0, 25)
	if !ok {
		return l, "The largest attachment is 0 to 25 MB."
	}
	n.MaxAttachmentBytes = int64(mb) << 20
	if n.MaxPostsPerSenderPerHour, ok = atoi(r, "max_per_sender", l.MaxPostsPerSenderPerHour, 1, 1000); !ok {
		return l, "Posts per member per hour: 1 to 1000."
	}
	if n.MaxPostsPerListPerHour, ok = atoi(r, "max_per_list", l.MaxPostsPerListPerHour, 1, 10000); !ok {
		return l, "Posts per list per hour: 1 to 10000."
	}
	n.SubjectTag = listcore.CleanTag(r.PostFormValue("subject_tag"))
	n.ArchivePublic = r.PostFormValue("archive_public") != ""
	n.QuoteTrimLive = r.PostFormValue("quote_trim_live") != ""
	return n, ""
}

func (s *site) settingsPost(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber) {
	// One form saves the list's rules and the site's look together. Each half
	// acts only when its fields are present.
	n := l
	bad := func(msg string) {
		pg := s.page(p, n, s.adminNav(l, me, "settings"), s.settingsView(n, l))
		pg.Err = "Not saved. " + msg
		s.r.app(w, http.StatusBadRequest, "admin_settings", pg)
	}
	listForm := r.PostForm.Has("name")
	if listForm {
		var msg string
		if n, msg = s.parseList(r, l); msg != "" {
			n = l
			bad(msg)
			return
		}
	}
	ch, msg := s.parseSite(r)
	if msg != "" {
		bad(msg)
		return
	}
	if listForm {
		if err := s.App.Store.UpdateList(r.Context(), n); err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				bad("Another list already uses that address.")
				return
			}
			s.logf("settings", "err", err)
			s.serverError(w)
			return
		}
	}
	if err := s.applySite(r.Context(), ch); err != nil {
		s.logf("settings", "err", err)
		s.serverError(w)
		return
	}
	pg := s.page(p, n, s.adminNav(n, me, "settings"), s.settingsView(n, n))
	pg.Notice = "Saved"
	s.r.app(w, http.StatusOK, "admin_settings", pg)
}

func (s *site) digestSend(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber) {
	n, err := s.App.Digest.SendNow(r.Context(), l.ID)
	if err != nil {
		s.logf("digest now", "err", err)
		s.serverError(w)
		return
	}
	s.renderMembers(w, r, p, l, me, http.StatusOK, fmt.Sprintf("%d digest email%s sent", n, map[bool]string{true: "", false: "s"}[n == 1]), "")
}

type dnsView struct {
	Domain string
	// Connection is the configuration and provider checks; Items the DNS ones.
	Connection []listcore.DNSItem
	Items      []listcore.DNSItem
	// Delivery is the outbox check, and Failures the posts it gave up on.
	Delivery []listcore.DNSItem
	Failures []failureRow
}

type failureRow struct {
	listcore.DeliveryFailure
	Ago, Hint string
}

func (s *site) dnsPage(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber) {
	s.renderDNS(w, r, p, l, me, http.StatusOK, "", "")
}

// retryDelivery puts one post's failed copies back in the queue.
func (s *site) retryDelivery(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.notFound(w)
		return
	}
	n, err := s.App.Store.RetryFailed(r.Context(), l.ID, id)
	switch {
	case err != nil:
		s.logf("retry delivery", "err", err)
		s.serverError(w)
	case n == 0:
		s.renderDNS(w, r, p, l, me, http.StatusBadRequest, "", "Nothing to retry for that post.")
	default:
		s.renderDNS(w, r, p, l, me, http.StatusOK, "Queued again. They go out in the next few seconds; refresh to see.", "")
	}
}

func (s *site) renderDNS(w http.ResponseWriter, r *http.Request, p listcore.Principal, l listcore.List, me listcore.Subscriber, status int, notice, problem string) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	var res listcore.Resolver = net.DefaultResolver
	if s.App.Resolver != nil {
		res = s.App.Resolver
	}
	// Ask the provider while the DNS lookups run: each can take seconds.
	var acct *listcore.AccountStatus
	done := make(chan struct{})
	go func() {
		defer close(done)
		if s.App.Account != nil {
			a := s.App.Account.CheckAccount(ctx)
			acct = &a
		}
	}()
	items := listcore.CheckDNS(ctx, res, l.Domain(), s.App.DNS)
	<-done
	seen, err := s.App.Store.LastWebhook(ctx)
	if err != nil {
		s.logf("dns", "err", err)
	}
	now := s.now()
	v := dnsView{Domain: l.Domain(), Items: items,
		Connection: listcore.CheckSetup(s.App.Setup, l.Domain(), acct, seen, now)}
	rep, err := s.App.Store.DeliveryReport(ctx, l.ID, now.Add(-listcore.DeliveryWindow))
	if err != nil {
		s.logf("delivery report", "err", err)
	}
	v.Delivery = listcore.CheckDelivery(rep, now)
	for _, f := range rep.Failures {
		v.Failures = append(v.Failures, failureRow{DeliveryFailure: f, Ago: listcore.DeliveryFailureAgo(f, now), Hint: listcore.DeliveryHint(f.LastError)})
	}
	pg := s.page(p, l, s.adminNav(l, me, "dns"), v)
	pg.Notice, pg.Err = notice, problem
	s.r.app(w, status, "admin_dns", pg)
}
