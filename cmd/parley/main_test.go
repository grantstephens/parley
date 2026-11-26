package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestConfigRequiresSecretsAndBaseURL(t *testing.T) {
	full := map[string]string{"RESEND_API_KEY": "k", "RESEND_WEBHOOK_SECRET": "whsec_c2VjcmV0", "PARLEY_BASE_URL": "https://lists.example.org"}
	if _, err := loadConfig(env(full)); err != nil {
		t.Fatalf("complete config rejected: %v", err)
	}
	for missing := range full {
		cp := map[string]string{}
		for k, v := range full {
			if k != missing {
				cp[k] = v
			}
		}
		if _, err := loadConfig(env(cp)); err == nil {
			t.Errorf("started without %s", missing)
		}
	}
}

func TestConfigDefaults(t *testing.T) {
	c, err := loadConfig(env(map[string]string{"RESEND_API_KEY": "k", "RESEND_WEBHOOK_SECRET": "whsec_c2VjcmV0", "PARLEY_BASE_URL": "https://x.example/"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.DB != "parley.db" || c.Addr != "127.0.0.1:8080" || c.BaseURL != "https://x.example" {
		t.Fatalf("%+v", c)
	}
}

func TestSecretsCanComeFromFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := dir + "/" + name
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	c, err := loadConfig(env(map[string]string{
		"RESEND_API_KEY_FILE":        write("k", "re_from_file\n"),
		"RESEND_WEBHOOK_SECRET_FILE": write("w", "whsec_c2VjcmV0\n"),
		"PARLEY_BASE_URL":            "https://x.example",
	}))
	if err != nil || c.APIKey != "re_from_file" || c.WebhookSecret != "whsec_c2VjcmV0" {
		t.Fatalf("%+v %v (trailing newline must be trimmed)", c, err)
	}
	if _, err := loadConfig(env(map[string]string{"RESEND_API_KEY": "k", "RESEND_API_KEY_FILE": write("k2", "x"),
		"RESEND_WEBHOOK_SECRET": "whsec_c2VjcmV0", "PARLEY_BASE_URL": "https://x.example"})); err == nil {
		t.Error("both RESEND_API_KEY and RESEND_API_KEY_FILE set was accepted")
	}
	if _, err := loadConfig(env(map[string]string{"RESEND_API_KEY_FILE": dir + "/missing",
		"RESEND_WEBHOOK_SECRET": "whsec_c2VjcmV0", "PARLEY_BASE_URL": "https://x.example"})); err == nil {
		t.Error("an unreadable secret file was accepted")
	}
	if _, err := loadConfig(env(map[string]string{"RESEND_API_KEY_FILE": write("empty", "\n"),
		"RESEND_WEBHOOK_SECRET": "whsec_c2VjcmV0", "PARLEY_BASE_URL": "https://x.example"})); err == nil {
		t.Error("an empty secret file was accepted")
	}
}

func TestHealthcheckSucceedsOnlyOn200(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer ok.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer bad.Close()
	if err := healthcheck(ok.Listener.Addr().String()); err != nil {
		t.Errorf("healthy server: %v", err)
	}
	if err := healthcheck(bad.Listener.Addr().String()); err == nil {
		t.Error("a 503 passed the health check")
	}
	if err := healthcheck("127.0.0.1:1"); err == nil {
		t.Error("nothing listening passed the health check")
	}
}

func TestHealthcheckUsesTheListenPort(t *testing.T) {
	for in, want := range map[string]string{"0.0.0.0:8080": "127.0.0.1:8080", ":9000": "127.0.0.1:9000", "127.0.0.1:8081": "127.0.0.1:8081", "[::]:7000": "127.0.0.1:7000"} {
		if got := probeAddr(in); got != want {
			t.Errorf("probeAddr(%q) = %q, want %q", in, got, want)
		}
	}
}
