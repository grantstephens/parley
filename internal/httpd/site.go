package httpd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/grantstephens/parley/listcore"
)

const maxFormBytes = 8 << 10

// Site serves the public joining pages.
type Site struct {
	J *listcore.Joiner
	// TrustHeader names the proxy-set header holding the visitor's IP.
	TrustHeader string
	// Accent, when set, is the brand colour used until an owner picks one in
	// the admin (PARLEY_ACCENT). It reaches the browser through
	// /static/theme.css, because the CSP allows no inline styles.
	Accent string
	// Turnstile, when set, makes the sign-up form prove its visitor is a person
	// (PARLEY_TURNSTILE_SECRET). TurnstileSiteKey is the public half, used only
	// to fill in the embed snippet shown in the admin.
	Turnstile        *Turnstile
	TurnstileSiteKey string
	// TurnstileScriptURL is the widget script the embed snippet loads; empty
	// means Cloudflare's.
	TurnstileScriptURL string
	// Shadow, when set, checks sign-ups beside Turnstile without ever changing
	// the answer.
	Shadow *Shadow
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
	if s.Shadow != nil {
		s.J.OnConfirmed = s.Shadow.confirmed
	}
	r.instance = h.instanceLook
	r.theme = h.themeLook
	r.brand = h.brandLook
	mux := http.NewServeMux()
	mux.HandleFunc("GET /robots.txt", h.robots)
	mux.HandleFunc("GET /sitemap.xml", h.sitemap)
	mux.HandleFunc("GET /llms.txt", h.llmsTxt)
	mux.HandleFunc("POST /lists/{slug}/subscribe", h.subscribe)
	mux.HandleFunc("GET /lists/{slug}/check-email", h.checkEmail)
	mux.HandleFunc("GET /c/{token}", h.confirmPage)
	mux.HandleFunc("POST /c/{token}", h.confirm)
	mux.HandleFunc("GET /u/{token}", h.unsubPage)
	mux.HandleFunc("POST /u/{token}", h.unsub)
	mux.HandleFunc("GET /m/{token}", h.managePage)
	mux.HandleFunc("POST /m/{token}", h.manage)
	mux.HandleFunc("GET /static/site.css", h.css)
	mux.HandleFunc("GET /static/theme.css", h.themeCSS)
	mux.HandleFunc("POST /appearance", h.appearance)
	mux.HandleFunc("GET /static/parley-mark.svg", h.parleyMark)
	mux.HandleFunc("GET /static/logo", h.logo)
	mux.HandleFunc("GET /static/favicon", h.favicon)
	if h.App != nil {
		// The root of the deployment says where members go: a Parley usually
		// lives on its own subdomain, and a bare 404 there reads as breakage.
		mux.HandleFunc("GET /{$}", h.root)
		h.registerApp(mux)
	}
	return h.withVisitor(mux), nil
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
		"; connect-src " + h + "; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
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
	h := s.homeText(r.Context())
	pg := Page{Home: &h}
	if base := s.publicBase(); base != "" {
		pg.Canonical = base + "/"
	}
	s.r.page(w, http.StatusOK, "home", pg)
}

// homeText is the homepage wording: the saved text over the built-ins.
func (s *site) homeText(ctx context.Context) listcore.Home {
	h := homeDefaults
	if s.App == nil || s.App.Store == nil {
		return h
	}
	stored, err := s.App.Store.Home(ctx)
	if err != nil {
		s.logf("home", "err", err)
		return h
	}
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
	return h
}

// robots keeps crawlers out of the token pages, whose URLs are secrets, and
// off the signed-in area; the homepage and public archives stay crawlable.
func (s *site) robots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	io.WriteString(w, "User-agent: *\n"+
		"Disallow: /c/\nDisallow: /u/\nDisallow: /m/\nDisallow: /r/\nDisallow: /a/\n"+
		"Disallow: /signin/\nDisallow: /me\nDisallow: /admin\n")
	if base := s.publicBase(); base != "" {
		io.WriteString(w, "Sitemap: "+base+"/sitemap.xml\n")
	}
}

