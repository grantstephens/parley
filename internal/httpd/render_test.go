package httpd

import (
	"math"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/grantstephens/parley/listcore"
)

// sampleData is the shared page data; the homepage fields are added only for
// "home", because Home also marks a page as the indexable homepage.
func sampleData(name string) Page {
	d := Page{
		List:   listcore.List{Name: "Riverside Allotments", Slug: "allotments"},
		Email:  "sam@example.org",
		Name:   "Sam",
		Paras:  []string{"We keep your address to send list mail.", "You can leave at any time."},
		State:  "joined",
		Err:    "That doesn't look like an email address.",
		Unsub:  "/u/abc",
		Saved:  true,
		Source: SourceURL,
	}
	if name == "home" {
		d.Home = &listcore.Home{Title: "Riverside list", Description: "The allotment list", Heading: "Riverside Allotments", Intro: "Talk by email."}
	}
	return d
}

var allPages = []string{"home", "confirm", "confirmed", "unsub", "unsubscribed", "manage", "checkemail", "closed", "invalid", "formerror", "signin", "signinsent", "signinbutton", "alt", "alted"}

func renderTo(t *testing.T, r *renderer, name string, d Page) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	r.page(w, http.StatusOK, name, d)
	return w
}

func TestEveryPageRendersWithTheSecurityHeaders(t *testing.T) {
	r, err := newRenderer()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range allPages {
		w := renderTo(t, r, name, sampleData(name))
		if w.Code != 200 || len(w.Body.String()) < 200 {
			t.Errorf("%s: %d, %d bytes", name, w.Code, w.Body.Len())
		}
		h := w.Header()
		want := map[string]string{
			"Content-Security-Policy": "default-src 'none'; img-src 'self'; style-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'",
			"Referrer-Policy":         "no-referrer",
			"X-Content-Type-Options":  "nosniff",
			"Cache-Control":           "no-store",
		}
		for k, v := range want {
			if h.Get(k) != v {
				t.Errorf("%s: %s = %q", name, k, h.Get(k))
			}
		}
		if !strings.HasPrefix(h.Get("Content-Type"), "text/html") {
			t.Errorf("%s: content type %q", name, h.Get("Content-Type"))
		}
	}
}

func TestPagesAreSelfContainedAndHaveAtMostOneCoralButton(t *testing.T) {
	r, _ := newRenderer()
	for _, name := range allPages {
		body := renderTo(t, r, name, sampleData(name)).Body.String()
		if n := strings.Count(body, "btn-primary"); n > 1 {
			t.Errorf("%s: %d primary buttons", name, n)
		}
		for _, bad := range []string{"<script", "style=", "<iframe", "http://", "javascript:", "<link rel=\"preload"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s contains %q", name, bad)
			}
		}
		for _, u := range regexp.MustCompile(`https://[^"'\s<)]+`).FindAllString(body, -1) {
			if u != SourceURL && u != ProductURL {
				t.Errorf("%s links to %s", name, u)
			}
		}
		for _, must := range []string{`lang="en-GB"`, `name="viewport"`, `href="/static/site.css?v=`, SourceURL, "<h1"} {
			if !strings.Contains(body, must) {
				t.Errorf("%s lacks %q", name, must)
			}
		}
		if strings.Count(body, "<h1") != 1 {
			t.Errorf("%s: want exactly one h1", name)
		}
	}
}

func TestActionPagesHaveExactlyOnePrimaryButton(t *testing.T) {
	r, _ := newRenderer()
	for name, want := range map[string]int{"confirm": 1, "unsub": 1, "manage": 1, "confirmed": 0, "checkemail": 0, "invalid": 0} {
		if got := strings.Count(renderTo(t, r, name, sampleData(name)).Body.String(), "btn-primary"); got != want {
			t.Errorf("%s: %d primary buttons, want %d", name, got, want)
		}
	}
}

func TestUserTextIsEscaped(t *testing.T) {
	r, _ := newRenderer()
	d := sampleData("confirm")
	d.Email = `"><script>alert(1)</script>`
	d.Name = `"><img src=x onerror=alert(1)>`
	d.List.Name = `<b>Evil</b>`
	d.Paras = []string{`<script>x</script>`}
	for _, name := range []string{"confirm", "manage", "unsub"} {
		body := renderTo(t, r, name, d).Body.String()
		if strings.Contains(body, "<script>") || strings.Contains(body, "<img src=x") || strings.Contains(body, "<b>Evil") {
			t.Errorf("%s: unescaped user text", name)
		}
	}
}

