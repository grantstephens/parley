// Command demoseed builds a demonstration database for Parley: an invented
// allotment society with members, a few weeks of threaded posts, two held
// posts and a logo. It is for trying the product, taking screenshots and
// showing it to people, and is not part of the server image.
//
//	go run ./cmd/demoseed -db demo.db
//
// Everything goes through the real pipeline and store, with a clock that
// moves from message to message, so the archive, queue and member list look as
// they would after a few weeks of use. All people and addresses are fictional
// (.example addresses). The result is deterministic: the same command always
// produces the same data.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/mail"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/grantstephens/parley/listcore"
	"github.com/grantstephens/parley/store/sqlite"
)

//go:embed larkfield.svg
var logoSVG []byte

const (
	slug        = "plots"
	listName    = "Larkfield Allotment Society"
	listAddress = "plots@lists.larkfield.example"
	privacy     = "Larkfield Allotment Society keeps your name and email address only to run this list: to send you the messages members post and to let committee members check who is on it. We never share it or use it for anything else. Your name is hidden from other members unless you choose to show it. You can unsubscribe at any time from the link in every message, or ask a committee member to erase your details."
)

type person struct {
	key, name, email string
	role             listcore.Role
	mode             listcore.DeliveryMode
}

// people are the committee and members. Most take the default daily digest;
// three choose otherwise so the delivery modes show in the admin.
var people = []person{
	{"maya", "Maya Okafor", "maya@larkfield.example", listcore.RoleOwner, listcore.ModeDaily},
	{"tom", "Tom Brennan", "tom@larkfield.example", listcore.RoleModerator, listcore.ModeDaily},
	{"priya", "Priya Nair", "priya@larkfield.example", listcore.RoleMember, listcore.ModeDaily},
	{"dave", "Dave Whitlow", "dave@larkfield.example", listcore.RoleMember, listcore.ModeAll},
	{"hannah", "Hannah Lowe", "hannah@larkfield.example", listcore.RoleMember, listcore.ModeWeekly},
	{"sam", "Sam Reyes", "sam@larkfield.example", listcore.RoleMember, listcore.ModeDaily},
	{"joan", "Joan Mercer", "joan@larkfield.example", listcore.RoleMember, listcore.ModeDaily},
	{"callum", "Callum Reid", "callum@larkfield.example", listcore.RoleMember, listcore.ModeDaily},
	{"esther", "Esther Adeyemi", "esther@larkfield.example", listcore.RoleMember, listcore.ModeDaily},
	{"ruth", "Ruth Calder", "ruth@larkfield.example", listcore.RoleMember, listcore.ModeDaily},
	{"gwen", "Gwen Pryce", "gwen@larkfield.example", listcore.RoleMember, listcore.ModeWebOnly},
	{"nadia", "Nadia Karim", "nadia@larkfield.example", listcore.RoleMember, listcore.ModeDaily},
	{"arthur", "Arthur Finch", "arthur@larkfield.example", listcore.RoleMember, listcore.ModeDaily},
}

type post struct {
	key, parent string
	from        string // a person key, or an address for someone who is not a member
	fromName    string // only for non-members
	at          time.Time
	subject     string
	body        string
	held        bool
}

func at(day, month, hour, min int) time.Time {
	return time.Date(2026, time.Month(month), day, hour, min, 0, 0, time.UTC)
}

