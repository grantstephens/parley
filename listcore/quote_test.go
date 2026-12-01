package listcore

import (
	"strings"
	"testing"
	"time"
)

func join(segs []Segment) string {
	var b strings.Builder
	for _, s := range segs {
		b.WriteString(s.Text)
	}
	return b.String()
}

func TestSplitQuotesIsLossless(t *testing.T) {
	for _, in := range []string{
		"", "plain", "a\n> b\nc\n", "On Mon, Sam wrote:\n> hi\n\nreply", "x\r\n> y\r\n",
		"-----Original Message-----\nFrom: a\nSent: b\n\nold", "> only quote",
	} {
		if got := join(SplitQuotes(in)); got != strings.ReplaceAll(in, "\r\n", "\n") {
			t.Errorf("%q came back as %q", in, got)
		}
	}
}

func TestTrimQuotesGmailTopPost(t *testing.T) {
	in := "Yes, Tuesday works.\n\nOn Mon, 30 Nov 2026 at 10:00, Sam <sam@example.org> wrote:\n> Can we meet Tuesday?\n>\n> Sam\n"
	want := "Yes, Tuesday works.\n\n" + TrimmedMarker + "\n"
	if got := TrimQuotes(in); got != want {
		t.Errorf("got %q", got)
	}
}

func TestTrimQuotesWrappedAttribution(t *testing.T) {
	in := "Agreed.\n\nOn Mon, 30 Nov 2026 at 10:00, Sam Longname\n<sam@example.org> wrote:\n> hello\n"
	if got := TrimQuotes(in); strings.Contains(got, "hello") || strings.Contains(got, "wrote") || !strings.HasPrefix(got, "Agreed.") {
		t.Errorf("got %q", got)
	}
}

func TestTrimQuotesInterleavedKeepsAnswers(t *testing.T) {
	in := "> Are you coming?\nYes.\n> And bringing cake?\nNo.\n"
	got := TrimQuotes(in)
	if !strings.Contains(got, "Yes.") || !strings.Contains(got, "No.") || strings.Contains(got, "cake") {
		t.Errorf("got %q", got)
	}
	if strings.Count(got, TrimmedMarker) != 2 {
		t.Errorf("want a marker per run: %q", got)
	}
}

func TestTrimQuotesOutlookOriginalMessage(t *testing.T) {
	in := "Thanks, done.\n\n-----Original Message-----\nFrom: Sam\nSent: Monday\nTo: List\nSubject: Rota\n\nCan you cover Friday?\n"
	got := TrimQuotes(in)
	if got != "Thanks, done.\n\n"+TrimmedMarker+"\n" {
		t.Errorf("got %q", got)
	}
}

func TestTrimQuotesOutlookBareHeaderBlock(t *testing.T) {
	in := "Sounds good.\n\nFrom: Sam <sam@example.org>\nSent: Monday, 30 November 2026 10:00\nTo: The List\nSubject: Rota\n\nold text\n"
	if got := TrimQuotes(in); strings.Contains(got, "old text") || !strings.HasPrefix(got, "Sounds good.") {
		t.Errorf("got %q", got)
	}
}

func TestAFromLineAloneIsNotAQuote(t *testing.T) {
	in := "From: the committee, with thanks\nPlease read the minutes.\n"
	if got := TrimQuotes(in); got != in {
		t.Errorf("trimmed real text: %q", got)
	}
}

func TestAMessageThatIsAllQuoteIsKept(t *testing.T) {
	in := "> forwarded without comment\n"
	if got := TrimQuotes(in); got != in {
		t.Errorf("emptied a message: %q", got)
	}
}

func TestSignatureIsNeverQuoted(t *testing.T) {
	in := "Reply text\n\n-- \nSam Jones\nSecretary\n"
	if got := TrimQuotes(in); got != in {
		t.Errorf("signature trimmed: %q", got)
	}
}

func TestHugeQuotedBodiesSplitInLinearTime(t *testing.T) {
	body := strings.Repeat("> quoted line of text here\n", 80000) // about 2 MB; quadratic code took 13 s
	start := time.Now()
	SplitQuotes(body)
	TrimQuotes(body)
	if d := time.Since(start); d > 8*time.Second {
		t.Fatalf("2 MB of quotes took %v", d)
	}
}
