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

func TestAuthenticatorAppStatesAndTheSpentStepGuard(t *testing.T) {
	e := newEnv(t)
	a := e.member(t, "a@x.example")
	if _, err := e.s.TOTP(e.ctx, a.Member.ID); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("no app yet: %v", err)
	}
	if err := e.s.SetTOTP(e.ctx, a.Member.ID, []byte("first-secret")); err != nil {
		t.Fatal(err)
	}
	// Starting again before confirming replaces the secret.
	if err := e.s.SetTOTP(e.ctx, a.Member.ID, []byte("second-secret")); err != nil {
		t.Fatal(err)
	}
	rec, _ := e.s.TOTP(e.ctx, a.Member.ID)
	if string(rec.Secret) != "second-secret" || rec.Confirmed {
		t.Fatalf("pending record: %+v", rec)
	}
	// A step cannot be spent before it is confirmed.
	if ok, _ := e.s.UseTOTPStep(e.ctx, a.Member.ID, 5); ok {
		t.Fatal("a pending app accepted a step")
	}
	if err := e.s.ConfirmTOTP(e.ctx, a.Member.ID, 100); err != nil {
		t.Fatal(err)
	}
	if err := e.s.ConfirmTOTP(e.ctx, a.Member.ID, 100); !errors.Is(err, listcore.ErrNotFound) {
		t.Fatalf("confirmed twice: %v", err)
	}
	// Once confirmed, the secret can no longer be swapped out from under it.
	e.s.SetTOTP(e.ctx, a.Member.ID, []byte("hijack"))
	if rec, _ := e.s.TOTP(e.ctx, a.Member.ID); string(rec.Secret) != "second-secret" || !rec.Confirmed || rec.LastStep != 100 {
		t.Fatalf("confirmed record changed: %+v", rec)
	}
	for _, c := range []struct {
		step int64
		ok   bool
	}{{100, false}, {99, false}, {101, true}, {101, false}, {150, true}} {
		got, err := e.s.UseTOTPStep(e.ctx, a.Member.ID, c.step)
		if err != nil || got != c.ok {
			t.Fatalf("step %d: got %v %v, want %v", c.step, got, err, c.ok)
		}
	}
	if ok, _ := e.s.UseTOTPStep(e.ctx, a.Member.ID, 150); ok {
		t.Fatal("a step was spent twice")
	}
}

func TestRecoveryCodesAreSpentOnceAndReplacedWhole(t *testing.T) {
	e := newEnv(t)
	a, b := e.member(t, "a@x.example"), e.member(t, "b@x.example")
	if err := e.s.ReplaceRecoveryCodes(e.ctx, a.Member.ID, []string{"h1", "h2", "h3"}); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.s.RecoveryCodesLeft(e.ctx, a.Member.ID); n != 3 {
		t.Fatalf("left = %d", n)
	}
	if ok, _ := e.s.UseRecoveryCode(e.ctx, b.Member.ID, "h1"); ok {
		t.Fatal("someone else's code was spent")
	}
	if ok, _ := e.s.UseRecoveryCode(e.ctx, a.Member.ID, "h1"); !ok {
		t.Fatal("a good code was refused")
	}
	if ok, _ := e.s.UseRecoveryCode(e.ctx, a.Member.ID, "h1"); ok {
		t.Fatal("a code was spent twice")
	}
	if err := e.s.ReplaceRecoveryCodes(e.ctx, a.Member.ID, []string{"n1"}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := e.s.UseRecoveryCode(e.ctx, a.Member.ID, "h2"); ok {
		t.Fatal("an old code survived a new set")
	}
	if n, _ := e.s.RecoveryCodesLeft(e.ctx, a.Member.ID); n != 1 {
		t.Fatalf("left = %d", n)
	}
}

func TestResetTwoStepKeepsPasskeysAndListsWhoHasASecondStep(t *testing.T) {
	e := newEnv(t)
	a, b := e.member(t, "a@x.example"), e.member(t, "b@x.example")
	e.s.SetTOTP(e.ctx, a.Member.ID, []byte("s"))
	e.s.ConfirmTOTP(e.ctx, a.Member.ID, 1)
	e.s.ReplaceRecoveryCodes(e.ctx, a.Member.ID, []string{"h"})
	e.s.AddPasskey(e.ctx, listcore.Passkey{MemberID: a.Member.ID, Kind: listcore.KindSecurityKey, CredentialID: []byte("k"), Name: "key", Credential: []byte("{}"), CreatedAt: *e.now})
	e.s.AddPasskey(e.ctx, listcore.Passkey{MemberID: a.Member.ID, CredentialID: []byte("p"), Name: "phone", Credential: []byte("{}"), CreatedAt: *e.now})
	e.s.SetTOTP(e.ctx, b.Member.ID, []byte("pending-only"))

	on, err := e.s.TwoStepMembers(e.ctx, e.list.ID)
	if err != nil || !on[a.Member.ID] || on[b.Member.ID] {
		t.Fatalf("who has a second step: %v %v (a setup still in progress must not count)", on, err)
	}
	if err := e.s.ResetTwoStep(e.ctx, a.Member.ID); err != nil {
		t.Fatal(err)
	}
	if on, _ := e.s.TwoStepMembers(e.ctx, e.list.ID); len(on) != 0 {
		t.Fatalf("still on after reset: %v", on)
	}
	if n, _ := e.s.RecoveryCodesLeft(e.ctx, a.Member.ID); n != 0 {
		t.Error("recovery codes survived")
	}
	ps, _ := e.s.Passkeys(e.ctx, a.Member.ID)
	if len(ps) != 1 || ps[0].Kind != listcore.KindPasskey {
		t.Fatalf("a reset must leave passkeys alone: %+v", ps)
	}
}
