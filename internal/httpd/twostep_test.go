package httpd_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/descope/virtualwebauthn"

	"github.com/grantstephens/parley/listcore"
)

func (e *appEnv) enableTwoStep() {
	e.t.Helper()
	e.enablePasskeys()
	tf := listcore.NewTwoFactor(e.st, e.app.Auth, e.app.Passkeys, listcore.NewLimiter(func() time.Time { return e.now }), pkOrigin)
	tf.Now = func() time.Time { return e.now }
	e.app.TwoFactor = tf
}

// totpAt is an authenticator app: RFC 6238, written again here so the tests
// do not just agree with the code they are testing.
func totpAt(secret []byte, t time.Time) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(t.Unix()/30))
	mac := hmac.New(sha1.New, secret)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0xf
	n := (uint32(sum[off])&0x7f)<<24 | uint32(sum[off+1])<<16 | uint32(sum[off+2])<<8 | uint32(sum[off+3])
	return fmt.Sprintf("%06d", n%1000000)
}

// firstStep signs in by emailed link and stops where a second step is asked
// for. It returns the client (no session yet) and the consume response.
func (e *appEnv) firstStep(email string) (*client, resp) {
	e.t.Helper()
	e.now = e.now.Add(61 * time.Minute) // the per-address sign-in limit is hourly
	c := e.client()
	if r := c.post("/signin", url.Values{"email": {email}}); r.Code != 303 {
		e.t.Fatalf("signin: %d", r.Code)
	}
	link := e.lastLink(`/signin/[A-Za-z0-9_.\-]+`)
	if r := c.get(link); r.Code != 200 {
		e.t.Fatalf("button page: %d", r.Code)
	}
	return c, c.post(link, url.Values{})
}

var codeRe = regexp.MustCompile(`<code>([a-z2-7]{4}-[a-z2-7]{4}-[a-z2-7]{4}-[a-z2-7]{4})</code>`)
var keyRe = regexp.MustCompile(`<code class="setup-key">([A-Z2-7 ]+)</code>`)

// enrolApp sets an authenticator app up through the pages and returns its
// secret and the recovery codes shown.
func (e *appEnv) enrolApp(c *client) (secret []byte, recovery []string) {
	e.t.Helper()
	page := c.act("/me/2fa/app/start", nil)
	if page.Code != 200 || !strings.Contains(page.Body, "<svg") || !strings.Contains(page.Body, `class="setup-key"`) {
		e.t.Fatalf("setup page: %d %s", page.Code, page.Body)
	}
	m := keyRe.FindStringSubmatch(page.Body)
	if m == nil {
		e.t.Fatalf("no setup key on the page: %s", page.Body)
	}
	secret = base32decode(e.t, strings.ReplaceAll(m[1], " ", ""))
	r := c.act("/me/2fa/app/confirm", url.Values{"code": {totpAt(secret, e.now)}})
	if r.Code != 200 {
		e.t.Fatalf("confirm: %d %s", r.Code, r.Body)
	}
	for _, m := range codeRe.FindAllStringSubmatch(r.Body, -1) {
		recovery = append(recovery, m[1])
	}
	return secret, recovery
}

