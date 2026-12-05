package httpd_test

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/descope/virtualwebauthn"

	"github.com/grantstephens/parley/listcore"
)

const pkOrigin = "https://club.example.org"

// A passkey device for the tests: a virtual authenticator holding one credential.
type device struct {
	rp   virtualwebauthn.RelyingParty
	auth virtualwebauthn.Authenticator
	cred virtualwebauthn.Credential
}

func newDevice() *device {
	return &device{
		rp:   virtualwebauthn.RelyingParty{Name: "club.example.org", ID: "club.example.org", Origin: pkOrigin},
		auth: virtualwebauthn.NewAuthenticator(),
		cred: virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2),
	}
}

// handle is the user handle the server files passkeys under for a member.
func handle(memberID int64) []byte {
	b := make([]byte, 9)
	b[0] = 'm'
	binary.BigEndian.PutUint64(b[1:], uint64(memberID))
	return b
}

func (e *appEnv) enablePasskeys() {
	e.t.Helper()
	pk, err := listcore.NewPasskeys(e.st, e.app.Auth, listcore.NewLimiter(func() time.Time { return e.now }), pkOrigin)
	if err != nil {
		e.t.Fatal(err)
	}
	pk.Now = func() time.Time { return e.now }
	e.app.Passkeys = pk
}

