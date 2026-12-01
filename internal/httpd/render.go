package httpd

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"net/http"

	"github.com/grantstephens/parley/listcore"
)

// SourceURL is where the AGPL says network users must be offered the source.
const SourceURL = "https://github.com/grantstephens/parley"

//go:embed static/site.css
var siteCSS []byte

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
}

type renderer struct{ pages, apps map[string]*template.Template }

var pageNames = []string{"confirm", "confirmed", "unsub", "unsubscribed", "manage", "checkemail", "closed", "invalid", "formerror",
	"signin", "signinsent", "signinbutton", "alt", "alted"}

// appNames are the pages with the top bar: member area, admin and archive.
var appNames = []string{"me", "admin_home", "admin_members", "admin_moderation", "admin_import", "admin_dns", "admin_settings",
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
	Nav         []NavItem
	Index       bool // a public archive may be indexed
	Notice, Err string
	Source      string
	D           any
}

func newRenderer() (*renderer, error) {
	r := &renderer{pages: map[string]*template.Template{}, apps: map[string]*template.Template{}}
	for _, n := range appNames {
		t, err := template.ParseFS(templateFS, "templates/app_layout.html", "templates/app_"+n+".html")
		if err != nil {
			return nil, fmt.Errorf("httpd: template %s: %w", n, err)
		}
		r.apps[n] = t
	}
	for _, n := range pageNames {
		t, err := template.ParseFS(templateFS, "templates/layout.html", "templates/"+n+".html")
		if err != nil {
			return nil, fmt.Errorf("httpd: template %s: %w", n, err)
		}
		r.pages[n] = t
	}
	return r, nil
}

const csp = "default-src 'none'; style-src 'self'; form-action 'self'; frame-ancestors 'none'"

// secure sets the headers every response carries. Tokens live in URLs, so no
// referrer is ever sent and nothing is cached.
func secure(h http.Header) {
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
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout", d); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	secure(w.Header())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write(buf.Bytes())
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
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout", d); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	secure(w.Header())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}
