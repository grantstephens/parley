package listcore_test

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/grantstephens/parley/listcore"
	"github.com/grantstephens/parley/provider/fake"
)

func (f *fx) admin() (*listcore.Admin, *fake.Sender, *listcore.Joiner) {
	fk := fake.New()
	clock := func() time.Time { return *f.now }
	signer, _ := listcore.NewSigner(bytes.Repeat([]byte{6}, 32), nil, clock)
	j := &listcore.Joiner{Store: f.st, Sender: fk, Signer: signer, Limiter: listcore.NewLimiter(clock), Now: clock, BaseURL: "https://lists.example.org"}
	return &listcore.Admin{Store: f.st, Sender: fk, Signer: signer, Now: clock, BaseURL: "https://lists.example.org"}, fk, j
}

func TestExportCarriesTheWholeConsentRecordAndDefusesFormulas(t *testing.T) {
	f := newFx(t)
	a, _, _ := f.admin()
	f.st.SetProfile(f.ctx, f.bob.Member.ID, "=HYPERLINK(\"http://evil\")", false)
	var buf bytes.Buffer
	if err := a.ExportCSV(f.ctx, f.list, &buf); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(&buf).ReadAll()
	if err != nil || len(rows) != 5 {
		t.Fatalf("%d rows, %v", len(rows), err)
	}
	if strings.Join(rows[0], ",") != strings.Join(listcore.CSVColumns, ",") {
		t.Fatalf("header %v", rows[0])
	}
	for _, r := range rows[1:] {
		if r[1] == "=HYPERLINK(\"http://evil\")" {
			t.Fatal("formula left live in the export")
		}
	}
	found := false
	for _, r := range rows[1:] {
		if strings.HasPrefix(r[1], "'=") {
			found = true
		}
	}
	if !found {
		t.Fatal("the quoted formula is missing")
	}
}

func TestImportRoundTripsAnExportAndMarksConsentUnverified(t *testing.T) {
	f := newFx(t)
	a, _, _ := f.admin()
	var buf bytes.Buffer
	a.ExportCSV(f.ctx, f.list, &buf)

	other, _ := f.st.CreateList(f.ctx, listcore.NewList("other", "Other", "other@lists.example.org"))
	rep, err := a.ImportCSV(f.ctx, other, &buf, listcore.ImportOptions{})
	if err != nil || rep.Added != 4 || rep.Invalid != 0 {
		t.Fatalf("%+v %v", rep, err)
	}
	s, err := f.st.Subscriber(f.ctx, other.ID, "bob@members.example.org")
	if err != nil || !s.Sub.Active || !s.Sub.ConsentUnverified || s.Sub.Method != listcore.MethodImport {
		t.Fatalf("%+v %v", s.Sub, err)
	}
	d, _ := f.st.Subscriber(f.ctx, other.ID, "dee@members.example.org")
	if d.Sub.Role != listcore.RoleModerator {
		t.Errorf("moderator role lost: %v", d.Sub.Role)
	}
}

