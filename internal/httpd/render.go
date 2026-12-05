package httpd

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"net/http"
	"strings"

	"github.com/grantstephens/parley/listcore"
)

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

//go:embed static/passkeys.js
var passkeysJS []byte

// passkeysJSVersion pins the script's URL to its content, like cssVersion.
var passkeysJSVersion = func() string {
	sum := sha256.Sum256(passkeysJS)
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
	// OwnScript loads Parley's passkey script and widens this page's CSP to
	// admit it: scripts and fetches to this origin only. Passkeys says the
	// sign-in page offers the passkey button.
	OwnScript bool
	Passkeys  bool
	// KeyStep and CodeStep say which second steps the sign-in's second page
	// offers: a security key (needs the script), a typed code.
	KeyStep, CodeStep bool
	// ThemeURL is the token stylesheet every colour comes from.
	ThemeURL string
	// Scheme is the visitor's own light/dark choice ("" follows their device);
	// SchemeUI shows the chooser, and Next is where it sends them back to.
	Scheme   string
	SchemeUI bool
	Next     string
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
	// theme returns the token stylesheet to link and whether visitors choose
	// their own light/dark.
	theme func() themeLook
	// brand returns the owner's logo, or nil when none is uploaded.
	brand func() *Brand
}

var pageNames = []string{"home", "confirm", "confirmed", "unsub", "unsubscribed", "manage", "checkemail", "closed", "invalid", "formerror",
	"signin", "signinsent", "signinbutton", "alt", "alted", "signin2fa"}

// footerTemplate is shared by both layouts.
const footerTemplate = "templates/footer.html"

// appNames are the pages with the top bar: member area, admin and archive.
var appNames = []string{"me", "admin_members", "admin_confirm", "admin_moderation", "admin_import", "admin_dns", "admin_settings",
	"archive_index", "archive_thread", "passkey_remove", "twostep", "twostep_setup", "recovery", "confirm_action"}

// NavItem is one entry in the top bar. Admin entries go in the tab row under
// it; the rest are the main menu.
type NavItem struct {
	Label, Href string
	Current     bool
	Icon        string
	Admin       bool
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
	// MainNav and AdminNav are Nav split for the two rows of the top bar; the
	// renderer fills them.
	MainNav, AdminNav []NavItem
	D                 any
	// Tracking is the optional analytics; a zero value renders no script.
	Tracking *listcore.Tracking
	// NoTracking keeps the analytics script (and its CSP origin) off pages
	// whose URL is a bearer token: the beacon must not receive the token.
	NoTracking bool
	// OwnScript: see Page.
	OwnScript bool
	// ThemeURL, Scheme, SchemeUI, Next and Brand: see Page.
	ThemeURL string
	Scheme   string
	SchemeUI bool
	Next     string
	Brand    *Brand
}

func newRenderer() (*renderer, error) {
	r := &renderer{pages: map[string]*template.Template{}, apps: map[string]*template.Template{}}
	funcs := template.FuncMap{
		"cssURL":      func() string { return "/static/site.css?v=" + cssVersion },
		"passkeysURL": func() string { return "/static/passkeys.js?v=" + passkeysJSVersion },
		"productURL":  func() string { return ProductURL },
		"icon":        icon,
		"initials":    initials,
		"avatar":      avatarClass,
		"whoName":     whoName,
	}
	for _, n := range appNames {
		t, err := template.New("layout").Funcs(funcs).ParseFS(templateFS, "templates/app_layout.html", footerTemplate, "templates/app_"+n+".html")
		if err != nil {
			return nil, fmt.Errorf("httpd: template %s: %w", n, err)
		}
		r.apps[n] = t
	}
	for _, n := range pageNames {
		t, err := template.New("layout").Funcs(funcs).ParseFS(templateFS, "templates/layout.html", footerTemplate, "templates/"+n+".html")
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
	tg, policy := r.instanceValue()
	look := r.themeLook()
	d.ThemeURL = look.URL
	d.Scheme, d.SchemeUI, d.Next = r.visitorScheme(w, look)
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
	if d.OwnScript {
		policy = withOwnScript(policy)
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

// themeLook is the token stylesheet to link and the visitor-choice setting.
func (r *renderer) themeLook() themeLook {
	if r.theme == nil {
		return themeLook{}
	}
	return r.theme()
}

// visitorScheme says which colour scheme to put on the page, whether to offer
// the chooser, and where the chooser sends the visitor back to. A scheme the
// owner has fixed leaves nothing for the visitor to choose.
func (r *renderer) visitorScheme(w http.ResponseWriter, look themeLook) (scheme string, ui bool, next string) {
	if !look.Auto {
		return "", false, ""
	}
	v := visitorOf(w)
	return v.scheme, v.next != "", v.next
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
	// Only a public page for a signed-out visitor may carry the analytics
	// beacon: everything else shows private content (members, threads,
	// settings), which a third-party script must never see.
	d.NoTracking = d.NoTracking || d.Member != nil || !d.Index
	for _, n := range d.Nav {
		if n.Admin {
			d.AdminNav = append(d.AdminNav, n)
		} else {
			d.MainNav = append(d.MainNav, n)
		}
	}
	tg, policy := r.instanceValue()
	look := r.themeLook()
	d.ThemeURL = look.URL
	d.Scheme, d.SchemeUI, d.Next = r.visitorScheme(w, look)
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
	if d.OwnScript {
		policy = withOwnScript(policy)
	}
	secure(w.Header(), policy)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}

// withOwnScript adds Parley's own origin to a policy's script-src and
// connect-src (adding the directives if the policy has none), for the pages
// that run the passkey script. Every other page keeps the policy it had.
func withOwnScript(policy string) string {
	var out []string
	script, connect := false, false
	for _, d := range strings.Split(policy, "; ") {
		switch {
		case strings.HasPrefix(d, "script-src "):
			d, script = "script-src 'self' "+strings.TrimPrefix(d, "script-src "), true
		case strings.HasPrefix(d, "connect-src "):
			d, connect = "connect-src 'self' "+strings.TrimPrefix(d, "connect-src "), true
		}
		out = append(out, d)
	}
	if !script {
		out = append(out, "script-src 'self'")
	}
	if !connect {
		out = append(out, "connect-src 'self'")
	}
	return strings.Join(out, "; ")
}
