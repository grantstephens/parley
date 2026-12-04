package listcore_test

import (
	"strings"
	"testing"
	"time"

	"github.com/grantstephens/parley/listcore"
)

func item(items []listcore.DNSItem, name string) (listcore.DNSItem, bool) {
	for _, i := range items {
		if i.Name == name {
			return i, true
		}
	}
	return listcore.DNSItem{}, false
}

func goodInfo() listcore.SetupInfo {
	return listcore.SetupInfo{BaseURL: "https://lists.example.org", TrustHeader: "X-Forwarded-For",
		APIKeySet: true, WebhookSecretSet: true, LinkKeySet: true}
}

func TestSetupAllGoodShowsNothingToDo(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	acct := &listcore.AccountStatus{Domains: []listcore.DomainInfo{{Name: "lists.example.org", Status: "verified", Sending: "enabled", Receiving: "enabled"}}}
	items := listcore.CheckSetup(goodInfo(), "lists.example.org", acct, now.Add(-3*time.Minute), now)
	for _, i := range items {
		if i.Status != listcore.DNSOK || i.Fix != "" {
			t.Errorf("%s: %s %q fix %q", i.Name, i.Status, i.Detail, i.Fix)
		}
	}
	if h, _ := item(items, "Resend webhook"); !strings.Contains(h.Detail, "3 minutes ago") {
		t.Errorf("webhook detail: %q", h.Detail)
	}
}

// SetupInfo carries only booleans, so a secret cannot reach the page: this
// checks the refusal case still gives advice and stops the domain checks.
func TestSetupWithARefusedKeyStopsThere(t *testing.T) {
	info := goodInfo()
	items := listcore.CheckSetup(info, "lists.example.org", &listcore.AccountStatus{KeyRefused: true, Refusal: "API key is invalid"}, time.Time{}, time.Now())
	if k, _ := item(items, "Resend API key"); k.Status != listcore.DNSFail || !strings.Contains(k.Detail, "refused") {
		t.Errorf("refused key: %+v", k)
	}
	if _, found := item(items, "Sending domain"); found {
		t.Error("domain checks ran with a key Resend refused")
	}
}

func TestSetupSaysWhatIsWrong(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name   string
		info   func(*listcore.SetupInfo)
		acct   *listcore.AccountStatus
		last   time.Time
		item   string
		status listcore.DNSStatus
		detail string
	}{
		{"http public address", func(i *listcore.SetupInfo) { i.BaseURL = "http://lists.example.org" }, nil, now, "Public address", listcore.DNSWarn, "not https"},
		{"local http is fine", func(i *listcore.SetupInfo) { i.BaseURL = "http://localhost:8080" }, nil, now, "Public address", listcore.DNSOK, "local testing"},
		{"no webhook yet", func(*listcore.SetupInfo) {}, nil, time.Time{}, "Resend webhook", listcore.DNSWarn, "has not called"},
		{"restricted key", func(*listcore.SetupInfo) {}, &listcore.AccountStatus{KeyRestricted: true}, now, "Resend API key", listcore.DNSWarn, "only has Sending access"},
		{"unreachable", func(*listcore.SetupInfo) {}, &listcore.AccountStatus{Err: "timeout"}, now, "Resend API key", listcore.DNSWarn, "could not be asked"},
		{"no proxy header", func(i *listcore.SetupInfo) { i.TrustHeader = "" }, nil, now, "Visitor address header", listcore.DNSWarn, "not set"},
		{"rotating link key", func(i *listcore.SetupInfo) { i.LinkKeyPreviousSet = true }, nil, now, "Link signing key", listcore.DNSOK, "rotation"},
		{"domain missing", func(*listcore.SetupInfo) {}, &listcore.AccountStatus{Domains: []listcore.DomainInfo{{Name: "other.org", Status: "verified"}}}, now, "Domain in Resend", listcore.DNSFail, "no domain named lists.example.org"},
		{"only the parent is added", func(*listcore.SetupInfo) {}, &listcore.AccountStatus{Domains: []listcore.DomainInfo{{Name: "example.org", Status: "verified"}}}, now, "Domain in Resend", listcore.DNSFail, "it does have example.org"},
		{"domain pending", func(*listcore.SetupInfo) {}, &listcore.AccountStatus{Domains: []listcore.DomainInfo{{Name: "lists.example.org", Status: "pending", Receiving: "enabled"}}}, now, "Sending domain", listcore.DNSWarn, "pending"},
		{"open tracking on", func(*listcore.SetupInfo) {}, &listcore.AccountStatus{Domains: []listcore.DomainInfo{{Name: "lists.example.org", Status: "verified", Sending: "enabled", Receiving: "enabled", OpenTracking: boolp(true), ClickTracking: boolp(false)}}}, now, "Open and click tracking", listcore.DNSWarn, "open tracking is on"},
		{"tracking off", func(*listcore.SetupInfo) {}, &listcore.AccountStatus{Domains: []listcore.DomainInfo{{Name: "lists.example.org", Status: "verified", Sending: "enabled", Receiving: "enabled", OpenTracking: boolp(false), ClickTracking: boolp(false)}}}, now, "Open and click tracking", listcore.DNSOK, "off for"},
		{"receiving off", func(*listcore.SetupInfo) {}, &listcore.AccountStatus{Domains: []listcore.DomainInfo{{Name: "lists.example.org", Status: "verified", Sending: "enabled", Receiving: "disabled"}}}, now, "Receiving mail", listcore.DNSFail, "receiving is off"},
	}
	for _, c := range cases {
		info := goodInfo()
		c.info(&info)
		items := listcore.CheckSetup(info, "lists.example.org", c.acct, c.last, now)
		it, ok := item(items, c.item)
		if !ok {
			t.Errorf("%s: no %q line", c.name, c.item)
			continue
		}
		if it.Status != c.status || !strings.Contains(it.Detail, c.detail) {
			t.Errorf("%s: %s %q, want %s containing %q", c.name, it.Status, it.Detail, c.status, c.detail)
		}
		if c.status != listcore.DNSOK && it.Fix == "" {
			t.Errorf("%s: a problem with no advice", c.name)
		}
	}
}

func TestSetupMissingRequiredSettingsAreFailures(t *testing.T) {
	items := listcore.CheckSetup(listcore.SetupInfo{BaseURL: "https://x.example"}, "x.example", nil, time.Time{}, time.Now())
	for _, name := range []string{"Resend API key", "Resend webhook", "Link signing key"} {
		if it, _ := item(items, name); it.Status != listcore.DNSFail || it.Fix == "" {
			t.Errorf("%s: %+v", name, it)
		}
	}
}

func boolp(b bool) *bool { return &b }
