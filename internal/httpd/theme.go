package httpd

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/grantstephens/parley/listcore"
)

// The theme engine turns an owner's few choices (a brand colour and some
// enums) into the whole token stylesheet. Every colour is derived in OKLCH from
// the accent and then checked on the real, rounded sRGB hex values against
// WCAG AA, so any accent, including ones that would fail contrast as given,
// produces a legible page. Only validated enums and #rrggbb values built here
// ever reach the output, which is served as CSS from user-controlled settings.

// themeTokens maps a colour token name (without the leading "--") to its
// {light, dark} hex values.
type themeTokens map[string][2]string

// thColourOrder is the order colour tokens are written in; it is also the full
// list of keys buildTokens returns.
var thColourOrder = func() []string {
	names := []string{
		"paper", "card", "sunken", "ink", "muted", "line", "field-border",
		"accent", "accent-hover", "on-accent", "accent-ink", "accent-soft", "accent-soft-ink",
		"ok-bg", "ok-ink", "warn-bg", "warn-ink", "bad-bg", "bad-ink",
		"danger", "on-danger",
		"header-bg", "header-ink", "header-line", "header-soft", "header-plate",
	}
	for k := range 8 {
		names = append(names, fmt.Sprintf("av%d-bg", k), fmt.Sprintf("av%d-ink", k))
	}
	return names
}()

// Radii (small, medium, large) and font stacks by enum value.
var (
	thRadii = map[string][3]int{
		"sharp": {2, 4, 6},
		"soft":  {6, 10, 16},
		"round": {10, 16, 24},
	}
	thFonts = map[string]string{
		"modern":   `-apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Helvetica Neue", Arial, "Noto Sans", sans-serif`,
		"humanist": `Seravek, "Gill Sans Nova", Ubuntu, Calibri, "DejaVu Sans", source-sans-pro, sans-serif`,
		"serif":    `Charter, "Bitstream Charter", "Sitka Text", Cambria, Georgia, serif`,
		"rounded":  `ui-rounded, "Hiragino Maru Gothic ProN", Quicksand, Comfortaa, Manjari, "Arial Rounded MT", "Arial Rounded MT Bold", Calibri, source-sans-pro, sans-serif`,
	}
)

const (
	thAA     = 4.52 // AA for text (4.5) plus a hair, so rounding never tips it under
	thAAUI   = 3.05 // AA for UI component outlines (3.0) plus a hair
	thWhite  = "#ffffff"
	thNearBk = "#111418"
)

// themeCSS is the token stylesheet for the theme: one :root block of custom
// properties plus, for the automatic scheme, the two attribute overrides a
// visitor's own light/dark choice uses.
func themeCSS(t listcore.Theme) string {
	t = t.Normalised()
	tok := buildTokens(t)
	var b strings.Builder
	b.WriteString(":root{\n")
	switch t.Scheme {
	case "light":
		b.WriteString("color-scheme:light;\n")
	case "dark":
		b.WriteString("color-scheme:dark;\n")
	default:
		b.WriteString("color-scheme:light dark;\n")
	}
	for _, name := range thColourOrder {
		v := tok[name]
		b.WriteString("--" + name + ":light-dark(" + v[0] + "," + v[1] + ");\n")
	}
	r := thRadii[t.Radius]
	b.WriteString("--r-sm:" + strconv.Itoa(r[0]) + "px;\n")
	b.WriteString("--r-md:" + strconv.Itoa(r[1]) + "px;\n")
	b.WriteString("--r-lg:" + strconv.Itoa(r[2]) + "px;\n")
	b.WriteString("--font:" + thFonts[t.Font] + ";\n")
	b.WriteString("}\n")
	if t.Scheme == "auto" {
		b.WriteString(":root[data-scheme=\"light\"]{color-scheme:light}\n")
		b.WriteString(":root[data-scheme=\"dark\"]{color-scheme:dark}\n")
	}
	return b.String()
}

// themeCSSVersion is 8 hex characters naming this exact stylesheet, for a
// ?v= cache-buster: it changes whenever the CSS does and not otherwise.
func themeCSSVersion(t listcore.Theme) string {
	sum := sha256.Sum256([]byte(themeCSS(t)))
	return hex.EncodeToString(sum[:4])
}