func TestConfirmPageShowsNoticeAndPostsToItself(t *testing.T) {
	r, _ := newRenderer()
	body := renderTo(t, r, "confirm", sampleData("confirm")).Body.String()
	for _, want := range []string{"We keep your address", "sam@example.org", "Confirm subscription", `method="post"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(body, `action=`) {
		t.Error("the form must post to the page's own URL, not carry a token in the markup")
	}
}

func TestHoneypotIsPresentedToBotsOnly(t *testing.T) {
	// The honeypot lives on the operator's own form, not on Parley's pages,
	// so none of our pages may contain a field called "website".
	r, _ := newRenderer()
	for _, name := range allPages {
		if strings.Contains(renderTo(t, r, name, sampleData(name)).Body.String(), `name="website"`) {
			t.Errorf("%s", name)
		}
	}
}

// ---- stylesheet ----

func TestStylesheetTokensMeetAAContrast(t *testing.T) {
	css := string(siteCSS)
	tok := map[string]string{}
	for _, m := range regexp.MustCompile(`--([a-z-]+):\s*(#[0-9a-fA-F]{6})\s*;`).FindAllStringSubmatch(css, -1) {
		tok[m[1]] = m[2]
	}
	for _, name := range []string{"paper", "card", "ink", "muted", "accent", "accent-hover", "sun", "line", "bad-bg", "bad-ink", "ok-bg", "ok-ink", "on-accent", "field-border"} {
		if tok[name] == "" {
			t.Fatalf("token --%s missing", name)
		}
	}
	for _, p := range [][2]string{
		{"ink", "paper"}, {"ink", "card"}, {"muted", "paper"}, {"muted", "card"},
		{"on-accent", "accent"}, {"on-accent", "accent-hover"}, {"ink", "sun"}, {"ink", "line"},
		{"bad-ink", "bad-bg"}, {"ok-ink", "ok-bg"},
	} {
		if r := contrast(tok[p[0]], tok[p[1]]); r < 4.5 {
			t.Errorf("%s on %s: %.2f:1 is below AA", p[0], p[1], r)
		}
	}
	// A form control's outline must stand out from its card (WCAG 1.4.11).
	if r := contrast(tok["field-border"], tok["card"]); r < 3 {
		t.Errorf("field border on card: %.2f:1 is below 3:1", r)
	}

	// The dark palette is its own set of tokens, checked on its own.
	_, darkCSS, ok := strings.Cut(css, "@media (prefers-color-scheme: dark)")
	if !ok {
		t.Fatal("no dark palette")
	}
	darkCSS, _, _ = strings.Cut(darkCSS, "\n}\n")
	dark := map[string]string{}
	for _, m := range regexp.MustCompile(`--([a-z-]+):\s*(#[0-9a-fA-F]{6})\s*;`).FindAllStringSubmatch(darkCSS, -1) {
		dark[m[1]] = m[2]
	}
	for _, p := range [][2]string{
		{"ink", "paper"}, {"ink", "card"}, {"muted", "paper"}, {"muted", "card"},
		{"on-accent", "accent"}, {"on-accent", "accent-hover"}, {"sun-ink", "sun"},
		{"bad-ink", "bad-bg"}, {"ok-ink", "ok-bg"},
	} {
		if dark[p[0]] == "" || dark[p[1]] == "" {
			t.Fatalf("dark palette lacks --%s or --%s", p[0], p[1])
		}
		if r := contrast(dark[p[0]], dark[p[1]]); r < 4.5 {
			t.Errorf("dark: %s on %s: %.2f:1 is below AA", p[0], p[1], r)
		}
	}
	if r := contrast(dark["field-border"], dark["card"]); r < 3 {
		t.Errorf("dark: field border on card: %.2f:1 is below 3:1", r)
	}
}

// Any accent an owner picks gets button text that reads on it, or is refused.
func TestOnAccentAlwaysReadable(t *testing.T) {
	for _, a := range []string{"#c8402a", "#2266aa", "#ffd400", "#000000", "#ffffff", "#7a7a7a"} {
		hover := darken(a, 0.88)
		on := onAccent(a, hover)
		legible := contrastRatio(on, a) >= 4.5 && contrastRatio(on, hover) >= 4.5
		if legible != accentLegible(a) {
			t.Errorf("%s: accentLegible disagrees with the chosen text colour", a)
		}
	}
	if !accentLegible("#2266aa") || !accentLegible("#ffd400") {
		t.Error("a dark blue and a bright yellow both have readable button text")
	}
	if accentLegible("#7a7a7a") {
		t.Error("mid-grey has no AA button text and must be refused")
	}
}

func lum(hex string) float64 {
	c := [3]float64{}
	for i := range c {
		v, _ := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		f := float64(v) / 255
		if f <= 0.03928 {
			c[i] = f / 12.92
		} else {
			c[i] = math.Pow((f+0.055)/1.055, 2.4)
		}
	}
	return 0.2126*c[0] + 0.7152*c[1] + 0.0722*c[2]
}

func contrast(a, b string) float64 {
	x, y := lum(a), lum(b)
	if x < y {
		x, y = y, x
	}
	return (x + 0.05) / (y + 0.05)
}

func TestStylesheetKeepsFocusVisibleAndBlocksNothingExternal(t *testing.T) {
	css := string(siteCSS)
	if !strings.Contains(css, ":focus-visible") {
		t.Error("no :focus-visible rule")
	}
	if regexp.MustCompile(`outline:\s*(none|0)`).MatchString(css) {
		t.Error("focus outline is removed")
	}
	for _, bad := range []string{"@import", "url(http", "@font-face", "javascript:"} {
		if strings.Contains(css, bad) {
			t.Errorf("stylesheet contains %q", bad)
		}
	}
	if !strings.Contains(css, "prefers-reduced-motion") {
		t.Error("no reduced-motion rule")
	}
	if !regexp.MustCompile(`min-height:\s*44px`).MatchString(css) {
		t.Error("primary button must be at least 44px tall")
	}
}

func TestOnlyTheHomepageIsIndexableAndTokenPagesHideFromTrackers(t *testing.T) {
	r, _ := newRenderer()
	home := renderTo(t, r, "home", sampleData("home")).Body.String()
	if strings.Contains(home, "noindex") || !strings.Contains(home, `name="description"`) {
		t.Error("the homepage must be indexable and carry the search description")
	}
	for _, name := range []string{"confirm", "unsub", "manage", "signin", "alt"} {
		body := renderTo(t, r, name, sampleData(name)).Body.String()
		if !strings.Contains(body, `name="robots" content="noindex"`) {
			t.Errorf("%s is not noindex", name)
		}
		if strings.Contains(body, "<script") {
			t.Errorf("%s would load a script", name)
		}
	}
}
