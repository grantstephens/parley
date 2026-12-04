package httpd

import (
	"fmt"
	"strings"
	"testing"
)

func TestInitialsAndAvatarColourFollowTheName(t *testing.T) {
	for in, want := range map[string]string{
		"Arthur Finch":                   "AF",
		"maya okafor":                    "MO",
		"Sam":                            "S",
		"Joan Mercer <joan@example.org>": "JM",
		"Mary Jane Watson":               "MW",
		"A member":                       "",
		"Former member":                  "",
		"":                               "",
		"   ":                            "",
		"Zoë":                            "Z",
	} {
		if got := initials(in); got != want {
			t.Errorf("initials(%q) = %q, want %q", in, got, want)
		}
	}
	// The same person is the same colour, wherever and however their name is cased.
	if avatarClass("Arthur Finch") != avatarClass("  arthur finch ") || avatarClass("Arthur Finch") != avatarClass("Arthur Finch <a@b.example>") {
		t.Error("a person's avatar colour changed with spacing, case or an address")
	}
	seen := map[string]bool{}
	for i := 0; i < 64; i++ {
		c := avatarClass(fmt.Sprintf("Member %d", i))
		if len(c) != 3 || c[:2] != "av" || c[2] < '0' || c[2] > '7' {
			t.Fatalf("avatar class %q is not one of av0..av7", c)
		}
		seen[c] = true
	}
	if len(seen) < 6 {
		t.Errorf("only %d of 8 avatar colours used across 64 names", len(seen))
	}
}

func TestPreviewTextIsTheOpeningWordsOnly(t *testing.T) {
	body := "Hi all,\n\nThe tap is fixed.\nThanks, Sam\n\nOn Tue, 3 Dec 2026, Ruth wrote:\n> old stuff\n> more old stuff\n-- \nSam\nManage: https://x.example/m/eyJ2IjoxfQ.sig\n"
	got := previewText(body, 180)
	if got != "Hi all, The tap is fixed. Thanks, Sam" {
		t.Errorf("preview = %q", got)
	}
	if got := previewText("> quoted only\n> more", 180); got != "" {
		t.Errorf("a post that is only a quote has no preview, got %q", got)
	}
	long := strings.Repeat("word ", 100)
	if got := previewText(long, 40); len([]rune(got)) > 41 || !strings.HasSuffix(got, "…") {
		t.Errorf("long preview not cut cleanly: %q", got)
	}
	if got := previewText("see https://club.example/u/eyJ2IjoxLCJwIjoidW5zdWIifQ.abc please", 180); strings.Contains(got, "eyJ") {
		t.Errorf("a bearer link reached a preview: %q", got)
	}
}

func TestIconsAreFixedMarkup(t *testing.T) {
	for name := range icons {
		got := string(icon(name))
		if !strings.HasPrefix(got, `<svg class="icon"`) || !strings.HasSuffix(got, "</svg>") || strings.Contains(got, "<script") {
			t.Errorf("icon %q renders %q", name, got)
		}
	}
	if icon("nonesuch") != "" || icon(`"><script>`) != "" {
		t.Error("an unknown icon name must render nothing")
	}
}
