package listcore

import (
	"context"
	"errors"
	"net"
	"strings"
)

// Resolver is the part of net.Resolver the DNS checklist uses.
type Resolver interface {
	LookupMX(ctx context.Context, name string) ([]*net.MX, error)
	LookupCNAME(ctx context.Context, name string) (string, error)
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

type DNSStatus string

const (
	DNSOK   DNSStatus = "ok"
	DNSWarn DNSStatus = "warn"
	DNSFail DNSStatus = "fail"
)

// DNSItem is one line of the checklist. Detail says what was found; Fix says
// what to do, and is empty when the item is fine.
type DNSItem struct {
	Name, Detail, Fix string
	Status            DNSStatus
}

// DNSExpect says what the mail provider's records look like. Defaults suit
// Resend, which has two generations of domain. Older ones run on Amazon SES:
// inbound MX at amazonaws.com and SPF include:amazonses.com on the send
// subdomain. Newer ones run on Resend's own mail servers: inbound MX at
// forge.rmta.net, and the send subdomain is a CNAME to forge.rmta.net, so its
// SPF is whatever Resend publishes there (a list of addresses, not an include).
// Either is right. The DKIM selector is "resend" in both.
type DNSExpect struct {
	MXSuffixes     []string
	SPFInclude     string
	SPFCNAMESuffix string
	DKIMSelector   string
	SendSubdomain  string
}

func (e DNSExpect) withDefaults() DNSExpect {
	if len(e.MXSuffixes) == 0 {
		e.MXSuffixes = []string{"amazonaws.com", "forge.rmta.net"}
	}
	if e.SPFInclude == "" {
		e.SPFInclude = "amazonses.com"
	}
	if e.SPFCNAMESuffix == "" {
		e.SPFCNAMESuffix = "forge.rmta.net"
	}
	if e.DKIMSelector == "" {
		e.DKIMSelector = "resend"
	}
	if e.SendSubdomain == "" {
		e.SendSubdomain = "send"
	}
	return e
}

// hostIn reports whether host is one of the domains or a name under one.
func hostIn(host string, domains []string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, d := range domains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

func txt(ctx context.Context, r Resolver, name string) ([]string, error) {
	rec, err := r.LookupTXT(ctx, name)
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
		return nil, nil
	}
	return rec, err
}

// CheckDNS looks up the records a list domain needs. It cannot see what the
// provider will accept, only what is published, and says so when it is unsure.
func CheckDNS(ctx context.Context, r Resolver, domain string, exp DNSExpect) []DNSItem {
	exp = exp.withDefaults()
	domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	var out []DNSItem

	// MX: who receives mail for the list's own domain.
	mx, err := r.LookupMX(ctx, domain)
	var dnsErr *net.DNSError
	notFound := errors.As(err, &dnsErr) && dnsErr.IsNotFound
	switch {
	case err != nil && !notFound:
		out = append(out, DNSItem{Name: "MX (incoming mail)", Status: DNSWarn, Detail: "lookup failed: " + err.Error(), Fix: "Check again in a minute."})
	case len(mx) == 0:
		out = append(out, DNSItem{Name: "MX (incoming mail)", Status: DNSFail, Detail: "no MX records",
			Fix: "Add the MX record your mail provider shows for receiving on " + domain + "."})
	default:
		var other []string
		for _, m := range mx {
			if !hostIn(m.Host, exp.MXSuffixes) {
				other = append(other, strings.ToLower(strings.TrimSuffix(m.Host, ".")))
			}
		}
		if len(other) > 0 {
			out = append(out, DNSItem{Name: "MX (incoming mail)", Status: DNSWarn,
				Detail: "this domain also receives mail somewhere else: " + strings.Join(other, ", "),
				Fix:    "If " + domain + " is also your everyday email domain, pointing its MX at the list provider will stop that mail. Use a subdomain such as lists." + domain + " unless you mean to."})
		} else {
			out = append(out, DNSItem{Name: "MX (incoming mail)", Status: DNSOK, Detail: "all MX records point at the mail provider"})
		}
	}

	// SPF: on the send subdomain (Resend) or the domain itself.
	spfOK, spfVia := false, ""
	var spfSeen []string
	var spfErr error
	for _, name := range []string{exp.SendSubdomain + "." + domain, domain} {
		// On a newer Resend domain this name is a CNAME to Resend's own
		// servers, which publish the SPF record there.
		if target, err := r.LookupCNAME(ctx, name); err == nil && hostIn(target, []string{exp.SPFCNAMESuffix}) {
			spfOK, spfVia = true, strings.ToLower(strings.TrimSuffix(target, "."))
		}
		recs, err := txt(ctx, r, name)
		if err != nil {
			spfErr = err
			continue
		}
		for _, t := range recs {
			if strings.HasPrefix(strings.ToLower(t), "v=spf1") {
				spfSeen = append(spfSeen, t)
				if strings.Contains(strings.ToLower(t), "include:"+exp.SPFInclude) {
					spfOK = true
				}
			}
		}
	}
	switch {
	case spfOK && spfVia != "":
		out = append(out, DNSItem{Name: "SPF (who may send)", Status: DNSOK, Detail: "published by Resend through " + spfVia})
	case spfOK:
		out = append(out, DNSItem{Name: "SPF (who may send)", Status: DNSOK, Detail: "includes " + exp.SPFInclude})
	case len(spfSeen) > 0:
		out = append(out, DNSItem{Name: "SPF (who may send)", Status: DNSFail, Detail: "found " + strings.Join(spfSeen, " | "),
			Fix: "Publish the SPF record Resend shows for " + domain + " on " + exp.SendSubdomain + "." + domain + ". On an older domain that is include:" + exp.SPFInclude + "; on a newer one it is a CNAME to " + exp.SPFCNAMESuffix + "."})
	case spfErr != nil:
		out = append(out, DNSItem{Name: "SPF (who may send)", Status: DNSWarn, Detail: "lookup failed: " + spfErr.Error(), Fix: "Check again in a minute."})
	default:
		out = append(out, DNSItem{Name: "SPF (who may send)", Status: DNSFail, Detail: "no SPF record",
			Fix: "Publish the SPF record your mail provider shows for " + domain + "."})
	}

	// DKIM.
	dkim := exp.DKIMSelector + "._domainkey." + domain
	recs, err := txt(ctx, r, dkim)
	dkimOK := false
	for _, t := range recs {
		if strings.Contains(t, "p=") {
			dkimOK = true
		}
	}
	switch {
	case dkimOK:
		out = append(out, DNSItem{Name: "DKIM (signature)", Status: DNSOK, Detail: dkim + " is published"})
	case err != nil:
		out = append(out, DNSItem{Name: "DKIM (signature)", Status: DNSWarn, Detail: "lookup failed: " + err.Error(), Fix: "Check again in a minute."})
	default:
		out = append(out, DNSItem{Name: "DKIM (signature)", Status: DNSFail, Detail: "nothing at " + dkim,
			Fix: "Publish the DKIM record your mail provider shows, at " + dkim + "."})
	}

	// DMARC.
	dm := "_dmarc." + domain
	recs, err = txt(ctx, r, dm)
	var dmarc string
	for _, t := range recs {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(t)), "v=dmarc1") {
			dmarc = t
		}
	}
	switch {
	case dmarc == "" && err != nil:
		out = append(out, DNSItem{Name: "DMARC (policy)", Status: DNSWarn, Detail: "lookup failed: " + err.Error(), Fix: "Check again in a minute."})
	case dmarc == "":
		out = append(out, DNSItem{Name: "DMARC (policy)", Status: DNSWarn, Detail: "no DMARC record",
			Fix: "Publish at " + dm + ": v=DMARC1; p=none; rua=mailto:you@yourdomain. Receivers like Gmail trust list mail more with one."})
	case strings.Contains(strings.ReplaceAll(strings.ToLower(dmarc), " ", ""), "p=none"):
		out = append(out, DNSItem{Name: "DMARC (policy)", Status: DNSOK, Detail: dmarc + " (monitoring only; tighten once reports look clean)"})
	default:
		out = append(out, DNSItem{Name: "DMARC (policy)", Status: DNSOK, Detail: dmarc})
	}
	return out
}
