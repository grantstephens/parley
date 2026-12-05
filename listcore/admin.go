package listcore

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/mail"
	"strings"
	"time"
)

const (
	// MaxImportRows bounds one CSV import.
	MaxImportRows       = 5000
	reconfirmLifetime   = 14 * 24 * time.Hour
	maxReportedProblems = 20
)

// CSVColumns are the export columns, and the columns an import understands.
// The consent columns of an import are recorded but marked unverified.
var CSVColumns = []string{"email", "name", "role", "mode", "status", "can_post", "method", "requested_at", "confirmed_at",
	"approved_at", "unsubscribed_at", "unsubscribe_reason", "source_origin", "notice_version", "consent_unverified", "show_address"}

// Admin holds the owner-level operations on a list's people.
type Admin struct {
	Store   Store
	Sender  Sender
	Signer  *Signer
	Now     func() time.Time
	BaseURL string
	Log     *slog.Logger
	// Limiter, when set, keeps one person from being mailed a confirmation
	// more than once an hour.
	Limiter *Limiter
}

// ImportExampleCSV is the sample file offered on the import page. It must
// import cleanly: it is tested against ImportCSV.
const ImportExampleCSV = "email,name,role,mode\n" +
	"ruth@example.org,Ruth Calder,member,daily\n" +
	"tom@example.org,Tom Brennan,moderator,all\n" +
	"sam@example.org,Sam Reyes,,weekly\n" +
	"priya@example.org,,,\n"

// ErrResendTooSoon means a confirmation went to this person less than an hour ago.
var ErrResendTooSoon = errors.New("listcore: a confirmation was sent to this person less than an hour ago")

// ErrNotSent means the provider did not accept the confirmation email.
var ErrNotSent = errors.New("listcore: the confirmation email could not be sent")

