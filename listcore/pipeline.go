package listcore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
)

// Pipeline wires the rules to a store and a provider. NewID returns only the
// unique local part of our Message-ID; the pipeline forms <{id}@{list domain}>.
type Pipeline struct {
	Store  Store
	Sender Sender
	Now    func() time.Time
	NewID  func() string
	Links  func(Subscriber) (unsubscribe, manage string)
	// Log receives operational events (send failures). Nil is silent.
	Log *slog.Logger

	// postMu makes the rate-limit check and the save one step, so concurrent
	// webhooks cannot slip past a limit together (single-process deployment).
	postMu sync.Mutex
}

type IngestResult struct {
	Disposition Disposition
	Reason      string
	MessageID   int64
	Queued      int
}

func (p *Pipeline) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// SynthesiseMessageID makes a Message-ID for mail that has none: a hash of
// the sender, subject, date, bodies and attachments. The same post redelivered
// gets the same ID and dedupes; different content does not collide.
func SynthesiseMessageID(in InboundMessage, domain string) string {
	h := sha256.New()
	date := ""
	for _, x := range in.Headers {
		if strings.EqualFold(x.Name, "Date") {
			date = x.Value
			break
		}
	}
	field := func(v string) { fmt.Fprintf(h, "%d:%s|", len(v), v) }
	for _, v := range []string{strings.ToLower(in.From.Address), in.Subject, date, in.Text, in.HTML} {
		field(v)
	}
	for _, set := range [][]Attachment{in.Attachments, in.Inline} {
		as := append([]Attachment(nil), set...)
		sort.SliceStable(as, func(i, j int) bool { return as[i].Filename < as[j].Filename })
		for _, a := range as {
			field(a.Filename)
			field(a.ContentID)
			fmt.Fprintf(h, "%d:", len(a.Data))
			h.Write(a.Data)
		}
		h.Write([]byte("#"))
	}
	return "<synth-" + hex.EncodeToString(h.Sum(nil)[:12]) + "@" + domain + ">"
}

func addrDomain(a string) string {
	if i := strings.LastIndexByte(a, '@'); i >= 0 {
		return strings.ToLower(a[i+1:])
	}
	return ""
}