// Fixed status colours, tuned separately for light and dark.
var thStatus = map[string][2]string{
	"ok-bg":    {"#e6f4ea", "#12301e"},
	"ok-ink":   {"#14532d", "#86e0a5"},
	"warn-bg":  {"#fdf1d8", "#38290a"},
	"warn-ink": {"#6b3e00", "#f5c76a"},
	"bad-bg":   {"#fde8e6", "#3b1512"},
	"bad-ink":  {"#8a1c14", "#ffa39b"},
	"danger":   {"#b42318", "#f97066"},
}

// buildTokens derives every colour token for the theme.
func buildTokens(t listcore.Theme) themeTokens {
	t = t.Normalised()
	acc := thHexToLCH(t.Accent)
	hue := acc.H
	if acc.C < 0.004 { // a grey has no hue worth following
		hue = 0
	}
	tinted := t.Neutrals == "tinted" && acc.C >= 0.01
	tok := themeTokens{}

	// Neutral surfaces and text. n builds one {light, dark} pair at the given
	// lightness and chroma, dropping the tint for neutral greys.
	n := func(ll, lc, dl, dc float64) [2]string {
		if !tinted {
			lc, dc = 0, 0
		}
		return [2]string{
			thLCHToHex(thLCH{ll, lc, hue}),
			thLCHToHex(thLCH{dl, dc, hue}),
		}
	}
	tok["paper"] = n(0.975, 0.005, 0.17, 0.012)
	tok["card"] = n(0.995, 0.003, 0.215, 0.014)
	tok["sunken"] = n(0.955, 0.006, 0.145, 0.010)
	tok["line"] = n(0.91, 0.007, 0.30, 0.014)
	surfaces := func(i int) []string {
		return []string{tok["paper"][i], tok["card"][i], tok["sunken"][i]}
	}
	// Text and outline colours start at their design lightness and are walked
	// only if the surfaces beneath demand it.
	walked := func(name string, v [2]string, floor float64) {
		tok[name] = [2]string{
			thWalk(v[0], -1, surfaces(0), floor),
			thWalk(v[1], +1, surfaces(1), floor),
		}
	}
	walked("ink", n(0.22, 0.02, 0.94, 0.01), thAA)
	walked("muted", n(0.46, 0.02, 0.74, 0.015), thAA)
	walked("field-border", n(0.55, 0.02, 0.62, 0.015), thAAUI)

	// Accent. The owner's own colour on light, nudged only when no text colour
	// reads on it; a lifted variant on dark so it stands out on the dark card.
	lAcc, lHov, lOn := thFitAccent(acc, t.Accent, 0, 1, -0.05)
	dBase := thLCH{math.Max(acc.L, 0.70), acc.C, acc.H}
	dAcc, dHov, dOn := thFitAccent(dBase, "", dBase.L, 1, +0.04)
	tok["accent"] = [2]string{lAcc, dAcc}
	tok["accent-hover"] = [2]string{lHov, dHov}
	tok["on-accent"] = [2]string{lOn, dOn}
	lInk := thWalk(lAcc, -1, surfaces(0), thAA)
	dInk := thWalk(dAcc, +1, surfaces(1), thAA)
	tok["accent-ink"] = [2]string{lInk, dInk}
	lSoft := thLCHToHex(thLCH{0.95, math.Min(acc.C, 0.05), acc.H})
	dSoft := thLCHToHex(thLCH{0.27, math.Min(acc.C*0.6, 0.06), acc.H})
	tok["accent-soft"] = [2]string{lSoft, dSoft}
	tok["accent-soft-ink"] = [2]string{
		thWalk(lInk, -1, []string{lSoft}, thAA),
		thWalk(dInk, +1, []string{dSoft}, thAA),
	}

	// Status colours are fixed; danger gets the better of white and near-black.
	for name, v := range thStatus {
		tok[name] = v
	}
	tok["on-danger"] = [2]string{thBestOn(tok["danger"][0]), thBestOn(tok["danger"][1])}

	// Header bar.
	if t.Header == "brand" {
		lBg := lAcc
		dBg := thLCHToHex(thLCH{0.30, math.Min(acc.C, 0.10), acc.H})
		lFg, dFg := thBestOn(lBg), thBestOn(dBg)
		tok["header-bg"] = [2]string{lBg, dBg}
		tok["header-ink"] = [2]string{lFg, dFg}
		tok["header-line"] = [2]string{thMix(lBg, lFg, 0.2), thMix(dBg, dFg, 0.2)}
		tok["header-soft"] = [2]string{thSoftMix(lBg, lFg), thSoftMix(dBg, dFg)}
		// A logo sits on a white plate over a coloured bar, in either scheme.
		tok["header-plate"] = [2]string{thWhite, thWhite}
	} else {
		tok["header-bg"] = tok["card"]
		tok["header-ink"] = tok["ink"]
		tok["header-line"] = tok["line"]
		tok["header-soft"] = tok["sunken"]
		// Over the plain bar a logo needs a plate only in dark mode, where it is
		// white; in light mode the plate is the bar's own colour, so invisible.
		tok["header-plate"] = [2]string{tok["card"][0], thWhite}
	}

	// Avatar chips: eight hues around the wheel starting at the accent's.
	for k := range 8 {
		h := math.Mod(hue+float64(k)*45, 360)
		lBg := thLCHToHex(thLCH{0.88, 0.07, h})
		dBg := thLCHToHex(thLCH{0.34, 0.07, h})
		lFg := thWalk(thLCHToHex(thLCH{0.30, 0.08, h}), -1, []string{lBg}, thAA)
		dFg := thWalk(thLCHToHex(thLCH{0.90, 0.05, h}), +1, []string{dBg}, thAA)
		tok[fmt.Sprintf("av%d-bg", k)] = [2]string{lBg, dBg}
		tok[fmt.Sprintf("av%d-ink", k)] = [2]string{lFg, dFg}
	}
	return tok
}

