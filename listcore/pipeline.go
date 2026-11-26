package listcore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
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

func synthesiseMessageID(domain string) string {
	var b [12]byte
	rand.Read(b[:])
	return "<synth-" + hex.EncodeToString(b[:]) + "@" + domain + ">"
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

	orig := NormaliseMessageID(in.MessageID)
	if orig == "" {
		orig = synthesiseMessageID(l.Domain())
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

	verdict := EvaluateAlignment(ParseAuthResults(in.AuthResults), addrDomain(in.From.Address))
	dec := Authorise(l, sub, in.AmbiguousFrom, verdict)
	if dec.Disposition == Rejected || dec.Disposition == Dropped {
		return IngestResult{Disposition: dec.Disposition, Reason: dec.Reason}, nil
	}
	if dec.Disposition == Accepted {
		dec = CheckAttachments(l, in)
	}
	var senderID int64
	if sub != nil {
		senderID = sub.Member.ID
	}
	if dec.Disposition == Accepted {
		since := p.now().Add(-time.Hour)
		if n, err := p.Store.CountAccepted(ctx, l.ID, senderID, since); err != nil {
			return IngestResult{}, err
		} else if senderID != 0 && n >= l.MaxPostsPerSenderPerHour {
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
	for _, a := range in.Inline {
		if !SafeInline(a) {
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
		if m, err := p.Store.FindByMessageID(ctx, l.ID, c); err == nil {
			parentID = m.ID
			break
		} else if !errors.Is(err, ErrNotFound) {
			return IngestResult{}, err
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

	msg := StoredMessage{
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
