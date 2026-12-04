package listcore

import (
	"strings"
	"testing"
	"time"
)

func TestPlainToHTMLEscapesLinksAndQuotes(t *testing.T) {
	got := PlainToHTML("Hi <script>alert(1)</script> & co\nSee https://x.example/a?b=1&c=2. Thanks\n  indented\n> quoted https://q.example/z)\n>> deeper\nback")
	for _, want := range []string{
		"&lt;script&gt;alert(1)&lt;/script&gt; &amp; co",
		`<a href="https://x.example/a?b=1&amp;c=2" rel="noopener noreferrer nofollow">https://x.example/a?b=1&amp;c=2</a>. Thanks`,
		"&nbsp;&nbsp;indented",
		`<blockquote style="`,
		`href="https://q.example/z" rel=`,
		"</blockquote></blockquote>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	if strings.Contains(got, "<script") {
		t.Errorf("unescaped markup: %s", got)
	}
	if strings.Count(got, "<blockquote") != 2 {
		t.Errorf("want a nested quote block: %s", got)
	}
}

func TestPostFooterShowsLinkTextNotTheSignedAddress(t *testing.T) {
	in := rewriteIn()
	in.Msg.Text, in.Msg.HTML = "plain words", ""
	in.ManageURL, in.UnsubscribeURL = "https://lists.example.org/m/SECRETM", "https://lists.example.org/u/SECRETU"
	out := BuildOutbound(in)
	for _, want := range []string{`>Manage your subscription</a>`, `>Unsubscribe</a>`, `Powered by <a`, `href="https://lists.example.org/u/SECRETU"`} {
		if !strings.Contains(out.HTML, want) {
			t.Errorf("html missing %q: %s", want, out.HTML)
		}
	}
	for _, bad := range []string{">https://lists.example.org/m/", ">https://lists.example.org/u/", "sent with parley"} {
		if strings.Contains(out.HTML, bad) || strings.Contains(out.Text, bad) {
			t.Errorf("found %q", bad)
		}
	}
	// The text part keeps the addresses, for clients that show only it.
	for _, want := range []string{"Manage your subscription: https://lists.example.org/m/SECRETM", "Unsubscribe: https://lists.example.org/u/SECRETU", "Powered by parley: " + ProductURL} {
		if !strings.Contains(out.Text, want) {
			t.Errorf("text missing %q: %s", want, out.Text)
		}
	}
}

func TestDigestHasHTMLWithLinkedFooterAndArchiveLinks(t *testing.T) {
	l := NewList("a", "Allotments", "a@lists.example.org")
	msgs := []StoredMessage{{ID: 7, Seq: 3, Subject: "Water <butts>", Text: "Anyone?\n> old\n", SenderMemberID: 5}}
	out := BuildDigest(DigestInput{
		List: l, To: Subscriber{Member: Member{ID: 2, Email: "t@x.example"}}, Msgs: msgs,
		Senders: map[int64]Member{5: {ID: 5, DisplayName: "Sam"}}, Mode: ModeDaily, At: time.Date(2026, 12, 4, 7, 0, 0, 0, time.UTC),
		ArchiveURL: "https://lists.example.org/archive", UnsubURL: "https://lists.example.org/u/TOK", ManageURL: "https://lists.example.org/m/TOK",
	})
	for _, want := range []string{"Water &lt;butts&gt;", `<a href="https://lists.example.org/archive/7"`, ">Read the whole conversation</a>", ">Change how you get these emails</a>", ">Unsubscribe</a>", "Powered by <a"} {
		if !strings.Contains(out.HTML, want) {
			t.Errorf("html missing %q: %s", want, out.HTML)
		}
	}
	if strings.Contains(out.HTML, "old") || strings.Contains(out.HTML, ">https://lists.example.org/u/") {
		t.Errorf("quotes or raw address leaked into html: %s", out.HTML)
	}
	if !strings.Contains(out.Text, "Unsubscribe: https://lists.example.org/u/TOK") {
		t.Errorf("text part lost its links: %s", out.Text)
	}
}

func TestSystemEmailsHideTheirSignedLinkBehindALabel(t *testing.T) {
	l := NewList("a", "Perth & Kinross", "a@lists.example.org")
	cases := []struct {
		name  string
		m     OutboundMessage
		path  string
		label string
	}{
		{"confirm", (&Joiner{BaseURL: "https://lists.example.org"}).confirmationMail(l, "x@y.example", "TOKEN", time.Now()), "/c/TOKEN", "Open the confirmation page"},
		{"sign in", (&Auth{BaseURL: "https://lists.example.org"}).loginMail(l, "x@y.example", "TOKEN", "nonce", true), "/signin/TOKEN", "Open the sign-in page"},
	}
	for _, c := range cases {
		link := "https://lists.example.org" + c.path
		if !strings.Contains(c.m.Text, link) {
			t.Errorf("%s: text part lost the link", c.name)
		}
		if !strings.Contains(c.m.HTML, `href="`+link+`"`) || !strings.Contains(c.m.HTML, ">"+c.label+"</a>") {
			t.Errorf("%s: html lacks the labelled link: %s", c.name, c.m.HTML)
		}
		if strings.Contains(c.m.HTML, ">"+link) || strings.Contains(c.m.HTML, "TOKEN</a>") {
			t.Errorf("%s: html shows the raw address: %s", c.name, c.m.HTML)
		}
		if !strings.Contains(c.m.HTML, "Powered by <a") || strings.Contains(c.m.HTML, "-- ") {
			t.Errorf("%s: footer wrong in html: %s", c.name, c.m.HTML)
		}
	}
	if !strings.Contains(cases[0].m.HTML, "Perth &amp; Kinross") {
		t.Errorf("list name not escaped: %s", cases[0].m.HTML)
	}
}
