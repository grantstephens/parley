package listcore

import (
	"context"
	"fmt"
	"net/mail"
	"strings"
	"time"
)

// ApprovalAlertInterval is the least time between two alerts that people are
// waiting for approval, so a run of sign-ups is one email an hour.
const ApprovalAlertInterval = time.Hour

func approvalAlertKey(l List) string { return "approval_alert_at:" + l.Slug }

// NotifyApprovals tells each list's organisers (owners and moderators) when
// people have asked to join since the last alert and are waiting for approval.
// Without it a request sits unseen until someone happens to open Members. It
// returns how many alerts it sent.
func (a *Admin) NotifyApprovals(ctx context.Context) (int, error) {
	lists, err := a.Store.Lists(ctx)
	if err != nil {
		return 0, err
	}
	now := a.now()
	sent := 0
	for _, l := range lists {
		last, err := a.Store.InstanceTime(ctx, approvalAlertKey(l))
		if err != nil {
			return sent, err
		}
		if !last.IsZero() && now.Sub(last) < ApprovalAlertInterval {
			continue
		}
		total, fresh, err := a.Store.CountAwaitingApproval(ctx, l.ID, last)
		if err != nil {
			return sent, err
		}
		if fresh == 0 {
			continue
		}
		subs, err := a.Store.ActiveSubscribers(ctx, l.ID)
		if err != nil {
			return sent, err
		}
		var msgs []OutboundMessage
		for _, s := range subs {
			if isStaff(s.Sub.Role) {
				msgs = append(msgs, a.approvalAlertMail(l, s.Member, total, now))
			}
		}
		if len(msgs) == 0 {
			continue
		}
		// Stable send IDs until the alert is recorded: a retry after a partial
		// failure cannot mail anyone twice, and one success closes the hour.
		ok := 0
		for _, r := range a.Sender.SendBatch(ctx, msgs) {
			if r.Err == nil {
				ok++
			} else if a.Log != nil {
				a.Log.Warn("approval alert failed", "list", l.Slug, "err", r.Err.Error())
			}
		}
		if ok == 0 {
			continue
		}
		if err := a.Store.SetInstanceTime(ctx, approvalAlertKey(l), now); err != nil {
			return sent, err
		}
		sent++
	}
	return sent, nil
}

func (a *Admin) approvalAlertMail(l List, to Member, total int, now time.Time) OutboundMessage {
	id := fmt.Sprintf("approvalalert-%d-%d-%d", l.ID, to.ID, now.Unix()/int64(ApprovalAlertInterval/time.Second))
	link := strings.TrimRight(a.BaseURL, "/") + "/admin/" + l.Slug + "/members"
	who := "1 person is"
	if total != 1 {
		who = fmt.Sprintf("%d people are", total)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s waiting for approval to join %s.\n\n", who, flatten(l.Name))
	fmt.Fprintf(&b, "Review them under Members (the people waiting are at the top): %s\n\n", link)
	fmt.Fprintf(&b, "You get at most one of these an hour.\n\n-- \nPowered by parley: %s\n", ProductURL)
	return WithHTML(OutboundMessage{
		ID: id, To: mail.Address{Address: to.Email}, From: mail.Address{Name: flatten(l.Name), Address: l.Address},
		Subject: "Waiting for approval: " + flatten(l.Name), MessageID: "<" + id + "@" + l.Domain() + ">",
		Text: b.String(), Headers: []Header{{Name: "Auto-Submitted", Value: "auto-generated"}, {Name: "X-Auto-Response-Suppress", Value: "OOF, AutoReply"}},
	}, map[string]string{link: "Review who is waiting"})
}
