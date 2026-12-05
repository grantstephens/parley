package httpd

import (
	"hash/fnv"
	"html/template"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/grantstephens/parley/listcore"
)

// icons are fixed inline SVG paths (Lucide-style strokes): markup, not images,
// so they need nothing from the CSP. The name is looked up, never interpolated.
var icons = map[string]string{
	"archive":      `<rect x="3" y="4" width="18" height="4" rx="1"/><path d="M5 8v10a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8M10 12h4"/>`,
	"user":         `<circle cx="12" cy="8" r="4"/><path d="M4 21a8 8 0 0 1 16 0"/>`,
	"users":        `<circle cx="9" cy="8" r="3.5"/><path d="M2.5 20a6.5 6.5 0 0 1 13 0M16 4.5a3.5 3.5 0 0 1 0 7M18 14.2A6.5 6.5 0 0 1 21.5 20"/>`,
	"held":         `<path d="M12 3 4 6v6c0 4.5 3.2 7.8 8 9 4.8-1.2 8-4.5 8-9V6l-8-3z"/><path d="M12 8v4M12 16h.01"/>`,
	"import":       `<path d="M12 16V4M7 9l5-5 5 5"/><path d="M4 16v3a1 1 0 0 0 1 1h14a1 1 0 0 0 1-1v-3"/>`,
	"settings":     `<path d="M4 6h10M18 6h2M4 12h4M12 12h8M4 18h12M20 18h0"/><circle cx="16" cy="6" r="2"/><circle cx="10" cy="12" r="2"/><circle cx="18" cy="18" r="2"/>`,
	"setup":        `<rect x="3" y="3" width="18" height="18" rx="3"/><path d="M3 9h18M9 21V9"/>`,
	"email":        `<rect x="3" y="5" width="18" height="14" rx="2"/><path d="m3 7 9 6 9-6"/>`,
	"logout":       `<path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4M16 17l5-5-5-5M21 12H9"/>`,
	"key":          `<circle cx="8" cy="15" r="4"/><path d="M11 12l9-9M16 7l3 3M14 9l2 2"/>`,
	"check":        `<path d="m5 12 5 5 9-10"/>`,
	"check-circle": `<circle cx="12" cy="12" r="9"/><path d="m8 12 3 3 5-6"/>`,
	"alert":        `<path d="M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0z"/><path d="M12 9v4M12 17h.01"/>`,
	"info":         `<circle cx="12" cy="12" r="9"/><path d="M12 11v5M12 8h.01"/>`,
	"chat":         `<path d="M21 12a8 8 0 0 1-11.6 7.1L4 20l1-4.6A8 8 0 1 1 21 12z"/>`,
	"more":         `<circle cx="5" cy="12" r="1.5" fill="currentColor"/><circle cx="12" cy="12" r="1.5" fill="currentColor"/><circle cx="19" cy="12" r="1.5" fill="currentColor"/>`,
	"search":       `<circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/>`,
	"arrow-left":   `<path d="M19 12H5M11 6l-6 6 6 6"/>`,
	"sun":          `<circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4"/>`,
	"moon":         `<path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8z"/>`,
	"auto":         `<rect x="3" y="4" width="18" height="12" rx="2"/><path d="M8 20h8M12 16v4"/>`,
	"paperclip":    `<path d="m21 11.5-8.6 8.6a5 5 0 0 1-7-7l8.6-8.6a3.4 3.4 0 0 1 4.8 4.8l-8.6 8.6a1.8 1.8 0 0 1-2.6-2.6l7.9-7.9"/>`,
	"download":     `<path d="M12 4v12M7 11l5 5 5-5M4 20h16"/>`,
	"lock":         `<rect x="4" y="11" width="16" height="10" rx="2"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/>`,
	"clock":        `<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>`,
	"trash":        `<path d="M4 7h16M10 11v6M14 11v6M6 7l1 13h10l1-13M9 7V4h6v3"/>`,
	"refresh":      `<path d="M3 12a9 9 0 0 1 15.5-6.2L21 8M21 3v5h-5M21 12a9 9 0 0 1-15.5 6.2L3 16M3 21v-5h5"/>`,
	"plus":         `<path d="M12 5v14M5 12h14"/>`,
	"quote":        `<path d="M4 11a4 4 0 0 1 4-4M4 11v5h5v-5H4zM14 11a4 4 0 0 1 4-4M14 11v5h5v-5h-5z"/>`,
	"inbox":        `<path d="M3 13l3-8h12l3 8v5a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1v-5z"/><path d="M3 13h5l1 3h6l1-3h5"/>`,
}

// icon renders a named icon; an unknown name renders nothing.
func icon(name string) template.HTML {
	p, ok := icons[name]
	if !ok {
		return ""
	}
	return template.HTML(`<svg class="icon" viewBox="0 0 24 24" aria-hidden="true" focusable="false">` + p + `</svg>`)
}

// who strips the " <address>" a label carries for members who chose to show it.
func whoName(who string) string {
	if i := strings.Index(who, " <"); i > 0 {
		return who[:i]
	}
	return who
}

// initials are the avatar letters: the first letter of the first and last
// word of a name. Neutral labels ("A member") have none, and show a person icon.
func initials(who string) string {
	name := strings.TrimSpace(whoName(who))
	switch name {
	case "", "A member", "Former member":
		return ""
	}
	words := strings.FieldsFunc(name, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(words) == 0 {
		return ""
	}
	first, _ := utf8.DecodeRuneInString(words[0])
	out := string(unicode.ToUpper(first))
	if len(words) > 1 {
		last, _ := utf8.DecodeRuneInString(words[len(words)-1])
		out += string(unicode.ToUpper(last))
	}
	return out
}

// avatarClass picks one of the eight avatar colours from the name, so a person
// is the same colour everywhere without storing anything.
func avatarClass(who string) string {
	h := fnv.New32a()
	h.Write([]byte(strings.ToLower(strings.TrimSpace(whoName(who)))))
	return "av" + string(rune('0'+h.Sum32()%8))
}

// previewText is the opening of a post for the archive list: its own words,
// without quoted lines, a signature, or the "On … wrote:" lead-in, on one line.
func previewText(text string, max int) string {
	text = listcore.ScrubLinks(text)
	var words []string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		switch {
		case t == "-- " || t == "--":
			goto done
		case strings.HasPrefix(t, ">"), t == "":
			continue
		case strings.HasPrefix(t, "On ") && strings.HasSuffix(t, "wrote:"):
			continue
		}
		words = append(words, strings.Fields(t)...)
		if len(words) > max/3 {
			break
		}
	}
done:
	out := strings.Join(words, " ")
	if utf8.RuneCountInString(out) > max {
		r := []rune(out)
		out = strings.TrimRightFunc(string(r[:max]), unicode.IsSpace) + "…"
	}
	return out
}
