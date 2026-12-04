package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"os"
	"strings"
	"time"

	"github.com/grantstephens/parley/listcore"
)

// adminStore is what the command line needs from the database; *sqlite.Store
// satisfies it.
type adminStore interface {
	CreateList(ctx context.Context, l listcore.List) (listcore.List, error)
	Lists(ctx context.Context) ([]listcore.List, error)
	ListBySlug(ctx context.Context, slug string) (listcore.List, error)
	UpdateList(ctx context.Context, l listcore.List) error
	AddMember(ctx context.Context, listID int64, m listcore.Member, role listcore.Role, mode listcore.DeliveryMode) (listcore.Subscriber, error)
	Subscriber(ctx context.Context, listID int64, email string) (listcore.Subscriber, error)
	Members(ctx context.Context, listID int64) ([]listcore.Subscriber, error)
	ApproveMember(ctx context.Context, listID, memberID int64) error
	RemoveMember(ctx context.Context, listID, memberID int64) error
}

// cliEnv is the command line's world. Sender is nil when no Resend key is set,
// in which case nobody is emailed.
type cliEnv struct {
	Store  adminStore
	Sender listcore.Sender
	Now    func() time.Time
}

const cliUsage = `usage:
  parley setup [<slug>] <name> <address> <owner-email> [--owner-name NAME]   first list and its owner
  parley list create [<slug>] <name> <address> [--join open|approval|invite]
      (without a <slug> it is made from the name: "The Club" gives the-club)
  parley list set <slug> [--join open|approval|invite] [--notice-file path]
  parley list show <slug>
  parley member add <slug> <email> [--name NAME] [--role member|moderator|owner]
  parley member list <slug>
  parley member approve <slug> <email>
  parley member remove <slug> <email>
`

// splitArgs separates positional arguments from "--flag value" pairs, in any order.
func splitArgs(args []string, allowed ...string) ([]string, map[string]string, error) {
	ok := map[string]bool{}
	for _, a := range allowed {
		ok[a] = true
	}
	var pos []string
	flags := map[string]string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") {
			pos = append(pos, a)
			continue
		}
		name := strings.TrimPrefix(a, "--")
		if !ok[name] {
			return nil, nil, fmt.Errorf("unknown flag %s", a)
		}
		if i+1 >= len(args) {
			return nil, nil, fmt.Errorf("flag %s needs a value", a)
		}
		i++
		flags[name] = args[i]
	}
	return pos, flags, nil
}

func parseJoin(s string) (listcore.JoinPolicy, error) {
	switch s {
	case "open":
		return listcore.JoinOpen, nil
	case "approval":
		return listcore.JoinApproval, nil
	case "invite", "invite_only":
		return listcore.JoinInviteOnly, nil
	}
	return "", fmt.Errorf("--join must be open, approval or invite, not %q", s)
}

func joinName(p listcore.JoinPolicy) string {
	if p == listcore.JoinInviteOnly {
		return "invite"
	}
	return string(p)
}

func bareAddress(s string) (string, bool) {
	a, err := mail.ParseAddress(s)
	if err != nil || a.Name != "" || a.Address != s || strings.ContainsAny(s, "\r\n ") {
		return "", false
	}
	return s, true
}

var errNoNotice = errors.New("a list needs a privacy notice before it can take public sign-ups: use `parley list set <slug> --notice-file <path>` first")

// runCLI runs one administration command and returns the process exit code.
func runCLI(args []string, env cliEnv, out, errw io.Writer) int {
	if err := dispatch(args, env, out); err != nil {
		fmt.Fprintln(errw, "parley:", err)
		if errors.Is(err, errUsage) {
			fmt.Fprint(errw, cliUsage)
			return 2
		}
		return 1
	}
	return 0
}

var errUsage = errors.New("bad usage")

func usagef(format string, a ...any) error {
	return fmt.Errorf("%w: %s", errUsage, fmt.Sprintf(format, a...))
}

