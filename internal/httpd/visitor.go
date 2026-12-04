package httpd

import (
	"net/http"
	"strings"
)

// A visitor may choose light or dark for themselves when the owner has left
// the site on "auto". The choice is a cookie that holds nothing else, read here
// and rendered as data-scheme on the html element: no script is involved.

const schemeCookie = "parley_scheme"

// themeLook is what the renderer needs of the instance theme.
type themeLook struct {
	// URL is the token stylesheet to link.
	URL string
	// Auto is true when visitors may pick light or dark; false when the
	// owner fixed the scheme for everyone.
	Auto bool
}

// visitor is what the middleware learned about this request that the renderer
// needs and the handlers do not pass down: the visitor's colour choice and the
// page to come back to after changing it.
type visitor struct {
	scheme string // "light", "dark", or "" for the device's own setting
	next   string // a same-site path, or "" where the address is a bearer token
}

// visitorWriter carries the visitor to the renderer through the ResponseWriter,
// so no handler signature has to change.
type visitorWriter struct {
	http.ResponseWriter
	v visitor
}

// Unwrap lets http.ResponseController reach the real writer.
func (w *visitorWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// tokenPrefixes are paths whose address is itself a credential; they are never
// echoed into a page or a redirect.
var tokenPrefixes = []string{"/c/", "/u/", "/m/", "/r/", "/a/", "/signin/"}

func (s *site) withVisitor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := visitor{next: r.URL.Path}
		if r.Method != http.MethodGet {
			// A POST's address is not a page to come back to (and would tell
			// closed and unknown lists apart on the sign-up form).
			v.next = ""
		}
		for _, p := range tokenPrefixes {
			if strings.HasPrefix(r.URL.Path, p) {
				v.next = ""
			}
		}
		if v.next != "" && r.URL.RawQuery != "" && len(r.URL.RawQuery) <= 200 {
			v.next += "?" + r.URL.RawQuery
		}
		if len(v.next) > 300 {
			v.next = ""
		}
		if c, err := r.Cookie(schemeCookie); err == nil && (c.Value == "light" || c.Value == "dark") {
			v.scheme = c.Value
		}
		next.ServeHTTP(&visitorWriter{ResponseWriter: w, v: v}, r)
	})
}

// visitorOf reads what withVisitor stored on the writer.
func visitorOf(w http.ResponseWriter) visitor {
	if vw, ok := w.(*visitorWriter); ok {
		return vw.v
	}
	return visitor{}
}

// safeNext keeps the redirect after choosing a scheme on this site: a path that
// starts with a single slash, and nothing a browser could read as another host.
func safeNext(n string) string {
	if n == "" || n[0] != '/' || strings.HasPrefix(n, "//") || strings.HasPrefix(n, "/\\") || strings.ContainsAny(n, "\r\n") {
		return "/"
	}
	return n
}

// appearance saves a visitor's light/dark/auto choice and sends them back.
func (s *site) appearance(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		s.expired(w)
		return
	}
	if !s.form(w, r) {
		return
	}
	if s.theme(r.Context()).Scheme == "auto" {
		value, age := "", -1
		if sc := r.PostFormValue("scheme"); sc == "light" || sc == "dark" {
			value, age = sc, 365*24*3600
		}
		http.SetCookie(w, &http.Cookie{Name: schemeCookie, Value: value, Path: "/", MaxAge: age,
			Secure: s.secureCookies(), SameSite: http.SameSiteLaxMode})
	}
	s.back(w, r, safeNext(r.PostFormValue("next")))
}
