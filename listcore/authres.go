package listcore

import (
	"strings"

	"golang.org/x/net/publicsuffix"
)

type DKIMResult struct{ Result, Domain string }

// SPFResult.Identity is "mailfrom" or "helo".
type SPFResult struct{ Result, Domain, Identity string }

type AuthResults struct {
	Server string
	DKIM   []DKIMResult
	SPF    []SPFResult
}

// Verdict.Via is "dkim", "spf" or empty.
type Verdict struct {
	Aligned bool
	Via     string
	Reason  string
}

// splitClauses walks the value once, tracking quoted strings and comment
// nesting. It splits on ';' only at depth 0 outside quotes, and replaces each
// comment with a single space. Quotes are kept in the output.
func splitClauses(s string) []string {
	var clauses []string
	var cur strings.Builder
	depth := 0
	inQuote := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case depth > 0:
			switch c {
			case '\\':
				i++
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					cur.WriteByte(' ')
				}
			}
		case inQuote:
			cur.WriteByte(c)
			if c == '\\' && i+1 < len(s) {
				i++
				cur.WriteByte(s[i])
			} else if c == '"' {
				inQuote = false
			}
		case c == '"':
			inQuote = true
			cur.WriteByte(c)
		case c == '(':
			depth = 1
		case c == ';':
			clauses = append(clauses, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(c)
		}
	}
	clauses = append(clauses, cur.String())
	return clauses
}

// fields splits on whitespace outside quotes and unquotes values.
func fields(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inQuote:
			if c == '\\' && i+1 < len(s) {
				i++
				cur.WriteByte(s[i])
			} else if c == '"' {
				inQuote = false
			} else {
				cur.WriteByte(c)
			}
		case c == '"':
			inQuote = true
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			flush()
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return out
}

func domainOf(v string) string {
	if i := strings.LastIndexByte(v, '@'); i >= 0 {
		v = v[i+1:]
	}
	return strings.ToLower(strings.TrimSpace(v))
}

// ParseAuthResults parses an RFC 8601 Authentication-Results value. dmarc=
// and arc= are deliberately ignored.
func ParseAuthResults(value string) AuthResults {
	var ar AuthResults
	clauses := splitClauses(value)
	if len(clauses) == 0 {
		return ar
	}
	if f := fields(clauses[0]); len(f) > 0 {
		ar.Server = strings.ToLower(f[0])
	}
	for _, c := range clauses[1:] {
		f := fields(c)
		if len(f) == 0 {
			continue
		}
		method, result, ok := strings.Cut(f[0], "=")
		if !ok {
			continue
		}
		method, result = strings.ToLower(method), strings.ToLower(result)
		props := map[string]string{}
		for _, p := range f[1:] {
			k, v, ok := strings.Cut(p, "=")
			if !ok {
				continue
			}
			props[strings.ToLower(k)] = v
		}
		switch method {
		case "dkim":
			ar.DKIM = append(ar.DKIM, DKIMResult{Result: result, Domain: domainOf(props["header.d"])})
		case "spf":
			if v, ok := props["smtp.mailfrom"]; ok {
				ar.SPF = append(ar.SPF, SPFResult{Result: result, Domain: domainOf(v), Identity: "mailfrom"})
			} else if v, ok := props["smtp.helo"]; ok {
				ar.SPF = append(ar.SPF, SPFResult{Result: result, Domain: domainOf(v), Identity: "helo"})
			}
		}
	}
	return ar
}

// SelectTrustedAuthResults returns the topmost Authentication-Results value,
// but only if its server name is trusted and no other such header claims a
// trusted name. Otherwise "".
func SelectTrustedAuthResults(h []Header, trustedServers []string) string {
	trusted := func(v string) bool {
		server := strings.ToLower(ParseAuthResults(v).Server)
		for _, t := range trustedServers {
			if server == strings.ToLower(t) {
				return true
			}
		}
		return false
	}
	var values []string
	for _, hd := range h {
		if strings.EqualFold(hd.Name, "Authentication-Results") {
			values = append(values, hd.Value)
		}
	}
	if len(values) == 0 || !trusted(values[0]) {
		return ""
	}
	for _, v := range values[1:] {
		if trusted(v) {
			return ""
		}
	}
	return values[0]
}

func orgDomain(d string) string {
	d = strings.ToLower(strings.TrimSpace(d))
	if o, err := publicsuffix.EffectiveTLDPlusOne(d); err == nil {
		return o
	}
	return d
}

// EvaluateAlignment computes relaxed alignment of a passing DKIM signature or
// SPF mailfrom result with the From domain.
func EvaluateAlignment(ar AuthResults, fromDomain string) Verdict {
	if ar.Server == "" && len(ar.DKIM) == 0 && len(ar.SPF) == 0 {
		return Verdict{Reason: "no_auth_results"}
	}
	from := orgDomain(fromDomain)
	if from == "" {
		return Verdict{Reason: "no_from_domain"}
	}
	for _, d := range ar.DKIM {
		if d.Result == "pass" && d.Domain != "" && orgDomain(d.Domain) == from {
			return Verdict{Aligned: true, Via: "dkim"}
		}
	}
	for _, s := range ar.SPF {
		if s.Result == "pass" && s.Identity == "mailfrom" && s.Domain != "" && orgDomain(s.Domain) == from {
			return Verdict{Aligned: true, Via: "spf"}
		}
	}
	return Verdict{Reason: "unaligned"}
}
