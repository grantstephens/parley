package httpd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/grantstephens/parley/listcore"
)

const maxFormBytes = 8 << 10

// Site serves the public joining pages.
type Site struct {
	J *listcore.Joiner
	// TrustHeader names the proxy-set header holding the visitor's IP.
	TrustHeader string
	// Accent, when set, is a hex colour that replaces the default coral in
	// every button, link and highlight. It reaches the browser through
	// /static/theme.css, because the CSP allows no inline styles.
	Accent string
	Log    *slog.Logger
	// App, when set, adds sign-in, the member area, the archive and the admin.
	App *App
}

type site struct {
	Site
	r *renderer
}

func NewSite(s Site) (http.Handler, error) {
	r, err := newRenderer()
	if err != nil {
		return nil, err
	}
	h := &site{Site: s, r: r}
	r.instance = h.instanceLook
	mux := http.NewServeMux()
	mux.HandleFunc("POST /lists/{slug}/subscribe", h.subscribe)
	mux.HandleFunc("GET /lists/{slug}/check-email", h.checkEmail)
	mux.HandleFunc("GET /c/{token}", h.confirmPage)
	mux.HandleFunc("POST /c/{token}", h.confirm)
	mux.HandleFunc("GET /u/{token}", h.unsubPage)
	mux.HandleFunc("POST /u/{token}", h.unsub)
	mux.HandleFunc("GET /m/{token}", h.managePage)
	mux.HandleFunc("POST /m/{token}", h.manage)
	mux.HandleFunc("GET /static/site.css", h.css)
	mux.HandleFunc("GET /static/theme.css", h.theme)
	mux.HandleFunc("GET /static/logo", h.logo)
	mux.HandleFunc("GET /static/favicon", h.favicon)
	if h.App != nil {
		// The root of the deployment says where members go: a Parley usually
		// lives on its own subdomain, and a bare 404 there reads as breakage.
		mux.HandleFunc("GET /{$}", h.root)
		h.registerApp(mux)
	}
	return mux, nil
}

func (s *site) logf(msg string, args ...any) {
	if s.Log != nil {
		s.Log.Error(msg, args...)
	}
}

// trackingHostRe is a plain host[:port]: letters, digits, hyphens, dots and an
// optional port — nothing that could smuggle a CSP source expression.
var trackingHostRe = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?)*(:[0-9]{1,5})?$`)

// trackingHost returns the host[:port] of an https analytics script address,
// or "" when the address is not one a CSP can safely carry: the CSP string is
// built from this value, so a "*", an 'unsafe-inline' or any other source
// expression in the host would widen script-src for every page.
func trackingHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || !trackingHostRe.MatchString(u.Host) {
		return ""
	}
	return u.Host
}

// instanceLook reads the analytics setting once and returns it with the CSP
// that admits exactly its script's origin. Only that origin is ever admitted:
// Parley itself still serves no script of its own.
func (s *site) instanceLook() (*listcore.Tracking, string) {
	t := &listcore.Tracking{}
	if s.App == nil || s.App.Store == nil {
		return t, csp
	}
	if got, err := s.App.Store.Tracking(context.Background()); err != nil {
		s.logf("tracking", "err", err)
		return t, csp
	} else {
		t = &got
	}
	h := trackingHost(t.ScriptURL)
	if h == "" {
		return t, csp
	}
	return t, "default-src 'none'; img-src 'self'; style-src 'self'; script-src " + h +
		"; connect-src " + h + "; form-action 'self'; frame-ancestors 'none'"
}

// homeDefaults is the built-in homepage wording; an owner can replace every
// line of it in the admin settings.
var homeDefaults = listcore.Home{
	Title:       "A mailing list powered by Parley",
	Description: "A discussion mailing list: members talk by email and read the archive on the web.",
	Heading:     "A mailing list for your group",
	Intro:       "Send one email and everyone on the list receives it; replies come back to the group.",
}

// root is the homepage: the public face of a deployment that usually lives on
// its own subdomain. Unlike every other public page it is indexable, and it
// reveals nothing: no names, no addresses, no hint of what lists exist.
func (s *site) root(w http.ResponseWriter, r *http.Request) {
	h := homeDefaults
	if s.App == nil || s.App.Store == nil {
		s.r.page(w, http.StatusOK, "home", Page{Home: &h, Source: SourceURL})
		return
	}
	if stored, err := s.App.Store.Home(r.Context()); err != nil {
		s.logf("home", "err", err)
	} else {
		if stored.Title != "" {
			h.Title = stored.Title
		}
		if stored.Description != "" {
			h.Description = stored.Description
		}
		if stored.Heading != "" {
			h.Heading = stored.Heading
		}
		if stored.Intro != "" {
			h.Intro = stored.Intro
		}
	}
	s.r.page(w, http.StatusOK, "home", Page{Home: &h, Source: SourceURL})
}

// faviconSVG is the built-in pennant monogram: the p stands as the flagpole
// and the pennant flies from it at golden-ratio proportions (fly =
// x-height · φ). The p is drawn as paths, never text: a favicon must not
// depend on fonts. %[1]s is the accent colour.
const faviconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 82 56">
<style>.p{fill:#1b1d21}@media(prefers-color-scheme:dark){.p{fill:#e9ebef}}</style>
<path d="M2 27.64 L42 15.28 L42 40 Z" fill="%[1]s"/>
<path class="p" d="M42 15.28 h7 v34.16 h-7 Z"/>
<path class="p" fill-rule="evenodd" d="M61 15.28 a12.36 12.36 0 1 0 0 24.72 a12.36 12.36 0 1 0 0 -24.72 Z M61.6 22.9 a5.2 5.2 0 1 0 0 10.4 a5.2 5.2 0 1 0 0 -10.4 Z"/>
</svg>`

