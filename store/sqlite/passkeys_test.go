package sqlite

import (
	"errors"
	"testing"
	"time"

	"github.com/grantstephens/parley/listcore"
)

func TestPasskeysBelongToTheirMemberAndCredentialIdsAreUnique(t *testing.T) {
	e := newEnv(t)
	a, b := e.member(t, "a@x.example"), e.member(t, "b@x.example")
	pk, err := e.s.AddPasskey(e.ctx, listcore.Passkey{MemberID: a.Member.ID, CredentialID: []byte{1, 2, 3}, Name: "Phone", Credential: []byte(`{"id":"AQID"}`), CreatedAt: *e.now})
	if err != nil || pk.ID == 0 {
		t.Fatalf("add: %+v %v", pk, err)
	}
	if _, err := e.s.AddPasskey(e.ctx, listcore.Passkey{MemberID: b.Member.ID, CredentialID: []byte{1, 2, 3}, Name: "Copy", Credential: []byte(`{}`), CreatedAt: *e.now}); !errors.Is(err, listcore.ErrPasskeyExists) {
		t.Fatalf("a credential id was registered twice: %v", err)
	}
	got, err := e.s.PasskeyByCredentialID(e.ctx, []byte{1, 2, 3})
	if err != nil || got.MemberID != a.Member.ID || got.Name != "Phone" || !got.LastUsedAt.IsZero() {
		t.Fatalf("lookup: %+v %v", got, err)
	}
	if _, err := e.s.PasskeyByCredentialID(e.ctx, []byte{9}); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("unknown credential: %v", err)
	}
	used := e.now.Add(time.Hour)
	if err := e.s.UpdatePasskey(e.ctx, pk.ID, []byte(`{"id":"AQID","n":1}`), used); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.s.PasskeyByCredentialID(e.ctx, []byte{1, 2, 3}); string(got.Credential) != `{"id":"AQID","n":1}` || !got.LastUsedAt.Equal(used.UTC().Truncate(time.Second)) {
		t.Fatalf("update not kept: %+v", got)
	}
	// Only the owner can delete one.
	if err := e.s.DeletePasskey(e.ctx, b.Member.ID, pk.ID); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("another member deleted it: %v", err)
	}
	if err := e.s.DeletePasskey(e.ctx, a.Member.ID, pk.ID); err != nil {
		t.Fatal(err)
	}
	if ps, _ := e.s.Passkeys(e.ctx, a.Member.ID); len(ps) != 0 {
		t.Fatalf("still there: %+v", ps)
	}
}
