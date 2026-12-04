package listcore

import (
	"fmt"
	"html"
	"net/mail"
	"strings"
	"unicode"
)

// HeaderAllowlist is the only set of original headers copied to outbound mail.
var HeaderAllowlist = []string{"Content-Language"}

const neutralLabel = "A member"

type RewriteInput struct {
	List           List
	Msg            StoredMessage
	Sender         Member
	To             Subscriber
	ParentOurID    string
	AncestorOurIDs []string
	UnsubscribeURL string
	ManageURL      string
}

// flatten turns control characters and whitespace runs into single spaces so
// a value can never break a header line.
func flatten(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) { // bidi overrides, zero-width characters
			return -1
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// roleWords are names a member must not present under: a post "from
// Moderator" reads as the list or its organisers speaking.
var roleWords = map[string]bool{
	"owner": true, "owners": true, "moderator": true, "moderators": true, "mod": true, "mods": true,
	"admin": true, "admins": true, "administrator": true, "administrators": true,
	"organiser": true, "organisers": true, "organizer": true, "organizers": true,
	"staff": true, "postmaster": true, "parley": true, "system": true,
}

// lookalikes folds the digits and the few Cyrillic/Greek letters that are
// routinely swapped in to dodge a word match.
var lookalikes = strings.NewReplacer(
	"0", "o", "1", "i", "3", "e", "4", "a", "5", "s", "$", "s", "|", "l",
	"\u0430", "a", "\u0435", "e", "\u043e", "o", "\u0440", "p", "\u0441", "c", "\u0445", "x", "\u0443", "y", "\u0456", "i", "\u0455", "s",
	"\u03bf", "o", "\u03b1", "a", "\u03b5", "e",
)

// ReservedName reports whether a display name is, or contains as a whole
// word, a role such as "Moderator" or "Admin". It folds case, look-alike
// characters and spacing, so "M0derator", "List  ADMIN" and "m o d e r a t o r"
// match while "Modesty" and "Padmini" do not. Best effort: it stops the casual
// impersonation, not a determined one.
func ReservedName(s string) bool {
	s = lookalikes.Replace(strings.ToLower(flatten(s)))
	var letters strings.Builder
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) }) {
		if roleWords[w] {
			return true
		}
		letters.WriteString(w)
	}
	return roleWords[letters.String()]
}

// DisplayLabel is the public name shown for a sender. It never falls back to
// the email address or its local part, and anything that looks like an
// address, or presents as a role, becomes a neutral label.
func DisplayLabel(m Member) string {
	n := flatten(m.DisplayName)
	// Fullwidth and small commercial-at look like "@" to a reader.
	n = strings.NewReplacer("\uff20", "@", "\ufe6b", "@").Replace(n)
	if strings.Contains(n, "@") {
		return neutralLabel
	}
	n = flatten(strings.NewReplacer("<", "", ">", "").Replace(n))
	if n == "" || ReservedName(n) {
		return neutralLabel
	}
	if r := []rune(n); len(r) > 60 {
		n = string(r[:60])
	}
	return n
}

