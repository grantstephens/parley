package listcore

import (
	"errors"
	"strings"
)

// DefaultAccent is the built-in brand colour, used whenever a theme names none
// or names one that does not parse.
const DefaultAccent = "#c8402a"

// Theme is the owner's look-and-feel choice. Every field is an enum except
// Accent, which is a #rrggbb colour; Normalised turns anything else into the
// default, so a Theme read from storage or a form is always safe to render.
type Theme struct {
	Accent   string // #rrggbb; "" = DefaultAccent
	Neutrals string // "tinted" (default: greys carry a trace of the accent hue) | "neutral"
	Radius   string // "sharp" | "soft" (default) | "round"
	Font     string // "modern" (default) | "humanist" | "serif" | "rounded"
	Header   string // "plain" (default) | "brand"
	Scheme   string // "auto" (default: follow each visitor's device) | "light" | "dark"
}

// ThemeChoice is one option of an enum field, for the settings form.
type ThemeChoice struct{ Value, Label, Hint string }

// AccentPreset is a named brand colour for the swatch picker.
type AccentPreset struct{ Name, Hex string }

// The choices for each enum field; the first of each is the default.
var (
	ThemeNeutrals = []ThemeChoice{
		{"tinted", "Tinted", "Greys carry a trace of your brand colour"},
		{"neutral", "Neutral", "Pure greys, no tint"},
	}
	ThemeRadii = []ThemeChoice{
		{"soft", "Soft", "Gently rounded corners"},
		{"sharp", "Sharp", "Crisp, nearly square corners"},
		{"round", "Round", "Generously rounded corners"},
	}
	ThemeFonts = []ThemeChoice{
		{"modern", "Modern", "Your device's clean system font"},
		{"humanist", "Humanist", "Warm, open letterforms"},
		{"serif", "Serif", "Classic, bookish type"},
		{"rounded", "Rounded", "Soft, friendly letterforms"},
	}
	ThemeHeaders = []ThemeChoice{
		{"plain", "Plain", "A quiet bar that matches the page"},
		{"brand", "Brand", "A bar in your brand colour"},
	}
	ThemeSchemes = []ThemeChoice{
		{"auto", "Automatic", "Follow each visitor's device, light or dark"},
		{"light", "Light", "Always light"},
		{"dark", "Dark", "Always dark"},
	}
)

// AccentPresets are eight brand colours for a swatch picker.
var AccentPresets = []AccentPreset{
	{"Coral", "#c8402a"},
	{"Ocean", "#1d5fd1"},
	{"Forest", "#2f7d4f"},
	{"Plum", "#7a3e9d"},
	{"Amber", "#b45309"},
	{"Teal", "#0f766e"},
	{"Rose", "#be185d"},
	{"Slate", "#475569"},
}

// Normalised returns the theme with every field lower-cased and validated;
// anything empty or invalid becomes its default (an invalid Accent becomes
// DefaultAccent).
func (t Theme) Normalised() Theme {
	accent, err := ParseAccent(t.Accent)
	if err != nil {
		accent = DefaultAccent
	}
	return Theme{
		Accent:   accent,
		Neutrals: themePick(t.Neutrals, ThemeNeutrals),
		Radius:   themePick(t.Radius, ThemeRadii),
		Font:     themePick(t.Font, ThemeFonts),
		Header:   themePick(t.Header, ThemeHeaders),
		Scheme:   themePick(t.Scheme, ThemeSchemes),
	}
}

// themePick returns v, lower-cased, when it names one of the choices, else the
// first (default) choice.
func themePick(v string, choices []ThemeChoice) string {
	v = strings.ToLower(strings.TrimSpace(v))
	for _, c := range choices {
		if c.Value == v {
			return v
		}
	}
	return choices[0].Value
}

var errAccent = errors.New("accent must be a hex colour like #c8402a")

// ParseAccent canonicalises a hex colour: "#abc", "#aabbcc", "abc" and
// "AABBCC" (any case) all become lower-case "#rrggbb".
func ParseAccent(v string) (string, error) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "#")
	if len(v) != 3 && len(v) != 6 {
		return "", errAccent
	}
	out := make([]byte, 0, 7)
	out = append(out, '#')
	for i := range len(v) {
		c := v[i]
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f':
		case c >= 'A' && c <= 'F':
			c += 'a' - 'A'
		default:
			return "", errAccent
		}
		out = append(out, c)
		if len(v) == 3 {
			out = append(out, c)
		}
	}
	return string(out), nil
}
