// Command send fires one test message through Resend or Mailgun and prints the
// raw API response. Throwaway spike code (M0): stdlib only, no abstractions.
//
// Env: RESEND_API_KEY | MAILGUN_API_KEY + MAILGUN_DOMAIN [+ MAILGUN_BASE]
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strings"
)

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func main() {
	var hdrs multiFlag
	provider := flag.String("provider", "", "resend | mailgun")
	from := flag.String("from", "", `e.g. "Jane via List <list@rs.lists-test.example.org>"`)
	to := flag.String("to", "", "comma-separated recipients")
	subject := flag.String("subject", "parley spike", "subject")
	body := flag.String("body", "spike test body", "plain-text body")
	flag.Var(&hdrs, "h", `extra header "Name: value" (repeatable), e.g. -h "Reply-To: list@x" -h "List-Id: <l.x>"`)
	flag.Parse()

	if *provider == "" || *from == "" || *to == "" {
		flag.Usage()
		os.Exit(2)
	}
	recips := strings.Split(*to, ",")
	extra := map[string]string{}
	for _, h := range hdrs {
		k, v, ok := strings.Cut(h, ":")
		if !ok {
			fatal("bad -h %q", h)
		}
		extra[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}

	var req *http.Request
	var err error
	switch *provider {
	case "resend":
		req, err = resendReq(*from, recips, *subject, *body, extra)
	case "mailgun":
		req, err = mailgunReq(*from, recips, *subject, *body, extra)
	default:
		fatal("unknown provider %q", *provider)
	}
	if err != nil {
		fatal("%v", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fatal("%v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	fmt.Printf("%s\n%s\n", resp.Status, b)
}

func resendReq(from string, to []string, subject, body string, extra map[string]string) (*http.Request, error) {
	key := mustEnv("RESEND_API_KEY")
	payload := map[string]any{"from": from, "to": to, "subject": subject, "text": body}
	if len(extra) > 0 {
		payload["headers"] = extra // Resend takes custom headers as a map
	}
	j, _ := json.Marshal(payload)
	r, err := http.NewRequest("POST", "https://api.resend.com/emails", bytes.NewReader(j))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("Content-Type", "application/json")
	return r, nil
}

func mailgunReq(from string, to []string, subject, body string, extra map[string]string) (*http.Request, error) {
	key, domain := mustEnv("MAILGUN_API_KEY"), mustEnv("MAILGUN_DOMAIN")
	base := os.Getenv("MAILGUN_BASE")
	if base == "" {
		base = "https://api.mailgun.net" // EU: https://api.eu.mailgun.net
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("from", from)
	for _, t := range to {
		mw.WriteField("to", t)
	}
	mw.WriteField("subject", subject)
	mw.WriteField("text", body)
	for k, v := range extra {
		mw.WriteField("h:"+k, v) // Mailgun custom headers use the h: prefix
	}
	mw.Close()
	r, err := http.NewRequest("POST", base+"/v3/"+url.PathEscape(domain)+"/messages", &buf)
	if err != nil {
		return nil, err
	}
	r.SetBasicAuth("api", key)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	return r, nil
}

func mustEnv(k string) string {
	v := os.Getenv(k)
	if v == "" {
		fatal("%s not set", k)
	}
	return v
}

func fatal(f string, a ...any) {
	fmt.Fprintf(os.Stderr, f+"\n", a...)
	os.Exit(1)
}
