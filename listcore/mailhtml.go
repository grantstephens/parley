package listcore

import (
	"html"
	"regexp"
	"strings"
)

// Mail footers show readable link text in the HTML part, where the long signed
// addresses live in the href and never in front of the reader, and keep the
// plain-text part for clients that show only that.

const (
	linkRel    = ` rel="noopener noreferrer nofollow"`
	mutedStyle = `color:#666666;font-size:0.85em;margin:0`
	ruleStyle  = `border:0;border-top:1px solid #dddddd;margin:1.5em 0 0.75em`
	quoteStyle = `margin:0.25em 0;padding:0 0 0 0.75em;border-left:2px solid #c8c8c8;color:#555555`
)

var urlRe = regexp.MustCompile(`https?://[^\s<>"']+`)

// linkify escapes text for HTML and turns web addresses in it into links. A
// full stop or bracket that ends the sentence is not part of the address.
func linkify(s string) string { return linkifyLabelled(s, nil) }

// linkifyLabelled is linkify, except an address with an entry in labels shows
// that text instead of the address.
func linkifyLabelled(s string, labels map[string]string) string {
	var b strings.Builder
	last := 0
	for _, m := range urlRe.FindAllStringIndex(s, -1) {
		start, end := m[0], m[1]
		for end > start && strings.ContainsRune(".,;:!?)]}", rune(s[end-1])) {
			end--
		}
		if end <= start+len("https://") {
			continue
		}
		b.WriteString(html.EscapeString(s[last:start]))
		u := html.EscapeString(s[start:end])
		shown := u
		if l, ok := labels[s[start:end]]; ok {
			shown = html.EscapeString(l)
		}
		b.WriteString(`<a href="` + u + `"` + linkRel + `>` + shown + `</a>`)
		last = end
	}
	b.WriteString(html.EscapeString(s[last:]))
	return b.String()
}

func isQuoted(line string) bool { return strings.HasPrefix(strings.TrimLeft(line, " \t"), ">") }

// unquote removes one level of quoting from a line.
func unquote(line string) string {
	line = strings.TrimLeft(line, " \t")
	line = strings.TrimPrefix(line, ">")
	return strings.TrimPrefix(line, " ")
}

// PlainToHTML renders plain text as HTML that mail clients show faithfully:
// everything is escaped, web addresses become links, line breaks and
// indentation are kept, and lines quoted with ">" go in a quote block. It uses
// no scripts, images or external styles.
func PlainToHTML(text string) string { return plainToHTMLLabelled(text, nil) }

func plainToHTMLLabelled(text string, labels map[string]string) string {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	return "<div>" + renderLines(strings.Split(strings.TrimRight(text, "\n"), "\n"), labels, 0) + "</div>"
}

// maxQuoteDepth bounds the nesting of quote blocks. Deeper ">" markers are
// shown as plain text: unbounded nesting is quadratic work and deep recursion
// for a single line of ">" characters.
const maxQuoteDepth = 6

func renderLines(lines []string, labels map[string]string, depth int) string {
	var b strings.Builder
	for i := 0; i < len(lines); {
		if depth < maxQuoteDepth && isQuoted(lines[i]) {
			j := i
			var inner []string
			for j < len(lines) && isQuoted(lines[j]) {
				inner = append(inner, unquote(lines[j]))
				j++
			}
			b.WriteString(`<blockquote style="` + quoteStyle + `">` + renderLines(inner, labels, depth+1) + `</blockquote>`)
			i = j
			continue
		}
		b.WriteString(indent(lines[i], labels))
		b.WriteString("<br>\n")
		i++
	}
	return strings.TrimSuffix(b.String(), "<br>\n")
}

// indent keeps leading spaces, which HTML would otherwise collapse.
func indent(line string, labels map[string]string) string {
	trimmed := strings.TrimLeft(line, " \t")
	lead := len(line) - len(trimmed)
	pad := strings.Repeat("&nbsp;", lead)
	return pad + linkifyLabelled(trimmed, labels)
}

// mailFooter builds the two forms of a message's footer. names are the lines
// above the links (the list's name, and "Posted by …" when the sender chose to
// show their address); links are the actions.
type footerLink struct{ Label, URL string }

func mailFooter(names []string, links []footerLink) (text, htmlOut string) {
	var t strings.Builder
	t.WriteString("\n\n-- \n")
	for _, n := range names {
		t.WriteString(n + "\n")
	}
	for _, l := range links {
		t.WriteString(l.Label + ": " + l.URL + "\n")
	}
	t.WriteString("Powered by parley: " + ProductURL + "\n")

	var h strings.Builder
	h.WriteString(`<hr style="` + ruleStyle + `"><p style="` + mutedStyle + `">`)
	for _, n := range names {
		h.WriteString(html.EscapeString(n) + "<br>")
	}
	for _, l := range links {
		h.WriteString(`<a href="` + html.EscapeString(l.URL) + `"` + linkRel + `>` + html.EscapeString(l.Label) + `</a> &middot; `)
	}
	h.WriteString(`Powered by <a href="` + ProductURL + `"` + linkRel + `>parley</a></p>`)
	return t.String(), h.String()
}

// WithHTML gives a system email (sign-in link, confirmation and so on) an HTML
// part made from its text, so each address in links is shown as the label it
// maps to ("Open the sign-in page") instead of the long signed address. The
// text part is unchanged. The credit line after "-- " becomes a footer.
func WithHTML(m OutboundMessage, links map[string]string) OutboundMessage {
	body := m.Text
	if i := strings.LastIndex(body, "\n-- \n"); i >= 0 {
		body = body[:i]
	}
	m.HTML = plainToHTMLLabelled(body, links) +
		`<hr style="` + ruleStyle + `"><p style="` + mutedStyle + `">Powered by <a href="` + ProductURL + `"` + linkRel + `>parley</a></p>`
	return m
}
