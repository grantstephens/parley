package listcore

import (
	"context"
	"fmt"
	"net/mail"
	"strings"
	"time"
)

// DeliveryReport is how list email is getting out, from the outbox: what is
// waiting, when the last post went, and what Parley has given up on. It covers
// copies of posts to members; sign-in links, confirmations and digests are sent
// directly and are not in it.
type DeliveryReport struct {
	// Waiting counts copies still to be sent, of which Retrying have already
	// failed at least once. OldestWaiting is when the oldest waiting post
	// arrived (zero when nothing waits).
	Waiting, Retrying int
	OldestWaiting     time.Time
	// LastSent is when a copy last went out (zero if none has since the
	// delivery check began recording it).
	LastSent time.Time
	// FailedRecent counts copies given up on in the window asked for, and
	// Failures groups them by post, newest first.
	FailedRecent int
	Failures     []DeliveryFailure
}

// DeliveryFailure is one post whose copies could not be delivered.
type DeliveryFailure struct {
	MessageID int64
	Subject   string
	// Copies is how many members' copies failed; Attempts the most tries any
	// of them had.
	Copies, Attempts int
	LastError        string
	At               time.Time
}

// DeliveryHint turns a provider's error into what to do about it. The text is
// a pointer, not a diagnosis: it says what is the usual cause.
func DeliveryHint(lastError string) string {
	e := strings.ToLower(lastError)
	switch {
	case strings.Contains(e, "quota") || strings.Contains(e, "rate_limit") || strings.Contains(e, "daily") || strings.Contains(e, "monthly"):
		return "Resend's sending limit was reached. The free plan allows 100 emails a day; wait for it to reset or move to a paid plan, then use Try again."
	case strings.Contains(e, "401") || strings.Contains(e, "403") || strings.Contains(e, "api key") || strings.Contains(e, "unauthor") || strings.Contains(e, "restricted"):
		return "Resend refused the API key. Check RESEND_API_KEY is current and has Full access, then use Try again."
	case strings.Contains(e, "domain") || strings.Contains(e, "not verified") || strings.Contains(e, "verify"):
		return "Resend says the sending domain isn't verified. Check the domain under Domains in Resend, then use Try again."
	case strings.Contains(e, "lease expired"):
		return "The server stopped while sending, repeatedly. Check the container is healthy, then use Try again."
	}
	return "Check the error above and Resend's dashboard. When it is fixed, use Try again."
}

// DeliveryAlertInterval is the least time between two alerts about failed
// deliveries for a list, so a long outage is one email a few times a day.
const DeliveryAlertInterval = 6 * time.Hour

func deliveryAlertKey(l List) string { return "delivery_alert_at:" + l.Slug }

// NotifyDeliveryProblems tells each list's owners when copies of posts have
// failed for good since the last alert, at most every DeliveryAlertInterval.
// It returns how many alerts it sent.
func (a *Admin) NotifyDeliveryProblems(ctx context.Context) (int, error) {
	lists, err := a.Store.Lists(ctx)
	if err != nil {
		return 0, err
	}
	now := a.now()
	sent := 0
	for _, l := range lists {
		last, err := a.Store.InstanceTime(ctx, deliveryAlertKey(l))
		if err != nil {
			return sent, err
		}
		if !last.IsZero() && now.Sub(last) < DeliveryAlertInterval {
			continue
		}
		since := last
		if since.IsZero() {
			since = now.Add(-24 * time.Hour)
		}
		n, err := a.Store.CountFailedSince(ctx, l.ID, since)
		if err != nil {
			return sent, err
		}
		if n == 0 {
			continue
		}
		subs, err := a.Store.ActiveSubscribers(ctx, l.ID)
		if err != nil {
			return sent, err
		}
		var msgs []OutboundMessage
		for _, s := range subs {
			if s.Sub.Role == RoleOwner {
				msgs = append(msgs, a.deliveryAlertMail(l, s.Member, n, now))
			}
		}
		if len(msgs) == 0 {
			continue
		}
		ok := 0
		for _, r := range a.Sender.SendBatch(ctx, msgs) {
			if r.Err == nil {
				ok++
			} else if a.Log != nil {
				a.Log.Warn("delivery alert failed", "list", l.Slug, "err", r.Err.Error())
			}
		}
		if ok == 0 {
			continue
		}
		if err := a.Store.SetInstanceTime(ctx, deliveryAlertKey(l), now); err != nil {
			return sent, err
		}
		sent++
	}
	return sent, nil
}