// logoSVG is the built-in pennant on its own, the small footer mark. %[1]s is
// the accent colour.
const logoSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 53 32"><path d="M0.2 16 L52 0 L52 32 Z" fill="%[1]s"/></svg>`

// brandImage serves an uploaded asset, or a built-in pennant SVG when none
// has been uploaded. The response carries the page CSP: an uploaded SVG can
// contain anything, but scripts never run, even on direct navigation.
func (s *site) brandImage(w http.ResponseWriter, r *http.Request, custom func(context.Context) (listcore.BrandAsset, error), fallback string) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", csp)
	w.Header().Set("Cache-Control", "no-store")
	if custom != nil {
		if a, err := custom(r.Context()); err != nil {
			s.logf("brand", "err", err)
		} else if a.Type != "" && len(a.Data) > 0 {
			w.Header().Set("Content-Type", a.Type)
			w.Write(a.Data)
			return
		}
	}
	accent := s.accent(r.Context())
	if accent == "" {
		accent = defaultAccent
	}
	w.Header().Set("Content-Type", "image/svg+xml")
	fmt.Fprintf(w, fallback, accent)
}

// logo serves the uploaded logo or the built-in pennant with the effective
// accent colour; it follows theme changes, so it is never cached.
func (s *site) logo(w http.ResponseWriter, r *http.Request) {
	if s.App == nil || s.App.Store == nil {
		s.brandImage(w, r, nil, logoSVG)
		return
	}
	s.brandImage(w, r, s.App.Store.Logo, logoSVG)
}

// favicon serves the uploaded favicon or the built-in monogram.
func (s *site) favicon(w http.ResponseWriter, r *http.Request) {
	if s.App == nil || s.App.Store == nil {
		s.brandImage(w, r, nil, faviconSVG)
		return
	}
	s.brandImage(w, r, s.App.Store.Favicon, faviconSVG)
}

func (s *site) css(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// The URL the pages link carries a content hash (cssVersion), so a day
	// of caching is safe: a new binary means a new URL, never a stale file.
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Write(siteCSS)
}

// theme overrides the accent colour, which an owner may change at any time in
// the admin settings (stored in the database) or set once for the whole
// deployment through PARLEY_ACCENT. It is only a few bytes, so no caching.
func (s *site) theme(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	accent := s.accent(r.Context())
	if accent == "" {
		return
	}
	fmt.Fprintf(w, ":root{--accent:%s;--accent-hover:%s}\n", accent, darken(accent, 0.88))
}