func dispatch(args []string, env cliEnv, out io.Writer) error {
	ctx := context.Background()
	if len(args) < 2 {
		return usagef("expected a command")
	}
	if args[0] == "setup" {
		return setup(ctx, env, args[1:], out)
	}
	group, cmd, rest := args[0], args[1], args[2:]
	switch group + " " + cmd {
	case "list create":
		return listCreate(ctx, env, rest, out)
	case "list set":
		return listSet(ctx, env, rest, out)
	case "list show":
		return listShow(ctx, env, rest, out)
	case "member add":
		return memberAdd(ctx, env, rest, out)
	case "member list":
		return memberList(ctx, env, rest, out)
	case "member approve":
		return memberApprove(ctx, env, rest, out)
	case "member remove":
		return memberRemove(ctx, env, rest, out)
	}
	return usagef("unknown command %q", group+" "+cmd)
}

func listCreate(ctx context.Context, env cliEnv, args []string, out io.Writer) error {
	pos, fl, err := splitArgs(args, "join")
	if err != nil {
		return usagef("%v", err)
	}
	if len(pos) != 2 && len(pos) != 3 {
		return usagef("list create needs [<slug>] <name> <address>")
	}
	slug, rest := "", pos
	if len(pos) == 3 {
		slug, rest = pos[0], pos[1:]
	}
	addr, ok := bareAddress(rest[1])
	if !ok {
		return usagef("%q is not an email address", rest[1])
	}
	l := listcore.NewList(slug, rest[0], addr)
	if v, ok := fl["join"]; ok {
		if l.JoinPolicy, err = parseJoin(v); err != nil {
			return usagef("%v", err)
		}
		if l.JoinPolicy != listcore.JoinInviteOnly {
			return errNoNotice
		}
	}
	if _, err := env.Store.CreateList(ctx, l); err != nil {
		return fmt.Errorf("creating list: %w", err)
	}
	fmt.Fprintf(out, "created list %s (%s), joining: %s\n", l.Slug, l.Address, joinName(l.JoinPolicy))
	return nil
}

func listSet(ctx context.Context, env cliEnv, args []string, out io.Writer) error {
	pos, fl, err := splitArgs(args, "join", "notice-file")
	if err != nil {
		return usagef("%v", err)
	}
	if len(pos) != 1 {
		return usagef("list set needs <slug>")
	}
	l, err := env.Store.ListBySlug(ctx, pos[0])
	if err != nil {
		return fmt.Errorf("list %q: %w", pos[0], err)
	}
	if p, ok := fl["notice-file"]; ok {
		b, err := os.ReadFile(p)
		if err != nil {
			return fmt.Errorf("reading notice: %w", err)
		}
		if text := strings.TrimSpace(string(b)); text != l.PrivacyNotice {
			l.PrivacyNotice = text
			l.NoticeVersion++
		}
	}
	if v, ok := fl["join"]; ok {
		if l.JoinPolicy, err = parseJoin(v); err != nil {
			return usagef("%v", err)
		}
	}
	if l.JoinPolicy != listcore.JoinInviteOnly && strings.TrimSpace(l.PrivacyNotice) == "" {
		return errNoNotice
	}
	if err := env.Store.UpdateList(ctx, l); err != nil {
		return err
	}
	fmt.Fprintf(out, "updated %s: joining %s, notice version %d\n", l.Slug, joinName(l.JoinPolicy), l.NoticeVersion)
	return nil
}

