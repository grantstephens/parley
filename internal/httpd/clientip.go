package httpd

import (
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

// clientIP is the address used for per-visitor rate limits. It is the socket's
// peer unless trustHeader names a header set by the one proxy the operator
// trusts (CF-Connecting-IP behind Cloudflare, for example). That is only safe
// when the container is reachable through the proxy alone. For a header that
// can carry a chain (X-Forwarded-For) the last entry is the one our proxy
// appended. A value that is not an IP address is ignored.
func clientIP(r *http.Request, trustHeader string) string {
	remote := r.RemoteAddr
	if h, _, err := net.SplitHostPort(remote); err == nil {
		remote = h
	}
	if trustHeader == "" {
		return remote
	}
	vals := r.Header.Values(trustHeader)
	if len(vals) == 0 {
		return remote
	}
	parts := strings.Split(strings.Join(vals, ","), ",")
	last := strings.TrimSpace(parts[len(parts)-1])
	if a, err := netip.ParseAddr(last); err == nil {
		return a.String()
	}
	return remote
}

// originOf names the site a form was posted from: the Origin header, else the
// origin of the Referer. Anything that is not an http(s) origin is dropped.
func originOf(r *http.Request) string {
	for _, v := range []string{r.Header.Get("Origin"), r.Header.Get("Referer")} {
		if v == "" || v == "null" {
			continue
		}
		u, err := url.Parse(v)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			continue
		}
		return u.Scheme + "://" + u.Host
	}
	return ""
}
