package listcore

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/mail"
	"strings"
	"sync"
	"time"
)

// LastSlot is the most recent moment a digest of this kind was due, in the
// list's own timezone: today (or yesterday) at DigestHour for daily, and the
// latest DigestWeekday at DigestHour for weekly. It is computed from local
// clock time each call, so a clock change moves nothing by an hour.
func LastSlot(l List, mode DeliveryMode, now time.Time) time.Time {
	loc := l.Location()
	local := now.In(loc)
	slot := time.Date(local.Year(), local.Month(), local.Day(), l.DigestHour, 0, 0, 0, loc)
	if mode == ModeWeekly {
		back := (int(local.Weekday()) - l.DigestWeekday + 7) % 7
		slot = time.Date(local.Year(), local.Month(), local.Day()-back, l.DigestHour, 0, 0, 0, loc)
		if slot.After(now) {
			slot = time.Date(slot.Year(), slot.Month(), slot.Day()-7, l.DigestHour, 0, 0, 0, loc)
		}
		return slot
	}
	if slot.After(now) {
		slot = time.Date(local.Year(), local.Month(), local.Day()-1, l.DigestHour, 0, 0, 0, loc)
	}
	return slot
}

// DigestInput is one recipient's digest.
type DigestInput struct {
	List       List
	To         Subscriber
	Msgs       []StoredMessage
	Senders    map[int64]Member
	Mode       DeliveryMode
	At         time.Time
	ArchiveURL string // base of the list's archive, "" when there is none
	UnsubURL   string
	ManageURL  string
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}

