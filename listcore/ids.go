package listcore

import (
	"path"
	"strings"
	"unicode"
)

// NormaliseMessageID returns the ID trimmed and wrapped in angle brackets.
// An empty ID stays empty.
func NormaliseMessageID(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "<")
	s = strings.TrimSuffix(s, ">")
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return "<" + s + ">"
}

// SafeFilename treats a filename as hostile: no directories, no control
// characters, no trailing dots or spaces; never empty.
func SafeFilename(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = strings.ReplaceAll(s, "\\", "/")
	s = path.Base(s)
	s = strings.TrimRight(s, ". ")
	s = strings.TrimLeft(s, " ")
	if s == "" || s == "." || s == "/" {
		return "attachment"
	}
	return s
}
