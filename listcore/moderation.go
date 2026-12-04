package listcore

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"strings"
	"time"
)

// NoticeInterval is the most often moderators are emailed about held posts.
const NoticeInterval = time.Hour

// Moderator acts on held posts and tells moderators when there are some.
type Moderator struct {
	Store   Store
	Sender  Sender
	Now     func() time.Time
	BaseURL string
	Log     *slog.Logger
}

func (m *Moderator) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// Approve accepts a held post and queues it for every member who gets live
// mail, except its sender. It is one transaction in the store, so a crash
// cannot leave a post accepted and unsent.
func (m *Moderator) Approve(ctx context.Context, listID, messageID int64) error {
	msg, err := m.Store.MessageByID(ctx, messageID)
	if err != nil {
		return err
	}
	if msg.ListID != listID || msg.Disposition != Held {
		return ErrNotFound
	}
	subs, err := m.Store.ActiveSubscribers(ctx, listID)
	if err != nil {
		return err
	}
	var rcpt []int64
	for _, s := range subs {
		if s.Sub.Mode == ModeAll && s.Member.ID != msg.SenderMemberID {
			rcpt = append(rcpt, s.Member.ID)
		}
	}
	return m.Store.ReleaseHeld(ctx, messageID, rcpt)
}

// Reject deletes a held post. Nobody is told: replying to a forged From
// address would send backscatter to a third party.
func (m *Moderator) Reject(ctx context.Context, listID, messageID int64) error {
	msg, err := m.Store.MessageByID(ctx, messageID)
	if err != nil {
		return err
	}
	if msg.ListID != listID {
		return ErrNotFound
	}
	return m.Store.DeleteHeld(ctx, messageID)
}

// ErrCannotBlock: the held post's sender was never verified.
var ErrCannotBlock = errors.New("listcore: this sender was not verified, so blocking the address could block someone else")

// Block denies the sender from now on and deletes everything of theirs that
// is still held.
func (m *Moderator) Block(ctx context.Context, listID, messageID int64) error {
	msg, err := m.Store.MessageByID(ctx, messageID)
	if err != nil {
		return err
	}
	if msg.ListID != listID || msg.Disposition != Held || msg.FromEmail == "" {
		return ErrNotFound
	}
	// A post whose sender was not verified may be a forgery in a real member's
	// name; blocking its From address would silence that member.
	if msg.HoldReason == "auth_failed" || msg.HoldReason == "ambiguous_from" || !msg.Aligned {
		return ErrCannotBlock
	}
	if err := m.Store.DenySender(ctx, listID, msg.FromEmail); err != nil {
		return err
	}
	held, err := m.Store.HeldMessages(ctx, listID)
	if err != nil {
		return err
	}
	for _, h := range held {
		if strings.EqualFold(h.FromEmail, msg.FromEmail) {
			if err := m.Store.DeleteHeld(ctx, h.ID); err != nil && !errors.Is(err, ErrNotFound) {
				return err
			}
		}
	}
	return nil
}

// Purge deletes held posts older than each list's HeldDays.
func (m *Moderator) Purge(ctx context.Context) (int, error) {
	lists, err := m.Store.Lists(ctx)
	if err != nil {
		return 0, err
	}
	total := 0
	for _, l := range lists {
		if l.HeldDays <= 0 {
			continue
		}
		n, err := m.Store.PurgeHeld(ctx, l.ID, m.now().AddDate(0, 0, -l.HeldDays))
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// Notify emails the moderators and owners of any list that has gained held
// posts since the last notice, at most once an hour per list.
func (m *Moderator) Notify(ctx context.Context) (int, error) {
	lists, err := m.Store.Lists(ctx)
	if err != nil {
		return 0, err
	}
	now := m.now()
	notices := 0
	for _, l := range lists {
		if !l.LastModNotice.IsZero() && now.Sub(l.LastModNotice) < NoticeInterval {
			continue
		}
		n, err := m.Store.CountHeldSince(ctx, l.ID, l.LastModNotice)
		if err != nil {
			return notices, err
		}
		if n == 0 {
			continue
		}
		held, err := m.Store.HeldMessages(ctx, l.ID)
		if err != nil {
			return notices, err
		}
		total := len(held)
		subs, err := m.Store.ActiveSubscribers(ctx, l.ID)
		if err != nil {
			return notices, err
		}
		var msgs []OutboundMessage
		for _, s := range subs {
			if isStaff(s.Sub.Role) {
				msgs = append(msgs, m.noticeMail(l, s.Member, total, now))
			}
		}
		if len(msgs) == 0 {
			continue
		}
		// The send IDs are stable until a notice is recorded, so a retry after
		// a partial failure cannot mail anyone twice. One success is enough to
		// close the hour: a permanently bad address must not make everyone
		// else's notices repeat every minute.
		ok := 0
		for _, r := range m.Sender.SendBatch(ctx, msgs) {
			if r.Err == nil {
				ok++
			} else if m.Log != nil {
				m.Log.Warn("moderator notice failed", "list", l.Slug, "err", r.Err.Error())
			}
		}
		if ok == 0 {
			continue
		}
		if err := m.Store.SetModNotice(ctx, l.ID, now); err != nil {
			return notices, err
		}
		notices++
	}
	return notices, nil
}

func (m *Moderator) noticeMail(l List, to Member, n int, now time.Time) OutboundMessage {
	id := fmt.Sprintf("modnotice-%d-%d-%d", l.ID, to.ID, l.LastModNotice.Unix())
	link := strings.TrimRight(m.BaseURL, "/") + "/admin/" + l.Slug + "/moderation"
	var b strings.Builder
	fmt.Fprintf(&b, "%d post%s waiting for a moderator on %s.\n\nReview %s: %s\n\n", n, plural(n), flatten(l.Name), pronoun(n), link)
	b.WriteString("You get at most one of these an hour. Nobody has been told their post is held.\n\n-- \nPowered by parley: " + ProductURL + "\n")
	return WithHTML(OutboundMessage{
		ID:        id,
		To:        mail.Address{Address: to.Email},
		From:      mail.Address{Name: flatten(l.Name), Address: l.Address},
		Subject:   fmt.Sprintf("%d held post%s on %s", n, plural(n), flatten(l.Name)),
		MessageID: "<" + id + "@" + l.Domain() + ">",
		Text:      b.String(),
		Headers:   []Header{{Name: "Auto-Submitted", Value: "auto-generated"}, {Name: "X-Auto-Response-Suppress", Value: "OOF, AutoReply"}},
	}, map[string]string{link: "Open the moderation queue"})
}

func pronoun(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}
