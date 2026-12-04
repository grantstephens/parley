package listcore

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
)

// SetupInfo is what the Email setup page may say about this deployment's
// configuration. It never carries a secret's value, only whether one is set.
type SetupInfo struct {
	BaseURL     string
	TrustHeader string

	APIKeySet, WebhookSecretSet, LinkKeySet, LinkKeyPreviousSet bool
}

// DomainInfo is one sending domain as the provider reports it. Sending and
// Receiving are "enabled", "disabled" or "" when the provider did not say.
type DomainInfo struct {
	Name, Status       string
	Sending, Receiving string
	// OpenTracking and ClickTracking are nil when the provider did not say.
	OpenTracking, ClickTracking *bool
}

// AccountStatus is what the provider says about the account behind the API
// key, from one live call.
type AccountStatus struct {
	// Err means the provider could not be asked or gave an unexpected answer.
	Err string
	// KeyRefused means the provider rejected the key itself; Refusal is why.
	KeyRefused bool
	Refusal    string
	// KeyRestricted means the key works for sending only, so the account (its
	// domains) cannot be inspected with it.
	KeyRestricted bool
	Domains       []DomainInfo
}

// AccountChecker asks the mail provider about the account behind the API key.
type AccountChecker interface {
	CheckAccount(ctx context.Context) AccountStatus
}

// WebhookEvents are the events the Resend webhook must be subscribed to.
const WebhookEvents = "email.received, email.sent, email.delivered, email.bounced and email.complained"

// CheckSetup turns the deployment's configuration, a live look at the provider
// account (acct is nil when none was made), and the last time the provider
// called the webhook into checklist lines. Secrets are never shown.
func CheckSetup(info SetupInfo, domain string, acct *AccountStatus, lastWebhook, now time.Time) []DNSItem {
	var out []DNSItem
	domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))

	// Public address: every emailed link is built from it.
	switch u, err := url.Parse(info.BaseURL); {
	case info.BaseURL == "" || err != nil || u.Host == "":
		out = append(out, DNSItem{Name: "Public address", Status: DNSFail, Detail: "PARLEY_BASE_URL is not a web address",
			Fix: "Set PARLEY_BASE_URL to the public https address people use, such as https://lists.example.org, and restart."})
	case u.Scheme == "https":
		out = append(out, DNSItem{Name: "Public address", Status: DNSOK, Detail: info.BaseURL})
	case isLoopback(u.Hostname()):
		out = append(out, DNSItem{Name: "Public address", Status: DNSOK, Detail: info.BaseURL + " (local testing)"})
	default:
		out = append(out, DNSItem{Name: "Public address", Status: DNSWarn, Detail: info.BaseURL + " is not https",
			Fix: "Serve Parley over HTTPS and set PARLEY_BASE_URL to that address, so the links in your emails are secure."})
	}

	// API key, then what the provider says about it.
	key := DNSItem{Name: "Resend API key"}
	switch {
	case !info.APIKeySet:
		key.Status, key.Detail = DNSFail, "not set"
		key.Fix = "Create an API key in Resend and set RESEND_API_KEY (or RESEND_API_KEY_FILE), then restart."
	case acct == nil:
		key.Status, key.Detail = DNSOK, "set (not checked with Resend)"
	case acct.KeyRefused:
		key.Status, key.Detail = DNSFail, "Resend refused the key: "+acct.Refusal
		key.Fix = "Create a new API key in Resend, set RESEND_API_KEY and restart."
	case acct.Err != "":
		key.Status, key.Detail = DNSWarn, "set, but Resend could not be asked: "+acct.Err
		key.Fix = "Check again in a minute. If it keeps failing, check this server can reach api.resend.com."
	case acct.KeyRestricted:
		key.Status, key.Detail = DNSWarn, "set and accepted, but it only has Sending access, so your domain could not be checked here"
		key.Fix = "Parley also reads the mail Resend receives, which a sending-only key is not allowed to do. In Resend, open API Keys, create a key with Full access, set RESEND_API_KEY and restart."
	default:
		key.Status, key.Detail = DNSOK, "set, and Resend accepted it"
	}
	out = append(out, key)

	if acct != nil && info.APIKeySet && !acct.KeyRefused && !acct.KeyRestricted && acct.Err == "" {
		out = append(out, domainItems(domain, acct.Domains)...)
	}

	// Webhook: the secret is only proven right by a call that verified.
	hook := DNSItem{Name: "Resend webhook"}
	switch {
	case !info.WebhookSecretSet:
		hook.Status, hook.Detail = DNSFail, "signing secret not set"
		hook.Fix = "Create a webhook in Resend and set RESEND_WEBHOOK_SECRET (or RESEND_WEBHOOK_SECRET_FILE) to its whsec_ secret, then restart."
	case lastWebhook.IsZero():
		hook.Status, hook.Detail = DNSWarn, "secret set, but Resend has not called the webhook yet"
		hook.Fix = "In Resend, create a webhook pointing at " + strings.TrimRight(info.BaseURL, "/") + "/webhooks/resend with the events " + WebhookEvents + ", and make sure its secret matches. Then send a test email to your list address."
	default:
		hook.Status, hook.Detail = DNSOK, "secret set, and Resend last called it "+ago(now.Sub(lastWebhook))+" with a valid signature"
	}
	out = append(out, hook)

	// Link signing key.
	link := DNSItem{Name: "Link signing key"}
	switch {
	case !info.LinkKeySet:
		link.Status, link.Detail = DNSFail, "not set"
		link.Fix = "Generate one with openssl rand -base64 32, set PARLEY_LINK_KEY and restart. Keep it: changing it breaks links already in inboxes."
	case info.LinkKeyPreviousSet:
		link.Status, link.Detail = DNSOK, "set; a previous key is also accepted (a rotation is in progress)"
	default:
		link.Status, link.Detail = DNSOK, "set"
	}
	out = append(out, link)

	// Visitor address header, so rate limits are per visitor.
	hdr := DNSItem{Name: "Visitor address header"}
	u, _ := url.Parse(info.BaseURL)
	switch {
	case info.TrustHeader != "":
		hdr.Status, hdr.Detail = DNSOK, "reading each visitor's address from "+info.TrustHeader
	case u != nil && isLoopback(u.Hostname()):
		hdr.Status, hdr.Detail = DNSOK, "not set (not needed for local testing)"
	default:
		hdr.Status, hdr.Detail = DNSWarn, "PARLEY_TRUST_PROXY_HEADER is not set"
		hdr.Fix = "Behind a proxy every visitor looks like the proxy, so the hourly limits on sign-in and sign-up become one limit for everyone. Set it to the header your proxy sets, such as X-Forwarded-For (Caddy) or CF-Connecting-IP (Cloudflare)."
	}
	out = append(out, hdr)
	return out
}