// Ingest authorises, sanitises and stores one inbound post and queues its
// fan-out. It is idempotent on Message-ID.
func (p *Pipeline) Ingest(ctx context.Context, in InboundMessage) (IngestResult, error) {
	l, err := p.Store.ListByAddress(ctx, in.Recipient)
	if errors.Is(err, ErrNotFound) {
		return IngestResult{Disposition: Dropped, Reason: "unknown_list"}, nil
	}
	if err != nil {
		return IngestResult{}, err
	}
	if IsLoop(l, in) {
		return IngestResult{Disposition: Dropped, Reason: "loop"}, nil
	}

	// A blocked sender is dropped without a trace: no notice, no bounce.
	if denied, err := p.Store.IsDenied(ctx, l.ID, in.From.Address); err != nil {
		return IngestResult{}, err
	} else if denied {
		return IngestResult{Disposition: Dropped, Reason: "denied"}, nil
	}

	orig := NormaliseMessageID(in.MessageID)
	if orig == "" {
		orig = SynthesiseMessageID(in, l.Domain())
	}
	if _, err := p.Store.FindByMessageID(ctx, l.ID, orig); err == nil {
		return IngestResult{Disposition: Duplicate, Reason: "duplicate"}, nil
	} else if !errors.Is(err, ErrNotFound) {
		return IngestResult{}, err
	}

	var sub *Subscriber
	s, err := p.Store.Subscriber(ctx, l.ID, in.From.Address)
	switch {
	case err == nil:
		sub = &s
	case !errors.Is(err, ErrNotFound):
		return IngestResult{}, err
	}

	verdict := Verdict{Aligned: true, Via: "provider"}
	if !in.AuthVerified {
		verdict = EvaluateAlignment(ParseAuthResults(in.AuthResults), addrDomain(in.From.Address))
	}
	dec := Authorise(l, sub, in.AmbiguousFrom, verdict)
	if dec.Disposition == Rejected || dec.Disposition == Dropped {
		return IngestResult{Disposition: dec.Disposition, Reason: dec.Reason}, nil
	}
	// Run the attachment check for every post: a held post is stored too, and
	// must not keep a blocked file around for a moderator to approve.
	if att := CheckAttachments(l, in); dec.Disposition == Accepted {
		dec = att
	}
	// An autoresponder that sent no automation header: a person decides.
	if dec.Disposition == Accepted && LooksAutomatic(in) {
		dec = Decision{Held, "looks_automatic"}
	}
	var senderID int64
	if sub != nil {
		senderID = sub.Member.ID
	}
	p.postMu.Lock()
	defer p.postMu.Unlock()
	// New members' first posts wait for a moderator when the list asks for it.
	if dec.Disposition == Accepted && sub != nil && l.ModerateFirstN > 0 && !isStaff(sub.Sub.Role) {
		n, err := p.Store.CountAccepted(ctx, l.ID, senderID, time.Time{})
		if err != nil {
			return IngestResult{}, err
		}
		if n < l.ModerateFirstN {
			dec = Decision{Held, "first_posts"}
		}
	}
	if dec.Disposition == Accepted {
		since := p.now().Add(-time.Hour)
		var n int
		var err error
		if senderID != 0 {
			n, err = p.Store.CountAccepted(ctx, l.ID, senderID, since)
		} else {
			n, err = p.Store.CountAcceptedFrom(ctx, l.ID, in.From.Address, since)
		}
		if err != nil {
			return IngestResult{}, err
		}
		if n >= l.MaxPostsPerSenderPerHour {
			dec = Decision{Held, "rate_limited"}
		} else if n, err := p.Store.CountAccepted(ctx, l.ID, 0, since); err != nil {
			return IngestResult{}, err
		} else if n >= l.MaxPostsPerListPerHour {
			dec = Decision{Held, "rate_limited"}
		}
	}

	// Structural sanitising. Remote images are kept here: the list's current
	// policy is applied at send time.
	cids := map[string]bool{}
	var inline, attachments []Attachment
	inlineTotal := int64(0)
	for _, a := range in.Inline {
		inlineTotal += int64(len(a.Data))
	}
	for _, a := range in.Inline {
		// Over the cap: never decode (a decode bomb must not need approval to run).
		if inlineTotal > l.MaxInlineBytes || !SafeInline(a) {
			continue
		}
		clean, err := StripImageMetadata(a)
		if err != nil {
			continue
		}
		clean.Filename = SafeFilename(a.Filename)
		clean.ContentID = strings.Trim(strings.TrimSpace(a.ContentID), "<>")
		cids[clean.ContentID] = true
		inline = append(inline, clean)
	}
	for _, a := range in.Attachments {
		if IsBlockedAttachment(a) {
			continue
		}
		a.Filename = SafeFilename(a.Filename)
		attachments = append(attachments, a)
	}
	var html string
	if strings.TrimSpace(in.HTML) != "" {
		html = Sanitize(in.HTML, SanitizeOptions{RemoteImages: RemoteImagesAllow, InlineCIDs: cids})
	}
	text := in.Text
	if strings.TrimSpace(text) == "" && html != "" {
		text = PlainFromHTML(html)
	}
	text, html = ScrubLinks(text), ScrubLinks(html)

	// Thread: In-Reply-To, then References nearest-first.
	var parentID int64
	cands := []string{in.InReplyTo}
	for i := len(in.References) - 1; i >= 0; i-- {
		cands = append(cands, in.References[i])
	}
	for _, c := range cands {
		c = NormaliseMessageID(c)
		if c == "" {
			continue
		}
		m, err := p.Store.FindByMessageID(ctx, l.ID, c)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return IngestResult{}, err
		}
		// Recipients never saw a held post: thread to its nearest accepted ancestor.
		for m.Disposition != Accepted && m.ParentID != 0 {
			if m, err = p.Store.MessageByID(ctx, m.ParentID); err != nil {
				return IngestResult{}, err
			}
		}
		if m.Disposition == Accepted {
			parentID = m.ID
			break
		}
	}

	var recipients []int64
	if dec.Disposition == Accepted {
		subs, err := p.Store.ActiveSubscribers(ctx, l.ID)
		if err != nil {
			return IngestResult{}, err
		}
		for _, s := range subs {
			if s.Sub.Mode == ModeAll && s.Member.ID != senderID {
				recipients = append(recipients, s.Member.ID)
			}
		}
	}

	var kept []Header
	for _, h := range in.Headers {
		for _, ok := range HeaderAllowlist {
			if strings.EqualFold(h.Name, ok) {
				kept = append(kept, Header{Name: ok, Value: flatten(h.Value)})
			}
		}
	}
	msg := StoredMessage{Headers: kept,
		ListID: l.ID, ParentID: parentID, SenderMemberID: senderID,
		OriginalMessageID: orig, OurMessageID: "<" + p.NewID() + "@" + l.Domain() + ">",
		FromEmail: in.From.Address, FromName: flatten(in.From.Name), Subject: flatten(in.Subject),
		Text: text, HTML: html, Disposition: dec.Disposition, HoldReason: dec.Reason, Aligned: verdict.Aligned,
		Attachments: attachments, Inline: inline, ReceivedAt: p.now(),
	}
	id, created, err := p.Store.SaveMessage(ctx, msg, recipients)
	if err != nil {
		return IngestResult{}, err
	}
	if !created {
		return IngestResult{Disposition: Duplicate, Reason: "duplicate", MessageID: id}, nil
	}
	return IngestResult{Disposition: dec.Disposition, Reason: dec.Reason, MessageID: id, Queued: len(recipients)}, nil
}

