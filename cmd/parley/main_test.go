package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testLinkKey is 32 bytes of 'A', base64 encoded.
const testLinkKey = "QUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE="

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestConfigRequiresSecretsAndBaseURL(t *testing.T) {
	full := map[string]string{"RESEND_API_KEY": "k", "RESEND_WEBHOOK_SECRET": "whsec_c2VjcmV0", "PARLEY_BASE_URL": "https://lists.example.org", "PARLEY_LINK_KEY": testLinkKey}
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
	c, err := loadConfig(env(map[string]string{"RESEND_API_KEY": "k", "RESEND_WEBHOOK_SECRET": "whsec_c2VjcmV0", "PARLEY_BASE_URL": "https://x.example/", "PARLEY_LINK_KEY": testLinkKey}))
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
		"PARLEY_LINK_KEY":            testLinkKey,
	}))
	if err != nil || c.APIKey != "re_from_file" || c.WebhookSecret != "whsec_c2VjcmV0" {
		t.Fatalf("%+v %v (trailing newline must be trimmed)", c, err)
	}
	if _, err := loadConfig(env(map[string]string{"RESEND_API_KEY": "k", "RESEND_API_KEY_FILE": write("k2", "x"),
		"RESEND_WEBHOOK_SECRET": "whsec_c2VjcmV0", "PARLEY_BASE_URL": "https://x.example", "PARLEY_LINK_KEY": testLinkKey})); err == nil {
		t.Error("both RESEND_API_KEY and RESEND_API_KEY_FILE set was accepted")
	}
	if _, err := loadConfig(env(map[string]string{"RESEND_API_KEY_FILE": dir + "/missing",
		"RESEND_WEBHOOK_SECRET": "whsec_c2VjcmV0", "PARLEY_BASE_URL": "https://x.example", "PARLEY_LINK_KEY": testLinkKey})); err == nil {
		t.Error("an unreadable secret file was accepted")
	}
	if _, err := loadConfig(env(map[string]string{"RESEND_API_KEY_FILE": write("empty", "\n"),
		"RESEND_WEBHOOK_SECRET": "whsec_c2VjcmV0", "PARLEY_BASE_URL": "https://x.example", "PARLEY_LINK_KEY": testLinkKey})); err == nil {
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

func baseEnv(extra map[string]string) func(string) string {
	m := map[string]string{"RESEND_API_KEY": "k", "RESEND_WEBHOOK_SECRET": "whsec_c2VjcmV0", "PARLEY_BASE_URL": "https://x.example", "PARLEY_LINK_KEY": testLinkKey}
	for k, v := range extra {
		m[k] = v
	}
	return env(m)
}

func TestLinkKeyIsRequiredAndMustBeStrong(t *testing.T) {
	c, err := loadConfig(baseEnv(nil))
	if err != nil || len(c.LinkKey) != 32 {
		t.Fatalf("%d bytes, %v", len(c.LinkKey), err)
	}
	for name, v := range map[string]string{
		"missing":    "",
		"not base64": "!!!not base64!!!",
		"too short":  "c2hvcnQ=",
		"31 bytes":   "QUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE=",
	} {
		if _, err := loadConfig(baseEnv(map[string]string{"PARLEY_LINK_KEY": v})); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Unpadded base64 (what some secret stores produce) is fine.
	if _, err := loadConfig(baseEnv(map[string]string{"PARLEY_LINK_KEY": strings.TrimRight(testLinkKey, "=")})); err != nil {
		t.Errorf("unpadded: %v", err)
	}
}

func TestLinkKeysCanComeFromFilesAndRotate(t *testing.T) {
	dir := t.TempDir()
	cur, prev := filepath.Join(dir, "cur"), filepath.Join(dir, "prev")
	os.WriteFile(cur, []byte(testLinkKey+"\n"), 0o600)
	os.WriteFile(prev, []byte("QkJCQkJCQkJCQkJCQkJCQkJCQkJCQkJCQkJCQkJCQkI=\n"), 0o600)
	c, err := loadConfig(env(map[string]string{
		"RESEND_API_KEY": "k", "RESEND_WEBHOOK_SECRET": "whsec_c2VjcmV0", "PARLEY_BASE_URL": "https://x.example",
		"PARLEY_LINK_KEY_FILE": cur, "PARLEY_LINK_KEY_PREVIOUS_FILE": prev,
	}))
	if err != nil || len(c.LinkKey) != 32 || len(c.LinkKeyPrevious) != 1 || c.LinkKeyPrevious[0][0] != 'B' {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := loadConfig(baseEnv(map[string]string{"PARLEY_LINK_KEY_PREVIOUS": "c2hvcnQ="})); err == nil {
		t.Error("a short previous key was accepted")
	}
}

func TestTrustProxyHeaderIsRead(t *testing.T) {
	c, err := loadConfig(baseEnv(map[string]string{"PARLEY_TRUST_PROXY_HEADER": "CF-Connecting-IP"}))
	if err != nil || c.TrustHeader != "CF-Connecting-IP" {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestTurnstileSettings(t *testing.T) {
	c, err := loadConfig(baseEnv(nil))
	if err != nil || c.TurnstileSecret != "" || c.TurnstileSiteKey != "" {
		t.Fatalf("off by default: %+v %v", c, err)
	}
	c, err = loadConfig(baseEnv(map[string]string{"PARLEY_TURNSTILE_SECRET": " 0xSECRET ", "PARLEY_TURNSTILE_SITEKEY": " 0xKEY "}))
	if err != nil || c.TurnstileSecret != "0xSECRET" || c.TurnstileSiteKey != "0xKEY" {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := loadConfig(baseEnv(map[string]string{"PARLEY_TURNSTILE_SITEKEY": "0xKEY"})); err == nil {
		t.Error("a site key without a secret was accepted")
	}
	file := filepath.Join(t.TempDir(), "turnstile")
	if err := os.WriteFile(file, []byte("0xFROMFILE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err = loadConfig(baseEnv(map[string]string{"PARLEY_TURNSTILE_SECRET_FILE": file}))
	if err != nil || c.TurnstileSecret != "0xFROMFILE" {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := loadConfig(baseEnv(map[string]string{"PARLEY_TURNSTILE_SECRET": "a", "PARLEY_TURNSTILE_SECRET_FILE": file})); err == nil {
		t.Error("both the secret and its file were accepted")
	}
}

func TestProxyWarning(t *testing.T) {
	for _, tc := range []struct {
		base, header string
		warn         bool
	}{
		{"https://lists.example.org", "", true},
		{"https://lists.example.org", "CF-Connecting-IP", false},
		{"http://localhost:8080", "", false},
		{"http://127.0.0.1:8080", "", false},
		{"http://[::1]:8080", "", false},
	} {
		if got := proxyWarning(tc.base, tc.header) != ""; got != tc.warn {
			t.Errorf("%s header=%q: warn=%v, want %v", tc.base, tc.header, got, tc.warn)
		}
	}
}

func TestCLIEntryPointUsesTheDatabase(t *testing.T) {
	db := filepath.Join(t.TempDir(), "cli.db")
	get := env(map[string]string{"PARLEY_DB": db})
	var out, errw bytes.Buffer
	if code := cliMain([]string{"list", "create", "club", "The Club", "club@lists.example.org"}, get, &out, &errw); code != 0 {
		t.Fatalf("create: %d %s", code, errw.String())
	}
	out.Reset()
	if code := cliMain([]string{"list", "show", "club"}, get, &out, &errw); code != 0 || !strings.Contains(out.String(), "The Club") {
		t.Fatalf("show: %d %s %s", code, out.String(), errw.String())
	}
	if code := cliMain([]string{"list", "show", "nope"}, get, &out, &errw); code == 0 {
		t.Error("unknown list succeeded")
	}
}

func TestFirstListConfigComesFromTheBaseURLAndTheOwner(t *testing.T) {
	base := map[string]string{"RESEND_API_KEY": "k", "RESEND_WEBHOOK_SECRET": "whsec_c2VjcmV0", "PARLEY_BASE_URL": "https://lists.example.org:8443/", "PARLEY_LINK_KEY": testLinkKey}
	with := func(extra map[string]string) (config, error) {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return loadConfig(env(m))
	}
	c, err := with(nil)
	if err != nil || c.ListAddress != "list@lists.example.org" || c.OwnerEmail != "" {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	if c, err = with(map[string]string{"PARLEY_OWNER_EMAIL": " boss@example.org "}); err != nil || c.OwnerEmail != "boss@example.org" {
		t.Errorf("owner: %+v %v", c, err)
	}
	for _, bad := range []map[string]string{{"PARLEY_OWNER_EMAIL": "not an address"}, {"PARLEY_BASE_URL": "lists"}} {
		if _, err := with(bad); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}

func TestShadowSettings(t *testing.T) {
	all := map[string]string{"PARLEY_SHADOW_URL": "https://d.example/__shadow/", "PARLEY_SHADOW_SITEKEY": "key1", "PARLEY_SHADOW_SECRET": "shh"}
	c, err := loadConfig(baseEnv(all))
	if err != nil || c.ShadowURL != "https://d.example/__shadow" || c.ShadowSiteKey != "key1" || c.ShadowSecret != "shh" {
		t.Fatalf("%+v %v", c, err)
	}
	for name := range all {
		m := map[string]string{}
		for k, v := range all {
			if k != name {
				m[k] = v
			}
		}
		if _, err := loadConfig(baseEnv(m)); err == nil {
			t.Errorf("accepted without %s", name)
		}
	}
	if _, err := loadConfig(baseEnv(map[string]string{"PARLEY_TURNSTILE_SCRIPT_URL": `https://x/"><script>`})); err == nil {
		t.Error("accepted a script address that breaks out of the snippet")
	}
}