func TestAuthenticatorAppSetupAndTheSecondStep(t *testing.T) {
	e := newAppEnv(t)
	e.enableTwoStep()
	c := e.signIn("mod@example.org")

	// A wrong code does not turn it on.
	page := c.act("/me/2fa/app/start", nil)
	if r := c.act("/me/2fa/app/confirm", url.Values{"code": {"000000"}}); r.Code != 400 || !strings.Contains(html.UnescapeString(r.Body), "didn't match") {
		t.Fatalf("wrong setup code: %d", r.Code)
	}
	_ = page
	sentBefore := len(e.fk.Sent())
	secret, recovery := e.enrolApp(c)
	if len(recovery) != 10 {
		t.Fatalf("expected 10 recovery codes on the first second step, got %d", len(recovery))
	}
	if sent := e.fk.Sent(); len(sent) != sentBefore+1 || !strings.Contains(sent[len(sent)-1].Subject, "Two-step sign-in was turned on") {
		t.Fatalf("no notice that two-step was turned on: %+v", sent[sentBefore:])
	}
	if !strings.Contains(c.get("/me").Body, `class="pill pill-accent">on<`) {
		t.Error("My account does not say two-step is on")
	}
	// The codes are shown once: the stored copy is hashes only.
	if body := c.get("/me/2fa").Body; strings.Contains(body, recovery[0]) || !strings.Contains(body, "10</strong> unused codes") {
		t.Fatalf("the manage page: %s", body)
	}

	t.Run("a link alone no longer signs in", func(t *testing.T) {
		fresh, r := e.firstStep("mod@example.org")
		if r.Code != 303 || r.Header.Get("Location") != "/signin/2fa" {
			t.Fatalf("consume: %d %v", r.Code, r.Header)
		}
		if got := fresh.get("/me"); got.Code == 200 {
			t.Fatal("the first step alone gave a session")
		}
		if page := fresh.get("/signin/2fa"); page.Code != 200 || !strings.Contains(page.Body, `name="code"`) ||
			strings.Contains(page.Body, "<script") || strings.Contains(page.Header.Get("Content-Security-Policy"), "script-src") {
			t.Fatalf("second step page: %d csp=%q", page.Code, page.Header.Get("Content-Security-Policy"))
		}
		if r := fresh.post("/signin/2fa", url.Values{"code": {"123456"}}); r.Code != 400 || !strings.Contains(html.UnescapeString(r.Body), "didn't work") {
			t.Fatalf("wrong code: %d", r.Code)
		}
		if got := fresh.get("/me"); got.Code == 200 {
			t.Fatal("a wrong code gave a session")
		}
		if r := fresh.post("/signin/2fa", url.Values{"code": {totpAt(secret, e.now)}}); r.Code != 303 {
			t.Fatalf("right code: %d %s", r.Code, r.Body)
		}
		if got := fresh.get("/me"); got.Code != 200 {
			t.Fatalf("no session after the right code: %d", got.Code)
		}
	})

	t.Run("a code cannot be used twice, but the next one can", func(t *testing.T) {
		// The code the last sub-test spent is the same time step: refused.
		again, _ := e.firstStepSameClock("mod@example.org")
		if r := again.post("/signin/2fa", url.Values{"code": {totpAt(secret, e.now)}}); r.Code != 400 {
			t.Fatalf("a spent code was accepted again: %d", r.Code)
		}
		e.now = e.now.Add(30 * time.Second)
		if r := again.post("/signin/2fa", url.Values{"code": {totpAt(secret, e.now)}}); r.Code != 303 {
			t.Fatalf("the next step's code: %d %s", r.Code, r.Body)
		}
	})

	t.Run("a recovery code signs in once", func(t *testing.T) {
		fresh, _ := e.firstStep("mod@example.org")
		before := len(e.fk.Sent())
		if r := fresh.post("/signin/2fa", url.Values{"code": {strings.ToUpper(recovery[0])}}); r.Code != 303 {
			t.Fatalf("recovery code: %d %s", r.Code, r.Body)
		}
		if sent := e.fk.Sent(); len(sent) != before+1 || !strings.Contains(sent[len(sent)-1].Text, "9 recovery codes left") {
			t.Fatalf("no notice that a recovery code was used: %+v", sent[before:])
		}
		again, _ := e.firstStep("mod@example.org")
		if r := again.post("/signin/2fa", url.Values{"code": {recovery[0]}}); r.Code != 400 {
			t.Fatalf("a recovery code worked twice: %d", r.Code)
		}
	})

	t.Run("too many wrong tries drop the sign-in", func(t *testing.T) {
		fresh, _ := e.firstStep("mod@example.org")
		var last resp
		for i := 0; i < 6; i++ {
			last = fresh.post("/signin/2fa", url.Values{"code": {fmt.Sprintf("11111%d", i)}})
		}
		if last.Code != 429 || !strings.Contains(last.Body, "Too many wrong codes") {
			t.Fatalf("sixth wrong code: %d %s", last.Code, last.Body)
		}
		// Even the right code now needs a new link.
		e.now = e.now.Add(30 * time.Second)
		if r := fresh.post("/signin/2fa", url.Values{"code": {totpAt(secret, e.now)}}); r.Code == 303 {
			t.Fatal("the right code worked after the sign-in was dropped")
		}
	})

	t.Run("no waiting sign-in, no page", func(t *testing.T) {
		if r := e.client().get("/signin/2fa"); !strings.Contains(r.Body, "timed out") {
			t.Fatalf("a stranger saw the second step: %d", r.Code)
		}
		if r := e.client().post("/signin/2fa", url.Values{"code": {totpAt(secret, e.now)}}); r.Code == 303 {
			t.Fatal("a code with no waiting sign-in made a session")
		}
	})
}

