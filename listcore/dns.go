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
// Resend: inbound MX on Amazon SES, SPF include:amazonses.com on the send
// subdomain, DKIM selector "resend".
type DNSExpect struct {
	MXSuffix      string
	SPFInclude    string
	DKIMSelector  string
	SendSubdomain string
}

func (e DNSExpect) withDefaults() DNSExpect {
	if e.MXSuffix == "" {
		e.MXSuffix = "amazonaws.com"
	}
	if e.SPFInclude == "" {
		e.SPFInclude = "amazonses.com"
	}
	if e.DKIMSelector == "" {
		e.DKIMSelector = "resend"
	}
	if e.SendSubdomain == "" {
		e.SendSubdomain = "send"
	}
	return e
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
			host := strings.ToLower(strings.TrimSuffix(m.Host, "."))
			if !strings.HasSuffix(host, exp.MXSuffix) {
				other = append(other, host)
			}
		}
		if len(other) > 0 {
			out = append(out, DNSItem{Name: "MX (incoming mail)", Status: DNSWarn,
				Detail: "this domain also receives mail somewhere else: " + strings.Join(other, ", "),
				Fix:    "If " + domain + " is also your everyday email domain, pointing its MX at the list provider will stop that mail. Use a subdomain such as lists." + domain + " unless you mean to."})
		} else {
			out = append(out, DNSItem{Name: "MX (incoming mail)", Status: DNSOK, Detail: "all MX records point at " + exp.MXSuffix})
		}
	}

	// SPF: on the send subdomain (Resend) or the domain itself.
	spfOK := false
	var spfSeen []string
	var spfErr error
	for _, name := range []string{exp.SendSubdomain + "." + domain, domain} {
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
	case spfOK:
		out = append(out, DNSItem{Name: "SPF (who may send)", Status: DNSOK, Detail: "includes " + exp.SPFInclude})
	case len(spfSeen) > 0:
		out = append(out, DNSItem{Name: "SPF (who may send)", Status: DNSFail, Detail: "found " + strings.Join(spfSeen, " | "),
			Fix: "Add include:" + exp.SPFInclude + " to the SPF record on " + exp.SendSubdomain + "." + domain + " (or the domain itself)."})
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
