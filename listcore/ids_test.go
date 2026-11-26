package listcore

import "testing"

func TestNormaliseMessageID(t *testing.T) {
	for in, want := range map[string]string{
		" abc@x ": "<abc@x>",
		"<abc@x>": "<abc@x>",
		"":        "",
	} {
		if got := NormaliseMessageID(in); got != want {
			t.Errorf("NormaliseMessageID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSafeFilename(t *testing.T) {
	for in, want := range map[string]string{
		"../../etc/passwd": "passwd",
		"a\x00b.pdf":       "ab.pdf",
		"report.pdf. ":     "report.pdf",
		"":                 "attachment",
	} {
		if got := SafeFilename(in); got != want {
			t.Errorf("SafeFilename(%q) = %q, want %q", in, got, want)
		}
	}
}