var posts = []post{
	{key: "w1", from: "maya", at: at(24, 11, 9, 12), subject: "Water butts: bulk order?", body: `Morning all,

The council's water butt scheme is back and they'll deliver 200 litre butts to the main gate at a discount if we order ten or more together. They're about £22 each.

Would anyone like one? Reply here and I'll put the order in by the end of the month.

Maya`},
	{key: "w2", parent: "w1", from: "dave", at: at(24, 11, 10, 3), subject: "Re: Water butts: bulk order?", body: `Count me in for two, one for the shed roof and one for the bean patch.

Dave

On Tue, 24 Nov at 09:12, Maya Okafor wrote:
> Morning all,
>
> The council's water butt scheme is back and they'll deliver 200 litre
> butts to the main gate at a discount if we order ten or more together.
> Would anyone like one?`},
	{key: "w3", parent: "w1", from: "priya", at: at(24, 11, 11, 40), subject: "Re: Water butts: bulk order?", body: `I'll take one please. Could we collect from the main gate rather than carry them to the plots?

Priya

On Tue, 24 Nov at 09:12, Maya Okafor wrote:
> Would anyone like one? Reply here and I'll put the order in by the end
> of the month.`},
	{key: "w4", parent: "w3", from: "maya", at: at(24, 11, 14, 22), subject: "Re: Water butts: bulk order?", body: `Thanks both. That makes three so far, seven to go. Collection from the gate is fine, I'll ask them to leave a pallet by the notice board.

Maya

On Tue, 24 Nov at 11:40, Priya Nair wrote:
> I'll take one please. Could we collect from the main gate rather than
> carry them to the plots?`},
	{key: "w5", parent: "w4", from: "esther", at: at(25, 11, 8, 5), subject: "Re: Water butts: bulk order?", body: `Put me down for one as well, and thank you for organising this, Maya.

Esther

On Tue, 24 Nov at 14:22, Maya Okafor wrote:
> Thanks both. That makes three so far, seven to go.`},
	{key: "a1", from: "maya", at: at(30, 11, 20, 15), subject: "AGM: date for the diary", body: `The AGM is on Thursday 21 January at 7pm in the village hall. Papers will go out a fortnight before. If you'd like to stand for the committee, tell me or Tom.

Maya`},
	{key: "p1", from: "tom", at: at(2, 12, 18, 5), subject: "Working party, Saturday 14th: hands needed", body: `Hello everyone,

The next working party is Saturday 14th from 10am. Jobs this time: re-laying the path by the compost bins, clearing the bramble at the top boundary, and mending the gate latch.

Bring gloves. Tea and biscuits as usual, and please say if you can bring a wheelbarrow.

Tom`},
	{key: "p2", parent: "p1", from: "hannah", at: at(2, 12, 19, 30), subject: "Re: Working party, Saturday 14th: hands needed", body: `I can come and I'll bring my barrow and a spade.

Hannah

On Wed, 2 Dec at 18:05, Tom Brennan wrote:
> Bring gloves. Tea and biscuits as usual, and please say if you can
> bring a wheelbarrow.`},
	{key: "p3", parent: "p1", from: "callum", at: at(3, 12, 7, 48), subject: "Re: Working party, Saturday 14th: hands needed", body: `Can't make the morning but I'll turn up after lunch for the bramble if there's any left.

Callum`},
	{key: "o1", from: "joan", at: at(3, 12, 8, 30), subject: "Plot 12 is looking very overgrown", body: `Not wanting to tell tales, but plot 12 hasn't been touched since the summer and the brambles are coming through onto mine. Does anyone know if the tenant is okay?

Joan`},
	{key: "o2", parent: "o1", from: "tom", at: at(3, 12, 12, 10), subject: "Re: Plot 12 is looking very overgrown", body: `Thanks Joan. I'll knock on their door this week; they had a hip operation in the autumn so I suspect they just haven't been able to get down. If a few of us could help clear it after the working party that would be kind.

Tom

On Thu, 3 Dec at 08:30, Joan Mercer wrote:
> Not wanting to tell tales, but plot 12 hasn't been touched since the
> summer and the brambles are coming through onto mine.`},
	{key: "r1", from: "esther", at: at(3, 12, 13, 15), subject: "Spare rhubarb crowns, free to a good home", body: `I've divided my rhubarb and have six spare crowns. Free to anyone who wants one. They're by the gate in a crate marked Esther.

Esther`},
	{key: "r2", parent: "r1", from: "sam", at: at(3, 12, 16, 42), subject: "Re: Spare rhubarb crowns, free to a good home", body: `Yes please! I'll collect one this afternoon. Thank you.

Sam

On Thu, 3 Dec at 13:15, Esther Adeyemi wrote:
> I've divided my rhubarb and have six spare crowns. Free to anyone who
> wants one.`},
	{key: "s1", from: "arthur", at: at(4, 12, 7, 50), subject: "Who has the spare shed key?", body: `The padlock on the tool shed is stuck and I think the spare key lives with one of the committee. Anyone know who?

Arthur`},
	{key: "s2", parent: "s1", from: "ruth", at: at(4, 12, 8, 35), subject: "Re: Who has the spare shed key?", body: `I've got it. I'll leave it in the biscuit tin at the working party on Saturday.

Ruth

On Fri, 4 Dec at 07:50, Arthur Finch wrote:
> The padlock on the tool shed is stuck and I think the spare key lives
> with one of the committee.`},
	// Not members: the list is set to hold these for a moderator.
	{key: "h1", from: "fiona.walsh@mailbox.example", fromName: "Fiona Walsh", at: at(3, 12, 21, 20), subject: "Is there a waiting list for plots?", held: true, body: `Hello, I live on Beech Road and walk past the allotments most days. Is there a waiting list for a half plot? I'm happy to be sent a form.

Thanks,
Fiona`},
	{key: "h2", from: "deals@gardenstuff.example", fromName: "GardenStuff Deals", at: at(4, 12, 3, 12), subject: "Premium sheds at wholesale prices", held: true, body: `Dear allotment holder, save up to 60% on our premium garden sheds. Click here for a free quote today.`},
}