// Deliver claims queued outbox items, renders one message per recipient and
// hands them to the provider. It returns how many sends the provider
// accepted. Duplicate prevention relies on the provider deduplicating by our
// deterministic send ID ("{messageID}-{memberID}").
func (p *Pipeline) Deliver(ctx context.Context, limit int) (int, error) {
	items, err := p.Store.ClaimOutbox(ctx, limit)
	if err != nil {
		return 0, err
	}
	var firstErr error
	note := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	ignoreLost := func(err error) error {
		if errors.Is(err, ErrLostLease) {
			return nil // another claim owns this item now
		}
		return err
	}
	fail := func(it OutboxItem, reason string) { note(ignoreLost(p.Store.FailOutbox(ctx, it, reason))) }

	var batch []OutboundMessage
	byID := map[string]OutboxItem{}
	cache := map[int64]*threadCtx{}
	for _, it := range items {
		out, skip, err := p.render(ctx, it, cache)
		switch {
		case err != nil:
			fail(it, err.Error())
		case skip:
			note(ignoreLost(p.Store.CompleteOutbox(ctx, it, "skipped:inactive")))
		default:
			batch = append(batch, out)
			byID[out.ID] = it
		}
	}
	// Send in small chunks and acknowledge each before the next: the provider
	// reports a message's real Message-ID within about a second, and a reply
	// can only be threaded once the outbox row holds the provider id.
	sent := 0
	for len(batch) > 0 {
		n := min(sendChunk, len(batch))
		chunk := batch[:n]
		batch = batch[n:]
		results := p.Sender.SendBatch(ctx, chunk)
		seen := map[string]bool{}
		for _, r := range results {
			it, ok := byID[r.ID]
			if !ok || seen[r.ID] {
				continue
			}
			seen[r.ID] = true
			if r.Err != nil {
				p.logSendFailure(it, r)
				if r.Permanent {
					note(ignoreLost(p.Store.AbandonOutbox(ctx, it, r.Err.Error())))
				} else {
					fail(it, r.Err.Error())
				}
				continue
			}
			if err := p.Store.CompleteOutbox(ctx, it, r.ProviderID); err != nil {
				note(ignoreLost(err))
				continue
			}
			sent++
		}
		for _, m := range chunk {
			if !seen[m.ID] {
				fail(byID[m.ID], "provider returned no result")
			}
		}
	}
	return sent, firstErr
}