// firstStepSameClock is firstStep without moving the clock, for tests of
// the same time step.
func (e *appEnv) firstStepSameClock(email string) (*client, resp) {
	e.t.Helper()
	e.now = e.now.Add(-61 * time.Minute)
	return e.firstStep(email)
}

func TestPasskeySkipsTheSecondStepAndRemovingTheAppTurnsItOff(t *testing.T) {
	e := newAppEnv(t)
	e.enableTwoStep()
	c := e.signIn("mem@example.org")
	e.enrolApp(c)
	dev := newDevice()
	if r := dev.register(t, c, e.member.Member.ID, "Phone"); r.Code != 200 {
		t.Fatalf("register passkey: %d %s", r.Code, r.Body)
	}
	// A passkey is two factors already: no second step.
	if r := dev.signIn(t, e.client(), e.member.Member.ID); r.Code != 200 {
		t.Fatalf("passkey sign-in with two-step on: %d %s", r.Code, r.Body)
	}

	// Turning it off: a confirmation page first, then the codes go with it.
	if r := c.get("/me/2fa/app/remove/confirm"); r.Code != 200 || !strings.Contains(r.Body, "Remove the authenticator app?") {
		t.Fatalf("confirm: %d", r.Code)
	}
	if r := c.act("/me/2fa/app/remove", nil); r.Code != 200 || !strings.Contains(r.Body, "Authenticator app removed") {
		t.Fatalf("remove: %d %s", r.Code, r.Body)
	}
	if left, _ := e.st.RecoveryCodesLeft(context.Background(), e.member.Member.ID); left != 0 {
		t.Fatalf("%d recovery codes outlived the last second step", left)
	}
	if sent := e.fk.Sent(); !strings.Contains(sent[len(sent)-1].Text, "Two-step sign-in is now off") {
		t.Fatalf("no notice: %s", sent[len(sent)-1].Text)
	}
	// Back to a link being enough.
	fresh, r := e.firstStep("mem@example.org")
	if r.Header.Get("Location") == "/signin/2fa" || fresh.get("/me").Code != 200 {
		t.Fatalf("still asked for a second step after removing it: %v", r.Header)
	}
}