// jsonPost is what the script sends: JSON, with the CSRF token in a header.
func (c *client) jsonPost(path, csrf, body string, hdr ...string) resp {
	c.e.t.Helper()
	req, _ := http.NewRequest("POST", c.e.srv.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	return c.do(req)
}

type begun struct {
	Ref     string          `json:"ref"`
	Options json.RawMessage `json:"options"`
}

func mustBegin(t *testing.T, r resp) begun {
	t.Helper()
	if r.Code != 200 {
		t.Fatalf("begin: %d %s", r.Code, r.Body)
	}
	var b begun
	if err := json.Unmarshal([]byte(r.Body), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

// register adds the device's passkey to the signed-in client's account.
func (d *device) register(t *testing.T, c *client, memberID int64, name string) resp {
	t.Helper()
	csrf := c.csrf()
	b := mustBegin(t, c.jsonPost("/me/passkeys/begin", csrf, "{}"))
	opts, err := virtualwebauthn.ParseAttestationOptions(string(b.Options))
	if err != nil {
		t.Fatalf("parse options: %v\n%s", err, b.Options)
	}
	d.auth.Options.UserHandle = handle(memberID)
	answer := virtualwebauthn.CreateAttestationResponse(d.rp, d.auth, d.cred, *opts)
	return c.jsonPost("/me/passkeys/finish?ref="+url.QueryEscape(b.Ref)+"&name="+url.QueryEscape(name), csrf, answer)
}

// signIn runs a whole passkey sign-in as a signed-out client.
func (d *device) signIn(t *testing.T, c *client, memberID int64) resp {
	t.Helper()
	b := mustBegin(t, c.jsonPost("/passkeys/login/begin", "", "{}"))
	return d.answer(t, c, b, memberID)
}

func (d *device) answer(t *testing.T, c *client, b begun, memberID int64) resp {
	t.Helper()
	opts, err := virtualwebauthn.ParseAssertionOptions(string(b.Options))
	if err != nil {
		t.Fatalf("parse options: %v\n%s", err, b.Options)
	}
	d.auth.Options.UserHandle = handle(memberID)
	answer := virtualwebauthn.CreateAssertionResponse(d.rp, d.auth, d.cred, *opts)
	return c.jsonPost("/passkeys/login/finish?ref="+url.QueryEscape(b.Ref), "", answer)
}

func TestPasskeyRegistersAndSignsInAndTheEmailLinkStillWorks(t *testing.T) {
	e := newAppEnv(t)
	e.enablePasskeys()
	dev := newDevice()

	// Sign in by email, then add a passkey.
	c := e.signIn("mod@example.org")
	before := len(e.fk.Sent())
	if r := dev.register(t, c, e.mod.Member.ID, "My phone"); r.Code != 200 {
		t.Fatalf("register: %d %s", r.Code, r.Body)
	}
	me := c.get("/me").Body
	if !strings.Contains(me, "My phone") || !strings.Contains(me, "/me/passkeys/") {
		t.Fatalf("My account does not list the passkey: %s", me)
	}
	// The account's owner is told a passkey was added.
	sent := e.fk.Sent()
	if len(sent) != before+1 || sent[len(sent)-1].To.Address != "mod@example.org" || !strings.Contains(sent[len(sent)-1].Subject, "passkey was added") {
		t.Fatalf("no notice about the new passkey: %+v", sent[before:])
	}

	// A signed-out browser signs in with it, and lands where a moderator belongs.
	fresh := e.client()
	r := dev.signIn(t, fresh, e.mod.Member.ID)
	if r.Code != 200 || !strings.Contains(r.Body, `"next":"/admin"`) {
		t.Fatalf("passkey sign-in: %d %s", r.Code, r.Body)
	}
	if got := fresh.get("/me"); got.Code != 200 || !strings.Contains(got.Body, "mod@example.org") {
		t.Fatalf("the passkey session does not work: %d", got.Code)
	}
	// It is recorded as used.
	if !strings.Contains(fresh.get("/me").Body, "last used") {
		t.Error("My account does not show the passkey was used")
	}

	// The emailed link is untouched by any of this.
	again := e.signIn("mod@example.org")
	if again.get("/me").Code != 200 {
		t.Fatal("email sign-in stopped working once a passkey existed")
	}
}

func TestPasskeySignInIsRefusedWhenItShouldBe(t *testing.T) {
	e := newAppEnv(t)
	e.enablePasskeys()
	dev := newDevice()
	member := e.signIn("mem@example.org")
	if r := dev.register(t, member, e.member.Member.ID, "Laptop"); r.Code != 200 {
		t.Fatalf("register: %d %s", r.Code, r.Body)
	}

	t.Run("a challenge works once", func(t *testing.T) {
		c := e.client()
		b := mustBegin(t, c.jsonPost("/passkeys/login/begin", "", "{}"))
		if r := dev.answer(t, c, b, e.member.Member.ID); r.Code != 200 {
			t.Fatalf("first answer: %d %s", r.Code, r.Body)
		}
		if r := dev.answer(t, e.client(), b, e.member.Member.ID); r.Code != 401 {
			t.Fatalf("a replayed answer was accepted: %d %s", r.Code, r.Body)
		}
	})
	t.Run("a device that was never registered", func(t *testing.T) {
		other := newDevice()
		if r := other.signIn(t, e.client(), e.member.Member.ID); r.Code != 401 {
			t.Fatalf("unknown passkey accepted: %d %s", r.Code, r.Body)
		}
	})
	t.Run("someone else's user handle", func(t *testing.T) {
		if r := dev.signIn(t, e.client(), e.owner.Member.ID); r.Code != 401 {
			t.Fatalf("a passkey signed in under another member's handle: %d %s", r.Code, r.Body)
		}
	})
	t.Run("a copied key whose counter went backwards", func(t *testing.T) {
		dev.cred.Counter = 10
		if r := dev.signIn(t, e.client(), e.member.Member.ID); r.Code != 200 {
			t.Fatalf("counter 10: %d %s", r.Code, r.Body)
		}
		dev.cred.Counter = 3
		if r := dev.signIn(t, e.client(), e.member.Member.ID); r.Code != 401 {
			t.Fatalf("a passkey whose counter went backwards was accepted: %d %s", r.Code, r.Body)
		}
	})
	t.Run("a person who is no longer on any list", func(t *testing.T) {
		dev.cred.Counter = 20
		if err := e.st.Unsubscribe(context.Background(), e.list.ID, e.member.Member.ID, listcore.ReasonAdmin); err != nil {
			t.Fatal(err)
		}
		if r := dev.signIn(t, e.client(), e.member.Member.ID); r.Code != 401 {
			t.Fatalf("a removed member signed in with a passkey: %d %s", r.Code, r.Body)
		}
	})
}

func TestPasskeyEndpointsAreAsStrictAsTheForms(t *testing.T) {
	e := newAppEnv(t)
	e.enablePasskeys()
	c := e.signIn("mem@example.org")
	csrf := c.csrf()

	if r := e.client().jsonPost("/me/passkeys/begin", csrf, "{}"); r.Code != 401 {
		t.Errorf("signed-out registration: %d", r.Code)
	}
	if r := c.jsonPost("/me/passkeys/begin", "wrong", "{}"); r.Code != 403 {
		t.Errorf("wrong CSRF token: %d", r.Code)
	}
	if r := c.jsonPost("/me/passkeys/begin", "", "{}"); r.Code != 403 {
		t.Errorf("no CSRF token: %d", r.Code)
	}
	if r := c.jsonPost("/me/passkeys/begin", csrf, "{}", "Origin", "https://evil.example"); r.Code != 403 {
		t.Errorf("cross-site origin: %d", r.Code)
	}
	if r := c.jsonPost("/me/passkeys/begin", csrf, "{}", "Sec-Fetch-Site", "cross-site"); r.Code != 403 {
		t.Errorf("cross-site fetch: %d", r.Code)
	}
	if r := c.jsonPost("/passkeys/login/begin", "", "{}", "Content-Type", "text/plain"); r.Code != 403 {
		t.Errorf("a form-style content type: %d", r.Code)
	}
	if r := c.jsonPost("/me/passkeys/finish?ref=nope&name=x", csrf, "{}"); r.Code != 401 {
		t.Errorf("finishing a ceremony nobody began: %d %s", r.Code, "")
	}
	// A ceremony begun by one member cannot be finished by another.
	dev := newDevice()
	b := mustBegin(t, c.jsonPost("/me/passkeys/begin", csrf, "{}"))
	opts, _ := virtualwebauthn.ParseAttestationOptions(string(b.Options))
	dev.auth.Options.UserHandle = handle(e.member.Member.ID)
	answer := virtualwebauthn.CreateAttestationResponse(dev.rp, dev.auth, dev.cred, *opts)
	other := e.signIn("mod@example.org")
	if r := other.jsonPost("/me/passkeys/finish?ref="+url.QueryEscape(b.Ref)+"&name=x", other.csrf(), answer); r.Code != 401 {
		t.Errorf("another member finished someone else's registration: %d", r.Code)
	}
}

func TestRemovingAPasskeyNeedsConfirmationAndOnlyWorksOnYourOwn(t *testing.T) {
	e := newAppEnv(t)
	e.enablePasskeys()
	dev := newDevice()
	c := e.signIn("mem@example.org")
	if r := dev.register(t, c, e.member.Member.ID, "Old tablet"); r.Code != 200 {
		t.Fatalf("register: %d %s", r.Code, r.Body)
	}
	keys, _ := e.st.Passkeys(context.Background(), e.member.Member.ID)
	if len(keys) != 1 {
		t.Fatalf("passkeys = %d", len(keys))
	}
	path := fmt.Sprintf("/me/passkeys/%d/remove", keys[0].ID)

	if r := c.get(path + "/confirm"); r.Code != 200 || !strings.Contains(r.Body, "Old tablet") || !strings.Contains(r.Body, "emailed sign-in link works") {
		t.Fatalf("confirmation page: %d %s", r.Code, r.Body)
	}
	// Somebody else cannot see or remove it.
	mod := e.signIn("mod@example.org")
	if r := mod.get(path + "/confirm"); r.Code != 404 {
		t.Errorf("another member saw the confirmation: %d", r.Code)
	}
	if r := mod.act(path, nil); r.Code != 404 {
		t.Errorf("another member removed it: %d", r.Code)
	}
	if n, _ := e.st.Passkeys(context.Background(), e.member.Member.ID); len(n) != 1 {
		t.Fatal("the passkey was removed by someone else")
	}
	if r := c.act(path, nil); r.Code != 200 || !strings.Contains(r.Body, "Passkey removed") {
		t.Fatalf("remove: %d %s", r.Code, r.Body)
	}
	if r := dev.signIn(t, e.client(), e.member.Member.ID); r.Code != 401 {
		t.Fatalf("a removed passkey still signs in: %d", r.Code)
	}
}

func TestOnlyThePasskeyPagesRunScript(t *testing.T) {
	e := newAppEnv(t)
	// Off: no script anywhere, no button, and the endpoints are not there.
	if r := e.client().get("/signin"); strings.Contains(r.Body, "passkeys.js") || strings.Contains(r.Body, "data-passkey") ||
		strings.Contains(r.Header.Get("Content-Security-Policy"), "script-src") {
		t.Fatalf("passkeys off, yet the sign-in page changed: %s", r.Header.Get("Content-Security-Policy"))
	}
	if r := e.client().jsonPost("/passkeys/login/begin", "", "{}"); r.Code != 404 {
		t.Errorf("endpoint answers with passkeys off: %d", r.Code)
	}

	e.enablePasskeys()
	r := e.client().get("/signin")
	csp := r.Header.Get("Content-Security-Policy")
	if !strings.Contains(r.Body, `src="/static/passkeys.js?v=`) || !strings.Contains(r.Body, "data-passkey-login") ||
		!strings.Contains(csp, "script-src 'self'") || !strings.Contains(csp, "connect-src 'self'") || strings.Contains(csp, "unsafe") {
		t.Fatalf("sign-in page: csp=%q\n%s", csp, r.Body)
	}
	// The email form is still there beside it.
	if !strings.Contains(r.Body, `name="email"`) {
		t.Error("the email form went missing")
	}
	c := e.signIn("owner@example.org")
	me := c.get("/me")
	if !strings.Contains(me.Header.Get("Content-Security-Policy"), "script-src 'self'") || !strings.Contains(me.Body, "data-passkey-add") {
		t.Fatalf("My account: %q", me.Header.Get("Content-Security-Policy"))
	}
	// Everywhere else keeps the strict policy: no script at all.
	for _, p := range []string{"/admin/club/members", "/admin/club/settings", "/lists/club/archive"} {
		got := c.get(p)
		if cs := got.Header.Get("Content-Security-Policy"); strings.Contains(cs, "script-src") || strings.Contains(cs, "connect-src") || strings.Contains(got.Body, "<script") {
			t.Errorf("%s runs or allows script: %q", p, cs)
		}
	}
	js := e.client().get("/static/passkeys.js")
	if js.Code != 200 || !strings.HasPrefix(js.Header.Get("Content-Type"), "text/javascript") || js.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("script: %d %q", js.Code, js.Header.Get("Content-Type"))
	}
}

func TestErasingAPersonDeletesTheirPasskeysAndTheExportListsThem(t *testing.T) {
	e := newAppEnv(t)
	e.enablePasskeys()
	dev := newDevice()
	c := e.signIn("mem@example.org")
	if r := dev.register(t, c, e.member.Member.ID, "Kitchen iPad"); r.Code != 200 {
		t.Fatalf("register: %d %s", r.Code, r.Body)
	}
	data := c.get("/me/data")
	if !strings.Contains(data.Body, "Kitchen iPad") || strings.Contains(data.Body, "publicKey") {
		t.Fatalf("the export should name the passkey and never carry its key: %s", data.Body)
	}
	if err := e.app.Admin.EraseMember(context.Background(), e.member.Member.ID); err != nil {
		t.Fatal(err)
	}
	if keys, _ := e.st.Passkeys(context.Background(), e.member.Member.ID); len(keys) != 0 {
		t.Fatalf("erasing left %d passkeys behind", len(keys))
	}
}