// sendChunk is how many messages go to the provider before their outbox rows
// are acknowledged.
const sendChunk = 8

func (p *Pipeline) logSendFailure(it OutboxItem, r SendResult) {
	if p.Log == nil {
		return
	}
	p.Log.Warn("send failed", "outbox_id", it.ID, "attempt", it.Attempts, "permanent", r.Permanent, "err", r.Err.Error())
}

// threadCtx is what every recipient of one message shares; it is loaded once
// per Deliver call so large attachments are not re-read per recipient.
type threadCtx struct {
	msg StoredMessage
	l   List
	// ancestorIDs are the stored ids of the ancestors, oldest first, ending
	// with the parent; ancestorOurIDs are their Message-IDs as we minted them
	// (the fallback when a recipient's own copy ID is not known yet).
	ancestorIDs    []int64
	ancestorOurIDs []string
}

func (p *Pipeline) thread(ctx context.Context, id int64, cache map[int64]*threadCtx) (*threadCtx, error) {
	if t, ok := cache[id]; ok {
		return t, nil
	}
	msg, err := p.Store.MessageByID(ctx, id)
	if err != nil {
		return nil, err
	}
	l, err := p.Store.ListByID(ctx, msg.ListID)
	if err != nil {
		return nil, err
	}
	t := &threadCtx{msg: msg, l: l}
	if msg.ParentID != 0 {
		anc, err := p.Store.Ancestors(ctx, msg.ID)
		if err != nil {
			return nil, err
		}
		for _, a := range anc {
			t.ancestorIDs = append(t.ancestorIDs, a.ID)
			t.ancestorOurIDs = append(t.ancestorOurIDs, a.OurMessageID)
		}
	}
	cache[id] = t
	return t, nil
}

// render builds the outbound message for one outbox item. skip is true when
// the recipient is no longer an active subscriber.
func (p *Pipeline) render(ctx context.Context, it OutboxItem, cache map[int64]*threadCtx) (out OutboundMessage, skip bool, err error) {
	t, err := p.thread(ctx, it.MessageID, cache)
	if err != nil {
		return out, false, err
	}
	sub, err := p.Store.SubscriberByMemberID(ctx, t.l.ID, it.MemberID)
	if errors.Is(err, ErrNotFound) {
		return out, true, nil
	}
	if err != nil {
		return out, false, err
	}
	// Suppressed: delivery to this address has stopped (hard bounce, complaint).
	if !sub.Sub.Active || sub.Sub.Suppressed {
		return out, true, nil
	}
	// A non-member's self-chosen name is unverified, so they get the neutral label.
	var sender Member
	if t.msg.SenderMemberID != 0 {
		if sender, err = p.Store.MemberByID(ctx, t.msg.SenderMemberID); err != nil {
			return out, false, err
		}
	}
	if p.Links == nil {
		return out, false, errors.New("listcore: Pipeline.Links is not set; refusing to send without unsubscribe links")
	}
	// Thread against the IDs this recipient's mailbox actually holds: the
	// provider replaced our Message-ID, so our own IDs match nothing there.
	var chain []string
	if len(t.ancestorIDs) > 0 {
		mine, err := p.Store.MailboxMessageIDs(ctx, it.MemberID, t.ancestorIDs)
		if err != nil {
			return out, false, err
		}
		for i, id := range t.ancestorIDs {
			if m, ok := mine[id]; ok {
				chain = append(chain, m)
			} else {
				chain = append(chain, t.ancestorOurIDs[i])
			}
		}
	}
	in := RewriteInput{List: t.l, Msg: t.msg, Sender: sender, To: sub}
	if n := len(chain); n > 0 {
		in.ParentOurID, in.AncestorOurIDs = chain[n-1], chain[:n-1]
	}
	in.UnsubscribeURL, in.ManageURL = p.Links(sub)
	return BuildOutbound(in), false, nil
}
