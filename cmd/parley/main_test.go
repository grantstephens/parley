package main

import "testing"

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
