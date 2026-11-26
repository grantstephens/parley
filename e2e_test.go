package parley_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/grantstephens/parley/internal/testutil"
	"github.com/grantstephens/parley/listcore"
	"github.com/grantstephens/parley/provider/fake"
	"github.com/grantstephens/parley/provider/mailgun"
	"github.com/grantstephens/parley/store/sqlite"
)

func TestFixturesThroughTheWholePipeline(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(testutil.Timestamp, 0)
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "e2e.db"), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	list, err := st.CreateList(ctx, listcore.NewList("council", "Council", "council@lists.example.org"))
	if err != nil {
		t.Fatal(err)
	}
	hold := listcore.NewList("hold", "Hold", "hold@lists.example.org")
	hold.NonMemberPolicy = listcore.NonMemberHold
	if hold, err = st.CreateList(ctx, hold); err != nil {
		t.Fatal(err)
	}
	for _, m := range []struct {
		email, name string
		role        listcore.Role
	}{
		{"jane@members.example.org", "Jane Member", listcore.RoleMember},
		{"bob@members.example.org", "Bob", listcore.RoleMember},
		{"dee@members.example.org", "Dee", listcore.RoleModerator},
		{"clerk@hotmail.example", "Council Clerk", listcore.RoleOwner},
	} {
		if _, err := st.AddMember(ctx, list.ID, listcore.Member{Email: m.email, DisplayName: m.name}, m.role, listcore.ModeAll); err != nil {
			t.Fatal(err)
		}
	}

	dec := mailgun.NewDecoder(mailgun.Config{
		SigningKey:  testutil.SigningKey,
		AuthServers: []string{"mxa.eu.mailgun.org", "mxb.eu.mailgun.org"},
		Now:         func() time.Time { return now },
	})
	fk := fake.New()
	var n int
	p := &listcore.Pipeline{
		Store: st, Sender: fk,
		Now:   func() time.Time { return now },
		NewID: func() string { n++; return fmt.Sprintf("our-%d", n) },
		Links: func(s listcore.Subscriber) (string, string) {
			return fmt.Sprintf("https://lists.example.org/u/%d", s.Member.ID), fmt.Sprintf("https://lists.example.org/m/%d", s.Member.ID)
		},
	}

	run := func(r *http.Request) (listcore.IngestResult, []listcore.OutboundMessage) {
		t.Helper()
		in, err := dec.DecodeInbound(r)
		if err != nil {
			t.Fatal(err)
		}
		before := len(fk.Sent())
		res, err := p.Ingest(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Deliver(ctx, 100); err != nil {
			t.Fatal(err)
		}
		return res, fk.Sent()[before:]
	}
	recipients := func(ms []listcore.OutboundMessage) string {
		var a []string
		for _, m := range ms {
			a = append(a, m.To.Address)
		}
		return strings.Join(a, ",")
	}

	// 1. aligned: three recipients, none to the sender.
	res, sent := run(testutil.FixturePost(t, "inbound-aligned"))
	if res.Disposition != listcore.Accepted || len(sent) != 3 {
		t.Fatalf("aligned: %+v sent=%s", res, recipients(sent))
	}
	for _, want := range []string{"bob@members.example.org", "dee@members.example.org", "clerk@hotmail.example"} {
		if !strings.Contains(recipients(sent), want) {
			t.Errorf("aligned: %s missing from %s", want, recipients(sent))
		}
	}
	if strings.Contains(recipients(sent), "jane@") {
		t.Error("sender got their own post")
	}

	// 2. forged: held, nothing sent.
	res, sent = run(testutil.FixturePost(t, "inbound-forged"))
	if res.Disposition != listcore.Held || res.Reason != "auth_failed" || len(sent) != 0 {
		t.Fatalf("forged: %+v sent=%d", res, len(sent))
	}

	// 3. send-as: rejected and not stored by default; held when the list holds non-members.
	res, sent = run(testutil.FixturePost(t, "inbound-sendas-unaligned"))
	if res.Disposition != listcore.Rejected || res.MessageID != 0 || len(sent) != 0 {
		t.Fatalf("send-as: %+v", res)
	}
	v := testutil.FixtureValues(t, "inbound-sendas-unaligned")
	v.Set("recipient", hold.Address)
	v.Set("token", "ffff000000000000000000000000000000000000000000006") // re-signed: a new token is a new webhook
	testutil.Sign(testutil.SigningKey, v)
	res, sent = run(testutil.PostValues(v))
	if res.Disposition != listcore.Held || res.Reason != "non_member" || len(sent) != 0 {
		t.Fatalf("send-as on hold list: %+v", res)
	}

	// 4. outlook with an inline image.
	logo, err := os.ReadFile("testdata/mailgun/logo.png")
	if err != nil {
		t.Fatal(err)
	}
	res, sent = run(testutil.MultipartPost(t, "inbound-outlook-inline-image", map[string][]byte{"attachment-1": logo}))
	if res.Disposition != listcore.Accepted || len(sent) != 3 {
		t.Fatalf("outlook: %+v sent=%s", res, recipients(sent))
	}
	for _, m := range sent {
		if !strings.Contains(m.HTML, "cid:logo-cid-1") || len(m.Inline) != 1 {
			t.Errorf("outlook: inline lost: html=%q inline=%d", m.HTML, len(m.Inline))
		}
		if strings.Contains(m.HTML, "http://") || strings.Contains(m.HTML, "https://t") {
			t.Errorf("remote image present: %s", m.HTML)
		}
		all := m.Text + m.HTML + m.From.String() + m.ReplyTo.String() + m.Subject
		for _, h := range m.Headers {
			all += h.Name + h.Value
		}
		if strings.Contains(strings.ToLower(all), "clerk@hotmail.example") {
			t.Errorf("sender address leaked to %s", m.To.Address)
		}
	}

	// 5. reply threads to the first post.
	res, sent = run(testutil.FixturePost(t, "inbound-reply"))
	if res.Disposition != listcore.Accepted || len(sent) == 0 {
		t.Fatalf("reply: %+v", res)
	}
	for _, m := range sent {
		if m.InReplyTo != "<our-1@lists.example.org>" {
			t.Errorf("reply InReplyTo = %q", m.InReplyTo)
		}
	}
}
