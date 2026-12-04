package listcore

import (
	"net/mail"
	"strings"
	"testing"
	"unicode"
)

func rewriteIn() RewriteInput {
	l := testList()
	return RewriteInput{
		List: l,
		Msg: StoredMessage{
			ID: 7, ListID: 1, OurMessageID: "<our-1@lists.example.org>", Subject: "Hello", Text: "plain body",
			FromEmail: "jane@members.example.org", FromName: "Jane Member",
		},
		Sender:         Member{ID: 1, Email: "jane@members.example.org", DisplayName: "Jane Member"},
		To:             Subscriber{Member: Member{ID: 2, Email: "bob@members.example.org", DisplayName: "Bob"}},
		UnsubscribeURL: "https://lists.example.org/u/abc",
		ManageURL:      "https://lists.example.org/m/abc",
	}
}

func hdr(m OutboundMessage, name string) string {
	for _, h := range m.Headers {
		if strings.EqualFold(h.Name, name) {
			return h.Value
		}
	}
	return ""
}

func TestBuildOutboundMatchesSpikeHeaders(t *testing.T) {
	in := rewriteIn()
	in.List.Name = "Council"
	in.Msg.Subject = "Hello"
	out := BuildOutbound(in)
	if out.From.Name != "Jane Member via Council" || out.From.Address != "council@lists.example.org" {
		t.Errorf("From = %+v", out.From)
	}
	if out.ReplyTo.Address != "council@lists.example.org" {
		t.Errorf("ReplyTo = %+v", out.ReplyTo)
	}
	if out.MessageID != "<our-1@lists.example.org>" || out.ID != "7-2" {
		t.Errorf("ids = %q %q", out.MessageID, out.ID)
	}
	if out.To.Address != "bob@members.example.org" {
		t.Errorf("To = %+v", out.To)
	}
	for k, want := range map[string]string{
		"List-Id":                  "Council <council.lists.example.org>",
		"List-Post":                "<mailto:council@lists.example.org>",
		"List-Unsubscribe":         "<https://lists.example.org/u/abc>",
		"List-Unsubscribe-Post":    "List-Unsubscribe=One-Click",
		"Precedence":               "list",
		"X-Auto-Response-Suppress": "OOF, AutoReply",
	} {
		if got := hdr(out, k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	for _, h := range out.Headers {
		switch strings.ToLower(h.Name) {
		case "received", "x-originating-ip", "authentication-results", "dkim-signature":
			t.Errorf("leaked header %s", h.Name)
		}
	}
}

func TestBuildOutboundHidesAddressUnlessShown(t *testing.T) {
	in := rewriteIn()
	in.Msg.HTML = "<p>hi</p>"
	all := func(m OutboundMessage) string {
		s := m.Text + m.HTML + m.From.String() + m.ReplyTo.String() + m.To.Name + m.Subject
		for _, h := range m.Headers {
			s += h.Name + h.Value
		}
		return s
	}
	hidden := BuildOutbound(in)
	if strings.Contains(strings.ToLower(all(hidden)), "jane@members.example.org") {
		t.Error("address leaked while hidden")
	}
	in.Sender.ShowAddress = true
	shown := BuildOutbound(in)
	if !strings.Contains(shown.Text, "jane@members.example.org") || !strings.Contains(shown.HTML, "jane@members.example.org") {
		t.Error("address missing from footer when shown")
	}
	if strings.Contains(shown.ReplyTo.String(), "jane@") || strings.Contains(shown.From.String(), "jane@") {
		t.Error("address in From/Reply-To")
	}
	// Identical rendering whatever the recipient's role.
	in2 := rewriteIn()
	a, b := in2, in2
	a.To.Sub.Role, b.To.Sub.Role = RoleMember, RoleOwner
	if x, y := BuildOutbound(a), BuildOutbound(b); x.Text != y.Text || x.HTML != y.HTML || x.From != y.From {
		t.Error("rendering differs by role")
	}
}

func TestBuildOutboundThreading(t *testing.T) {
	in := rewriteIn()
	if out := BuildOutbound(in); out.InReplyTo != "" || len(out.References) != 0 {
		t.Errorf("no parent: %+v", out)
	}
	in.ParentOurID = "<our-0@lists.example.org>"
	in.AncestorOurIDs = []string{"<our-a@lists.example.org>", "<our-b@lists.example.org>"}
	out := BuildOutbound(in)
	if out.InReplyTo != in.ParentOurID {
		t.Errorf("InReplyTo = %q", out.InReplyTo)
	}
	want := []string{"<our-a@lists.example.org>", "<our-b@lists.example.org>", "<our-0@lists.example.org>"}
	if strings.Join(out.References, " ") != strings.Join(want, " ") {
		t.Errorf("References = %v", out.References)
	}
}

func TestBuildOutboundSubjectTag(t *testing.T) {
	for in, want := range map[string]string{
		"Hello":              "[Council] Hello",
		"Re: Hello":          "[Council] Re: Hello",
		"Re: [Council] x":    "Re: [Council] x",
		"RE: [council] x":    "RE: [council] x",
		"AW: [Council] x":    "AW: [Council] x",
		"Fwd: [Council] x":   "Fwd: [Council] x",
		"[Council] x":        "[Council] x",
		"a\r\nBcc: x@y.test": "[Council] a Bcc: x@y.test",
	} {
		r := rewriteIn()
		r.List.Name, r.List.SubjectTag = "Council", "Council"
		r.Msg.Subject = in
		got := BuildOutbound(r).Subject
		if got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
		if strings.ContainsAny(got, "\r\n") {
			t.Errorf("CR/LF in subject %q", got)
		}
	}
}

func TestBuildOutboundHasPlainAlternative(t *testing.T) {
	in := rewriteIn()
	in.Msg.Text, in.Msg.HTML = "", "<p>Hello <b>there</b></p>"
	out := BuildOutbound(in)
	if !strings.Contains(out.Text, "Hello there") || out.HTML == "" {
		t.Errorf("html-only: text=%q html=%q", out.Text, out.HTML)
	}
	in.Msg.Text, in.Msg.HTML = "just text", ""
	out = BuildOutbound(in)
	if !strings.Contains(out.HTML, "just text") || !strings.Contains(out.Text, "just text") {
		t.Errorf("plain-only: text=%q html=%q", out.Text, out.HTML)
	}
	for _, s := range []string{out.Text, BuildOutbound(func() RewriteInput { i := in; i.Msg.HTML = "<p>x</p>"; return i }()).HTML} {
		if !strings.Contains(s, in.ManageURL) || !strings.Contains(s, in.UnsubscribeURL) {
			t.Errorf("footer missing links: %q", s)
		}
	}
}

func TestBuildOutboundAppliesCurrentImagePolicy(t *testing.T) {
	in := rewriteIn()
	in.Msg.HTML = `<p>x</p><img src="https://t.example/p.gif"><img src="cid:logo">`
	in.Msg.Inline = []Attachment{{Filename: "logo.png", ContentType: "image/png", ContentID: "logo", Data: []byte("x")}}
	out := BuildOutbound(in)
	if strings.Contains(out.HTML, "t.example") || !strings.Contains(out.HTML, "cid:logo") {
		t.Errorf("block: %s", out.HTML)
	}
	in.List.RemoteImages = RemoteImagesAllow
	out = BuildOutbound(in)
	if !strings.Contains(out.HTML, "t.example") || !strings.Contains(out.HTML, "cid:logo") {
		t.Errorf("allow: %s", out.HTML)
	}
	if len(out.Inline) != 1 {
		t.Errorf("inline = %d", len(out.Inline))
	}
}

func TestBuildOutboundSurvivesHostileNames(t *testing.T) {
	for _, name := range []string{
		`Bridgend, Gannochy and "Kinnoull" Council`,
		"Evil\r\nBcc: x@y.example",
		"Zoë \"The\" Clerk\x00",
	} {
		in := rewriteIn()
		in.Sender.DisplayName = name
		out := BuildOutbound(in)
		s := out.From.String()
		if strings.ContainsAny(s, "\r\n") {
			t.Errorf("%q: CR/LF in From %q", name, s)
		}
		parsed, err := mail.ParseAddress(s)
		if err != nil || parsed.Address != "council@lists.example.org" {
			t.Errorf("%q: From %q does not round-trip: %v %+v", name, s, err, parsed)
		}
	}
	for _, name := range []string{"Treasurer <treasurer@council.example>", "jane@members.example.org", "", "  "} {
		in := rewriteIn()
		in.Sender.DisplayName = name
		if got := BuildOutbound(in).From.Name; got != "A member via Council" && got != "A member via "+in.List.Name {
			t.Errorf("%q → From name %q", name, got)
		}
		if got := DisplayLabel(in.Sender); got != "A member" {
			t.Errorf("DisplayLabel(%q) = %q", name, got)
		}
	}
	if got := DisplayLabel(Member{DisplayName: "<Tre>asurer"}); strings.ContainsAny(got, "<>@") {
		t.Errorf("DisplayLabel left markers: %q", got)
	}
}

func TestDisplayLabelRejectsLookalikes(t *testing.T) {
	for _, n := range []string{"treasurer\uff20council.example", "treasurer\ufe6bcouncil.example", "jane\u200b@x.example"} {
		if got := DisplayLabel(Member{DisplayName: n}); got != "A member" {
			t.Errorf("%q → %q", n, got)
		}
	}
	got := DisplayLabel(Member{DisplayName: "Treasurer\u202eevil\u200b"})
	for _, r := range got {
		if unicode.Is(unicode.Cf, r) {
			t.Errorf("format char %U survived in %q", r, got)
		}
	}
}

func TestLiveQuoteTrimmingIsOffByDefaultAndTrimsTheHTMLToo(t *testing.T) {
	l := NewList("a", "A", "a@lists.example.org")
	msg := StoredMessage{ID: 1, OurMessageID: "<x@lists.example.org>", Subject: "s",
		Text: "Yes.\n\nOn Mon, Sam wrote:\n> old words\n", HTML: "<p>Yes.</p><blockquote>old words</blockquote>"}
	in := RewriteInput{List: l, Msg: msg, To: Subscriber{Member: Member{ID: 2, Email: "t@x.example"}}, UnsubscribeURL: "https://x/u", ManageURL: "https://x/m"}
	out := BuildOutbound(in)
	if !strings.Contains(out.Text, "old words") || out.HTML == "" {
		t.Fatalf("default must keep quotes and HTML: %q", out.Text)
	}
	l.QuoteTrimLive = true
	in.List = l
	out = BuildOutbound(in)
	if strings.Contains(out.Text, "old words") || !strings.Contains(out.Text, "Yes.") ||
		strings.Contains(out.HTML, "old words") || !strings.Contains(out.HTML, "Yes.") {
		t.Fatalf("trimmed: %q html=%q", out.Text, out.HTML)
	}
}

func TestReservedNameCatchesRolesNotPeople(t *testing.T) {
	for _, n := range []string{"Moderator", "moderator", "MODERATOR", "Admin", "List Admin", "The Owner", "M0derator", "m o d e r a t o r", "m\u043ederator", "Organiser", "Postmaster", "Parley", "Mods"} {
		if !ReservedName(n) {
			t.Errorf("%q should be reserved", n)
		}
	}
	for _, n := range []string{"Modesty Blaise", "Padmini", "Adminah", "Owen", "Tom Brennan", "Sam", "", "Ruth Calder", "Moda"} {
		if ReservedName(n) {
			t.Errorf("%q is a person, not a role", n)
		}
	}
}

func TestDisplayLabelNeverUsesTheAddressOrARole(t *testing.T) {
	// No name given: the part before the @ must not stand in for one.
	if got := DisplayLabel(Member{Email: "jsmith@example.org"}); got != "A member" {
		t.Errorf("no name → %q", got)
	}
	for _, n := range []string{"Moderator", "Admin", "Owner", "M0derator"} {
		if got := DisplayLabel(Member{Email: "x@example.org", DisplayName: n}); got != "A member" {
			t.Errorf("%q → %q", n, got)
		}
	}
	if got := DisplayLabel(Member{DisplayName: "Priya Nair"}); got != "Priya Nair" {
		t.Errorf("a real name was changed: %q", got)
	}
}

func TestANewListPrefixesSubjectsWithItsNameUntilChanged(t *testing.T) {
	l := NewList("main", "Allotments", "list@lists.example.org")
	in := RewriteInput{List: l, Msg: StoredMessage{ID: 1, OurMessageID: "<x@lists.example.org>", Subject: "Water butts", Text: "hi"},
		To: Subscriber{Member: Member{ID: 2, Email: "t@x.example"}}, UnsubscribeURL: "https://x/u", ManageURL: "https://x/m"}
	if got := BuildOutbound(in).Subject; got != "[Allotments] Water butts" {
		t.Errorf("default subject = %q", got)
	}
	l.SubjectTag = "allotment list"
	in.List = l
	if got := BuildOutbound(in).Subject; got != "[allotment list] Water butts" {
		t.Errorf("custom prefix = %q", got)
	}
	l.SubjectTag = ""
	in.List = l
	if got := BuildOutbound(in).Subject; got != "Water butts" {
		t.Errorf("no prefix = %q", got)
	}
}

func TestCleanTagDropsTypedBrackets(t *testing.T) {
	for in, want := range map[string]string{"[Club]": "Club", " Club ": "Club", "[[a b]]": "a b", "": "", "[]": "", "Club [x]": "Club [x]"} {
		if got := CleanTag(in); got != want {
			t.Errorf("CleanTag(%q) = %q, want %q", in, got, want)
		}
	}
}
