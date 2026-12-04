package httpd

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/grantstephens/parley/listcore"
)

// thTestRatio is WCAG contrast, written independently of the engine's maths.
func thTestRatio(t *testing.T, a, b string) float64 {
	t.Helper()
	lum := func(h string) float64 {
		if !thTestHex.MatchString(h) {
			t.Fatalf("not a lower-case #rrggbb colour: %q", h)
		}
		v, _ := strconv.ParseUint(h[1:], 16, 32)
		var y float64
		for i, k := range [3]float64{0.2126, 0.7152, 0.0722} {
			c := float64(v>>(16-8*uint(i))&0xff) / 255
			if c <= 0.04045 {
				c /= 12.92
			} else {
				c = math.Pow((c+0.055)/1.055, 2.4)
			}
			y += k * c
		}
		return y
	}
	x, y := lum(a), lum(b)
	if x < y {
		x, y = y, x
	}
	return (x + 0.05) / (y + 0.05)
}

var thTestHex = regexp.MustCompile(`^#[0-9a-f]{6}$`)

// thTestAccents is a deterministic spread across hue, lightness and chroma,
// the presets, and the awkward edge colours.
func thTestAccents() []string {
	var out []string
	for h := 0.0; h < 360; h += 20 {
		for _, l := range []float64{0.2, 0.4, 0.55, 0.65, 0.8, 0.95} {
			for _, c := range []float64{0.02, 0.09, 0.2} {
				out = append(out, thLCHToHex(thLCH{l, c, h}))
			}
		}
	}
	out = append(out, "#ffd400", "#101010", "#7a7a7a", "#ffffff", "#000000", "#ff0000", "#00ff00", "#0000ff",
		"#00ffff", "#ff00ff", "#ffff00", "#808080", "#777777", "#767676", "#ff8800", "#0066ff")
	for _, p := range listcore.AccentPresets {
		out = append(out, p.Hex)
	}
	return append(out, listcore.DefaultAccent)
}

func thTestCheck(t *testing.T, name string, th listcore.Theme) {
	t.Helper()
	tok := buildTokens(th)
	if len(tok) != len(thColourOrder) {
		t.Fatalf("%s: %d tokens, want %d", name, len(tok), len(thColourOrder))
	}
	for _, n := range thColourOrder {
		v, ok := tok[n]
		if !ok {
			t.Fatalf("%s: missing token %s", name, n)
		}
		for i := range v {
			if !thTestHex.MatchString(v[i]) {
				t.Fatalf("%s: token %s[%d] = %q", name, n, i, v[i])
			}
		}
	}
	for i, scheme := range []string{"light", "dark"} {
		get := func(n string) string { return tok[n][i] }
		need := func(fg, bg string, min float64) {
			t.Helper()
			if r := thTestRatio(t, get(fg), get(bg)); r < min {
				t.Errorf("%s %s: %s %s on %s %s = %.2f, want >= %.1f",
					name, scheme, fg, get(fg), bg, get(bg), r, min)
			}
		}
		for _, s := range []string{"paper", "card", "sunken"} {
			need("ink", s, 4.5)
			need("muted", s, 4.5)
			need("accent-ink", s, 4.5)
		}
		need("field-border", "card", 3)
		need("on-accent", "accent", 4.5)
		need("on-accent", "accent-hover", 4.5)
		need("accent-soft-ink", "accent-soft", 4.5)
		need("ok-ink", "ok-bg", 4.5)
		need("warn-ink", "warn-bg", 4.5)
		need("bad-ink", "bad-bg", 4.5)
		need("on-danger", "danger", 4.5)
		need("header-ink", "header-bg", 4.5)
		need("header-ink", "header-soft", 4.5)
		for k := range 8 {
			need(fmt.Sprintf("av%d-ink", k), fmt.Sprintf("av%d-bg", k), 4.5)
		}
	}
}

func TestThemeContrast(t *testing.T) {
	thTestCheck(t, "default", listcore.Theme{})
	accents := thTestAccents()
	if len(accents) < 200 {
		t.Fatalf("only %d accents", len(accents))
	}
	var combos []listcore.Theme
	for _, n := range []string{"tinted", "neutral"} {
		for _, h := range []string{"plain", "brand"} {
			combos = append(combos, listcore.Theme{Neutrals: n, Header: h})
		}
	}
	for i, a := range accents {
		// Every accent gets one rotating combination; the edge colours and
		// presets (the tail) get all four.
		use := combos[i%len(combos) : i%len(combos)+1]
		if i >= len(accents)-24 {
			use = combos
		}
		for _, c := range use {
			c.Accent = a
			thTestCheck(t, fmt.Sprintf("%s/%s/%s", a, c.Neutrals, c.Header), c)
		}
	}
}

