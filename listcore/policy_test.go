package listcore

import (
	"net/mail"
	"strings"
	"testing"
)

func testList() List { return NewList("council", "Council", "council@lists.example.org") }

func subOf(role Role, active bool, canPost *bool) *Subscriber {
	return &Subscriber{Member: Member{ID: 1}, Sub: Subscription{Role: role, Active: active, CanPost: canPost}}
}

func TestAuthorise(t *testing.T) {
	yes, no := true, false
	ok := Verdict{Aligned: true, Via: "dkim"}
	bad := Verdict{Reason: "unaligned"}
	withNM := func(p NonMemberPolicy) List { l := testList(); l.NonMemberPolicy = p; return l }
	withPP := func(p PostPolicy) List { l := testList(); l.PostPolicy = p; return l }
	for _, c := range []struct {
		name   string
		l      List
		sub    *Subscriber
		ambig  bool
		v      Verdict
		want   Disposition
		reason string
	}{
		{"nonmember reject", withNM(NonMemberReject), nil, false, ok, Rejected, ""},
		{"nonmember reject skips auth", withNM(NonMemberReject), nil, true, bad, Rejected, ""},
		{"nonmember hold", withNM(NonMemberHold), nil, false, ok, Held, "non_member"},
		{"nonmember accept aligned", withNM(NonMemberAccept), nil, false, ok, Accepted, ""},
		{"nonmember accept unaligned", withNM(NonMemberAccept), nil, false, bad, Held, "auth_failed"},
		{"inactive is nonmember", withNM(NonMemberReject), subOf(RoleMember, false, nil), false, ok, Rejected, ""},
		{"ambiguous from", testList(), subOf(RoleMember, true, nil), true, ok, Held, "ambiguous_from"},
		{"ambiguous owner", testList(), subOf(RoleOwner, true, nil), true, ok, Held, "ambiguous_from"},
		{"unaligned any_member", withPP(PostAnyMember), subOf(RoleMember, true, nil), false, bad, Held, "auth_failed"},
		{"unaligned approved", withPP(PostApprovedPosters), subOf(RoleMember, true, &yes), false, bad, Held, "auth_failed"},
		{"unaligned mods only owner", withPP(PostModeratorsOnly), subOf(RoleOwner, true, nil), false, bad, Held, "auth_failed"},
		{"unaligned moderator", testList(), subOf(RoleModerator, true, nil), false, bad, Held, "auth_failed"},
		{"member ok", testList(), subOf(RoleMember, true, nil), false, ok, Accepted, ""},
		{"approved needs canpost nil", withPP(PostApprovedPosters), subOf(RoleMember, true, nil), false, ok, Held, "not_permitted"},
		{"approved needs canpost false", withPP(PostApprovedPosters), subOf(RoleMember, true, &no), false, ok, Held, "not_permitted"},
		{"approved canpost", withPP(PostApprovedPosters), subOf(RoleMember, true, &yes), false, ok, Accepted, ""},
		{"approved moderator", withPP(PostApprovedPosters), subOf(RoleModerator, true, nil), false, ok, Accepted, ""},
		{"approved owner", withPP(PostApprovedPosters), subOf(RoleOwner, true, nil), false, ok, Accepted, ""},
		{"mods only member", withPP(PostModeratorsOnly), subOf(RoleMember, true, &yes), false, ok, Held, "not_permitted"},
		{"mods only moderator", withPP(PostModeratorsOnly), subOf(RoleModerator, true, nil), false, ok, Accepted, ""},
	} {
		got := Authorise(c.l, c.sub, c.ambig, c.v)
		if got.Disposition != c.want || got.Reason != c.reason {
			t.Errorf("%s: got %+v, want %s/%s", c.name, got, c.want, c.reason)
		}
	}
}