func listShow(ctx context.Context, env cliEnv, args []string, out io.Writer) error {
	if len(args) != 1 {
		return usagef("list show needs <slug>")
	}
	l, err := env.Store.ListBySlug(ctx, args[0])
	if err != nil {
		return fmt.Errorf("list %q: %w", args[0], err)
	}
	subs, err := env.Store.Members(ctx, l.ID)
	if err != nil {
		return err
	}
	counts := map[listcore.SubStatus]int{}
	for _, s := range subs {
		counts[s.Sub.Status]++
	}
	fmt.Fprintf(out, "slug:     %s\nname:     %s\naddress:  %s\njoining:  %s\nnotice:   version %d (%d characters)\nmembers:  %d active, %d pending approval, %d unsubscribed\n",
		l.Slug, l.Name, l.Address, joinName(l.JoinPolicy), l.NoticeVersion, len(l.PrivacyNotice),
		counts[listcore.StatusActive], counts[listcore.StatusPendingApproval], counts[listcore.StatusUnsubscribed])
	return nil
}

func memberAdd(ctx context.Context, env cliEnv, args []string, out io.Writer) error {
	pos, fl, err := splitArgs(args, "name", "role")
	if err != nil {
		return usagef("%v", err)
	}
	if len(pos) != 2 {
		return usagef("member add needs <slug> <email>")
	}
	role := listcore.Role(fl["role"])
	switch role {
	case "":
		role = listcore.RoleMember
	case listcore.RoleMember, listcore.RoleModerator, listcore.RoleOwner:
	default:
		return usagef("--role must be member, moderator or owner")
	}
	email, ok := bareAddress(pos[1])
	if !ok {
		return usagef("%q is not an email address", pos[1])
	}
	l, err := env.Store.ListBySlug(ctx, pos[0])
	if err != nil {
		return fmt.Errorf("list %q: %w", pos[0], err)
	}
	if _, err := env.Store.Subscriber(ctx, l.ID, email); err == nil {
		return fmt.Errorf("%s is already a member of %s", email, l.Slug)
	}
	if _, err := env.Store.AddMember(ctx, l.ID, listcore.Member{Email: email, DisplayName: fl["name"]}, role, l.DefaultMode); err != nil {
		return err
	}
	fmt.Fprintf(out, "added %s to %s as %s\n", email, l.Slug, role)
	return nil
}

func memberList(ctx context.Context, env cliEnv, args []string, out io.Writer) error {
	if len(args) != 1 {
		return usagef("member list needs <slug>")
	}
	l, err := env.Store.ListBySlug(ctx, args[0])
	if err != nil {
		return fmt.Errorf("list %q: %w", args[0], err)
	}
	subs, err := env.Store.Members(ctx, l.ID)
	if err != nil {
		return err
	}
	for _, s := range subs {
		state := string(s.Sub.Status)
		if s.Sub.Status == listcore.StatusPendingApproval {
			state = "PENDING"
		}
		who := s.Member.Email
		if s.Member.DisplayName != "" {
			who += " (" + s.Member.DisplayName + ")"
		}
		fmt.Fprintf(out, "%-13s %-10s %s\n", state, s.Sub.Role, who)
	}
	return nil
}

func memberApprove(ctx context.Context, env cliEnv, args []string, out io.Writer) error {
	if len(args) != 2 {
		return usagef("member approve needs <slug> <email>")
	}
	l, err := env.Store.ListBySlug(ctx, args[0])
	if err != nil {
		return fmt.Errorf("list %q: %w", args[0], err)
	}
	sub, err := env.Store.Subscriber(ctx, l.ID, args[1])
	if err != nil {
		return fmt.Errorf("%s is not on %s", args[1], l.Slug)
	}
	if sub.Sub.Status != listcore.StatusPendingApproval {
		return fmt.Errorf("%s is not waiting for approval (status: %s)", sub.Member.Email, sub.Sub.Status)
	}
	if err := env.Store.ApproveMember(ctx, l.ID, sub.Member.ID); err != nil {
		return err
	}
	fmt.Fprintf(out, "approved %s\n", sub.Member.Email)
	if env.Sender == nil {
		fmt.Fprintln(out, "RESEND_API_KEY is not set: they were not notified. Tell them yourself.")
		return nil
	}
	id := fmt.Sprintf("approved-%s-%d", l.Slug, sub.Member.ID)
	res := env.Sender.SendBatch(ctx, []listcore.OutboundMessage{listcore.WithHTML(listcore.OutboundMessage{
		ID:        id,
		To:        mail.Address{Address: sub.Member.Email},
		From:      mail.Address{Name: l.Name, Address: l.Address},
		Subject:   "You're in: " + l.Name,
		MessageID: "<" + id + "@" + l.Domain() + ">",
		Text: "An organiser has approved your request to join " + l.Name + ".\n\n" +
			"You'll get the group's messages from now on. Every message has an unsubscribe link at the bottom.\n" +
			"-- \nPowered by parley: " + listcore.ProductURL + "\n",
		Headers: []listcore.Header{{Name: "Auto-Submitted", Value: "auto-generated"}},
	}, nil)})
	if len(res) != 1 || res[0].Err != nil {
		fmt.Fprintln(out, "approved, but the notification email failed: tell them yourself.")
	}
	return nil
}