// sitemap lists the crawlable surfaces: the homepage and every public
// archive. Nothing else on a Parley is for search engines.
func (s *site) sitemap(w http.ResponseWriter, r *http.Request) {
	base := s.publicBase()
	if base == "" {
		http.NotFound(w, r)
		return
	}
	locs := []string{base + "/"}
	if s.App != nil && s.App.Store != nil {
		if lists, err := s.App.Store.Lists(r.Context()); err == nil {
			for _, l := range lists {
				if l.ArchivePublic {
					locs = append(locs, base+"/lists/"+l.Slug+"/archive")
				}
			}
		}
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" +
		`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")
	for _, loc := range locs {
		fmt.Fprintf(&b, "<url><loc>%s</loc></url>\n", xmlEscape(loc))
	}
	b.WriteString("</urlset>\n")
	io.WriteString(w, b.String())
}

// llmsTxt describes the place for the AI crawlers that ask for it, in the
// same words the owner chose for the homepage.
func (s *site) llmsTxt(w http.ResponseWriter, r *http.Request) {
	h := s.homeText(r.Context())
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n%s\n\n", h.Title, h.Description)
	if base := s.publicBase(); base != "" {
		fmt.Fprintf(&b, "- [Homepage](%s): %s\n", base, h.Intro)
		fmt.Fprintf(&b, "- [Member sign-in](%s/signin)\n", base)
	}
	fmt.Fprintf(&b, "- [Parley, the software behind this site](%s)\n", ProductURL)
	io.WriteString(w, b.String())
}

// publicBase is the deployment's public address, when the app knows one.
func (s *site) publicBase() string {
	if s.App == nil {
		return ""
	}
	return strings.TrimRight(s.App.BaseURL, "/")
}

// xmlEscape is the handful of characters a URL or name can carry that XML
// cares about.
func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&#34;", "'", "&#39;")
	return r.Replace(s)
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

// markSVG is Parley's own pennant, the footer's "powered by" mark. It is the
// product's, not the instance's: it never changes with the owner's accent or
// uploads, which brand the top of the page instead.
const markSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 53 32"><path d="M0.2 16 L52 0 L52 32 Z" fill="` + listcore.DefaultAccent + `"/></svg>`

func (s *site) parleyMark(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Content-Security-Policy", csp)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	io.WriteString(w, markSVG)
}

// brandLook is the owner's logo for the top of every page, nil when none has
// been uploaded. The alt text is the homepage title: the name of the place.
func (s *site) brandLook() *Brand {
	if s.App == nil || s.App.Store == nil {
		return nil
	}
	ctx := context.Background()
	has, err := s.App.Store.HasLogo(ctx)
	if err != nil {
		s.logf("brand", "err", err)
		return nil
	}
	if !has {
		return nil
	}
	alt := s.homeText(ctx).Title
	if alt == homeDefaults.Title {
		alt = "Home"
	}
	return &Brand{Alt: alt}
}

// brandImage serves an uploaded asset, or the built-in SVG fallback when there
// is one and nothing has been uploaded (an empty fallback means a 404). The
// response carries the page CSP: an uploaded SVG can contain anything, but
// scripts never run, even on direct navigation.
func (s *site) brandImage(w http.ResponseWriter, r *http.Request, custom func(context.Context) (listcore.BrandAsset, error), fallback string) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", csp)
	if custom != nil {
		if a, err := custom(r.Context()); err != nil {
			s.logf("brand", "err", err)
		} else if a.Type != "" && len(a.Data) > 0 {
			serveTagged(w, r, a.Type, a.Data)
			return
		}
	}
	if fallback == "" {
		http.NotFound(w, r)
		return
	}
	serveTagged(w, r, "image/svg+xml", []byte(fmt.Sprintf(fallback, s.theme(r.Context()).Accent)))
}

// serveTagged sends a body that can change at any time (the owner swaps a logo,
// the accent moves the built-in one): the browser keeps a copy but must ask
// first, and an unchanged answer costs a 304 instead of the bytes.
func serveTagged(w http.ResponseWriter, r *http.Request, ctype string, body []byte) {
	sum := sha256.Sum256(body)
	tag := `"` + hex.EncodeToString(sum[:8]) + `"`
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", tag)
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", ctype)
	w.Write(body)
}

// themeURL is the token stylesheet pages link: always present, because every
// colour on every page comes from it. The URL carries a hash of its content, so
// changing the theme changes the URL and a cached copy is never stale.
func (s *site) themeURL() string {
	return "/static/theme.css?v=" + themeCSSVersion(s.theme(context.Background()))
}

// themeLook is what the renderer needs of the theme: the stylesheet to link
// and whether visitors may choose light or dark themselves.
func (s *site) themeLook() themeLook {
	t := s.theme(context.Background())
	return themeLook{URL: "/static/theme.css?v=" + themeCSSVersion(t), Auto: t.Scheme == "auto"}
}

// theme is the effective instance theme: what the owner saved, with the
// deployment's PARLEY_ACCENT standing in for an accent nobody has chosen.
func (s *site) theme(ctx context.Context) listcore.Theme {
	var t listcore.Theme
	if s.App != nil && s.App.Store != nil {
		got, err := s.App.Store.Theme(ctx)
		if err != nil {
			s.logf("theme", "err", err)
		} else {
			t = got
		}
	}
	if t.Accent == "" {
		t.Accent = s.Accent
	}
	return t.Normalised()
}

// logo serves the owner's uploaded logo; with none uploaded there is no logo
// (the footer's Parley mark is a separate, fixed asset).
func (s *site) logo(w http.ResponseWriter, r *http.Request) {
	if s.App == nil || s.App.Store == nil {
		http.NotFound(w, r)
		return
	}
	s.brandImage(w, r, s.App.Store.Logo, "")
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

// themeCSS serves the token stylesheet for the instance theme.
func (s *site) themeCSS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	t := s.theme(r.Context())
	if r.URL.Query().Get("v") == themeCSSVersion(t) {
		// The page linked exactly this theme: the URL changes with it, so the
		// answer can be kept for good.
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-store")
	}
	io.WriteString(w, themeCSS(t))
}

// fail turns an error into a page: one generic page for every bad link, a
// plain 500 for real faults.
func (s *site) fail(w http.ResponseWriter, err error, what string) {
	if errors.Is(err, listcore.ErrInvalidLink) {
		s.r.page(w, http.StatusNotFound, "invalid", Page{NoTracking: true})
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
	ip := clientIP(r, s.TrustHeader)
	// The hidden field goes first: a bot that fills it is answered like anyone
	// else, without a lookup, and RequestJoin still ignores it.
	var run string
	if s.Shadow != nil && r.PostFormValue("website") == "" {
		run = s.Shadow.check(r.Context(), r.PostFormValue(shadowField))
	}
	if s.Turnstile != nil && r.PostFormValue("website") == "" {
		ok, err := s.Turnstile.Verify(r.Context(), r.PostFormValue(turnstileField), ip)
		if err != nil {
			s.logf("sign-up: turnstile check failed", "err", err)
		}
		if !ok {
			s.r.page(w, http.StatusBadRequest, "formerror", Page{Err: "We couldn't check that you're a person. Go back, wait for the tick to appear, and send the form again."})
			return
		}
	}
	res := s.J.RequestJoin(r.Context(), listcore.JoinRequest{
		Slug: slug, Email: r.PostFormValue("email"), Name: r.PostFormValue("name"),
		Consent: r.PostFormValue("consent") != "", Honeypot: r.PostFormValue("website"),
		Origin: originOf(r), ClientIP: ip, Run: run,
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
	s.r.page(w, http.StatusOK, "unsub", Page{List: v.List, Email: listcore.MaskEmail(v.Email), NoTracking: true})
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
	pg := Page{List: v.List, Email: listcore.MaskEmail(v.Member.Email), Name: v.Member.DisplayName,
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
	if err := s.J.SaveProfile(r.Context(), tok, r.PostFormValue("name"), r.PostFormValue("show_address") != ""); errors.Is(err, listcore.ErrNameNotAllowed) {
		if v, verr := s.J.ManageView(r.Context(), tok); verr == nil {
			pg := s.manageData(v, false, true)
			pg.Err = "That name can't be used. Please use your own name."
			pg.NoTracking = true
			s.r.page(w, http.StatusBadRequest, "manage", pg)
			return
		}
		s.fail(w, err, "manage save")
		return
	} else if err != nil {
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