// thFitAccent finds the accent fill, its hover shade and the text colour on
// both. It starts at c (exact, when non-empty, is c's own hex so an owner's
// colour is kept byte-for-byte) and, only if no text colour reaches AA on the
// fill and its hover, nudges lightness by the smallest step that works within
// [lo, hi]. hd is the lightness offset of the hover shade.
func thFitAccent(c thLCH, exact string, lo, hi, hd float64) (acc, hover, on string) {
	try := func(l float64, hexv string) (string, string, string, bool) {
		if hexv == "" {
			hexv = thLCHToHex(thLCH{l, c.C, c.H})
		}
		h := thLCHToHex(thLCH{thClamp(l+hd, 0, 1), c.C, c.H})
		o := thBestOn(hexv, h)
		return hexv, h, o, thContrast(o, hexv) >= thAA && thContrast(o, h) >= thAA
	}
	if a, h, o, ok := try(thClamp(c.L, lo, hi), exact); ok {
		return a, h, o
	}
	for i := 1; i <= 200; i++ {
		d := float64(i) * 0.005
		for _, l := range [2]float64{c.L - d, c.L + d} {
			if a, h, o, ok := try(thClamp(l, lo, hi), ""); ok {
				return a, h, o
			}
		}
	}
	a, h, o, _ := try(hi, "")
	return a, h, o
}

// thWalk returns start when it reaches floor contrast on every background, else
// the nearest colour to it, stepping lightness in dir (-1 darker, +1 lighter)
// at the same hue and chroma, that does. It ends at black or white, which
// always pass for the surfaces used here.
func thWalk(start string, dir float64, bgs []string, floor float64) string {
	ok := func(hexv string) bool {
		for _, bg := range bgs {
			if thContrast(hexv, bg) < floor {
				return false
			}
		}
		return true
	}
	if ok(start) {
		return start
	}
	c := thHexToLCH(start)
	out := start
	for i := 1; i <= 200; i++ {
		l := thClamp(c.L+dir*float64(i)*0.005, 0, 1)
		out = thLCHToHex(thLCH{l, c.C, c.H})
		if ok(out) || l == 0 || l == 1 {
			break
		}
	}
	return out
}

// thSoftMix is a subtle tint of bg toward fg for hover backgrounds, as strong
// as it can be (up to 16%) while fg stays AA on it.
func thSoftMix(bg, fg string) string {
	for t := 0.16; t > 0.005; t -= 0.02 {
		if m := thMix(bg, fg, t); thContrast(fg, m) >= thAA {
			return m
		}
	}
	return bg
}

// thBestOn is the text colour (white or near-black) whose worst contrast
// across all the backgrounds is best.
func thBestOn(bgs ...string) string {
	worst := func(fg string) float64 {
		w := math.Inf(1)
		for _, bg := range bgs {
			w = math.Min(w, thContrast(fg, bg))
		}
		return w
	}
	if worst(thWhite) >= worst(thNearBk) {
		return thWhite
	}
	return thNearBk
}

// ---- colour maths: sRGB, OKLab/OKLCH (Björn Ottosson), WCAG ----

// thLCH is an OKLCH colour: L 0..1, chroma C, hue H in degrees.
type thLCH struct{ L, C, H float64 }

func thClamp(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }

