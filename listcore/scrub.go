package listcore

import (
	"regexp"
	"strings"
)

// A signed link in a mail body is a bearer token: whoever can read it can use
// it. Every post carries its recipient's own manage and unsubscribe links in
// the footer, and mail clients quote that footer when the recipient replies,
// which would hand the link to the whole list and to the archive. Posts are
// therefore scrubbed of Parley links when they arrive and again whenever they
// are shown or re-sent (so messages stored before this existed are covered).
var signedLinkRe = regexp.MustCompile(`https?://[^\s"'<>]*/(?:u|m|c|r|a|signin)/eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`)

// LinkRemoved stands in for a removed link.
const LinkRemoved = "[link removed]"

// ScrubLinks replaces every Parley signed link in s with LinkRemoved.
func ScrubLinks(s string) string {
	if !strings.Contains(s, "/eyJ") {
		return s
	}
	return signedLinkRe.ReplaceAllString(s, LinkRemoved)
}

// MaskEmail shortens an address for pages whose only credential is a link
// ("j***@e***.org"), so a link that leaked does not also give away the address.
func MaskEmail(email string) string {
	at := strings.LastIndex(email, "@")
	if at < 1 {
		return "***"
	}
	local, domain := email[:at], email[at+1:]
	first := func(s string) string {
		for _, r := range s {
			return string(r)
		}
		return ""
	}
	tld := ""
	if dot := strings.LastIndex(domain, "."); dot > 0 {
		tld, domain = domain[dot:], domain[:dot]
	}
	return first(local) + "***@" + first(domain) + "***" + tld
}
