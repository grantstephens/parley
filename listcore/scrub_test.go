package listcore

import (
	"strings"
	"testing"
	"time"
)

const leakedTok = "eyJ2IjoxLCJwIjoibWFuYWdlIiwibCI6MSwibSI6Mn0.qX3RgZun2Ek0wxESZNGSRDcGtyOROG0WXQ69-1rOqK0"

func TestScrubLinksRemovesBearerLinksFromQuotedFootersAndHTML(t *testing.T) {
	in := "Thanks!\n\n> -- \n> Manage your subscription: https://mail.club.example/m/" + leakedTok + "\n> Unsubscribe: https://mail.club.example/u/" + leakedTok + ".\n> Powered by parley: https://parley.hub13.xyz\n"
	got := ScrubLinks(in)
	if strings.Contains(got, "eyJ") || strings.Contains(got, "/m/") || strings.Contains(got, "/u/") {
		t.Errorf("a signed link survived: %s", got)
	}
	if !strings.Contains(got, "> Unsubscribe: "+LinkRemoved+".") || !strings.Contains(got, "https://parley.hub13.xyz") {
		t.Errorf("scrubbed too much or too little: %s", got)
	}
	h := `<blockquote><a href="https://mail.club.example/u/` + leakedTok + `" rel="noopener">Unsubscribe</a> https://mail.club.example/signin/` + leakedTok + `</blockquote>`
	if got := ScrubLinks(h); strings.Contains(got, "eyJ") {
		t.Errorf("html link survived: %s", got)
	}
	// Ordinary addresses are not touched, even ones that look like a path.
	plain := "see https://example.org/m/notes and https://example.org/u/1"
	if ScrubLinks(plain) != plain {
		t.Errorf("an ordinary link was changed: %s", ScrubLinks(plain))
	}
}

func TestLeakedLinksAreScrubbedWhenAStoredPostIsReSent(t *testing.T) {
	in := rewriteIn()
	in.Msg.Text = "> Manage: https://mail.club.example/m/" + leakedTok + "\nreply"
	in.Msg.HTML = ""
	out := BuildOutbound(in)
	if strings.Contains(out.Text, leakedTok) || strings.Contains(out.HTML, leakedTok) {
		t.Errorf("a stored post still carries someone's link: %s", out.Text)
	}
}

func TestMaskEmail(t *testing.T) {
	for in, want := range map[string]string{
		"jsmith@example.org": "j***@e***.org",
		"a@b.co.uk":          "a***@b***.uk",
		"x@localhost":        "x***@l***",
		"weird":              "***",
		"@nolocal.example":   "***",
	} {
		if got := MaskEmail(in); got != want {
			t.Errorf("MaskEmail(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDeeplyNestedQuotesAreCheap(t *testing.T) {
	start := time.Now()
	got := PlainToHTML(strings.Repeat(">", 300000) + " hello")
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("a line of quote marks took %s", d)
	}
	if n := strings.Count(got, "<blockquote"); n > maxQuoteDepth {
		t.Errorf("%d nested blocks, cap is %d", n, maxQuoteDepth)
	}
}