func thToLinear(c float64) float64 {
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func thFromLinear(c float64) float64 {
	if c <= 0.0031308 {
		return 12.92 * c
	}
	return 1.055*math.Pow(c, 1/2.4) - 0.055
}

// thHexRGB reads a #rrggbb colour as 0..255 channel values; anything that is
// not one reads as black (callers only pass hex built or validated here).
func thHexRGB(hexv string) (r, g, b float64) {
	v, err := strconv.ParseUint(strings.TrimPrefix(hexv, "#"), 16, 32)
	if err != nil {
		return 0, 0, 0
	}
	return float64(v >> 16 & 0xff), float64(v >> 8 & 0xff), float64(v & 0xff)
}

func thHexToLab(hexv string) (L, a, b float64) {
	r8, g8, b8 := thHexRGB(hexv)
	r, g, bl := thToLinear(r8/255), thToLinear(g8/255), thToLinear(b8/255)
	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*bl)
	m := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*bl)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*bl)
	return 0.2104542553*l + 0.7936177850*m - 0.0040720468*s,
		1.9779984951*l - 2.4285922050*m + 0.4505937099*s,
		0.0259040371*l + 0.7827717662*m - 0.8086757660*s
}

func thHexToLCH(hexv string) thLCH {
	L, a, b := thHexToLab(hexv)
	c := math.Hypot(a, b)
	if c < 1e-4 { // achromatic: hue is numerical noise
		return thLCH{L, 0, 0}
	}
	h := math.Atan2(b, a) * 180 / math.Pi
	if h < 0 {
		h += 360
	}
	return thLCH{L, c, h}
}

// thLinearRGB converts OKLCH to unclamped linear sRGB.
func thLinearRGB(c thLCH) (r, g, b float64) {
	hr := c.H * math.Pi / 180
	a, bb := c.C*math.Cos(hr), c.C*math.Sin(hr)
	l := c.L + 0.3963377774*a + 0.2158037573*bb
	m := c.L - 0.1055613458*a - 0.0638541728*bb
	s := c.L - 0.0894841775*a - 1.2914855480*bb
	l, m, s = l*l*l, m*m*m, s*s*s
	return 4.0767416621*l - 3.3077115913*m + 0.2309699292*s,
		-1.2684380046*l + 2.6097574011*m - 0.3413193965*s,
		-0.0041960863*l - 0.7034186147*m + 1.7076147010*s
}

func thInGamut(c thLCH) bool {
	const eps = 1e-4
	r, g, b := thLinearRGB(c)
	in := func(v float64) bool { return v >= -eps && v <= 1+eps }
	return in(r) && in(g) && in(b)
}

// thLCHToHex renders an OKLCH colour as lower-case #rrggbb. A colour outside
// the sRGB gamut keeps its lightness and hue and loses only as much chroma as
// it must.
func thLCHToHex(c thLCH) string {
	c.L = thClamp(c.L, 0, 1)
	c.C = math.Max(c.C, 0)
	if !thInGamut(c) {
		lo, hi := 0.0, c.C
		for range 24 {
			mid := (lo + hi) / 2
			if thInGamut(thLCH{c.L, mid, c.H}) {
				lo = mid
			} else {
				hi = mid
			}
		}
		c.C = lo
	}
	r, g, b := thLinearRGB(c)
	q := func(v float64) int {
		return int(math.Round(thClamp(thFromLinear(thClamp(v, 0, 1)), 0, 1) * 255))
	}
	return fmt.Sprintf("#%02x%02x%02x", q(r), q(g), q(b))
}

// thMix blends two colours in OKLab, t of the way from a to b.
func thMix(a, b string, t float64) string {
	l1, a1, b1 := thHexToLab(a)
	l2, a2, b2 := thHexToLab(b)
	L, A, B := l1+(l2-l1)*t, a1+(a2-a1)*t, b1+(b2-b1)*t
	h := math.Atan2(B, A) * 180 / math.Pi
	if h < 0 {
		h += 360
	}
	return thLCHToHex(thLCH{L, math.Hypot(A, B), h})
}

func thLuminance(hexv string) float64 {
	r, g, b := thHexRGB(hexv)
	return 0.2126*thToLinear(r/255) + 0.7152*thToLinear(g/255) + 0.0722*thToLinear(b/255)
}

// thContrast is the WCAG 2 contrast ratio between two #rrggbb colours.
func thContrast(a, b string) float64 {
	x, y := thLuminance(a), thLuminance(b)
	if x < y {
		x, y = y, x
	}
	return (x + 0.05) / (y + 0.05)
}
