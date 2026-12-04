package listcore_test

import (
	"strings"
	"testing"

	"github.com/grantstephens/parley/listcore"
)

func TestSlugifyMakesAShortLowercaseAddress(t *testing.T) {
	for in, want := range map[string]string{
		"Larkfield Allotment Society": "larkfield-allotment-society",
		"  The Club!  ":               "the-club",
		"Café & Co":                   "caf-co",
		"Allotments 2026":             "allotments-2026",
		"a---b":                       "a-b",
		"":                            "list",
		"???":                         "list",
		"Ünïcödé":                     "n-c-d",
	} {
		if got := listcore.Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
	long := listcore.Slugify(strings.Repeat("word ", 30))
	if len(long) > 40 || strings.HasSuffix(long, "-") {
		t.Errorf("long slug %q (%d)", long, len(long))
	}
}

func TestNewListFallsBackFromSlugToNameToParley(t *testing.T) {
	cases := []struct{ slug, name, wantSlug, wantName string }{
		{"club", "The Club", "club", "The Club"}, // both given
		{"", "The Club", "the-club", "The Club"}, // no slug: made from the name
		{"", "", "parley", "Parley"},             // no name either: Parley
		{"plots", "", "plots", "Parley"},         // a slug alone keeps the slug
		{"  ", "  ", "parley", "Parley"},         // blanks count as not set
	}
	for _, c := range cases {
		l := listcore.NewList(c.slug, c.name, "a@lists.example.org")
		if l.Slug != c.wantSlug || l.Name != c.wantName || l.SubjectTag != c.wantName {
			t.Errorf("NewList(%q, %q) = slug %q name %q prefix %q, want %q / %q", c.slug, c.name, l.Slug, l.Name, l.SubjectTag, c.wantSlug, c.wantName)
		}
	}
}