func TestThemeAccentKeptWhenLegible(t *testing.T) {
	// The default coral reads with white on both it and its hover shade, so the
	// owner's exact colour is the light accent.
	tok := buildTokens(listcore.Theme{})
	if got := tok["accent"][0]; got != listcore.DefaultAccent {
		t.Errorf("light accent = %s, want the owner's %s", got, listcore.DefaultAccent)
	}
	// Dark accent is a lifted variant: lighter than the light one.
	if thHexToLCH(tok["accent"][1]).L < 0.70 {
		t.Errorf("dark accent %s is too dark to stand out on the dark card", tok["accent"][1])
	}
	// A mid-tone that neither white nor near-black reads on is nudged.
	tok = buildTokens(listcore.Theme{Accent: "#808080"})
	if tok["accent"][0] == "#808080" {
		t.Error("mid grey accent should be nudged until a text colour reads on it")
	}
}

func TestThemeColourMaths(t *testing.T) {
	// Known OKLCH values (Ottosson): white, and sRGB red.
	if w := thHexToLCH("#ffffff"); math.Abs(w.L-1) > 1e-3 || w.C > 1e-3 {
		t.Errorf("white = %+v", w)
	}
	r := thHexToLCH("#ff0000")
	if math.Abs(r.L-0.628) > 2e-3 || math.Abs(r.C-0.2577) > 2e-3 || math.Abs(r.H-29.23) > 0.1 {
		t.Errorf("red = %+v, want L .628 C .2577 H 29.2", r)
	}
	// hex -> OKLCH -> hex is the identity across the cube.
	for _, rr := range []int{0, 37, 128, 200, 255} {
		for _, gg := range []int{0, 64, 129, 255} {
			for _, bb := range []int{0, 90, 180, 255} {
				in := fmt.Sprintf("#%02x%02x%02x", rr, gg, bb)
				if out := thLCHToHex(thHexToLCH(in)); out != in {
					t.Errorf("round trip %s -> %s", in, out)
				}
			}
		}
	}
	// Out-of-gamut input is clamped by losing chroma, never by hue/lightness drift.
	h := thHexToLCH(thLCHToHex(thLCH{0.6, 0.4, 150}))
	if math.Abs(h.L-0.6) > 0.01 || math.Abs(h.H-150) > 3 {
		t.Errorf("clamped colour drifted: %+v", h)
	}
}

func TestThemeCSSShape(t *testing.T) {
	css := themeCSS(listcore.Theme{})
	for _, want := range []string{
		":root{", "color-scheme:light dark;", "--accent:light-dark(", "--paper:light-dark(",
		"--r-md:10px;", `--font:-apple-system, BlinkMacSystemFont, "Segoe UI"`,
		`:root[data-scheme="light"]{color-scheme:light}`, `:root[data-scheme="dark"]{color-scheme:dark}`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("default css lacks %q", want)
		}
	}
	for _, n := range thColourOrder {
		if !strings.Contains(css, "--"+n+":light-dark(") {
			t.Errorf("css lacks token --%s", n)
		}
	}
	light := themeCSS(listcore.Theme{Scheme: "light"})
	if !strings.Contains(light, "color-scheme:light;") || strings.Contains(light, "data-scheme") || strings.Contains(light, "light dark") {
		t.Errorf("light scheme css wrong:\n%s", light)
	}
	dark := themeCSS(listcore.Theme{Scheme: "DARK"})
	if !strings.Contains(dark, "color-scheme:dark;") || strings.Contains(dark, "data-scheme") || strings.Contains(dark, "light dark") {
		t.Errorf("dark scheme css wrong:\n%s", dark)
	}
	if r := themeCSS(listcore.Theme{Radius: "sharp"}); !strings.Contains(r, "--r-sm:2px;") || !strings.Contains(r, "--r-lg:6px;") {
		t.Error("sharp radii missing")
	}
	if r := themeCSS(listcore.Theme{Radius: "round"}); !strings.Contains(r, "--r-sm:10px;") || !strings.Contains(r, "--r-lg:24px;") {
		t.Error("round radii missing")
	}
	for _, f := range []string{"modern", "humanist", "serif", "rounded"} {
		if !strings.Contains(themeCSS(listcore.Theme{Font: f}), "--font:"+thFonts[f]+";") {
			t.Errorf("font %s missing", f)
		}
	}
	// Header "brand" changes the header tokens, "plain" follows the card.
	plain := buildTokens(listcore.Theme{Header: "plain"})
	brand := buildTokens(listcore.Theme{Header: "brand"})
	if plain["header-bg"] != plain["card"] {
		t.Error("plain header should sit on the card colour")
	}
	if brand["header-bg"][0] != brand["accent"][0] {
		t.Error("brand header should be the accent in light")
	}
}

