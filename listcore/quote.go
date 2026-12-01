package listcore

import (
	"regexp"
	"strings"
)

// Segment is a run of a message body. Quoted runs are earlier messages being
// replied to; the archive folds them and digests drop them.
type Segment struct {
	Text   string
	Quoted bool
}

var (
	// "On Mon, 1 Dec 2026 at 10:00, Sam <sam@x> wrote:" possibly wrapped over two lines.
	reWroteFull  = regexp.MustCompile(`(?i)^\s*(on|am|le|el)\b.{0,200}\b(wrote|schrieb|a écrit|escribió):\s*$`)
	reWroteStart = regexp.MustCompile(`(?i)^\s*(on|am|le|el)\b.{0,200},?\s*$`)
	reWroteEnd   = regexp.MustCompile(`(?i)\b(wrote|schrieb|a écrit|escribió):\s*$`)
	reOriginal   = regexp.MustCompile(`(?i)^\s*-{2,}\s*(original message|forwarded message|ursprüngliche nachricht)\s*-{2,}\s*$`)
	reOutlook    = regexp.MustCompile(`(?i)^\s*(from|von|de):\s+\S`)
	reOutlookKey = regexp.MustCompile(`(?i)^\s*(sent|date|gesendet|envoyé|enviado|to|an|à|subject|betreff|objet|asunto|cc):`)
	reUnderscore = regexp.MustCompile(`^\s*_{10,}\s*$`)
)

func isQuoteLine(l string) bool { return strings.HasPrefix(strings.TrimLeft(l, " \t"), ">") }

// SplitQuotes divides a plain-text body into original and quoted runs. It is
// a heuristic and always returns every byte of the input: joining the
// segments gives the text back, so nothing is ever lost by trimming.
func SplitQuotes(text string) []Segment {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.SplitAfter(text, "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	quoted := make([]bool, len(lines))
	trim := func(i int) string { return strings.TrimRight(lines[i], "\n") }

	// Everything from an "Original Message" separator on is quoted, unless the
	// separator sits after a signature delimiter (a signature is never quoted).
	for i := range lines {
		if reOriginal.MatchString(trim(i)) || reUnderscore.MatchString(trim(i)) && outlookHeaderFollows(lines, i+1) {
			for j := i; j < len(lines); j++ {
				quoted[j] = true
			}
			break
		}
	}
	// A bare Outlook header block ("From: ... Sent: ...") starts a quoted tail
	// when it has at least two header keys in a row.
	for i := range lines {
		if !quoted[i] && reOutlook.MatchString(trim(i)) && outlookHeaderFollows(lines, i+1) {
			for j := i; j < len(lines); j++ {
				quoted[j] = true
			}
			break
		}
	}
	// ">" runs, with blank lines between two quoted lines kept inside the run,
	// and the attribution line above a run.
	for i := 0; i < len(lines); i++ {
		if quoted[i] || !isQuoteLine(trim(i)) {
			continue
		}
		quoted[i] = true
		// attribution above
		if i > 0 && !quoted[i-1] && reWroteFull.MatchString(trim(i-1)) {
			quoted[i-1] = true
		} else if i > 1 && !quoted[i-1] && !quoted[i-2] && reWroteEnd.MatchString(trim(i-1)) && reWroteStart.MatchString(trim(i-2)) {
			quoted[i-1], quoted[i-2] = true, true
		}
	}
	for i := 1; i+1 < len(lines); i++ {
		if !quoted[i] && strings.TrimSpace(lines[i]) == "" && quoted[i-1] && isQuoteLine(trim(i+1)) {
			quoted[i] = true
		}
	}

	// Slice the text once per run: appending line by line is quadratic on a
	// long message.
	var out []Segment
	start := 0
	for i := range lines {
		if i > start && quoted[i] != quoted[start] {
			out = append(out, Segment{Text: strings.Join(lines[start:i], ""), Quoted: quoted[start]})
			start = i
		}
	}
	if len(lines) > 0 {
		out = append(out, Segment{Text: strings.Join(lines[start:], ""), Quoted: quoted[start]})
	}
	return out
}

func outlookHeaderFollows(lines []string, from int) bool {
	n := 0
	for i := from; i < len(lines) && i < from+8; i++ {
		l := strings.TrimRight(lines[i], "\n")
		if strings.TrimSpace(l) == "" {
			if n > 0 {
				break
			}
			continue
		}
		if reOutlookKey.MatchString(l) || reOutlook.MatchString(l) {
			n++
			continue
		}
		break
	}
	return n >= 2
}

// TrimmedMarker replaces a dropped quoted run in digests and trimmed live mail.
const TrimmedMarker = "[earlier messages hidden]"

// TrimQuotes removes quoted runs, leaving one marker line for each. A message
// that is nothing but quote keeps its text, so a reply is never emptied.
func TrimQuotes(text string) string {
	segs := SplitQuotes(text)
	var b strings.Builder
	keep := false
	for _, s := range segs {
		if !s.Quoted && strings.TrimSpace(s.Text) != "" {
			keep = true
		}
	}
	if !keep {
		return text
	}
	for _, s := range segs {
		if s.Quoted {
			if !strings.HasSuffix(b.String(), TrimmedMarker+"\n") {
				b.WriteString(TrimmedMarker + "\n")
			}
			continue
		}
		b.WriteString(s.Text)
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}