func TestImportRejectsBadRowsKeepsGoodOnesAndNeverCreatesOwners(t *testing.T) {
	f := newFx(t)
	a, _, _ := f.admin()
	csvText := "\ufeffEmail,Name,Role,Mode\n" +
		"new@x.example,New Person,owner,all\n" +
		"not-an-email,Bad,,\n" +
		"\"Evil <x@y.example>\",Hdr,,\n" +
		"bob@members.example.org,Bob again,,\n" +
		"web@x.example,Web,,carrier-pigeon\n"
	rep, err := a.ImportCSV(f.ctx, f.list, strings.NewReader(csvText), listcore.ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Added != 2 || rep.Skipped != 1 || rep.Invalid != 2 || len(rep.Problems) != 2 {
		t.Fatalf("%+v", rep)
	}
	s, _ := f.st.Subscriber(f.ctx, f.list.ID, "new@x.example")
	if s.Sub.Role != listcore.RoleMember {
		t.Fatalf("an import made an owner: %v", s.Sub.Role)
	}
	w, _ := f.st.Subscriber(f.ctx, f.list.ID, "web@x.example")
	if w.Sub.Mode != f.list.DefaultMode {
		t.Fatalf("bad mode kept: %v", w.Sub.Mode)
	}
}

func TestImportWithoutAnEmailColumnOrWithTooManyRowsIsRefused(t *testing.T) {
	f := newFx(t)
	a, _, _ := f.admin()
	if _, err := a.ImportCSV(f.ctx, f.list, strings.NewReader("name\nx\n"), listcore.ImportOptions{}); err == nil {
		t.Fatal("no email column accepted")
	}
	if _, err := a.ImportCSV(f.ctx, f.list, strings.NewReader(""), listcore.ImportOptions{}); err == nil {
		t.Fatal("empty file accepted")
	}
	var b strings.Builder
	b.WriteString("email\n")
	for i := 0; i < listcore.MaxImportRows+1; i++ {
		b.WriteString("u")
		b.WriteString(strings.Repeat("a", 1+i%7))
		b.WriteString(string(rune('a'+i%26)) + "@x.example\n")
	}
	if _, err := a.ImportCSV(f.ctx, f.list, strings.NewReader(b.String()), listcore.ImportOptions{}); err == nil {
		t.Fatal("oversize file accepted")
	}
}

func TestReconfirmImportSendsNoListMailUntilTheyPressConfirm(t *testing.T) {
	f := newFx(t)
	a, fk, j := f.admin()
	rep, err := a.ImportCSV(f.ctx, f.list, strings.NewReader("email,name\nnew@x.example,New\n"), listcore.ImportOptions{Reconfirm: true})
	if err != nil || rep.Added != 1 || len(rep.Pending) != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	if n, err := a.SendReconfirmations(f.ctx, f.list); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if n, _ := a.SendReconfirmations(f.ctx, f.list); n != 1 || len(fk.Sent()) != 1 {
		t.Fatalf("a second press mailed twice: sent=%d", len(fk.Sent()))
	}
	// A post while they are pending does not reach them.
	f.ingest(f.msg("jane@members.example.org", "<p@x>"))
	f.deliverWith(fk)
	for _, m := range fk.Sent() {
		if m.To.Address == "new@x.example" && !strings.Contains(m.Subject, "confirm") {
			t.Fatalf("pending member got list mail: %q", m.Subject)
		}
	}
	tok := regexp.MustCompile(`/r/([A-Za-z0-9_.\-]+)`).FindStringSubmatch(fk.Sent()[0].Text)[1]
	if v, err := j.ReconfirmView(f.ctx, tok); err != nil || v.Email != "new@x.example" {
		t.Fatalf("%+v %v", v, err)
	}
	s, _ := f.st.Subscriber(f.ctx, f.list.ID, "new@x.example")
	if s.Sub.Active {
		t.Fatal("viewing the page confirmed")
	}
	if res, _, err := j.Reconfirm(f.ctx, tok); err != nil || res != listcore.ConfirmJoined {
		t.Fatalf("%v %v", res, err)
	}
	if res, _, _ := j.Reconfirm(f.ctx, tok); res != listcore.ConfirmAlready {
		t.Fatalf("second press: %v", res)
	}
	s, _ = f.st.Subscriber(f.ctx, f.list.ID, "new@x.example")
	if !s.Sub.Active || s.Sub.ConsentUnverified {
		t.Fatalf("%+v", s.Sub)
	}
	if _, err := j.ReconfirmView(f.ctx, "junk"); !errors.Is(err, listcore.ErrInvalidLink) {
		t.Fatalf("%v", err)
	}
}

func (f *fx) deliverWith(fk *fake.Sender) {
	f.p.Sender = fk
	f.deliver()
}

func TestErasingAnOwnerIsRefusedAndAnyoneElseIsAnonymised(t *testing.T) {
	f := newFx(t)
	a, _, _ := f.admin()
	owner, _ := f.st.AddMember(f.ctx, f.list.ID, listcore.Member{Email: "own@x.example", DisplayName: "Own"}, listcore.RoleOwner, listcore.ModeAll)
	if err := a.EraseMember(f.ctx, owner.Member.ID); err == nil {
		t.Fatal("erased an owner")
	}
	if err := a.EraseMember(f.ctx, f.bob.Member.ID); err != nil {
		t.Fatal(err)
	}
	m, _ := f.st.MemberByID(f.ctx, f.bob.Member.ID)
	if m.DisplayName != "Former member" {
		t.Fatalf("%+v", m)
	}
}

func TestMemberJSONHoldsTheDataAboutThemAndNoOneElse(t *testing.T) {
	f := newFx(t)
	a, _, _ := f.admin()
	f.ingest(f.msg("jane@members.example.org", "<j@x>"))
	b, err := a.MemberJSON(f.ctx, f.jane.Member.ID)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{"jane@members.example.org", "memberships", "privacy_notice_version", "Hello"} {
		if !strings.Contains(s, want) {
			t.Errorf("export lacks %q", want)
		}
	}
	if strings.Contains(s, "bob@members") {
		t.Error("another member's address in the export")
	}
}

// ---- DNS ----

type fakeDNS struct {
	mx  map[string][]*net.MX
	txt map[string][]string
	// cname maps a name to its CNAME target. A name without one resolves to
	// itself, as the system resolver does.
	cname map[string]string
	err   error
}

func (d fakeDNS) LookupCNAME(_ context.Context, name string) (string, error) {
	if d.err != nil {
		return "", d.err
	}
	if v, ok := d.cname[name]; ok {
		return v, nil
	}
	return name + ".", nil
}

func (d fakeDNS) LookupMX(_ context.Context, name string) ([]*net.MX, error) {
	if d.err != nil {
		return nil, d.err
	}
	if v, ok := d.mx[name]; ok {
		return v, nil
	}
	return nil, &net.DNSError{IsNotFound: true}
}

func (d fakeDNS) LookupTXT(_ context.Context, name string) ([]string, error) {
	if d.err != nil {
		return nil, d.err
	}
	if v, ok := d.txt[name]; ok {
		return v, nil
	}
	return nil, &net.DNSError{IsNotFound: true}
}

func statusOf(items []listcore.DNSItem) map[string]listcore.DNSStatus {
	m := map[string]listcore.DNSStatus{}
	for _, i := range items {
		m[strings.Fields(i.Name)[0]] = i.Status
	}
	return m
}

func TestDNSChecklistAllGood(t *testing.T) {
	d := fakeDNS{
		mx:  map[string][]*net.MX{"lists.example.org": {{Host: "inbound-smtp.eu-west-1.amazonaws.com."}}},
		txt: map[string][]string{"send.lists.example.org": {"v=spf1 include:amazonses.com ~all"}, "resend._domainkey.lists.example.org": {"p=MIGfMA0G"}, "_dmarc.lists.example.org": {"v=DMARC1; p=none; rua=mailto:a@b.example"}},
	}
	got := statusOf(listcore.CheckDNS(context.Background(), d, "Lists.Example.org.", listcore.DNSExpect{}))
	for k, v := range got {
		if v != listcore.DNSOK {
			t.Errorf("%s = %s", k, v)
		}
	}
	if len(got) != 4 {
		t.Fatalf("%v", got)
	}
}

// Newer Resend domains run on Resend's own servers, not Amazon SES: inbound MX
// at forge.rmta.net and a send subdomain that is a CNAME there, so its SPF is a
// list of addresses with no include:amazonses.com. These are the records a real
// domain was given, and the check must not call them wrong.
func TestDNSChecklistAcceptsResendOwnServers(t *testing.T) {
	d := fakeDNS{
		mx:    map[string][]*net.MX{"lists.example.org": {{Host: "receive-euw1.forge.rmta.net."}}},
		cname: map[string]string{"send.lists.example.org": "send.forge.rmta.net."},
		txt: map[string][]string{
			"send.lists.example.org":              {"v=spf1 ip4:52.3.252.119 ip4:44.222.39.36 ip4:199.249.231.0/24 ~all"},
			"resend._domainkey.lists.example.org": {"p=MIGfMA0G"},
			"_dmarc.lists.example.org":            {"v=DMARC1; p=none"},
		},
	}
	for _, i := range listcore.CheckDNS(context.Background(), d, "lists.example.org", listcore.DNSExpect{}) {
		if i.Status != listcore.DNSOK {
			t.Errorf("%s = %s: %s", i.Name, i.Status, i.Detail)
		}
	}
}

// An address list on a send subdomain that is not a CNAME to Resend is just
// somebody's SPF record, and still fails; a lookalike host is not Resend's.
func TestDNSChecklistDoesNotTrustLookalikes(t *testing.T) {
	d := fakeDNS{
		mx:    map[string][]*net.MX{"example.org": {{Host: "mx.evilforge.rmta.net."}, {Host: "inbound-smtp.eu-west-1.amazonaws.com.evil.example."}}},
		cname: map[string]string{"send.example.org": "send.notforge.rmta.net."},
		txt:   map[string][]string{"send.example.org": {"v=spf1 ip4:52.3.252.119 ~all"}},
	}
	got := statusOf(listcore.CheckDNS(context.Background(), d, "example.org", listcore.DNSExpect{}))
	if got["MX"] != listcore.DNSWarn || got["SPF"] != listcore.DNSFail {
		t.Fatalf("%v", got)
	}
}

func TestDNSChecklistApexWithOtherMXWarnsAndNamesThem(t *testing.T) {
	d := fakeDNS{mx: map[string][]*net.MX{"example.org": {{Host: "aspmx.l.google.com."}, {Host: "inbound-smtp.eu-west-1.amazonaws.com."}}}}
	items := listcore.CheckDNS(context.Background(), d, "example.org", listcore.DNSExpect{})
	if items[0].Status != listcore.DNSWarn || !strings.Contains(items[0].Detail, "aspmx.l.google.com") {
		t.Fatalf("%+v", items[0])
	}
}

func TestDNSChecklistFindsMissingAndWrongRecords(t *testing.T) {
	d := fakeDNS{txt: map[string][]string{"example.org": {"v=spf1 include:_spf.google.com ~all"}}}
	got := statusOf(listcore.CheckDNS(context.Background(), d, "example.org", listcore.DNSExpect{}))
	if got["MX"] != listcore.DNSFail || got["SPF"] != listcore.DNSFail || got["DKIM"] != listcore.DNSFail || got["DMARC"] != listcore.DNSWarn {
		t.Fatalf("%v", got)
	}
}

func TestDNSLookupFailuresAreWarningsNotFalseAlarms(t *testing.T) {
	d := fakeDNS{err: errors.New("i/o timeout")}
	for _, i := range listcore.CheckDNS(context.Background(), d, "example.org", listcore.DNSExpect{}) {
		if i.Status == listcore.DNSOK {
			t.Errorf("%s passed on a failed lookup", i.Name)
		}
		if i.Status == listcore.DNSFail {
			t.Errorf("%s failed on a timeout", i.Name)
		}
	}
}

func TestOversizeImportChangesNothing(t *testing.T) {
	f := newFx(t)
	a, _, _ := f.admin()
	var b strings.Builder
	b.WriteString("email\n")
	for i := 0; i <= listcore.MaxImportRows; i++ {
		fmt.Fprintf(&b, "p%d@x.example\n", i)
	}
	if _, err := a.ImportCSV(f.ctx, f.list, strings.NewReader(b.String()), listcore.ImportOptions{}); err == nil {
		t.Fatal("accepted")
	}
	if _, err := f.st.Subscriber(f.ctx, f.list.ID, "p0@x.example"); err == nil {
		t.Fatal("the first rows were imported before the limit was noticed")
	}
}

func TestImportAskingForConfirmationNeverResurrectsSomeoneWhoLeft(t *testing.T) {
	f := newFx(t)
	a, fk, _ := f.admin()
	f.st.Unsubscribe(f.ctx, f.list.ID, f.bob.Member.ID, listcore.ReasonMember)
	rep, err := a.ImportCSV(f.ctx, f.list, strings.NewReader("email\nbob@members.example.org\n"), listcore.ImportOptions{Reconfirm: true})
	if err != nil || rep.Skipped != 1 || rep.Added+rep.Updated != 0 {
		t.Fatalf("%+v %v", rep, err)
	}
	a.SendReconfirmations(f.ctx, f.list)
	if len(fk.Sent()) != 0 {
		t.Fatal("someone who unsubscribed was emailed")
	}
}

func TestExportThenImportKeepsNamesThatLookLikeFormulas(t *testing.T) {
	f := newFx(t)
	a, _, _ := f.admin()
	f.st.SetProfile(f.ctx, f.bob.Member.ID, "=Bob", false)
	var buf bytes.Buffer
	a.ExportCSV(f.ctx, f.list, &buf)
	other, _ := f.st.CreateList(f.ctx, listcore.NewList("o", "O", "o@lists.example.org"))
	a.ImportCSV(f.ctx, other, &buf, listcore.ImportOptions{})
	s, _ := f.st.Subscriber(f.ctx, other.ID, "bob@members.example.org")
	if s.Member.DisplayName != "=Bob" && s.Member.DisplayName != "Bob" {
		// the member already exists org-wide, so the name stays as it was
		t.Fatalf("name = %q", s.Member.DisplayName)
	}
}

func TestOnlyTheOwnersListsAppearInAnOrganisersDataDownload(t *testing.T) {
	f := newFx(t)
	a, _, _ := f.admin()
	other, _ := f.st.CreateList(f.ctx, listcore.NewList("trustees", "Trustees", "trustees@lists.example.org"))
	f.st.AddMember(f.ctx, other.ID, listcore.Member{Email: "jane@members.example.org"}, listcore.RoleMember, listcore.ModeAll)
	f.ingest(f.msg("jane@members.example.org", "<j@x>"))
	b, err := a.MemberJSONForList(f.ctx, f.list.ID, f.jane.Member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "Trustees") {
		t.Fatalf("another list's membership leaked:\n%s", b)
	}
	if !strings.Contains(string(b), "Council") {
		t.Fatalf("own list missing:\n%s", b)
	}
}

func TestTheOnlyOwnerCannotLeave(t *testing.T) {
	f := newFx(t)
	owner, _ := f.st.AddMember(f.ctx, f.list.ID, listcore.Member{Email: "own@x.example", DisplayName: "O"}, listcore.RoleOwner, listcore.ModeAll)
	if err := listcore.MayLeave(f.ctx, f.st, owner); !errors.Is(err, listcore.ErrLastOwner) {
		t.Fatalf("%v", err)
	}
	f.st.AddMember(f.ctx, f.list.ID, listcore.Member{Email: "own2@x.example", DisplayName: "O2"}, listcore.RoleOwner, listcore.ModeAll)
	if err := listcore.MayLeave(f.ctx, f.st, owner); err != nil {
		t.Fatalf("with a second owner: %v", err)
	}
	if err := listcore.MayLeave(f.ctx, f.st, f.bob); err != nil {
		t.Fatalf("a plain member: %v", err)
	}
}

func TestTheExampleCSVImportsCleanly(t *testing.T) {
	f := newFx(t)
	a, _, _ := f.admin()
	rep, err := a.ImportCSV(f.ctx, f.list, strings.NewReader(listcore.ImportExampleCSV), listcore.ImportOptions{})
	if err != nil || rep.Added != 4 || rep.Invalid != 0 || rep.Skipped != 0 {
		t.Fatalf("the sample file does not import cleanly: %+v %v", rep, err)
	}
	tom, _ := f.st.Subscriber(f.ctx, f.list.ID, "tom@example.org")
	if tom.Sub.Role != listcore.RoleModerator || tom.Sub.Mode != listcore.ModeAll {
		t.Errorf("the sample's role and mode columns are not read: %+v", tom.Sub)
	}
}

func TestResendingAConfirmationIsOnePersonAtATimeAndOncePerHour(t *testing.T) {
	f := newFx(t)
	a, fk, _ := f.admin()
	clock := func() time.Time { return *f.now }
	a.Limiter = listcore.NewLimiter(clock)
	a.Signer, _ = listcore.NewSigner(bytes.Repeat([]byte{6}, 32), nil, clock)
	rep, err := a.ImportCSV(f.ctx, f.list, strings.NewReader("email\nwaiting@x.example\nother@x.example\n"), listcore.ImportOptions{Reconfirm: true})
	if err != nil || len(rep.Pending) != 2 {
		t.Fatalf("setup: %+v %v", rep, err)
	}
	waiting, _ := f.st.Subscriber(f.ctx, f.list.ID, "waiting@x.example")
	if err := a.SendReconfirmation(f.ctx, f.list, waiting.Member.ID); err != nil {
		t.Fatal(err)
	}
	sent := fk.Sent()
	if len(sent) != 1 || sent[0].To.Address != "waiting@x.example" || !strings.Contains(sent[0].Text, "/r/") {
		t.Fatalf("a resend must mail exactly that person a fresh link: %+v", sent)
	}
	// The same person again within the hour is refused, not silently dropped.
	if err := a.SendReconfirmation(f.ctx, f.list, waiting.Member.ID); !errors.Is(err, listcore.ErrResendTooSoon) {
		t.Fatalf("second resend in an hour: %v", err)
	}
	if len(fk.Sent()) != 1 {
		t.Fatal("a refused resend still mailed")
	}
	// An hour later it is a new send, with its own ID so the provider does not dedupe it.
	*f.now = f.now.Add(61 * time.Minute)
	if err := a.SendReconfirmation(f.ctx, f.list, waiting.Member.ID); err != nil {
		t.Fatal(err)
	}
	all := fk.Sent()
	if len(all) != 2 || all[0].ID == all[1].ID {
		t.Fatalf("the later send reused the earlier send ID: %+v", all)
	}
	// Nobody else was mailed, and someone who is not waiting cannot be resent to.
	for _, m := range all {
		if m.To.Address != "waiting@x.example" {
			t.Errorf("mailed %s", m.To.Address)
		}
	}
	if err := a.SendReconfirmation(f.ctx, f.list, f.bob.Member.ID); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("an active member is not waiting to confirm: %v", err)
	}
}