// CleanTag tidies a subject prefix typed by a person. The square brackets are
// added when it is used, so a pair wrapped around the whole thing is dropped.
func CleanTag(s string) string {
	s = flatten(s)
	for strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

func applyTag(subject, tag string) string {
	subject = flatten(subject)
	tag = flatten(tag)
	if tag == "" {
		return subject
	}
	marker := "[" + tag + "]"
	if strings.Contains(strings.ToLower(subject), strings.ToLower(marker)) {
		return subject
	}
	return strings.TrimSpace(marker + " " + subject)
}

// BuildOutbound renders one recipient's copy of an accepted post. Every
// recipient gets the same rendering.
func BuildOutbound(in RewriteInput) OutboundMessage {
	l, msg := in.List, in.Msg
	label := DisplayLabel(in.Sender)

	cids := map[string]bool{}
	for _, a := range msg.Inline {
		if a.ContentID != "" {
			cids[a.ContentID] = true
		}
	}

	var bodyHTML, bodyText string
	if strings.TrimSpace(msg.HTML) != "" {
		bodyHTML = Sanitize(msg.HTML, SanitizeOptions{RemoteImages: l.RemoteImages, InlineCIDs: cids})
	}
	bodyText = msg.Text
	if strings.TrimSpace(bodyText) == "" && bodyHTML != "" {
		bodyText = PlainFromHTML(bodyHTML)
	}

	// Optional live trimming is plain text only: the HTML part would still
	// carry the quotes, so it is dropped when the list asks for trimmed mail.
	if l.QuoteTrimLive {
		bodyText = TrimQuotes(bodyText)
		bodyHTML = ""
	}

	// Footers.
	var tf strings.Builder
	tf.WriteString("\n\n-- \n" + flatten(l.Name) + "\n")
	if in.Sender.ShowAddress {
		tf.WriteString("Posted by " + label + " <" + in.Sender.Email + ">\n")
	}
	tf.WriteString("Manage your subscription: " + in.ManageURL + "\n")
	tf.WriteString("Unsubscribe: " + in.UnsubscribeURL + "\n")
	tf.WriteString("sent with parley: " + ProductURL + "\n")

	var hf strings.Builder
	hf.WriteString("<hr><p>" + html.EscapeString(flatten(l.Name)) + "<br>")
	if in.Sender.ShowAddress {
		hf.WriteString("Posted by " + html.EscapeString(label) + " &lt;" + html.EscapeString(in.Sender.Email) + "&gt;<br>")
	}
	hf.WriteString(`<a href="` + html.EscapeString(in.ManageURL) + `" rel="noopener noreferrer nofollow">Manage your subscription</a> · `)
	hf.WriteString(`<a href="` + html.EscapeString(in.UnsubscribeURL) + `" rel="noopener noreferrer nofollow">Unsubscribe</a> · <a href="` + ProductURL + `" rel="noopener noreferrer nofollow">parley</a></p>`)

	out := OutboundMessage{
		ID:          fmt.Sprintf("%d-%d", msg.ID, in.To.Member.ID),
		To:          mail.Address{Address: in.To.Member.Email},
		From:        mail.Address{Name: label + " via " + flatten(l.Name), Address: l.Address},
		ReplyTo:     mail.Address{Address: l.Address},
		Subject:     applyTag(msg.Subject, l.SubjectTag),
		MessageID:   msg.OurMessageID,
		Text:        strings.TrimRight(bodyText, "\n") + tf.String(),
		Attachments: msg.Attachments,
		Inline:      msg.Inline,
		Headers: []Header{
			{"List-Id", flatten(l.Name) + " <" + ListIDValue(l) + ">"},
			{"List-Post", "<mailto:" + l.Address + ">"},
			// HTTPS only: a mailto: form needs email commands, which do not exist yet,
			// and a dead address is worse than none. RFC 8058 one-click needs only this.
			{"List-Unsubscribe", "<" + in.UnsubscribeURL + ">"},
			{"List-Unsubscribe-Post", "List-Unsubscribe=One-Click"},
			{"Precedence", "list"},
			{"X-Auto-Response-Suppress", "OOF, AutoReply"},
		},
	}
	for _, h := range msg.Headers {
		for _, ok := range HeaderAllowlist {
			if strings.EqualFold(h.Name, ok) {
				out.Headers = append(out.Headers, Header{Name: ok, Value: flatten(h.Value)})
			}
		}
	}
	if bodyHTML != "" {
		out.HTML = bodyHTML + hf.String()
	}
	if in.ParentOurID != "" {
		out.InReplyTo = in.ParentOurID
		out.References = append(append([]string{}, in.AncestorOurIDs...), in.ParentOurID)
	}
	return out
}
