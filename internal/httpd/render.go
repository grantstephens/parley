package httpd

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"net/http"

	"github.com/grantstephens/parley/listcore"
)

// SourceURL is where the AGPL says network users must be offered the source.
const SourceURL = "https://github.com/grantstephens/parley"

// ProductURL is Parley's own homepage; the footer logo links here.
const ProductURL = listcore.ProductURL

//go:embed static/site.css
var siteCSS []byte

// cssVersion pins the stylesheet URL to its content: a browser may cache the
// file for a day, yet a new binary serves a new URL and every visitor picks
// it up on their next page view.
var cssVersion = func() string {
	sum := sha256.Sum256(siteCSS)
	return hex.EncodeToString(sum[:4])
}()

//go:embed templates/*.html
var templateFS embed.FS

// Page is the data every page template may use.
type Page struct {
	List        listcore.List
	Email, Name string
	Paras       []string
	// State picks the wording of the "confirmed" page: joined, pending, already.
	State       string
	Err         string
	Unsub       string
	Saved       bool
	ShowAddress bool
	Source      string
	// Mode and Modes drive the delivery choice on the manage page.
	Mode  string
	Modes []modeOption
	// Home is the editable text of the public homepage, and marks the page as
	// the homepage: indexable, where every other public page is noindex.
	Home *listcore.Home
	// Tracking is the optional analytics; a zero value renders no script.
	Tracking *listcore.Tracking
	// NoTracking keeps the analytics script (and its CSP origin) off pages
	// whose URL is a bearer token: the beacon must not receive the token.
	NoTracking bool
	// ThemeURL is the accent override stylesheet; empty when the owner has
	// not changed the colour, so no page waits on a request for nothing.
	ThemeURL string
	// Canonical is the homepage's own public address, when known.
	Canonical string
	// Brand is the owner's uploaded logo for the top of the page; nil when
	// there is none.
	Brand *Brand
}

// Brand is the instance's own logo, shown at the top of every page. The
// Parley mark in the footer is separate and fixed.
type Brand struct{ Alt string }

type renderer struct {
	pages, apps map[string]*template.Template
	// instance, when set, reads the analytics setting once per render and
	// returns it with the CSP that admits exactly its origin.
	instance func() (*listcore.Tracking, string)
	// theme returns the accent stylesheet URL, or "" for the built-in colour.
	theme func() string
	// brand returns the owner's logo, or nil when none is uploaded.
	brand func() *Brand
}

var pageNames = []string{"home", "confirm", "confirmed", "unsub", "unsubscribed", "manage", "checkemail", "closed", "invalid", "formerror",
	"signin", "signinsent", "signinbutton", "alt", "alted"}

// appNames are the pages with the top bar: member area, admin and archive.
var appNames = []string{"me", "admin_home", "admin_members", "admin_moderation", "admin_import", "admin_dns", "admin_settings", "admin_setup",
	"archive_index", "archive_thread"}

// NavItem is one pill in the top bar.
type NavItem struct {
	Label, Href string
	Current     bool
}

// AppPage is the data an app page template may use. D carries the page's own view.
type AppPage struct {
	Member      *listcore.Member
	CSRF        string
	List        listcore.List
	Index       bool // a public archive may be indexed
	Description string
	Notice, Err string
	Nav         []NavItem
	Source      string
	D           any
	// Tracking is the optional analytics; a zero value renders no script.
	Tracking *listcore.Tracking
	// NoTracking keeps the analytics script (and its CSP origin) off pages
	// whose URL is a bearer token: the beacon must not receive the token.
	NoTracking bool
	// ThemeURL and Brand: see Page.
	ThemeURL string
	Brand    *Brand
}

func newRenderer() (*renderer, error) {
	r := &renderer{pages: map[string]*template.Template{}, apps: map[string]*template.Template{}}
	funcs := template.FuncMap{
		"cssURL":     func() string { return "/static/site.css?v=" + cssVersion },
		"productURL": func() string { return ProductURL },
	}
	for _, n := range appNames {
		t, err := template.New("layout").Funcs(funcs).ParseFS(templateFS, "templates/app_layout.html", "templates/app_"+n+".html")
		if err != nil {
			return nil, fmt.Errorf("httpd: template %s: %w", n, err)
		}
		r.apps[n] = t
	}
	for _, n := range pageNames {
		t, err := template.New("layout").Funcs(funcs).ParseFS(templateFS, "templates/layout.html", "templates/"+n+".html")
		if err != nil {
			return nil, fmt.Errorf("httpd: template %s: %w", n, err)
		}
		r.pages[n] = t
	}
	return r, nil
}

// img-src 'self' admits only the footer logo, served from this origin.
const csp = "default-src 'none'; img-src 'self'; style-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// secure sets the headers every response carries. Tokens live in URLs, so no
// referrer is ever sent and nothing is cached. csp is this response's
// policy: the base one, or the base plus a tracking origin.
func secure(h http.Header, csp string) {
	h.Set("Content-Security-Policy", csp)
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
}

// page renders into a buffer first so a template error becomes a clean 500
// instead of half a page.
func (r *renderer) page(w http.ResponseWriter, status int, name string, d Page) {
	t, ok := r.pages[name]
	if !ok {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if d.Source == "" {
		d.Source = SourceURL
	}
	tg, policy := r.instanceValue()
	d.ThemeURL = r.themeURL()
	d.Brand = r.brandLogo()
	switch {
	case d.NoTracking:
		// The page's URL is a bearer token: no beacon, no third-party origin.
		policy = csp
		if d.Tracking == nil {
			d.Tracking = &listcore.Tracking{}
		}
	case d.Tracking == nil:
		d.Tracking = tg
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout", d); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	secure(w.Header(), policy)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}

// instanceValue reads the instance's analytics setting once and derives this
// response's CSP from the same value, so the script tag and the policy can
// never disagree. Pages whose URL is a bearer token pass noTracking and get
// neither: a third-party beacon must not receive the token in location.
func (r *renderer) instanceValue() (*listcore.Tracking, string) {
	if r.instance == nil {
		return &listcore.Tracking{}, csp
	}
	return r.instance()
}

// themeURL is the accent stylesheet to link, if the owner changed the colour.
func (r *renderer) themeURL() string {
	if r.theme == nil {
		return ""
	}
	return r.theme()
}

// brandLogo is the owner's logo to show at the top, if one is uploaded.
func (r *renderer) brandLogo() *Brand {
	if r.brand == nil {
		return nil
	}
	return r.brand()
}

// app renders a page with the top bar, buffered like page.
func (r *renderer) app(w http.ResponseWriter, status int, name string, d AppPage) {
	t, ok := r.apps[name]
	if !ok {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if d.Source == "" {
		d.Source = SourceURL
	}
	tg, policy := r.instanceValue()
	d.ThemeURL = r.themeURL()
	d.Brand = r.brandLogo()
	switch {
	case d.NoTracking:
		// The page's URL is a bearer token: no beacon, no third-party origin.
		policy = csp
		if d.Tracking == nil {
			d.Tracking = &listcore.Tracking{}
		}
	case d.Tracking == nil:
		d.Tracking = tg
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout", d); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	secure(w.Header(), policy)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}