// accent is the effective theme colour: the one saved from the settings page
// wins, then PARLEY_ACCENT, then the built-in default in the stylesheet.
func (s *site) accent(ctx context.Context) string {
	if s.App != nil && s.App.Store != nil {
		a, err := s.App.Store.Accent(ctx)
		if err != nil {
			s.logf("theme", "err", err)
		} else if a != "" {
			return a
		}
	}
	return s.Accent
}

// darken blends a #rrggbb colour toward black; 0.88 keeps a little of the
// original brightness. It returns the input unchanged when it does not parse.
func darken(hex string, f float64) string {
	v, err := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 32)
	if err != nil {
		return hex
	}
	r, g, b := float64(v>>16&0xff), float64(v>>8&0xff), float64(v&0xff)
	return fmt.Sprintf("#%02x%02x%02x", uint8(r*f), uint8(g*f), uint8(b*f))
}

// fail turns an error into a page: one generic page for every bad link, a
// plain 500 for real faults.
func (s *site) fail(w http.ResponseWriter, err error, what string) {
	if errors.Is(err, listcore.ErrInvalidLink) {
		s.r.page(w, http.StatusNotFound, "invalid", Page{})
		return
	}
	s.logf(what, "err", err)
	secure(w.Header(), csp)
	http.Error(w, "Something went wrong. Please try again in a minute.", http.StatusInternalServerError)
}

// form reads a small form body, answering 413 itself when it is too big.
func (s *site) form(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		var tooBig *http.MaxBytesError
		secure(w.Header(), csp)
		if errors.As(err, &tooBig) {
			http.Error(w, "That request is too large.", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "That request could not be read.", http.StatusBadRequest)
		}
		return false
	}
	return true
}

func (s *site) subscribe(w http.ResponseWriter, r *http.Request) {
	if !s.form(w, r) {
		return
	}
	slug := r.PathValue("slug")
	res := s.J.RequestJoin(r.Context(), listcore.JoinRequest{
		Slug: slug, Email: r.PostFormValue("email"), Name: r.PostFormValue("name"),
		Consent: r.PostFormValue("consent") != "", Honeypot: r.PostFormValue("website"),
		Origin: originOf(r), ClientIP: clientIP(r, s.TrustHeader),
	})
	switch res {
	case listcore.JoinCheckEmail:
		secure(w.Header(), csp)
		http.Redirect(w, r, "/lists/"+slug+"/check-email", http.StatusSeeOther)
	case listcore.JoinInvalid:
		msg := "That doesn't look like an email address."
		if r.PostFormValue("consent") == "" {
			msg = "Please tick the box to say you agree."
		}
		s.r.page(w, http.StatusBadRequest, "formerror", Page{Err: msg})
	default:
		s.r.page(w, http.StatusOK, "closed", Page{})
	}
}

func (s *site) checkEmail(w http.ResponseWriter, r *http.Request) {
	s.r.page(w, http.StatusOK, "checkemail", Page{})
}

