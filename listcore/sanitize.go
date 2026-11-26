package listcore

import (
	"bytes"
	"errors"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/http"
	"regexp"
	"strings"

	"github.com/microcosm-cc/bluemonday"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

type SanitizeOptions struct {
	RemoteImages RemoteImages
	// InlineCIDs are the cid: references (no brackets) that are backed by an
	// accepted inline part.
	InlineCIDs map[string]bool
}

func basePolicy() *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowElements("p", "br", "b", "strong", "i", "em", "u", "s", "ul", "ol", "li", "blockquote",
		"pre", "code", "h1", "h2", "h3", "h4", "h5", "h6", "div", "span", "hr", "sub", "sup",
		"table", "thead", "tbody", "tr", "td", "th")
	p.AllowAttrs("href").OnElements("a")
	p.AllowAttrs("src", "alt").OnElements("img")
	p.AllowURLSchemes("http", "https", "mailto", "cid")
	p.AllowElements("a", "img")
	return p
}

var policy = basePolicy()

func schemeOK(v string, schemes ...string) bool {
	v = strings.ToLower(strings.TrimSpace(v))
	for _, s := range schemes {
		if strings.HasPrefix(v, s+":") {
			return true
		}
	}
	return false
}

// Sanitize strips active content, keeps basic formatting, adds rel to links
// and applies the image policy: cid: images only when backed by an inline part,
// remote images only under RemoteImagesAllow, nothing else.
func Sanitize(in string, o SanitizeOptions) string {
	cleaned := policy.Sanitize(in)
	nodes, err := html.ParseFragment(strings.NewReader(cleaned), &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body})
	if err != nil {
		return ""
	}
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; {
			next := c.NextSibling
			if c.Type == html.ElementNode {
				switch c.DataAtom {
				case atom.Img:
					if !imgAllowed(c, o) {
						n.RemoveChild(c)
						c = next
						continue
					}
				case atom.A:
					setAttr(c, "rel", "noopener noreferrer nofollow")
					if href := getAttr(c, "href"); href != "" && !schemeOK(href, "http", "https", "mailto") {
						delAttr(c, "href")
					}
				}
			}
			walk(c)
			c = next
		}
	}
	root := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	for _, n := range nodes {
		root.AppendChild(n)
	}
	walk(root)
	var b bytes.Buffer
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		html.Render(&b, c)
	}
	return b.String()
}

func imgAllowed(n *html.Node, o SanitizeOptions) bool {
	src := strings.TrimSpace(getAttr(n, "src"))
	switch {
	case src == "":
		return false
	case schemeOK(src, "cid"):
		return o.InlineCIDs[strings.Trim(src[4:], "<>")]
	case schemeOK(src, "http", "https"):
		return o.RemoteImages == RemoteImagesAllow
	}
	return false
}

func getAttr(n *html.Node, k string) string {
	for _, a := range n.Attr {
		if a.Key == k {
			return a.Val
		}
	}
	return ""
}

func setAttr(n *html.Node, k, v string) {
	for i, a := range n.Attr {
		if a.Key == k {
			n.Attr[i].Val = v
			return
		}
	}
	n.Attr = append(n.Attr, html.Attribute{Key: k, Val: v})
}

func delAttr(n *html.Node, k string) {
	out := n.Attr[:0]
	for _, a := range n.Attr {
		if a.Key != k {
			out = append(out, a)
		}
	}
	n.Attr = out
}

// ---- plain text ----

var (
	wsRun    = regexp.MustCompile(`[ \t\r\n]+`)
	nlRun    = regexp.MustCompile(`\n{3,}`)
	trailing = regexp.MustCompile(`[ \t]+\n`)
)

// PlainFromHTML renders a readable plain-text alternative.
func PlainFromHTML(src string) string {
	nodes, err := html.ParseFragment(strings.NewReader(src), &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body})
	if err != nil {
		return ""
	}
	var sb strings.Builder
	for _, n := range nodes {
		renderText(n, &sb)
	}
	return tidy(sb.String())
}

func tidy(s string) string {
	s = trailing.ReplaceAllString(s, "\n")
	s = nlRun.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

func renderText(n *html.Node, sb *strings.Builder) {
	switch n.Type {
	case html.TextNode:
		sb.WriteString(wsRun.ReplaceAllString(n.Data, " "))
		return
	case html.ElementNode:
	default:
		return
	}
	children := func(w *strings.Builder) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			renderText(c, w)
		}
	}
	switch n.DataAtom {
	case atom.Script, atom.Style, atom.Head:
	case atom.Br:
		sb.WriteString("\n")
	case atom.P, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.Ul, atom.Ol, atom.Pre, atom.Table:
		sb.WriteString("\n\n")
		children(sb)
		sb.WriteString("\n\n")
	case atom.Div, atom.Tr:
		sb.WriteString("\n")
		children(sb)
		sb.WriteString("\n")
	case atom.Li:
		var inner strings.Builder
		children(&inner)
		sb.WriteString("\n- " + strings.TrimSpace(inner.String()))
	case atom.Blockquote:
		var inner strings.Builder
		children(&inner)
		lines := strings.Split(tidy(inner.String()), "\n")
		for i, l := range lines {
			l = strings.TrimSpace(l)
			if l == "" {
				lines[i] = ">"
			} else {
				lines[i] = "> " + l
			}
		}
		sb.WriteString("\n\n" + strings.Join(lines, "\n") + "\n\n")
	case atom.A:
		var inner strings.Builder
		children(&inner)
		text := strings.TrimSpace(inner.String())
		href := strings.TrimSpace(getAttr(n, "href"))
		switch {
		case href == "" || text == href:
			sb.WriteString(inner.String())
		case text == "":
			sb.WriteString("<" + href + ">")
		default:
			sb.WriteString(text + " <" + href + ">")
		}
	default:
		children(sb)
	}
}

// ---- inline images ----

// SafeInline sniffs the content (never trusting the declared type) and allows
// only PNG, JPEG and GIF. WebP is dropped for v1: no safe re-encoder.
func SafeInline(a Attachment) bool {
	switch http.DetectContentType(a.Data) {
	case "image/png", "image/jpeg", "image/gif":
		return true
	}
	return false
}

const maxPixels = 50_000_000

// StripImageMetadata decodes and re-encodes the image, dropping EXIF, GPS and
// any other embedded metadata. Animated GIFs lose animation (only the first
// frame survives); acceptable for v1.
func StripImageMetadata(a Attachment) (Attachment, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(a.Data))
	if err != nil {
		return a, err
	}
	if cfg.Width*cfg.Height > maxPixels {
		return a, errors.New("image too large to re-encode")
	}
	img, _, err := image.Decode(bytes.NewReader(a.Data))
	if err != nil {
		return a, err
	}
	var buf bytes.Buffer
	switch format {
	case "png":
		err = png.Encode(&buf, img)
	case "jpeg":
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90})
	case "gif":
		err = gif.Encode(&buf, img, nil)
	default:
		return a, errors.New("unsupported image format " + format)
	}
	if err != nil {
		return a, err
	}
	a.Data = buf.Bytes()
	a.ContentType = "image/" + format
	return a, nil
}