// BuildDigest renders one digest: a numbered index first, then each message
// with its quoted replies hidden (the original is always in the archive).
func BuildDigest(in DigestInput) OutboundMessage {
	l := in.List
	loc := l.Location()
	kind := "Daily digest"
	if in.Mode == ModeWeekly {
		kind = "Weekly digest"
	}
	label := func(m StoredMessage) string {
		if m.SenderMemberID != 0 {
			if mem, ok := in.Senders[m.SenderMemberID]; ok {
				return DisplayLabel(mem)
			}
		}
		return neutralLabel
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s, %s\n%d message%s\n\nIN THIS DIGEST\n", flatten(l.Name), kind, in.At.In(loc).Format("2 January 2006"), len(in.Msgs), plural(len(in.Msgs)))
	for i, m := range in.Msgs {
		fmt.Fprintf(&b, "%d. %s (%s)\n", i+1, flatten(m.Subject), label(m))
	}
	for i, m := range in.Msgs {
		fmt.Fprintf(&b, "\n----------------------------------------\n[%d] %s\nFrom: %s", i+1, flatten(m.Subject), label(m))
		if mem, ok := in.Senders[m.SenderMemberID]; ok && mem.ShowAddress {
			fmt.Fprintf(&b, " <%s>", mem.Email)
		}
		fmt.Fprintf(&b, "\nDate: %s\n\n", m.ReceivedAt.In(loc).Format("Mon 2 Jan 2006, 15:04"))
		body := m.Text
		if strings.TrimSpace(body) == "" && m.HTML != "" {
			body = PlainFromHTML(m.HTML)
		}
		body = ScrubLinks(body)
		b.WriteString(strings.TrimRight(TrimQuotes(body), "\n") + "\n")
		for _, a := range m.Attachments {
			fmt.Fprintf(&b, "\nAttachment: %s (%s)", SafeFilename(a.Filename), humanSize(a.Size))
		}
		if len(m.Attachments) > 0 {
			b.WriteString("\n")
		}
		if in.ArchiveURL != "" {
			fmt.Fprintf(&b, "\nRead the whole conversation: %s/%d\n", in.ArchiveURL, m.ID)
		}
	}
	footText, footHTML := mailFooter([]string{flatten(l.Name)}, []footerLink{
		{"Change how you get these emails", in.ManageURL},
		{"Unsubscribe", in.UnsubURL},
	})
	b.WriteString(footText)

	last := in.Msgs[len(in.Msgs)-1].Seq
	id := fmt.Sprintf("digest-%d-%d-%d", l.ID, in.To.Member.ID, last)
	return OutboundMessage{
		ID:        id,
		To:        mail.Address{Address: in.To.Member.Email},
		From:      mail.Address{Name: flatten(l.Name), Address: l.Address},
		ReplyTo:   mail.Address{Address: l.Address},
		Subject:   applyTag(fmt.Sprintf("%s: %d message%s, %s", kind, len(in.Msgs), plural(len(in.Msgs)), in.At.In(loc).Format("2 Jan")), l.SubjectTag),
		MessageID: "<" + id + "@" + l.Domain() + ">",
		Text:      b.String(),
		HTML:      digestHTML(in, kind, label) + footHTML,
		Headers: []Header{
			{"List-Id", flatten(l.Name) + " <" + ListIDValue(l) + ">"},
			{"List-Post", "<mailto:" + l.Address + ">"},
			{"List-Unsubscribe", "<" + in.UnsubURL + ">"},
			{"List-Unsubscribe-Post", "List-Unsubscribe=One-Click"},
			{"Precedence", "list"},
			{"X-Auto-Response-Suppress", "OOF, AutoReply"},
		},
	}
}

// digestHTML is the HTML form of a digest: the same index and messages as the
// text, with "Read the whole conversation" as a link.
func digestHTML(in DigestInput, kind string, label func(StoredMessage) string) string {
	l := in.List
	loc := l.Location()
	var b strings.Builder
	esc := html.EscapeString
	fmt.Fprintf(&b, "<p><strong>%s: %s, %s</strong><br>%d message%s</p>", esc(flatten(l.Name)), kind, in.At.In(loc).Format("2 January 2006"), len(in.Msgs), plural(len(in.Msgs)))
	b.WriteString("<p><strong>In this digest</strong></p><ol>")
	for _, m := range in.Msgs {
		fmt.Fprintf(&b, "<li>%s (%s)</li>", esc(flatten(m.Subject)), esc(label(m)))
	}
	b.WriteString("</ol>")
	for _, m := range in.Msgs {
		b.WriteString(`<hr style="` + ruleStyle + `">`)
		fmt.Fprintf(&b, "<p><strong>%s</strong><br>From: %s", esc(flatten(m.Subject)), esc(label(m)))
		if mem, ok := in.Senders[m.SenderMemberID]; ok && mem.ShowAddress {
			fmt.Fprintf(&b, " &lt;%s&gt;", esc(mem.Email))
		}
		fmt.Fprintf(&b, "<br>Date: %s</p>", esc(m.ReceivedAt.In(loc).Format("Mon 2 Jan 2006, 15:04")))
		body := m.Text
		if strings.TrimSpace(body) == "" && m.HTML != "" {
			body = PlainFromHTML(m.HTML)
		}
		b.WriteString(PlainToHTML(TrimQuotes(ScrubLinks(body))))
		for _, a := range m.Attachments {
			fmt.Fprintf(&b, "<p>Attachment: %s (%s)</p>", esc(SafeFilename(a.Filename)), esc(humanSize(a.Size)))
		}
		if in.ArchiveURL != "" {
			fmt.Fprintf(&b, `<p><a href="%s/%d"%s>Read the whole conversation</a></p>`, esc(in.ArchiveURL), m.ID, linkRel)
		}
	}
	return b.String()
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// Digester sends the scheduled digests. Each member's cursor moves only after
// a successful send and the send ID names the last message included, so a
// retry cannot double-send and switching mode mid-week loses nothing.
type Digester struct {
	Store   Store
	Sender  Sender
	Links   func(Subscriber) (unsubscribe, manage string)
	Now     func() time.Time
	BaseURL string
	Log     *slog.Logger

	// mu keeps the scheduled run and the admin's "send now" from reading the
	// same cursor at once and sending overlapping digests.
	mu sync.Mutex
}

func (d *Digester) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d *Digester) warn(msg string, args ...any) {
	if d.Log != nil {
		d.Log.Warn(msg, args...)
	}
}

// Run sends every digest that has come due since the last run. It returns
// how many digests the provider accepted.
func (d *Digester) Run(ctx context.Context) (int, error) {
	lists, err := d.Store.Lists(ctx)
	if err != nil {
		return 0, err
	}
	now := d.now()
	sent := 0
	var firstErr error
	for _, l := range lists {
		for _, mode := range []DeliveryMode{ModeDaily, ModeWeekly} {
			n, err := d.runList(ctx, l, mode, LastSlot(l, mode, now))
			sent += n
			if err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return sent, firstErr
}

// SendNow sends the pending digests of one list immediately (the admin's
// "send now" button), including posts that arrived since the last slot.
func (d *Digester) SendNow(ctx context.Context, listID int64) (int, error) {
	l, err := d.Store.ListByID(ctx, listID)
	if err != nil {
		return 0, err
	}
	sent := 0
	for _, mode := range []DeliveryMode{ModeDaily, ModeWeekly} {
		n, err := d.runList(ctx, l, mode, d.now())
		sent += n
		if err != nil {
			return sent, err
		}
	}
	return sent, nil
}

func (d *Digester) runList(ctx context.Context, l List, mode DeliveryMode, upTo time.Time) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.Links == nil {
		return 0, errors.New("listcore: Digester.Links is not set; refusing to send without unsubscribe links")
	}
	subs, err := d.Store.ActiveSubscribers(ctx, l.ID)
	if err != nil {
		return 0, err
	}
	byCursor := map[int64][]StoredMessage{}
	senders := map[int64]Member{}
	var batch []OutboundMessage
	cursors := map[string]int64{} // send ID -> last message id
	members := map[string]int64{}
	for _, s := range subs {
		if s.Sub.Mode != mode {
			continue
		}
		msgs, ok := byCursor[s.Sub.DigestCursor]
		if !ok {
			if msgs, err = d.Store.MessagesAfter(ctx, l.ID, s.Sub.DigestCursor, upTo); err != nil {
				return 0, err
			}
			byCursor[s.Sub.DigestCursor] = msgs
		}
		// A member never gets their own post back, in a digest as in live mail.
		var mine []StoredMessage
		for _, m := range msgs {
			if m.SenderMemberID != s.Member.ID {
				mine = append(mine, m)
			}
		}
		if len(mine) == 0 {
			// Nothing to send, but skip past what they posted so it is not re-read forever.
			if len(msgs) > 0 {
				if err := d.Store.AdvanceDigest(ctx, l.ID, s.Member.ID, msgs[len(msgs)-1].Seq); err != nil {
					return 0, err
				}
			}
			continue
		}
		for _, m := range mine {
			if m.SenderMemberID != 0 {
				if _, ok := senders[m.SenderMemberID]; !ok {
					if senders[m.SenderMemberID], err = d.Store.MemberByID(ctx, m.SenderMemberID); err != nil && !errors.Is(err, ErrNotFound) {
						return 0, err
					}
				}
			}
		}
		unsub, manage := d.Links(s)
		out := BuildDigest(DigestInput{List: l, To: s, Msgs: mine, Senders: senders, Mode: mode, At: upTo,
			ArchiveURL: strings.TrimRight(d.BaseURL, "/") + "/lists/" + l.Slug + "/archive", UnsubURL: unsub, ManageURL: manage})
		batch = append(batch, out)
		// The cursor advances to the end of everything read, including the
		// member's own posts, which were skipped.
		cursors[out.ID] = msgs[len(msgs)-1].Seq
		members[out.ID] = s.Member.ID
	}
	sent := 0
	for len(batch) > 0 {
		n := min(sendChunk, len(batch))
		chunk := batch[:n]
		batch = batch[n:]
		for _, r := range d.Sender.SendBatch(ctx, chunk) {
			if r.Err != nil {
				d.warn("digest send failed", "list", l.Slug, "id", r.ID, "err", r.Err.Error())
				continue
			}
			if err := d.Store.AdvanceDigest(ctx, l.ID, members[r.ID], cursors[r.ID]); err != nil {
				return sent, err
			}
			sent++
		}
	}
	return sent, nil
}
