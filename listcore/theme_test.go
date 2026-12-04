package listcore

import (
	"regexp"
	"strings"
	"testing"
)

func TestParseAccent(t *testing.T) {
	for in, want := range map[string]string{
		"#abc":      "#aabbcc",
		"#aabbcc":   "#aabbcc",
		"abc":       "#aabbcc",
		"AABBCC":    "#aabbcc",
		"#C8402A":   "#c8402a",
		" #1d5Fd1 ": "#1d5fd1",
		"#000":      "#000000",
		"fFf":       "#ffffff",
	} {
		got, err := ParseAccent(in)
		if err != nil || got != want {
			t.Errorf("ParseAccent(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "#", "#12", "#1234", "#12345", "#1234567", "##abc", "#ggg", "red", "javascript:",
		"#fff;}body{display:none}", "rgb(1,2,3)", "#ａｂｃ", "#abc\x00", "0x123456", "#-12345", "#+12345",
		strings.Repeat("a", 4096),
	} {
		if got, err := ParseAccent(in); err == nil {
			t.Errorf("ParseAccent(%.20q) = %q, want an error", in, got)
		}
	}
}

func TestThemeNormalised(t *testing.T) {
	def := Theme{Accent: DefaultAccent, Neutrals: "tinted", Radius: "soft", Font: "modern", Header: "plain", Scheme: "auto"}
	for name, c := range map[string]struct{ in, want Theme }{
		"zero value":       {Theme{}, def},
		"already normal":   {def, def},
		"idempotent":       {def.Normalised(), def},
		"short hex":        {Theme{Accent: "#ABC"}, Theme{Accent: "#aabbcc", Neutrals: "tinted", Radius: "soft", Font: "modern", Header: "plain", Scheme: "auto"}},
		"bad accent":       {Theme{Accent: "red"}, def},
		"hostile accent":   {Theme{Accent: "#fff;}body{display:none}"}, def},
		"upper-case enums": {Theme{Neutrals: "NEUTRAL", Radius: "Round", Font: "SERIF", Header: "Brand", Scheme: "DARK"}, Theme{Accent: DefaultAccent, Neutrals: "neutral", Radius: "round", Font: "serif", Header: "brand", Scheme: "dark"}},
		"padded enums":     {Theme{Radius: " sharp ", Font: "rounded"}, Theme{Accent: DefaultAccent, Neutrals: "tinted", Radius: "sharp", Font: "rounded", Header: "plain", Scheme: "auto"}},
		"unknown enums":    {Theme{Neutrals: "x", Radius: "huge", Font: "comic", Header: "", Scheme: "sepia"}, def},
		"humanist light":   {Theme{Font: "humanist", Scheme: "light"}, Theme{Accent: DefaultAccent, Neutrals: "tinted", Radius: "soft", Font: "humanist", Header: "plain", Scheme: "light"}},
	} {
		if got := c.in.Normalised(); got != c.want {
			t.Errorf("%s: Normalised(%+v) = %+v, want %+v", name, c.in, got, c.want)
		}
	}
}

func TestThemeChoicesAndPresets(t *testing.T) {
	for name, c := range map[string]struct {
		choices []ThemeChoice
		def     string
	}{
		"neutrals": {ThemeNeutrals, Theme{}.Normalised().Neutrals},
		"radii":    {ThemeRadii, Theme{}.Normalised().Radius},
		"fonts":    {ThemeFonts, Theme{}.Normalised().Font},
		"headers":  {ThemeHeaders, Theme{}.Normalised().Header},
		"schemes":  {ThemeSchemes, Theme{}.Normalised().Scheme},
	} {
		if len(c.choices) < 2 || c.choices[0].Value != c.def {
			t.Errorf("%s: first choice must be the default %q: %+v", name, c.def, c.choices)
		}
		for _, ch := range c.choices {
			if ch.Value == "" || ch.Label == "" || ch.Hint == "" || ch.Value != strings.ToLower(ch.Value) {
				t.Errorf("%s: incomplete choice %+v", name, ch)
			}
		}
	}
	if len(AccentPresets) != 8 {
		t.Errorf("%d presets, want 8", len(AccentPresets))
	}
	hex := regexp.MustCompile(`^#[0-9a-f]{6}$`)
	for _, p := range AccentPresets {
		if p.Name == "" || !hex.MatchString(p.Hex) {
			t.Errorf("bad preset %+v", p)
		}
	}
	if AccentPresets[0].Hex != DefaultAccent {
		t.Errorf("first preset %s should be the default accent %s", AccentPresets[0].Hex, DefaultAccent)
	}
}
