// Command recv is a THROWAWAY capture-only webhook receiver for the M1b
// experiments. It dumps every request to disk, runs the real Mailgun decoder
// over it and logs the verdict, and answers per a control file so retry
// behaviour can be provoked. It never acts on a message.
//
// Captures go OUTSIDE the Syncthing tree (default ~/parley-captures).
// Control: write "200", "500" or "delay:30s" into <capdir>/mode.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/grantstephens/parley/provider/mailgun"
)

func loadEnv(path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if k, v, ok := strings.Cut(l, "="); ok && !strings.HasPrefix(l, "#") {
			v, _, _ = strings.Cut(v, " #")
			if os.Getenv(k) == "" {
				os.Setenv(k, strings.Trim(strings.TrimSpace(v), `"'`))
			}
		}
	}
}

func main() {
	home, _ := os.UserHomeDir()
	addr := flag.String("addr", "127.0.0.1:8080", "listen address")
	capdir := flag.String("cap", filepath.Join(home, "parley-captures"), "capture dir (keep outside ~/sync)")
	flag.Parse()
	loadEnv(".env")
	os.MkdirAll(*capdir, 0o700)

	dec := mailgun.NewDecoder(mailgun.Config{
		SigningKey:  os.Getenv("MAILGUN_WEBHOOK_SIGNING_KEY"),
		AuthServers: []string{"mxa.eu.mailgun.org", "mxb.eu.mailgun.org"},
	})
	var n atomic.Int64

	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		id := fmt.Sprintf("%s-%03d", time.Now().UTC().Format("20060102T150405.000"), n.Add(1))
		body, _ := io.ReadAll(io.LimitReader(r.Body, 30<<20))
		dir := filepath.Join(*capdir, id)
		os.MkdirAll(dir, 0o700)
		hdr, _ := json.MarshalIndent(map[string]any{"method": r.Method, "url": r.URL.String(), "remote": r.RemoteAddr, "header": r.Header}, "", " ")
		os.WriteFile(filepath.Join(dir, "request.json"), hdr, 0o600)
		os.WriteFile(filepath.Join(dir, "body.raw"), body, 0o600)

		verdict := "n/a"
		if strings.HasPrefix(r.URL.Path, "/inbound") {
			r2 := r.Clone(r.Context())
			r2.Body = io.NopCloser(bytes.NewReader(body))
			m, err := dec.DecodeInbound(r2)
			if err != nil {
				verdict = "DECODE ERROR: " + err.Error()
			} else {
				j, _ := json.MarshalIndent(m, "", " ")
				os.WriteFile(filepath.Join(dir, "decoded.json"), j, 0o600)
				verdict = fmt.Sprintf("decoded ok: from=%q msgid=%q", m.From, m.MessageID)
			}
		}
		os.WriteFile(filepath.Join(dir, "verdict.txt"), []byte(verdict), 0o600)

		mode := "200"
		if !strings.HasPrefix(r.URL.Path, "/inbound") && !strings.HasPrefix(r.URL.Path, "/resend") {
			// only /inbound and /resend obey the control file; events always get 200
		} else if b, err := os.ReadFile(filepath.Join(*capdir, "mode")); err == nil {
			mode = strings.TrimSpace(string(b))
		}
		log.Printf("%s %s %s bytes=%d mode=%s -> %s", id, r.Method, r.URL.Path, len(body), mode, verdict)
		switch {
		case mode == "500":
			http.Error(w, "boom", 500)
		case strings.HasPrefix(mode, "delay:"):
			d, _ := time.ParseDuration(strings.TrimPrefix(mode, "delay:"))
			time.Sleep(d)
			w.WriteHeader(200)
		default:
			w.WriteHeader(200)
		}
	})
	log.Printf("listening %s, captures in %s", *addr, *capdir)
	log.Fatal(http.ListenAndServe(*addr, nil))
}