func TestIsLoop(t *testing.T) {
	l := testList()
	base := func() InboundMessage {
		return InboundMessage{
			EnvelopeFrom: "jane@members.example.org",
			From:         mail.Address{Address: "jane@members.example.org"},
			ContentType:  "text/plain",
		}
	}
	withH := func(n, v string) InboundMessage { m := base(); m.Headers = []Header{{n, v}}; return m }
	for name, m := range map[string]InboundMessage{
		"auto-submitted":        withH("Auto-Submitted", "auto-replied"),
		"x-autoreply":           withH("X-Autoreply", "yes"),
		"x-autorespond":         withH("x-autorespond", "1"),
		"precedence bulk":       withH("Precedence", "bulk"),
		"precedence junk":       withH("Precedence", "Junk"),
		"precedence list":       withH("Precedence", "list"),
		"precedence auto_reply": withH("Precedence", "auto_reply"),
		"own list-id":           withH("List-Id", "Council <council.lists.example.org>"),
		"empty envelope":        func() InboundMessage { m := base(); m.EnvelopeFrom = ""; return m }(),
		"null envelope":         func() InboundMessage { m := base(); m.EnvelopeFrom = "<>"; return m }(),
		"mailer-daemon":         func() InboundMessage { m := base(); m.EnvelopeFrom = "MAILER-DAEMON@x.example"; return m }(),
		"postmaster":            func() InboundMessage { m := base(); m.EnvelopeFrom = "postmaster@x.example"; return m }(),
		"multipart/report": func() InboundMessage {
			m := base()
			m.ContentType = "multipart/report; report-type=delivery-status"
			return m
		}(),
		"from is the list": func() InboundMessage { m := base(); m.From.Address = "Council@lists.example.org"; return m }(),
	} {
		if !IsLoop(l, m) {
			t.Errorf("%s: want loop", name)
		}
	}
	for name, m := range map[string]InboundMessage{
		"ordinary":                  base(),
		"auto-submitted no":         withH("Auto-Submitted", "no"),
		"auto-submitted no comment": withH("Auto-Submitted", "no (sent by a human)"),
		"other list-id":             withH("List-Id", "Other <other.lists.example.org>"),
		"normal precedence":         withH("Precedence", "first-class"),
	} {
		if IsLoop(l, m) {
			t.Errorf("%s: not a loop", name)
		}
	}
}

func TestCheckAttachments(t *testing.T) {
	l := testList()
	att := func(name string, size int) Attachment { return Attachment{Filename: name, Data: make([]byte, size)} }
	in := func(a ...Attachment) InboundMessage { return InboundMessage{Attachments: a} }
	if d := CheckAttachments(l, in(att("minutes.pdf", 1000))); d.Disposition != Accepted {
		t.Errorf("pdf: %+v", d)
	}
	if d := CheckAttachments(l, in(att("big.pdf", int(l.MaxAttachmentBytes)+1))); d.Disposition != Held || d.Reason != "attachment_too_large" {
		t.Errorf("big: %+v", d)
	}
	if d := CheckAttachments(l, in(att("a.pdf", int(l.MaxAttachmentBytes)/2+1), att("b.pdf", int(l.MaxAttachmentBytes)/2+1))); d.Reason != "attachment_too_large" {
		t.Errorf("sum over cap: %+v", d)
	}
	for _, ext := range strings.Fields(".svg .svgz .xhtml .xht .mht .mhtml .shtml .chm .cpl .pif .reg .sh .one .url .xll .xlam .dotm .exe .scr .bat .cmd .com .js .jse .vbs .vbe .wsf .hta .lnk .msi .jar .ps1 .iso .img .html .htm .docm .xlsm .pptm") {
		for _, name := range []string{"x" + ext, "X" + strings.ToUpper(ext), "x" + ext + ".", "x" + ext + " "} {
			if d := CheckAttachments(l, in(att(name, 10))); d.Disposition != Held || d.Reason != "blocked_attachment_type" {
				t.Errorf("%q: %+v", name, d)
			}
		}
	}
	for _, ct := range []string{"image/svg+xml", "text/html; charset=utf-8", "TEXT/HTML", "application/xhtml+xml", "message/rfc822"} {
		a := Attachment{Filename: "notes.dat", ContentType: ct, Data: []byte("x")}
		if d := CheckAttachments(l, in(a)); d.Disposition != Held || d.Reason != "blocked_attachment_type" {
			t.Errorf("declared %q: %+v", ct, d)
		}
	}
	inl := InboundMessage{Inline: []Attachment{att("a.png", int(l.MaxInlineBytes)/2+1), att("b.png", int(l.MaxInlineBytes)/2+1)}}
	if d := CheckAttachments(l, inl); d.Disposition != Held || d.Reason != "inline_too_large" {
		t.Errorf("inline: %+v", d)
	}
}

func TestLooksAutomatic(t *testing.T) {
	subj := func(s string) InboundMessage { return InboundMessage{Subject: s} }
	for _, s := range []string{
		"Automatic reply: Allotment gate code", "  AUTOMATIC REPLY: Re: rota", "Out of Office: back Monday",
		"Out of office autoreply", "Undeliverable: Water butts", "Delivery Status Notification (Failure)",
		"Mail delivery failed: returning message to sender", "Autoreply: thanks for your email",
	} {
		if !LooksAutomatic(subj(s)) {
			t.Errorf("%q: want automatic", s)
		}
	}
	for _, s := range []string{
		"", "Water butts", "Re: Out of office rota for the shed", "Re: Automatic reply: odd", "Is the automatic reply working?",
		"Delivery of the manure", "Our out of office day",
	} {
		if LooksAutomatic(subj(s)) {
			t.Errorf("%q: a person wrote this", s)
		}
	}
}