func TestThemeCSSHygiene(t *testing.T) {
	line := regexp.MustCompile(`^(` +
		`:root\{|\}|color-scheme:(light dark|light|dark);|` +
		`--[a-z0-9-]+:light-dark\(#[0-9a-f]{6},#[0-9a-f]{6}\);|` +
		`--r-(sm|md|lg):\d+px;|--font:[A-Za-z0-9 ,"-]+;|` +
		`:root\[data-scheme="(light|dark)"\]\{color-scheme:(light|dark)\})$`)
	for _, th := range []listcore.Theme{
		{}, {Accent: "#ffd400", Neutrals: "neutral", Header: "brand", Scheme: "dark", Font: "rounded", Radius: "round"},
		{Accent: "#101010", Font: "serif", Radius: "sharp", Scheme: "light"},
	} {
		css := themeCSS(th)
		for _, bad := range []string{"url(", "@import", "@font-face", ";}", "<", "expression", "\\"} {
			if strings.Contains(css, bad) {
				t.Errorf("css contains %q", bad)
			}
		}
		for _, l := range strings.Split(strings.TrimRight(css, "\n"), "\n") {
			if !line.MatchString(l) {
				t.Errorf("unexpected css line %q", l)
			}
		}
	}
}

func TestThemeHostileValues(t *testing.T) {
	def := themeCSS(listcore.Theme{})
	huge := strings.Repeat("a", 1<<16)
	hostile := []string{
		"#fff;}body{display:none}", "red", "javascript:", "", "#12", "#12345", "#1234567", "#ggg", "#ｆｆｆ",
		"expression(alert(1))", "url(http://evil)", "\"><script>", "#abc\n", huge, "#" + huge,
		"\x00", "#aaa;}", "rgb(1,2,3)",
	}
	for _, h := range hostile {
		for _, th := range []listcore.Theme{
			{Accent: h}, {Neutrals: h}, {Radius: h}, {Font: h}, {Header: h}, {Scheme: h},
			{Accent: h, Neutrals: h, Radius: h, Font: h, Header: h, Scheme: h},
		} {
			got := themeCSS(th)
			// Accent "#abc\n" trims to a valid colour: that, and only that, may differ.
			if a, err := listcore.ParseAccent(th.Accent); err == nil && a != listcore.DefaultAccent {
				th.Accent = a
				want := themeCSS(listcore.Theme{Accent: a})
				if got != want {
					t.Errorf("hostile theme %q differs from the plain accent theme", h)
				}
				continue
			}
			if got != def {
				t.Errorf("hostile value %.20q changed the output", h)
			}
			if len(h) > 6 && strings.Contains(got, h) {
				t.Errorf("hostile value %.20q reached the output", h)
			}
		}
	}
	// A valid accent next to hostile enums gives the same sheet as the accent alone.
	want := themeCSS(listcore.Theme{Accent: "#1d5fd1"})
	got := themeCSS(listcore.Theme{Accent: "#1D5FD1", Neutrals: "}", Radius: ";", Font: "url(x)", Header: "@import", Scheme: "x"})
	if got != want {
		t.Error("hostile enums with a valid accent should fall back to defaults")
	}
}

func TestThemeCSSVersion(t *testing.T) {
	a := themeCSSVersion(listcore.Theme{Accent: "#1d5fd1"})
	if !regexp.MustCompile(`^[0-9a-f]{8}$`).MatchString(a) {
		t.Fatalf("version %q is not 8 hex chars", a)
	}
	if b := themeCSSVersion(listcore.Theme{Accent: "#1D5FD1"}); a != b {
		t.Errorf("equal themes gave %s and %s", a, b)
	}
	if themeCSSVersion(listcore.Theme{}) != themeCSSVersion(listcore.Theme{Accent: listcore.DefaultAccent, Radius: "soft", Scheme: "AUTO"}) {
		t.Error("a theme spelling out the defaults should share the default's version")
	}
	seen := map[string]string{}
	for _, th := range []listcore.Theme{
		{}, {Accent: "#1d5fd1"}, {Accent: "#2f7d4f"}, {Neutrals: "neutral"}, {Radius: "round"},
		{Font: "serif"}, {Header: "brand"}, {Scheme: "dark"},
	} {
		v := themeCSSVersion(th)
		if prev, dup := seen[v]; dup {
			t.Errorf("themes %+v and %s share version %s", th, prev, v)
		}
		seen[v] = fmt.Sprintf("%+v", th)
	}
}
