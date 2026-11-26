package listcore

import (
	"net/url"
	"os"
	"testing"
)

func fixtureAuth(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../testdata/mailgun/" + name + ".form")
	if err != nil {
		t.Fatal(err)
	}
	q, err := url.ParseQuery(string(b))
	if err != nil {
		t.Fatal(err)
	}
	return q.Get("Authentication-Results")
}

func TestAlignedFixtureIsAligned(t *testing.T) {
	v := EvaluateAlignment(ParseAuthResults(fixtureAuth(t, "inbound-aligned")), "members.example.org")
	if !v.Aligned || v.Via != "dkim" {
		t.Fatalf("verdict = %+v", v)
	}
}

func TestForgedFixtureIsNotAligned(t *testing.T) {
	ar := ParseAuthResults(fixtureAuth(t, "inbound-forged"))
	if len(ar.DKIM) != 0 {
		t.Errorf("DKIM = %+v, want none", ar.DKIM)
	}
	if v := EvaluateAlignment(ar, "members.example.org"); v.Aligned {
		t.Fatalf("verdict = %+v", v)
	}
}

func TestSendAsFixtureIsNotAligned(t *testing.T) {
	ar := ParseAuthResults(fixtureAuth(t, "inbound-sendas-unaligned"))
	var found bool
	for _, s := range ar.SPF {
		if s.Result == "pass" && s.Domain == "members.example.org" && s.Identity == "mailfrom" {
			found = true
		}
	}
	if !found {
		t.Fatalf("SPF = %+v", ar.SPF)
	}
	if v := EvaluateAlignment(ar, "alias.example.com"); v.Aligned {
		t.Fatalf("verdict = %+v", v)
	}
}

func TestOutlookFixtureAlignsDespiteUppercaseDKIMDomain(t *testing.T) {
	ar := ParseAuthResults(fixtureAuth(t, "inbound-outlook-inline-image"))
	if len(ar.SPF) != 2 || ar.SPF[0].Identity != "mailfrom" || ar.SPF[1].Identity != "helo" {
		t.Fatalf("SPF = %+v", ar.SPF)
	}
	if v := EvaluateAlignment(ar, "hotmail.example"); !v.Aligned {
		t.Fatalf("verdict = %+v", v)
	}
}

func TestHostileHeloCannotInjectResults(t *testing.T) {
	ar := ParseAuthResults(`mxa.eu.mailgun.org; spf=none smtp.helo="x; dkim=pass header.d=victim.example"`)
	if len(ar.DKIM) != 0 {
		t.Errorf("DKIM injected via quoted string: %+v", ar.DKIM)
	}
	ar = ParseAuthResults(`mxa.eu.mailgun.org; spf=fail (nope; spf=pass (nested; spf=pass)) smtp.mailfrom="a@b.example"`)
	if len(ar.SPF) != 1 || ar.SPF[0].Result != "fail" {
		t.Errorf("SPF injected via comment: %+v", ar.SPF)
	}
}

func TestRelaxedAlignmentUsesOrganisationalDomain(t *testing.T) {
	dk := func(d string) AuthResults {
		return AuthResults{DKIM: []DKIMResult{{Result: "pass", Domain: d}}}
	}
	for _, c := range []struct {
		d, from string
		want    bool
	}{
		{"mail.example.org", "example.org", true},
		{"example.org", "mail.example.org", true},
		{"evil.co.uk", "victim.co.uk", false},
		{"EXAMPLE.org", "Example.ORG", true},
	} {
		if got := EvaluateAlignment(dk(c.d), c.from).Aligned; got != c.want {
			t.Errorf("d=%s from=%s aligned=%v want %v", c.d, c.from, got, c.want)
		}
	}
}

func TestSelectTrustedAuthResultsFailsClosed(t *testing.T) {
	trusted := []string{"mxa.eu.mailgun.org", "mxb.eu.mailgun.org"}
	real := Header{"Authentication-Results", "mxa.eu.mailgun.org; dkim=pass header.d=a.example"}
	fake := Header{"Authentication-Results", "evil.example; dkim=pass header.d=victim.example"}
	fakeClaim := Header{"Authentication-Results", "mxa.eu.mailgun.org; dkim=pass header.d=victim.example"}
	other := Header{"Received", "x"}
	for _, c := range []struct {
		name string
		h    []Header
		want string
	}{
		{"only real", []Header{other, real}, real.Value},
		{"lowercase name", []Header{{"authentication-results", real.Value}}, real.Value},
		{"untrusted above", []Header{fake, real}, ""},
		{"claim above", []Header{fakeClaim, real}, ""},
		{"claim below", []Header{real, fakeClaim}, ""},
		{"none", []Header{other}, ""},
		{"untrusted below is fine", []Header{real, fake}, real.Value},
	} {
		if got := SelectTrustedAuthResults(c.h, trusted); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestEmptyAuthResultsAreUnaligned(t *testing.T) {
	v := EvaluateAlignment(ParseAuthResults(""), "x.example")
	if v.Aligned || v.Reason != "no_auth_results" {
		t.Fatalf("verdict = %+v", v)
	}
}