func TestSecurityKeyAsASecondStep(t *testing.T) {
	e := newAppEnv(t)
	e.enableTwoStep()
	c := e.signIn("mod@example.org")

	// A plain FIDO key: no PIN, so the user is present but not verified.
	key := newDevice()
	key.auth = virtualwebauthn.NewAuthenticatorWithOptions(virtualwebauthn.AuthenticatorOptions{UserNotVerified: true})
	csrf := c.csrf()
	b := mustBegin(t, c.jsonPost("/me/2fa/keys/begin", csrf, "{}"))
	opts, err := virtualwebauthn.ParseAttestationOptions(string(b.Options))
	if err != nil {
		t.Fatal(err)
	}
	key.auth.Options.UserHandle = handle(e.mod.Member.ID)
	answer := virtualwebauthn.CreateAttestationResponse(key.rp, key.auth, key.cred, *opts)
	if r := c.jsonPost("/me/2fa/keys/finish?ref="+url.QueryEscape(b.Ref)+"&name=Blue+key", csrf, answer); r.Code != 200 {
		t.Fatalf("add key: %d %s", r.Code, r.Body)
	}
	manage := c.get("/me/2fa").Body
	if !strings.Contains(manage, "Blue key") || !strings.Contains(manage, "no recovery codes") {
		t.Fatalf("manage page after adding a key: %s", manage)
	}
	// It is not a passkey: it does not appear there and cannot sign anyone in.
	if strings.Contains(c.get("/me").Body, "Blue key") {
		t.Error("a security key is listed among the passkeys")
	}
	if r := key.signIn(t, e.client(), e.mod.Member.ID); r.Code != 401 {
		t.Fatalf("a security key signed someone in on its own: %d %s", r.Code, r.Body)
	}
	// Recovery codes are made on request when the key was the first step.
	if r := c.act("/me/2fa/recovery", nil); r.Code != 200 || len(codeRe.FindAllString(r.Body, -1)) != 10 {
		t.Fatalf("recovery codes: %d", r.Code)
	}

	// Now the link is not enough, and the key finishes the job.
	fresh, r := e.firstStep("mod@example.org")
	if r.Header.Get("Location") != "/signin/2fa" {
		t.Fatalf("no second step for a member with a key: %v", r.Header)
	}
	page := fresh.get("/signin/2fa")
	if !strings.Contains(page.Body, "data-key-login") || !strings.Contains(page.Header.Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatalf("the key button or its script allowance is missing: %q", page.Header.Get("Content-Security-Policy"))
	}
	begun := mustBegin(t, fresh.jsonPost("/signin/2fa/key/begin", "", "{}"))
	aopts, err := virtualwebauthn.ParseAssertionOptions(string(begun.Options))
	if err != nil {
		t.Fatal(err)
	}
	if len(aopts.AllowCredentials) != 1 {
		t.Fatalf("the key was not asked for: %+v", aopts)
	}
	assertion := virtualwebauthn.CreateAssertionResponse(key.rp, key.auth, key.cred, *aopts)
	if r := fresh.jsonPost("/signin/2fa/key/finish?ref="+url.QueryEscape(begun.Ref), "", assertion); r.Code != 200 || !strings.Contains(r.Body, `"next":"/admin"`) {
		t.Fatalf("key answer: %d %s", r.Code, r.Body)
	}
	if fresh.get("/me").Code != 200 {
		t.Fatal("no session after the key")
	}

	// Someone with only a link, and no waiting sign-in, cannot ask for a key.
	if r := e.client().jsonPost("/signin/2fa/key/begin", "", "{}"); r.Code != 401 {
		t.Errorf("key challenge with no waiting sign-in: %d", r.Code)
	}
	// A different device cannot answer for the key.
	other, _ := e.firstStep("mod@example.org")
	ob := mustBegin(t, other.jsonPost("/signin/2fa/key/begin", "", "{}"))
	oo, _ := virtualwebauthn.ParseAssertionOptions(string(ob.Options))
	stranger := virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2)
	bad := virtualwebauthn.CreateAssertionResponse(key.rp, key.auth, stranger, *oo)
	if r := other.jsonPost("/signin/2fa/key/finish?ref="+url.QueryEscape(ob.Ref), "", bad); r.Code != 401 {
		t.Errorf("an unregistered key was accepted: %d", r.Code)
	}
}

func TestAnOwnerCanResetSomeoneElsesTwoStepAndNobodyElseCan(t *testing.T) {
	e := newAppEnv(t)
	e.enableTwoStep()
	mod := e.signIn("mod@example.org")
	e.enrolApp(mod)
	owner := e.signIn("owner@example.org")

	members := owner.get("/admin/club/members").Body
	resetPath := fmt.Sprintf("/admin/club/members/%d/reset2fa", e.mod.Member.ID)
	if !strings.Contains(members, resetPath+"/confirm") {
		t.Fatalf("the owner is not offered a reset: %s", members)
	}
	if strings.Contains(members, fmt.Sprintf("/admin/club/members/%d/reset2fa/confirm", e.member.Member.ID)) {
		t.Error("a reset is offered for someone with no second step")
	}
	if r := owner.get(resetPath + "/confirm"); r.Code != 200 || !strings.Contains(r.Body, "Reset two-step sign-in for") {
		t.Fatalf("confirm page: %d", r.Code)
	}
	// A moderator may not, not even on a plain member or themselves.
	if r := mod.act(resetPath, nil); r.Code != 400 {
		t.Errorf("a moderator reset two-step: %d", r.Code)
	}
	if r := owner.act(fmt.Sprintf("/admin/club/members/%d/reset2fa", e.owner.Member.ID), nil); r.Code != 400 {
		t.Errorf("an owner reset their own from the admin: %d", r.Code)
	}
	before := len(e.fk.Sent())
	if r := owner.act(resetPath, nil); r.Code != 200 || !strings.Contains(r.Body, "reset") {
		t.Fatalf("reset: %d %s", r.Code, r.Body)
	}
	if sent := e.fk.Sent(); len(sent) != before+1 || sent[len(sent)-1].To.Address != "mod@example.org" || !strings.Contains(sent[len(sent)-1].Subject, "reset") {
		t.Fatalf("the person was not told: %+v", sent[before:])
	}
	if _, r := e.firstStep("mod@example.org"); r.Header.Get("Location") == "/signin/2fa" {
		t.Fatal("still asked for a second step after the reset")
	}
	if left, _ := e.st.RecoveryCodesLeft(context.Background(), e.mod.Member.ID); left != 0 {
		t.Errorf("%d recovery codes survived the reset", left)
	}
}