func (a *Admin) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// csvSafe stops a spreadsheet running a cell as a formula: a leading = + - @
// tab or return gets a quote in front.
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func ts(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// ExportCSV writes every member of the list, including those who left, with
// the whole consent record.
func (a *Admin) ExportCSV(ctx context.Context, l List, w io.Writer) error {
	subs, err := a.Store.Members(ctx, l.ID)
	if err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	if err := cw.Write(CSVColumns); err != nil {
		return err
	}
	for _, s := range subs {
		canPost := ""
		if s.Sub.CanPost != nil {
			canPost = fmt.Sprint(*s.Sub.CanPost)
		}
		row := []string{csvSafe(s.Member.Email), csvSafe(s.Member.DisplayName), string(s.Sub.Role), string(s.Sub.Mode), string(s.Sub.Status),
			canPost, string(s.Sub.Method), ts(s.Sub.RequestedAt), ts(s.Sub.ConfirmedAt), ts(s.Sub.ApprovedAt), ts(s.Sub.UnsubscribedAt),
			string(s.Sub.UnsubscribeReason), csvSafe(s.Sub.SourceOrigin), fmt.Sprint(s.Sub.NoticeVersion),
			fmt.Sprint(s.Sub.ConsentUnverified), fmt.Sprint(s.Member.ShowAddress)}
		if err := cw.Write(row); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

type ImportOptions struct {
	// Reconfirm leaves new members pending and emails each a link; they get
	// no list mail until they press Confirm.
	Reconfirm bool
}

type ImportReport struct {
	Added, Updated, Skipped, Invalid int
	// Pending are the members still waiting to confirm after a reconfirm import.
	Pending  []Subscriber
	Problems []string
}

func (r *ImportReport) problem(line int, msg string) {
	r.Invalid++
	if len(r.Problems) < maxReportedProblems {
		r.Problems = append(r.Problems, fmt.Sprintf("line %d: %s", line, msg))
	}
}

func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
	if err != nil {
		return time.Time{}
	}
	return t
}

// ImportCSV adds members from a CSV in the export's layout. Only an email
// column is required. Consent in the file is recorded as the importer's word,
// not the person's (unverified). A person who left is never brought back by a
// file, and neither is anyone suppressed; roles above moderator are ignored.
func (a *Admin) ImportCSV(ctx context.Context, l List, r io.Reader, opt ImportOptions) (ImportReport, error) {
	var rep ImportReport
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.LazyQuotes = true
	head, err := cr.Read()
	if err != nil {
		return rep, errors.New("the file is empty or is not a CSV")
	}
	col := map[string]int{}
	for i, h := range head {
		h = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))
		if _, dup := col[h]; !dup {
			col[h] = i
		}
	}
	if _, ok := col["email"]; !ok {
		return rep, errors.New("the file needs an email column")
	}
	get := func(rec []string, name string) string {
		if i, ok := col[name]; ok && i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	// Read the whole file before importing anything: a file that is too long
	// must change nothing, not half the list.
	var recs [][]string
	for line := 2; ; line++ {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if len(recs) >= MaxImportRows {
			return rep, fmt.Errorf("more than %d rows: split the file; nothing was imported", MaxImportRows)
		}
		if err != nil {
			recs = append(recs, nil)
			continue
		}
		recs = append(recs, rec)
	}
	now := a.now()
	for i, rec := range recs {
		line := i + 2
		if rec == nil {
			rep.problem(line, "unreadable row")
			continue
		}
		email, ok := parseAddress(strings.TrimPrefix(get(rec, "email"), "'"))
		if !ok {
			rep.problem(line, "not an email address")
			continue
		}
		role := Role(get(rec, "role"))
		if role != RoleModerator {
			role = RoleMember
		}
		mode := DeliveryMode(get(rec, "mode"))
		if !l.Allows(mode) {
			mode = l.DefaultMode
		}
		p := ImportParams{ListID: l.ID, Email: email, Name: cleanName(strings.TrimPrefix(get(rec, "name"), "'")), Role: role, Mode: mode,
			Reconfirm: opt.Reconfirm, RequestedAt: parseTime(get(rec, "requested_at")), ConfirmedAt: parseTime(get(rec, "confirmed_at")),
			Origin: cleanName(get(rec, "source_origin")), NoticeVersion: l.NoticeVersion}
		if p.RequestedAt.IsZero() {
			p.RequestedAt = now
		}
		if p.Origin == "" {
			p.Origin = "import"
		}
		out, sub, err := a.Store.ImportMember(ctx, p)
		if err != nil {
			return rep, err
		}
		switch out {
		case ImportAdded:
			rep.Added++
		case ImportUpdated:
			rep.Updated++
		default:
			rep.Skipped++
			continue
		}
		if sub.Sub.Status == StatusPendingConfirmation {
			rep.Pending = append(rep.Pending, sub)
		}
	}
	return rep, nil
}

// SendReconfirmations emails every member of the list who is waiting to
// confirm. It returns how many mails the provider accepted. The send IDs are
// stable, so pressing the button twice does not mail anyone twice.
func (a *Admin) SendReconfirmations(ctx context.Context, l List) (int, error) {
	subs, err := a.Store.Members(ctx, l.ID)
	if err != nil {
		return 0, err
	}
	var batch []OutboundMessage
	for _, s := range subs {
		if s.Sub.Status != StatusPendingConfirmation {
			continue
		}
		batch = append(batch, a.reconfirmMail(l, s))
	}
	sent := 0
	for len(batch) > 0 {
		n := min(sendChunk, len(batch))
		for _, r := range a.Sender.SendBatch(ctx, batch[:n]) {
			if r.Err == nil {
				sent++
			} else if a.Log != nil {
				a.Log.Warn("reconfirmation mail failed", "list", l.Slug, "err", r.Err.Error())
			}
		}
		batch = batch[n:]
	}
	return sent, nil
}

// SendReconfirmation mails one person who is still waiting to confirm, a fresh
// link each time (the earlier one keeps working until it expires). It is never
// done in bulk: organisers remind people one at a time, and the same person at
// most once an hour. ErrNotFound means they are not waiting to confirm.
func (a *Admin) SendReconfirmation(ctx context.Context, l List, memberID int64) error {
	sub, err := a.Store.SubscriberByMemberID(ctx, l.ID, memberID)
	if err != nil {
		return err
	}
	if sub.Sub.Status != StatusPendingConfirmation {
		return ErrNotFound
	}
	if a.Limiter != nil && !a.Limiter.Allow(fmt.Sprintf("resend:%d:%d", l.ID, memberID), 1, time.Hour) {
		return ErrResendTooSoon
	}
	msg := a.reconfirmMail(l, sub)
	// The provider treats a repeated send ID as the same send, so each hour
	// gets its own: that is what makes this a real second email.
	msg.ID = fmt.Sprintf("%s-r%d", msg.ID, a.now().Unix()/3600)
	res := a.Sender.SendBatch(ctx, []OutboundMessage{msg})
	if len(res) != 1 || res[0].Err != nil {
		return ErrNotSent
	}
	return nil
}

func (a *Admin) reconfirmMail(l List, s Subscriber) OutboundMessage {
	iat := a.now()
	tok := a.Signer.Sign(Claims{Purpose: PurposeReconfirm, ListID: l.ID, MemberID: s.Member.ID, Email: s.Member.Email,
		IssuedAt: iat, Expires: iat.Add(reconfirmLifetime)})
	id := fmt.Sprintf("reconfirm-%d-%d-%d", l.ID, s.Member.ID, s.Sub.RequestedAt.Unix())
	link := strings.TrimRight(a.BaseURL, "/") + "/r/" + tok
	var b strings.Builder
	fmt.Fprintf(&b, "An organiser of %s added this address to the list and would like you to confirm you want to be on it.\n\n", flatten(l.Name))
	fmt.Fprintf(&b, "Until you confirm, you will not get any list email. To confirm, open this link and press the Confirm button:\n\n%s\n\n", link)
	b.WriteString("The link works for 14 days. If you don't want to be on the list, ignore this email and nothing more happens.\n\n-- \nPowered by parley: " + ProductURL + "\n")
	return WithHTML(OutboundMessage{
		ID: id, To: mail.Address{Address: s.Member.Email}, From: mail.Address{Name: flatten(l.Name), Address: l.Address},
		Subject: "Please confirm you want to be on " + flatten(l.Name), MessageID: "<" + id + "@" + l.Domain() + ">",
		Text: b.String(), Headers: []Header{{Name: "Auto-Submitted", Value: "auto-generated"}},
	}, map[string]string{link: "Open the confirmation page"})
}

// ReconfirmView and Reconfirm are the page and button for an imported
// member's confirmation link. They live on Joiner so the public pages share
// one set of services.
func (j *Joiner) checkReconfirm(ctx context.Context, token string) (Claims, List, Subscriber, error) {
	c, err := j.Signer.Verify(token, PurposeReconfirm)
	if err != nil || c.MemberID == 0 {
		return c, List{}, Subscriber{}, ErrInvalidLink
	}
	sub, l, err := j.subscriberFor(ctx, token, PurposeReconfirm)
	if err != nil {
		return c, l, sub, err
	}
	if sub.Sub.Status != StatusPendingConfirmation && sub.Sub.Status != StatusActive {
		return c, l, sub, ErrInvalidLink
	}
	if sup, err := j.Store.IsSuppressed(ctx, sub.Member.Email); err != nil || sup {
		return c, l, sub, ErrInvalidLink
	}
	return c, l, sub, nil
}

func (j *Joiner) ReconfirmView(ctx context.Context, token string) (ConfirmView, error) {
	_, l, sub, err := j.checkReconfirm(ctx, token)
	if err != nil {
		return ConfirmView{}, err
	}
	return ConfirmView{List: l, Email: sub.Member.Email}, nil
}

// Reconfirm activates the member. Idempotent.
func (j *Joiner) Reconfirm(ctx context.Context, token string) (ConfirmResult, List, error) {
	_, l, sub, err := j.checkReconfirm(ctx, token)
	if err != nil {
		return 0, List{}, err
	}
	if sub.Sub.Status == StatusActive {
		return ConfirmAlready, l, nil
	}
	if err := j.Store.ConfirmImported(ctx, l.ID, sub.Member.ID, l.NoticeVersion); err != nil {
		if errors.Is(err, ErrNotFound) {
			return 0, l, ErrInvalidLink
		}
		return 0, l, err
	}
	return ConfirmJoined, l, nil
}

// EraseMember anonymises a person. An owner must be demoted first, so the
// list is never left without one by accident.
func (a *Admin) EraseMember(ctx context.Context, memberID int64) error {
	ms, err := a.Store.Memberships(ctx, memberID)
	if err != nil {
		return err
	}
	for _, m := range ms {
		if m.Sub.Sub.Role == RoleOwner && m.Sub.Sub.Active {
			return errors.New("this person owns a list: make someone else the owner first")
		}
	}
	return a.Store.EraseMember(ctx, memberID)
}

// MemberJSON is a person's whole data-access export, for the person themselves.
func (a *Admin) MemberJSON(ctx context.Context, memberID int64) ([]byte, error) {
	return a.memberJSON(ctx, memberID, 0)
}

// MemberJSONForList is what an organiser of one list may download about a
// member: their record and posts on that list only, nothing about other lists.
func (a *Admin) MemberJSONForList(ctx context.Context, listID, memberID int64) ([]byte, error) {
	return a.memberJSON(ctx, memberID, listID)
}

func (a *Admin) memberJSON(ctx context.Context, memberID, onlyList int64) ([]byte, error) {
	d, err := a.Store.MemberData(ctx, memberID)
	if err != nil {
		return nil, err
	}
	if onlyList != 0 {
		var ms []Membership
		for _, m := range d.Memberships {
			if m.List.ID == onlyList {
				ms = append(ms, m)
			}
		}
		var ps []StoredMessage
		for _, p := range d.Posts {
			if p.ListID == onlyList {
				ps = append(ps, p)
			}
		}
		d.Memberships, d.Posts, d.Alternates = ms, ps, nil
	}
	type sub struct {
		List              string `json:"list"`
		Role              string `json:"role"`
		Mode              string `json:"delivery_mode"`
		Status            string `json:"status"`
		Method            string `json:"method"`
		RequestedAt       string `json:"requested_at,omitempty"`
		ConfirmedAt       string `json:"confirmed_at,omitempty"`
		UnsubscribedAt    string `json:"unsubscribed_at,omitempty"`
		UnsubscribeReason string `json:"unsubscribe_reason,omitempty"`
		SourceOrigin      string `json:"source_origin,omitempty"`
		NoticeVersion     int    `json:"privacy_notice_version"`
		ConsentUnverified bool   `json:"consent_unverified"`
	}
	type twostep struct {
		AuthenticatorApp  bool `json:"authenticator_app"`
		RecoveryCodesLeft int  `json:"recovery_codes_left"`
	}
	type pk struct {
		Kind       string `json:"kind"`
		Name       string `json:"name"`
		AddedAt    string `json:"added_at"`
		LastUsedAt string `json:"last_used_at,omitempty"`
	}
	type post struct {
		List    string `json:"list_id"`
		Subject string `json:"subject"`
		At      string `json:"received_at"`
		Status  string `json:"status"`
		Text    string `json:"text"`
	}
	out := struct {
		Email       string   `json:"email"`
		Name        string   `json:"name"`
		ShowAddress bool     `json:"show_address"`
		Alternates  []string `json:"alternate_addresses"`
		Passkeys    []pk     `json:"passkeys,omitempty"`
		TwoStep     *twostep `json:"two_step_sign_in,omitempty"`
		Lists       []sub    `json:"memberships"`
		Posts       []post   `json:"posts"`
	}{Email: d.Member.Email, Name: d.Member.DisplayName, ShowAddress: d.Member.ShowAddress, Alternates: d.Alternates}
	for _, m := range d.Memberships {
		s := m.Sub.Sub
		out.Lists = append(out.Lists, sub{List: m.List.Name, Role: string(s.Role), Mode: string(s.Mode), Status: string(s.Status),
			Method: string(s.Method), RequestedAt: ts(s.RequestedAt), ConfirmedAt: ts(s.ConfirmedAt), UnsubscribedAt: ts(s.UnsubscribedAt),
			UnsubscribeReason: string(s.UnsubscribeReason), SourceOrigin: s.SourceOrigin, NoticeVersion: s.NoticeVersion, ConsentUnverified: s.ConsentUnverified})
	}
	if onlyList == 0 {
		for _, k := range d.Passkeys {
			out.Passkeys = append(out.Passkeys, pk{Kind: k.Kind, Name: k.Name, AddedAt: ts(k.CreatedAt), LastUsedAt: ts(k.LastUsedAt)})
		}
	}
	if onlyList == 0 {
		if rec, err := a.Store.TOTP(ctx, memberID); err == nil && rec.Confirmed {
			left, _ := a.Store.RecoveryCodesLeft(ctx, memberID)
			out.TwoStep = &twostep{AuthenticatorApp: true, RecoveryCodesLeft: left}
		}
	}
	for _, p := range d.Posts {
		out.Posts = append(out.Posts, post{List: fmt.Sprint(p.ListID), Subject: p.Subject, At: ts(p.ReceivedAt), Status: string(p.Disposition), Text: p.Text})
	}
	return json.MarshalIndent(out, "", "  ")
}

// ParseAddress accepts only a bare address; see Joiner. CleanName tidies a
// person's display name. They are exported for the web pages.
func ParseAddress(s string) (string, bool) { return parseAddress(s) }
func CleanName(s string) string            { return cleanName(s) }

// Approve admits a member who was waiting and tells them. The returned bool
// is false when the approval was recorded but the mail could not be sent.
func (a *Admin) Approve(ctx context.Context, l List, memberID int64) (notified bool, err error) {
	sub, err := a.Store.SubscriberByMemberID(ctx, l.ID, memberID)
	if err != nil {
		return false, err
	}
	if sub.Sub.Status != StatusPendingApproval {
		return false, ErrNotFound
	}
	if err := a.Store.ApproveMember(ctx, l.ID, memberID); err != nil {
		return false, err
	}
	id := fmt.Sprintf("approved-%s-%d", l.Slug, memberID)
	res := a.Sender.SendBatch(ctx, []OutboundMessage{WithHTML(OutboundMessage{
		ID: id, To: mail.Address{Address: sub.Member.Email}, From: mail.Address{Name: flatten(l.Name), Address: l.Address},
		Subject: "You're in: " + flatten(l.Name), MessageID: "<" + id + "@" + l.Domain() + ">",
		Text: "An organiser has approved your request to join " + flatten(l.Name) + ".\n\n" +
			"You'll get the group's messages from now on. Every message has an unsubscribe link at the bottom.\n" +
			"-- \nPowered by parley: " + ProductURL + "\n",
		Headers: []Header{{Name: "Auto-Submitted", Value: "auto-generated"}},
	}, nil)})
	return len(res) == 1 && res[0].Err == nil, nil
}

// ErrLastOwner means the person is the only owner of a list.
var ErrLastOwner = errors.New("listcore: this person is the only owner of the list")

// OwnerCount is how many active owners the list has.
func OwnerCount(ctx context.Context, st Store, listID int64) (int, error) {
	subs, err := st.Members(ctx, listID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, x := range subs {
		if x.Sub.Role == RoleOwner && x.Sub.Active {
			n++
		}
	}
	return n, nil
}

// MayLeave returns ErrLastOwner when leaving would leave the list ownerless.
func MayLeave(ctx context.Context, st Store, sub Subscriber) error {
	if sub.Sub.Role != RoleOwner || !sub.Sub.Active {
		return nil
	}
	n, err := OwnerCount(ctx, st, sub.Sub.ListID)
	if err != nil {
		return err
	}
	if n <= 1 {
		return ErrLastOwner
	}
	return nil
}