func (a *Admin) deliveryAlertMail(l List, to Member, n int, now time.Time) OutboundMessage {
	id := fmt.Sprintf("deliveryalert-%d-%d-%d", l.ID, to.ID, now.Unix()/int64(DeliveryAlertInterval/time.Second))
	link := strings.TrimRight(a.BaseURL, "/") + "/admin/" + l.Slug + "/dns#delivery"
	var b strings.Builder
	copies := "copy of a post"
	if n != 1 {
		copies = fmt.Sprintf("%d copies of posts", n)
	} else {
		copies = "1 copy of a post"
	}
	fmt.Fprintf(&b, "Parley could not deliver %s to members of %s, and has stopped trying.\n\n", copies, flatten(l.Name))
	b.WriteString("The usual causes are Resend's daily sending limit (the free plan allows 100 emails a day), or an API key or domain that has stopped working.\n\n")
	fmt.Fprintf(&b, "See what failed and try again: %s\n\n", link)
	fmt.Fprintf(&b, "You get at most one of these every %d hours.\n\n-- \nPowered by parley: %s\n", int(DeliveryAlertInterval/time.Hour), ProductURL)
	return WithHTML(OutboundMessage{
		ID: id, To: mail.Address{Address: to.Email}, From: mail.Address{Name: flatten(l.Name), Address: l.Address},
		Subject: "Some list email could not be delivered: " + flatten(l.Name), MessageID: "<" + id + "@" + l.Domain() + ">",
		Text: b.String(), Headers: []Header{{Name: "Auto-Submitted", Value: "auto-generated"}, {Name: "X-Auto-Response-Suppress", Value: "OOF, AutoReply"}},
	}, map[string]string{link: "Open the delivery check"})
}

// DeliveryWindow is how far back the delivery check looks for failures.
const DeliveryWindow = 7 * 24 * time.Hour

// StaleQueue is how long a post can wait before the check calls it stuck.
const StaleQueue = 15 * time.Minute

func countOf(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// CheckDelivery turns the outbox report into checklist lines for the Email
// setup page: the same OK / Check / Missing language as the DNS checks.
func CheckDelivery(r DeliveryReport, now time.Time) []DNSItem {
	waiting := DNSItem{Name: "Waiting to send", Status: DNSOK, Detail: "Nothing is waiting."}
	if r.Waiting > 0 {
		age := now.Sub(r.OldestWaiting)
		waiting.Detail = countOf(r.Waiting, "copy is", "copies are") + " waiting; the oldest post arrived " + ago(age) + "."
		if r.Retrying > 0 {
			waiting.Detail += " " + countOf(r.Retrying, "has", "have") + " already failed once and will be tried again."
		}
		if age > StaleQueue || r.Retrying > 0 {
			waiting.Status = DNSWarn
			waiting.Fix = "A few minutes' wait is normal for a big list. If it does not clear, Resend is refusing or slow: check its dashboard. Parley retries for about 13 hours, then gives up and lists the post below."
		}
	}
	last := DNSItem{Name: "Last post sent", Status: DNSOK}
	switch {
	case !r.LastSent.IsZero():
		last.Detail = "A copy of a post went out " + ago(now.Sub(r.LastSent)) + "."
	case r.Waiting > 0:
		last.Status = DNSWarn
		last.Detail = "No copy has gone out since this check began recording."
		last.Fix = "If posts have been waiting a while, see the line above."
	default:
		last.Detail = "No post has gone out yet."
	}
	failed := DNSItem{Name: "Given up on (last 7 days)", Status: DNSOK, Detail: "Nothing."}
	if r.FailedRecent > 0 {
		failed.Status = DNSFail
		failed.Detail = countOf(r.FailedRecent, "copy", "copies") + " of " + countOf(len(r.Failures), "post", "posts") + " could not be delivered."
		failed.Fix = "See below for each post and what Resend said, fix the cause, and use Try again."
	}
	return []DNSItem{waiting, last, failed}
}

// DeliveryFailureAgo says how long ago a failure finished.
func DeliveryFailureAgo(f DeliveryFailure, now time.Time) string { return ago(now.Sub(f.At)) }
