// Command smtp is a THROWAWAY raw-SMTP sender for M1b experiments: it delivers
// straight to an MX with full control of headers (forged Authentication-Results,
// long References chains, big attachments). stdlib only.
package main

import (
	"crypto/rand"
	"encoding/base64"
	"flag"
	"fmt"
	"log"
	"net/smtp"
	"os"
	"strings"
	"time"
)

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func main() {
	var hdrs multi
	mx := flag.String("mx", "mxa.eu.mailgun.org:25", "MX host:port")
	from := flag.String("from", "", "envelope + From address")
	to := flag.String("to", "", "recipient")
	subj := flag.String("subject", "parley smtp spike", "subject")
	body := flag.String("body", "smtp spike body", "text body")
	attachMB := flag.Int("attach-mb", 0, "attach N MB of random data")
	flag.Var(&hdrs, "h", `extra header "Name: value" (repeatable)`)
	flag.Parse()
	if *from == "" || *to == "" {
		flag.Usage()
		os.Exit(2)
	}
	b := "=_parley_" + fmt.Sprint(time.Now().UnixNano())
	var sb strings.Builder
	h := func(k, v string) { fmt.Fprintf(&sb, "%s: %s\r\n", k, v) }
	h("From", *from)
	h("To", *to)
	h("Subject", *subj)
	h("Date", time.Now().Format(time.RFC1123Z))
	h("Message-ID", fmt.Sprintf("<smtp-spike-%d@spike.invalid>", time.Now().UnixNano()))
	for _, x := range hdrs {
		sb.WriteString(x + "\r\n")
	}
	h("MIME-Version", "1.0")
	h("Content-Type", `multipart/mixed; boundary="`+b+`"`)
	sb.WriteString("\r\n--" + b + "\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + *body + "\r\n")
	if *attachMB > 0 {
		buf := make([]byte, *attachMB<<20)
		rand.Read(buf)
		enc := base64.StdEncoding.EncodeToString(buf)
		sb.WriteString("--" + b + "\r\nContent-Type: application/octet-stream\r\nContent-Disposition: attachment; filename=\"blob.bin\"\r\nContent-Transfer-Encoding: base64\r\n\r\n")
		for i := 0; i < len(enc); i += 76 {
			e := min(i+76, len(enc))
			sb.WriteString(enc[i:e] + "\r\n")
		}
	}
	sb.WriteString("--" + b + "--\r\n")
	if err := smtp.SendMail(*mx, nil, *from, []string{*to}, []byte(sb.String())); err != nil {
		log.Fatal(err)
	}
	fmt.Println("accepted by", *mx)
}