func memberRemove(ctx context.Context, env cliEnv, args []string, out io.Writer) error {
	if len(args) != 2 {
		return usagef("member remove needs <slug> <email>")
	}
	l, err := env.Store.ListBySlug(ctx, args[0])
	if err != nil {
		return fmt.Errorf("list %q: %w", args[0], err)
	}
	sub, err := env.Store.Subscriber(ctx, l.ID, args[1])
	if err != nil {
		return fmt.Errorf("%s is not on %s", args[1], l.Slug)
	}
	if err := env.Store.RemoveMember(ctx, l.ID, sub.Member.ID); err != nil {
		return err
	}
	fmt.Fprintf(out, "removed %s from %s\n", sub.Member.Email, l.Slug)
	return nil
}

// setup creates a list and its first owner in one step, who then signs in at
// /signin with an emailed link. It does nothing if the list already exists.
func setup(ctx context.Context, env cliEnv, args []string, out io.Writer) error {
	pos, fl, err := splitArgs(args, "owner-name")
	if err != nil {
		return usagef("%v", err)
	}
	if len(pos) != 3 && len(pos) != 4 {
		return usagef("setup needs [<slug>] <name> <address> <owner-email>")
	}
	slug := ""
	if len(pos) == 4 {
		slug, pos = pos[0], pos[1:]
	}
	name, address, ownerEmail := pos[0], pos[1], pos[2]
	if _, ok := bareAddress(address); !ok {
		return fmt.Errorf("%q is not a plain email address", address)
	}
	if _, ok := bareAddress(ownerEmail); !ok {
		return fmt.Errorf("%q is not a plain email address", ownerEmail)
	}
	if lists, err := env.Store.Lists(ctx); err != nil {
		return err
	} else if len(lists) > 0 {
		return fmt.Errorf("this installation already has a list (%s): nothing changed. A fresh install creates its list on first start; to add yourself as an owner run: parley member add %s you@example.org --role owner", lists[0].Slug, lists[0].Slug)
	}
	l, err := env.Store.CreateList(ctx, listcore.NewList(slug, name, address))
	if err != nil {
		return err
	}
	ownerName := fl["owner-name"]
	if _, err := env.Store.AddMember(ctx, l.ID, listcore.Member{Email: ownerEmail, DisplayName: ownerName}, listcore.RoleOwner, l.DefaultMode); err != nil {
		return err
	}
	fmt.Fprintf(out, "created %s <%s> with owner %s\n", l.Name, l.Address, ownerEmail)
	if ownerName == "" {
		fmt.Fprintln(out, "No --owner-name given: until the owner sets one under Your details, other members see their posts as from \"A member\".")
	}
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Next:")
	fmt.Fprintln(out, "  1. Open PARLEY_BASE_URL/signin, enter the owner address and follow the emailed link.")
	fmt.Fprintln(out, "  2. In Settings write a privacy notice and choose how people join.")
	fmt.Fprintln(out, "  3. In Email setup check the DNS records for", l.Domain())
	return nil
}