// domainItems checks the list's domain against the provider's account.
func domainItems(domain string, domains []DomainInfo) []DNSItem {
	var found *DomainInfo
	var parent string
	for i, d := range domains {
		name := strings.ToLower(d.Name)
		switch {
		case name == domain:
			found = &domains[i]
		case strings.HasSuffix(domain, "."+name) && len(name) > len(parent):
			parent = name
		}
	}
	if found == nil {
		it := DNSItem{Name: "Domain in Resend", Status: DNSFail, Detail: "Resend has no domain named " + domain,
			Fix: "Add " + domain + " under Domains in Resend and publish the DNS records it shows."}
		if parent != "" {
			it.Detail += " (it does have " + parent + ")"
		}
		return []DNSItem{it}
	}
	send := DNSItem{Name: "Sending domain", Detail: domain + ": " + found.Status}
	switch {
	case found.Status == "verified" && found.Sending != "disabled":
		send.Status = DNSOK
	case found.Status == "failed" || found.Status == "temporary_failure":
		send.Status = DNSFail
		send.Fix = "Resend could not verify the DNS records. Check them against what Resend shows for " + domain + "."
	default:
		send.Status = DNSWarn
		send.Fix = "Publish the DNS records Resend shows for " + domain + ", then wait for it to verify."
	}
	recv := DNSItem{Name: "Receiving mail"}
	switch found.Receiving {
	case "enabled":
		recv.Status, recv.Detail = DNSOK, "Resend receives mail for "+domain
	case "disabled":
		recv.Status, recv.Detail = DNSFail, "receiving is off for "+domain
		recv.Fix = "Turn on receiving for the domain in Resend and add the MX records it gives you, or members' posts will never arrive."
	default:
		recv.Status, recv.Detail = DNSWarn, "Resend did not say whether receiving is on"
		recv.Fix = "Check in Resend that receiving is turned on for " + domain + "."
	}
	items := []DNSItem{send, recv}
	if found.OpenTracking != nil || found.ClickTracking != nil {
		open, click := found.OpenTracking != nil && *found.OpenTracking, found.ClickTracking != nil && *found.ClickTracking
		tr := DNSItem{Name: "Open and click tracking"}
		switch {
		case open && click:
			tr.Status, tr.Detail = DNSWarn, "both are on for "+domain
		case open:
			tr.Status, tr.Detail = DNSWarn, "open tracking is on for "+domain
		case click:
			tr.Status, tr.Detail = DNSWarn, "click tracking is on for "+domain
		default:
			tr.Status, tr.Detail = DNSOK, "off for "+domain
		}
		if tr.Status == DNSWarn {
			tr.Fix = "Parley's email is HTML, so Resend would add a tracking pixel and rewrite links, telling Resend and anyone reading its reports when members open mail. Turn open and click tracking off for " + domain + " in its Resend settings."
		}
		items = append(items, tr)
	}
	return items
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func ago(d time.Duration) string {
	switch {
	case d < 90*time.Second:
		return "a moment ago"
	case d < 90*time.Minute:
		return fmt.Sprintf("%d minutes ago", int(d.Round(time.Minute)/time.Minute))
	case d < 36*time.Hour:
		return fmt.Sprintf("%d hours ago", int(d.Round(time.Hour)/time.Hour))
	default:
		return fmt.Sprintf("%d days ago", int(d.Round(24*time.Hour)/(24*time.Hour)))
	}
}