func paragraphs(notice string) []string {
	notice = strings.ReplaceAll(notice, "\r\n", "\n")
	var out []string
	for _, p := range strings.Split(notice, "\n\n") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (s *site) confirmPage(w http.ResponseWriter, r *http.Request) {
	v, err := s.J.ConfirmView(r.Context(), r.PathValue("token"))
	if err != nil {
		s.fail(w, err, "confirm view")
		return
	}
	s.r.page(w, http.StatusOK, "confirm", Page{List: v.List, Email: v.Email, Paras: paragraphs(v.List.PrivacyNotice), NoTracking: true})
}

func (s *site) confirm(w http.ResponseWriter, r *http.Request) {
	res, l, err := s.J.Confirm(r.Context(), r.PathValue("token"))
	if err != nil {
		s.fail(w, err, "confirm")
		return
	}
	state := map[listcore.ConfirmResult]string{
		listcore.ConfirmJoined: "joined", listcore.ConfirmPending: "pending", listcore.ConfirmAlready: "already",
	}[res]
	s.r.page(w, http.StatusOK, "confirmed", Page{List: l, State: state, NoTracking: true})
}

func (s *site) unsubPage(w http.ResponseWriter, r *http.Request) {
	v, err := s.J.UnsubView(r.Context(), r.PathValue("token"))
	if err != nil {
		s.fail(w, err, "unsubscribe view")
		return
	}
	s.r.page(w, http.StatusOK, "unsub", Page{List: v.List, Email: v.Email, NoTracking: true})
}

// unsub is both the button on the page and the mail client's one-click POST
// (RFC 8058), which sends exactly "List-Unsubscribe=One-Click" and wants no page.
func (s *site) unsub(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxFormBytes))
	if err != nil {
		secure(w.Header(), csp)
		http.Error(w, "That request is too large.", http.StatusRequestEntityTooLarge)
		return
	}
	oneClick := strings.TrimSpace(string(body)) == "List-Unsubscribe=One-Click"
	reason := listcore.ReasonMember
	if oneClick {
		reason = listcore.ReasonOneClick
	}
	l, err := s.J.Unsubscribe(r.Context(), r.PathValue("token"), reason)
	if errors.Is(err, listcore.ErrLastOwner) {
		if oneClick {
			secure(w.Header(), csp)
			http.Error(w, "The only owner can't leave.", http.StatusConflict)
			return
		}
		s.r.page(w, http.StatusConflict, "formerror", Page{Err: "You're the only owner of this list. Make someone else an owner first, then you can unsubscribe.", NoTracking: true})
		return
	}
	if err != nil {
		s.fail(w, err, "unsubscribe")
		return
	}
	if oneClick {
		secure(w.Header(), csp)
		w.WriteHeader(http.StatusOK)
		return
	}
	s.r.page(w, http.StatusOK, "unsubscribed", Page{List: l, NoTracking: true})
}

func (s *site) manageData(v listcore.ManageView, saved, noTracking bool) Page {
	unsub := s.J.Signer.Sign(listcore.Claims{Purpose: listcore.PurposeUnsub, ListID: v.List.ID, MemberID: v.Member.ID})
	pg := Page{List: v.List, Email: v.Member.Email, Name: v.Member.DisplayName,
		ShowAddress: v.Member.ShowAddress, Unsub: "/u/" + unsub, Saved: saved, Mode: string(v.Mode), NoTracking: noTracking}
	for _, m := range []listcore.DeliveryMode{listcore.ModeAll, listcore.ModeDaily, listcore.ModeWeekly, listcore.ModeWebOnly} {
		if v.List.Allows(m) || m == v.Mode {
			pg.Modes = append(pg.Modes, modeOption{string(m), modeLabel(m)})
		}
	}
	return pg
}

func (s *site) managePage(w http.ResponseWriter, r *http.Request) {
	v, err := s.J.ManageView(r.Context(), r.PathValue("token"))
	if err != nil {
		s.fail(w, err, "manage view")
		return
	}
	s.r.page(w, http.StatusOK, "manage", s.manageData(v, false, true))
}

func (s *site) manage(w http.ResponseWriter, r *http.Request) {
	if !s.form(w, r) {
		return
	}
	tok := r.PathValue("token")
	if err := s.J.SaveProfile(r.Context(), tok, r.PostFormValue("name"), r.PostFormValue("show_address") != ""); err != nil {
		s.fail(w, err, "manage save")
		return
	}
	if mode := r.PostFormValue("mode"); mode != "" {
		if err := s.J.SaveMode(r.Context(), tok, listcore.DeliveryMode(mode)); errors.Is(err, listcore.ErrModeNotAllowed) {
			if v, verr := s.J.ManageView(r.Context(), tok); verr == nil {
				pg := s.manageData(v, false, true)
				pg.Err = "That choice isn't available on this list."
				pg.NoTracking = true
				s.r.page(w, http.StatusBadRequest, "manage", pg)
				return
			}
		} else if err != nil {
			s.fail(w, err, "manage mode")
			return
		}
	}
	v, err := s.J.ManageView(r.Context(), tok)
	if err != nil {
		s.fail(w, err, "manage view")
		return
	}
	s.r.page(w, http.StatusOK, "manage", s.manageData(v, true, true))
}