func main() {
	dbPath := flag.String("db", "", "path of the SQLite database to create (required; it must not already hold lists)")
	flag.Parse()
	if *dbPath == "" {
		fmt.Fprintln(os.Stderr, "demoseed: -db is required")
		flag.Usage()
		os.Exit(2)
	}
	if err := run(context.Background(), *dbPath, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "demoseed:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, dbPath string, out io.Writer) error {
	// The clock the store and pipeline use moves with the data being written.
	now := at(20, 11, 10, 0)
	clock := func() time.Time { return now }

	st, err := sqlite.Open(dbPath, clock)
	if err != nil {
		return err
	}
	defer st.Close()
	if _, err := st.ListBySlug(ctx, slug); err == nil {
		return fmt.Errorf("%s already holds the demo list %q; delete the file to start again", dbPath, slug)
	} else if !errors.Is(err, listcore.ErrNotFound) {
		return err
	}

	l, err := st.CreateList(ctx, listcore.NewList(slug, listName, listAddress))
	if err != nil {
		return err
	}
	l.JoinPolicy = listcore.JoinOpen
	l.PrivacyNotice = privacy
	l.NoticeVersion = 1
	l.NonMemberPolicy = listcore.NonMemberHold
	l.SubjectTag = "Larkfield"
	if err := st.UpdateList(ctx, l); err != nil {
		return err
	}
	if err := st.SetHome(ctx, listcore.Home{
		Title:       listName,
		Description: "The Larkfield Allotment Society's member mailing list: plot news, working parties and spare seedlings.",
		Heading:     listName,
		Intro:       "Plot news, working parties, spare seedlings and the shed key. Email the list and everyone on it gets your message.",
	}); err != nil {
		return err
	}
	if err := st.SetLogo(ctx, listcore.BrandAsset{Type: "image/svg+xml", Data: logoSVG}); err != nil {
		return err
	}

	byKey := map[string]person{}
	var owner listcore.Subscriber
	for _, p := range people {
		byKey[p.key] = p
		sub, err := st.AddMember(ctx, l.ID, listcore.Member{Email: p.email, DisplayName: p.name}, p.role, p.mode)
		if err != nil {
			return fmt.Errorf("add %s: %w", p.email, err)
		}
		if p.role == listcore.RoleOwner {
			owner = sub
		}
	}

	n := 0
	pl := &listcore.Pipeline{
		Store: st,
		Now:   clock,
		NewID: func() string { n++; return fmt.Sprintf("demo%03d", n) },
		Links: func(s listcore.Subscriber) (string, string) {
			return fmt.Sprintf("https://lists.larkfield.example/u/%d", s.Member.ID), fmt.Sprintf("https://lists.larkfield.example/m/%d", s.Member.ID)
		},
	}

	ordered := append([]post(nil), posts...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].at.Before(ordered[j].at) })
	messageIDs := map[string]string{}
	var accepted, held int
	var lastSeq int64
	for _, p := range ordered {
		now = p.at
		addr, name := p.from, p.fromName
		if m, ok := byKey[p.from]; ok {
			addr, name = m.email, m.name
		}
		msgID := fmt.Sprintf("<%s@%s>", p.key, addr[strings.IndexByte(addr, '@')+1:])
		messageIDs[p.key] = msgID
		in := listcore.InboundMessage{
			Recipient:    listAddress,
			EnvelopeFrom: addr,
			From:         mail.Address{Name: name, Address: addr},
			Subject:      p.subject,
			MessageID:    msgID,
			ContentType:  "text/plain",
			Text:         p.body,
			AuthVerified: true,
		}
		if p.parent != "" {
			in.InReplyTo = messageIDs[p.parent]
			in.References = []string{messageIDs[p.parent]}
		}
		r, err := pl.Ingest(ctx, in)
		if err != nil {
			return fmt.Errorf("post %s: %w", p.key, err)
		}
		want := listcore.Accepted
		if p.held {
			want = listcore.Held
		}
		if r.Disposition != want {
			return fmt.Errorf("post %s: got %s (%s), want %s", p.key, r.Disposition, r.Reason, want)
		}
		if r.Disposition == listcore.Accepted {
			accepted++
			m, err := st.MessageByID(ctx, r.MessageID)
			if err != nil {
				return err
			}
			lastSeq = m.Seq
		} else {
			held++
		}
	}

	// The demo is history: nothing should be sent when it is first opened.
	// Mark the queued copies delivered, and move every digest cursor to the
	// end so no digest is owed.
	for {
		items, err := st.ClaimOutbox(ctx, 500)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			break
		}
		for _, it := range items {
			if err := st.CompleteOutbox(ctx, it, "demo-seed"); err != nil {
				return err
			}
		}
	}
	subs, err := st.ActiveSubscribers(ctx, l.ID)
	if err != nil {
		return err
	}
	for _, s := range subs {
		if err := st.AdvanceDigest(ctx, l.ID, s.Member.ID, lastSeq); err != nil {
			return err
		}
	}

	// Sign-in links are emailed, and a demo list's domain cannot send mail, so
	// give the owner a session instead. It is random (never a fixed password),
	// printed once, and works for the usual session lifetime.
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	csrf := make([]byte, 18)
	if _, err := rand.Read(csrf); err != nil {
		return err
	}
	id := base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(id))
	wall := time.Now()
	if err := st.CreateSession(ctx, listcore.Session{
		IDHash: hex.EncodeToString(sum[:]), CSRF: base64.RawURLEncoding.EncodeToString(csrf),
		MemberID: owner.Member.ID, CreatedAt: wall, ExpiresAt: wall.Add(listcore.SessionLifetime),
	}); err != nil {
		return err
	}

	fmt.Fprintf(out, "created %s <%s> in %s\n", listName, listAddress, dbPath)
	fmt.Fprintf(out, "  %d members (owner %s, moderator %s), %d posts, %d held for a moderator\n\n", len(people), people[0].email, people[1].email, accepted, held)
	fmt.Fprintln(out, "Run Parley on it (a dummy key is fine: nothing here sends real mail):")
	fmt.Fprintf(out, "  PARLEY_DB=%s PARLEY_ADDR=127.0.0.1:8080 PARLEY_BASE_URL=http://localhost:8080 \\\n", dbPath)
	fmt.Fprintln(out, "  RESEND_API_KEY=re_demo RESEND_WEBHOOK_SECRET=whsec_ZGVtbw== PARLEY_LINK_KEY=$(openssl rand -base64 32) \\")
	fmt.Fprintln(out, "  go run ./cmd/parley serve")
	fmt.Fprintf(out, "\nTo be signed in as the owner, open http://localhost:8080/ and run this in the browser console, then go to /me:\n")
	fmt.Fprintf(out, "  document.cookie = \"parley_session=%s; path=/\"\n", id)
	fmt.Fprintln(out, "\nSigning in as someone else needs an emailed link, which a demo list cannot send.")
	return nil
}
