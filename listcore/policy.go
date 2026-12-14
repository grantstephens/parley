package listcore

import (
	"path"
	"strings"
)

type Decision struct {
	Disposition Disposition
	Reason      string
}

// ListIDValue is the bare List-Id identifier for a list: the list address with
// "@" replaced by ".", e.g. council.lists.example.org.
func ListIDValue(l List) string {
	return strings.ToLower(strings.ReplaceAll(l.Address, "@", "."))
}

func headerValues(h []Header, name string) []string {
	var out []string
	for _, x := range h {
		if strings.EqualFold(x.Name, name) {
			out = append(out, x.Value)
		}
	}
	return out
}

// IsLoop reports mail that must be dropped silently: auto-replies, bounces,
// bulk mail and the list's own output.
func IsLoop(l List, in InboundMessage) bool {
	for _, v := range headerValues(in.Headers, "Auto-Submitted") {
		if !strings.EqualFold(strings.TrimSpace(stripComments(v)), "no") {
			return true
		}
	}
	if len(headerValues(in.Headers, "X-Autoreply")) > 0 || len(headerValues(in.Headers, "X-Autorespond")) > 0 {
		return true
	}
	for _, v := range headerValues(in.Headers, "Precedence") {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "bulk", "junk", "list", "auto_reply":
			return true
		}
	}
	env := strings.Trim(strings.TrimSpace(in.EnvelopeFrom), "<>")
	if env == "" {
		return true
	}
	local, _, _ := strings.Cut(env, "@")
	switch strings.ToLower(local) {
	case "mailer-daemon", "postmaster":
		return true
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(in.ContentType)), "multipart/report") {
		return true
	}
	if strings.EqualFold(in.From.Address, l.Address) {
		return true
	}
	id := ListIDValue(l)
	for _, v := range headerValues(in.Headers, "List-Id") {
		v = strings.TrimSpace(v)
		if i := strings.LastIndexByte(v, '<'); i >= 0 {
			v = strings.TrimSuffix(v[i+1:], ">")
		}
		if strings.EqualFold(strings.TrimSpace(v), id) {
			return true
		}
	}
	return false
}

// automaticSubjects are how responders that send no automation header still
// announce themselves, in their usual wording (English only: Outlook localises
// its own). A subject is matched at the start, so a person's "Re: Out of office
// rota" is not caught.
var automaticSubjects = []string{
	"automatic reply:", "automatic response:", "auto reply:", "auto-reply:", "autoreply:", "auto response:",
	"out of office:", "out of office autoreply", "out-of-office:", "out of the office:",
	"undeliverable:", "undelivered mail returned to sender", "delivery status notification",
	"mail delivery failed", "mail delivery system", "returned mail:",
}

// LooksAutomatic reports a message whose subject reads like an automatic reply
// or a delivery failure. It is only a guess from wording, so a post it matches
// is held for a moderator and not dropped.
func LooksAutomatic(in InboundMessage) bool {
	subj := strings.ToLower(strings.TrimSpace(in.Subject))
	for _, p := range automaticSubjects {
		if strings.HasPrefix(subj, p) {
			return true
		}
	}
	return false
}

// stripComments removes RFC 5322 parenthesised comments (nesting allowed).
func stripComments(s string) string {
	var b strings.Builder
	depth := 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\' && depth > 0:
			i++
		case c == '(':
			depth++
		case c == ')' && depth > 0:
			depth--
		case depth == 0:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func isStaff(r Role) bool { return r == RoleOwner || r == RoleModerator }

// Authorise decides what happens to a post. sub is nil for a non-member.
func Authorise(l List, sub *Subscriber, ambiguousFrom bool, v Verdict) Decision {
	member := sub != nil && sub.Sub.Active
	if !member && l.NonMemberPolicy == NonMemberReject {
		return Decision{Disposition: Rejected}
	}
	if ambiguousFrom {
		return Decision{Held, "ambiguous_from"}
	}
	if !member {
		if l.NonMemberPolicy == NonMemberHold {
			return Decision{Held, "non_member"}
		}
		if !v.Aligned {
			return Decision{Held, "auth_failed"}
		}
		return Decision{Disposition: Accepted}
	}
	if !v.Aligned {
		return Decision{Held, "auth_failed"}
	}
	switch l.PostPolicy {
	case PostApprovedPosters:
		if !isStaff(sub.Sub.Role) && (sub.Sub.CanPost == nil || !*sub.Sub.CanPost) {
			return Decision{Held, "not_permitted"}
		}
	case PostModeratorsOnly:
		if !isStaff(sub.Sub.Role) {
			return Decision{Held, "not_permitted"}
		}
	}
	return Decision{Disposition: Accepted}
}

var blockedExt = map[string]bool{}

// blockedTypes are declared content types that carry script or can render as
// a page on the archive's origin. The declared type is attacker-controlled, so
// this is in addition to the extension check, not instead of it.
var blockedTypes = map[string]bool{
	"image/svg+xml": true, "text/html": true, "application/xhtml+xml": true, "message/rfc822": true,
}

func init() {
	for _, e := range strings.Fields("exe scr bat cmd com js jse vbs vbe wsf hta lnk msi jar ps1 iso img html htm docm xlsm pptm svg svgz xhtml xht mht mhtml shtml chm cpl pif reg sh one url xll xlam dotm") {
		blockedExt["."+e] = true
	}
}

func sum(as []Attachment) (n int64) {
	for _, a := range as {
		n += int64(len(a.Data))
	}
	return n
}

// CheckAttachments applies the list's size caps and the blocked-type list.
// Accepted means fine; otherwise the post is held.
func CheckAttachments(l List, in InboundMessage) Decision {
	for _, a := range in.Attachments {
		if IsBlockedAttachment(a) {
			return Decision{Held, "blocked_attachment_type"}
		}
	}
	if sum(in.Attachments) > l.MaxAttachmentBytes {
		return Decision{Held, "attachment_too_large"}
	}
	if sum(in.Inline) > l.MaxInlineBytes {
		return Decision{Held, "inline_too_large"}
	}
	return Decision{Disposition: Accepted}
}

// IsBlockedAttachment reports an executable, script-bearing or page-like type
// by extension or declared content type.
func IsBlockedAttachment(a Attachment) bool {
	ct, _, _ := strings.Cut(a.ContentType, ";")
	return blockedExt[strings.ToLower(path.Ext(SafeFilename(a.Filename)))] || blockedTypes[strings.ToLower(strings.TrimSpace(ct))]
}