func TestTwoStepPagesStayPlainUnlessTheyNeedTheScript(t *testing.T) {
	e := newAppEnv(t)
	e.enableTwoStep()
	c := e.signIn("mem@example.org")
	manage := c.get("/me/2fa")
	if !strings.Contains(manage.Header.Get("Content-Security-Policy"), "script-src 'self'") || !strings.Contains(manage.Body, "data-key-add") {
		t.Errorf("the manage page cannot add a key: %q", manage.Header.Get("Content-Security-Policy"))
	}
	// The setup page shows a QR code as inline SVG, which needs no script or image.
	setup := c.act("/me/2fa/app/start", nil)
	if csp := setup.Header.Get("Content-Security-Policy"); strings.Contains(csp, "script-src") || !strings.Contains(setup.Body, "<svg") {
		t.Errorf("setup page: csp=%q", csp)
	}
	// Signed out, none of it is there.
	if r := e.client().get("/me/2fa"); r.Code != 303 {
		t.Errorf("signed-out manage page: %d", r.Code)
	}
	if r := e.client().post("/me/2fa/app/confirm", url.Values{"code": {"123456"}}); r.Code == 200 {
		t.Errorf("signed-out confirm: %d", r.Code)
	}
}

func TestTwoStepIsOffWhenTheFeatureIsNotWired(t *testing.T) {
	e := newAppEnv(t) // no TwoFactor, no Passkeys
	c := e.signIn("mem@example.org")
	for _, p := range []string{"/me/2fa"} {
		if r := c.get(p); r.Code != 404 {
			t.Errorf("%s answers without the feature: %d", p, r.Code)
		}
	}
	if strings.Contains(c.get("/me").Body, "Two-step sign-in") {
		t.Error("My account offers two-step with the feature off")
	}
	if r := c.act("/me/2fa/app/start", nil); r.Code != 404 {
		t.Errorf("start: %d", r.Code)
	}
}

func TestErasingSomeoneDeletesTheirSecondSteps(t *testing.T) {
	e := newAppEnv(t)
	e.enableTwoStep()
	c := e.signIn("mem@example.org")
	e.enrolApp(c)
	ctx := context.Background()
	if err := e.app.Admin.EraseMember(ctx, e.member.Member.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.TOTP(ctx, e.member.Member.ID); err == nil {
		t.Error("the authenticator secret survived erasure")
	}
	if left, _ := e.st.RecoveryCodesLeft(ctx, e.member.Member.ID); left != 0 {
		t.Error("recovery codes survived erasure")
	}
}

func base32decode(t *testing.T, s string) []byte {
	t.Helper()
	const alpha = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	var bits, n uint
	var out []byte
	for _, r := range s {
		i := strings.IndexRune(alpha, r)
		if i < 0 {
			t.Fatalf("bad base32 %q", s)
		}
		bits = bits<<5 | uint(i)
		n += 5
		if n >= 8 {
			out = append(out, byte(bits>>(n-8)))
			n -= 8
		}
	}
	return out
}
