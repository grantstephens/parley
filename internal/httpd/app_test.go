package httpd_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/mail"
	"net/textproto"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/grantstephens/parley/internal/httpd"
	"github.com/grantstephens/parley/listcore"
	"github.com/grantstephens/parley/provider/fake"
	"github.com/grantstephens/parley/store/sqlite"
	xwebp "golang.org/x/image/webp"
)

type appEnv struct {
	t       *testing.T
	st      *sqlite.Store
	fk      *fake.Sender
	srv     *httptest.Server
	list    listcore.List
	now     time.Time
	pipe    *listcore.Pipeline
	owner   listcore.Subscriber
	mod     listcore.Subscriber
	member  listcore.Subscriber
	counter int
	app     *httpd.App
}

func newAppEnv(t *testing.T) *appEnv {
	t.Helper()
	e := &appEnv{t: t, now: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), fk: fake.New()}
	clock := func() time.Time { return e.now }
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "app.db"), clock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e.st = st
	ctx := context.Background()
	l := listcore.NewList("club", "The Club", "club@lists.example.org")
	l.PrivacyNotice, l.NoticeVersion = "We keep your address to send list mail.", 1
	if e.list, err = st.CreateList(ctx, l); err != nil {
		t.Fatal(err)
	}
	add := func(email, name string, role listcore.Role) listcore.Subscriber {
		s, err := st.AddMember(ctx, e.list.ID, listcore.Member{Email: email, DisplayName: name}, role, listcore.ModeAll)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	e.owner = add("owner@example.org", "Olive Owner", listcore.RoleOwner)
	e.mod = add("mod@example.org", "Mo Mod", listcore.RoleModerator)
	e.member = add("mem@example.org", "Mel Member", listcore.RoleMember)

	signer, _ := listcore.NewSigner(bytes.Repeat([]byte{8}, 32), nil, clock)
	lim := listcore.NewLimiter(clock)
	e.pipe = &listcore.Pipeline{Store: st, Sender: e.fk, Now: clock, NewID: func() string { e.counter++; return fmt.Sprintf("id%d", e.counter) },
		Links: func(s listcore.Subscriber) (string, string) { return "https://x/u", "https://x/m" }}
	app := &httpd.App{
		Auth:   &listcore.Auth{Store: st, Sender: e.fk, Signer: signer, Limiter: lim, Now: clock},
		Admin:  &listcore.Admin{Store: st, Sender: e.fk, Signer: signer, Now: clock, Limiter: lim},
		Mod:    &listcore.Moderator{Store: st, Sender: e.fk, Now: clock},
		Digest: &listcore.Digester{Store: st, Sender: e.fk, Now: clock, Links: e.pipe.Links},
		Joiner: &listcore.Joiner{Store: st, Sender: e.fk, Signer: signer, Limiter: lim, Now: clock},
		Store:  st,
	}
	e.app = app
	site, err := httpd.NewSite(httpd.Site{J: app.Joiner, App: app})
	if err != nil {
		t.Fatal(err)
	}
	e.srv = httptest.NewServer(site)
	t.Cleanup(e.srv.Close)
	app.BaseURL, app.Auth.BaseURL, app.Admin.BaseURL, app.Mod.BaseURL, app.Joiner.BaseURL, app.Digest.BaseURL = e.srv.URL, e.srv.URL, e.srv.URL, e.srv.URL, e.srv.URL, e.srv.URL
	return e
}

type client struct {
	e *appEnv
	c *http.Client
}

func (e *appEnv) client() *client {
	jar, _ := cookiejar.New(nil)
	return &client{e: e, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

type resp struct {
	Code   int
	Body   string
	Header http.Header
}

func (c *client) do(req *http.Request) resp {
	c.e.t.Helper()
	r, err := c.c.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return resp{r.StatusCode, string(b), r.Header}
}

func (c *client) get(path string) resp {
	req, _ := http.NewRequest("GET", c.e.srv.URL+path, nil)
	return c.do(req)
}

func (c *client) post(path string, v url.Values) resp {
	req, _ := http.NewRequest("POST", c.e.srv.URL+path, strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return c.do(req)
}

var csrfRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// csrf scrapes the token from a page the signed-in client can open.
func (c *client) csrf() string {
	c.e.t.Helper()
	m := csrfRe.FindStringSubmatch(c.get("/me").Body)
	if m == nil {
		c.e.t.Fatal("no csrf token on /me")
	}
	return m[1]
}

func (c *client) act(path string, v url.Values) resp {
	c.e.t.Helper()
	if v == nil {
		v = url.Values{}
	}
	v.Set("csrf", c.csrf())
	return c.post(path, v)
}

func (e *appEnv) lastLink(re string) string {
	e.t.Helper()
	sent := e.fk.Sent()
	for i := len(sent) - 1; i >= 0; i-- {
		if m := regexp.MustCompile(re).FindString(sent[i].Text); m != "" {
			return m
		}
	}
	e.t.Fatalf("no mail with %s", re)
	return ""
}

// signIn runs the real flow: form, mail, button page, button.
func (e *appEnv) signIn(email string) *client {
	e.t.Helper()
	c := e.client()
	if r := c.post("/signin", url.Values{"email": {email}}); r.Code != 303 || r.Header.Get("Location") != "/signin/sent" {
		e.t.Fatalf("signin: %d %v", r.Code, r.Header)
	}
	link := e.lastLink(`/signin/[A-Za-z0-9_.\-]+`)
	if r := c.get(link); r.Code != 200 || !strings.Contains(r.Body, "Sign in") {
		e.t.Fatalf("button page: %d", r.Code)
	}
	r := c.post(link, url.Values{})
	if r.Code != 303 {
		e.t.Fatalf("consume: %d %s", r.Code, r.Body)
	}
	return c
}

func TestAnonymousVisitorsAreSentToSignIn(t *testing.T) {
	e := newAppEnv(t)
	c := e.client()
	for _, p := range []string{"/me", "/admin", "/admin/club/members", "/me/data"} {
		if r := c.get(p); r.Code != 303 || r.Header.Get("Location") != "/signin" {
			t.Errorf("%s: %d %q", p, r.Code, r.Header.Get("Location"))
		}
	}
	if r := c.post("/me/profile", url.Values{"name": {"x"}}); r.Code != 303 {
		t.Errorf("anonymous POST: %d", r.Code)
	}
}

func TestSignInIsOneButtonPressAndLinksWorkOnce(t *testing.T) {
	e := newAppEnv(t)
	c := e.client()
	c.post("/signin", url.Values{"email": {"mem@example.org"}})
	link := e.lastLink(`/signin/[A-Za-z0-9_.\-]+`)
	scanner := e.client()
	for i := 0; i < 2; i++ {
		if r := scanner.get(link); r.Code != 200 {
			t.Fatalf("scanner GET %d: %d", i, r.Code)
		}
	}
	if r := scanner.get("/me"); r.Code != 303 {
		t.Fatal("a GET signed someone in")
	}
	if r := c.post(link, url.Values{}); r.Code != 303 || r.Header.Get("Location") != "/me" {
		t.Fatalf("press: %d %q", r.Code, r.Header.Get("Location"))
	}
	if r := c.get("/me"); r.Code != 200 || !strings.Contains(r.Body, "My account") {
		t.Fatalf("me: %d", r.Code)
	}
	if r := e.client().post(link, url.Values{}); r.Code != 404 {
		t.Fatalf("reused link: %d", r.Code)
	}
}

func TestSessionCookieIsHttpOnlyAndLaxSameSite(t *testing.T) {
	e := newAppEnv(t)
	c := e.client()
	c.post("/signin", url.Values{"email": {"mem@example.org"}})
	link := e.lastLink(`/signin/[A-Za-z0-9_.\-]+`)
	r := c.post(link, url.Values{})
	found := false
	for _, sc := range r.Header.Values("Set-Cookie") {
		if strings.HasPrefix(sc, "parley_session=") {
			found = true
			if !strings.Contains(sc, "HttpOnly") || !strings.Contains(sc, "SameSite=Lax") || !strings.Contains(sc, "Max-Age=") {
				t.Errorf("weak session cookie: %s", sc)
			}
		}
	}
	if !found {
		t.Fatal("no session cookie")
	}
}

func mustURL(s string) *url.URL { u, _ := url.Parse(s); return u }

func TestStaffLinkOpenedInAnotherBrowserIsRefused(t *testing.T) {
	e := newAppEnv(t)
	laptop := e.client()
	laptop.post("/signin", url.Values{"email": {"owner@example.org"}})
	link := e.lastLink(`/signin/[A-Za-z0-9_.\-]+`)
	phone := e.client()
	if r := phone.get(link); r.Code != 404 {
		t.Fatalf("phone GET: %d", r.Code)
	}
	if r := phone.post(link, url.Values{}); r.Code != 404 {
		t.Fatalf("phone POST: %d", r.Code)
	}
	if r := laptop.post(link, url.Values{}); r.Code != 303 || r.Header.Get("Location") != "/admin" {
		t.Fatalf("laptop: %d %q", r.Code, r.Header.Get("Location"))
	}
}

func TestUnknownAddressGetsTheSamePageAndNoMail(t *testing.T) {
	e := newAppEnv(t)
	c := e.client()
	r := c.post("/signin", url.Values{"email": {"nobody@example.org"}})
	if r.Code != 303 || r.Header.Get("Location") != "/signin/sent" || len(e.fk.Sent()) != 0 {
		t.Fatalf("%d %v sent=%d", r.Code, r.Header, len(e.fk.Sent()))
	}
}

func TestPostsNeedTheSessionsCSRFTokenAndASameSiteOrigin(t *testing.T) {
	e := newAppEnv(t)
	c := e.signIn("mem@example.org")
	if r := c.post("/me/profile", url.Values{"name": {"Hacked"}}); r.Code != 403 {
		t.Fatalf("no token: %d", r.Code)
	}
	if r := c.post("/me/profile", url.Values{"name": {"Hacked"}, "csrf": {"wrong"}}); r.Code != 403 {
		t.Fatalf("wrong token: %d", r.Code)
	}
	tok := c.csrf()
	req, _ := http.NewRequest("POST", e.srv.URL+"/me/profile", strings.NewReader(url.Values{"name": {"Hacked"}, "csrf": {tok}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	if r := c.do(req); r.Code != 403 {
		t.Fatalf("cross-site: %d", r.Code)
	}
	req, _ = http.NewRequest("POST", e.srv.URL+"/me/profile", strings.NewReader(url.Values{"name": {"Hacked"}, "csrf": {tok}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.example")
	if r := c.do(req); r.Code != 403 {
		t.Fatalf("foreign origin: %d", r.Code)
	}
	m, _ := e.st.MemberByID(context.Background(), e.member.Member.ID)
	if m.DisplayName != "Mel Member" {
		t.Fatalf("a rejected post changed data: %q", m.DisplayName)
	}
	if r := c.post("/me/profile", url.Values{"name": {"Melanie"}, "csrf": {tok}}); r.Code != 200 {
		t.Fatalf("good post: %d", r.Code)
	}
}

func TestSignOutEndsTheSession(t *testing.T) {
	e := newAppEnv(t)
	c := e.signIn("mem@example.org")
	if r := c.act("/signout", nil); r.Code != 303 {
		t.Fatalf("%d", r.Code)
	}
	if r := c.get("/me"); r.Code != 303 {
		t.Fatalf("still signed in: %d", r.Code)
	}
}

func TestAdminAccessFollowsTheRole(t *testing.T) {
	e := newAppEnv(t)
	member, mod, owner := e.signIn("mem@example.org"), e.signIn("mod@example.org"), e.signIn("owner@example.org")
	type want struct{ member, mod, owner int }
	for path, w := range map[string]want{
		"/admin/club/members":            {404, 200, 200},
		"/admin/club/moderation":         {404, 200, 200},
		"/admin/club/settings":           {404, 404, 200},
		"/admin/club/import/example.csv": {404, 404, 200},
		"/admin/club/import":             {404, 404, 200},
		"/admin/club/dns":                {404, 404, 200},
		"/admin/club/members.csv":        {404, 404, 200},
		"/admin/nope/members":            {404, 404, 404},
	} {
		for who, c := range map[string]*client{"member": member, "mod": mod, "owner": owner} {
			got := c.get(path).Code
			exp := map[string]int{"member": w.member, "mod": w.mod, "owner": w.owner}[who]
			if got != exp {
				t.Errorf("%s as %s: %d, want %d", path, who, got, exp)
			}
		}
	}
	if r := member.act("/admin/club/members/"+fmt.Sprint(e.member.Member.ID)+"/role", url.Values{"role": {"owner"}}); r.Code != 404 {
		t.Fatalf("a member made themselves owner: %d", r.Code)
	}
	if r := mod.act("/admin/club/members/"+fmt.Sprint(e.member.Member.ID)+"/role", url.Values{"role": {"owner"}}); !strings.Contains(r.Body, "Only an owner") {
		t.Fatalf("a moderator changed a role: %d", r.Code)
	}
}

func TestSetupUploadsConvertToWebpAndFollowTracking(t *testing.T) {
	e := newAppEnv(t)
	owner := e.signIn("owner@example.org")
	anon := e.client()
	// Nothing uploaded: no logo at the top of any page. The footer's Parley
	// mark is a separate, fixed asset.
	if r := anon.get("/static/logo"); r.Code != 404 {
		t.Fatalf("a logo exists before any upload: %d", r.Code)
	}
	if page := anon.get("/signin"); strings.Contains(page.Body, `class="masthead"`) || !strings.Contains(page.Body, `src="/static/parley-mark.svg"`) {
		t.Fatalf("no-logo page: %s", page.Body)
	}
	if r := anon.get("/static/parley-mark.svg"); !strings.Contains(r.Body, `viewBox="0 0 53 32"`) || !strings.Contains(r.Body, `fill="#c8402a"`) {
		t.Fatalf("parley mark: %d %s", r.Code, r.Body)
	}
	// An oversized PNG becomes a resized, lossless WebP logo.
	var raw bytes.Buffer
	if err := png.Encode(&raw, noiseImage(700, 400)); err != nil {
		t.Fatal(err)
	}
	if r := brandUpload(owner, "logo", "big.png", "image/png", raw.Bytes()); r.Code != 200 || !strings.Contains(r.Body, "Saved") {
		t.Fatalf("logo upload: %d %s", r.Code, r.Body)
	}
	// The owner's logo brands the top of public pages and of the app.
	if page := anon.get("/signin"); !strings.Contains(page.Body, `<div class="masthead"><a href="/"><img src="/static/logo"`) {
		t.Fatalf("public pages do not show the uploaded logo: %s", page.Body)
	}
	if page := owner.get("/me"); !strings.Contains(page.Body, `<a class="brand" href="/"><img src="/static/logo"`) {
		t.Fatalf("the top bar does not show the uploaded logo: %s", page.Body)
	}
	got := anon.get("/static/logo")
	if ct := got.Header.Get("Content-Type"); ct != "image/webp" {
		t.Fatalf("stored logo is %q, want image/webp", ct)
	}
	dec, err := xwebp.Decode(strings.NewReader(got.Body))
	if err != nil {
		t.Fatalf("stored logo does not decode: %v", err)
	}
	if b := dec.Bounds(); b.Dx() != 512 || b.Dy() > 512 {
		t.Fatalf("logo resized to %dx%d, want longest side 512", b.Dx(), b.Dy())
	}
	// A favicon shrinks to 64.
	raw.Reset()
	if err := png.Encode(&raw, noiseImage(100, 100)); err != nil {
		t.Fatal(err)
	}
	if r := brandUpload(owner, "favicon", "fav.png", "image/png", raw.Bytes()); r.Code != 200 {
		t.Fatalf("favicon upload: %d %s", r.Code, r.Body)
	}
	if r := anon.get("/static/favicon"); r.Header.Get("Content-Type") != "image/webp" {
		t.Fatalf("stored favicon is %q", r.Header.Get("Content-Type"))
	}
	dec, err = xwebp.Decode(strings.NewReader(anon.get("/static/favicon").Body))
	if err != nil {
		t.Fatalf("stored favicon does not decode: %v", err)
	}
	if b := dec.Bounds(); b.Dx() > 64 || b.Dy() > 64 {
		t.Fatalf("favicon resized to %dx%d, want at most 64", b.Dx(), b.Dy())
	}
	// An SVG stays SVG, garbage and pixel bombs are refused, and nothing
	// changes when they are.
	svg := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect width="10" height="10" fill="#123456"/></svg>`
	if r := brandUpload(owner, "logo", "mark.svg", "image/svg+xml", []byte(svg)); r.Code != 200 {
		t.Fatalf("svg upload: %d %s", r.Code, r.Body)
	}
	if r := anon.get("/static/logo"); r.Header.Get("Content-Type") != "image/svg+xml" {
		t.Fatalf("svg did not survive: %q", r.Header.Get("Content-Type"))
	}
	before := anon.get("/static/favicon").Body
	for _, bad := range []struct {
		name, ctype string
		data        []byte
	}{
		{"garbage", "image/png", []byte("not an image at all")},
		{"html junk", "image/png", []byte("<html>not an image</html>")},
		{"pixel bomb", "image/png", hugePNG()},
	} {
		if r := brandUpload(owner, "favicon", bad.name+".png", bad.ctype, bad.data); r.Code != 400 {
			t.Fatalf("%s accepted: %d", bad.name, r.Code)
		}
	}
	if anon.get("/static/favicon").Body != before {
		t.Fatal("a rejected upload changed the stored favicon")
	}
	// Analytics: the script loads, and only its origin joins the CSP.
	v := url.Values{"tracking_url": {"https://umami.example.org/script.js"}, "tracking_id": {"site-1"}}
	if r := owner.act("/admin/club/settings", v); r.Code != 200 {
		t.Fatalf("tracking save: %d", r.Code)
	}
	page := anon.get("/signin")
	if !strings.Contains(page.Body, `src="https://umami.example.org/script.js" data-website-id="site-1"`) {
		t.Fatalf("no tracking script: %s", page.Body)
	}
	if c := page.Header.Get("Content-Security-Policy"); !strings.Contains(c, "script-src umami.example.org") || !strings.Contains(c, "connect-src umami.example.org") {
		t.Fatalf("csp without the tracking origin: %s", c)
	}
	// Private pages never carry the beacon: it would see members, threads and
	// settings, and run in an origin that holds the session.
	for _, private := range []string{"/me", "/admin/club/members", "/admin/club/settings", "/lists/club/archive"} {
		r := owner.get(private)
		// (The Settings form shows the saved address in its own field; what
		// matters is that no script is loaded and the CSP admits no origin.)
		if strings.Contains(r.Body, "<script") || strings.Contains(r.Header.Get("Content-Security-Policy"), "umami.example.org") {
			t.Errorf("%s loads the analytics script for a signed-in member", private)
		}
	}
	// A script address that could smuggle a CSP source is refused.
	for _, hostile := range []string{
		"http://insecure.example/x.js", // not https
		"https://*",                    // would widen script-src to any origin
		"https://'unsafe-inline'",      // a CSP keyword, not a host
		"https://a;b",                  // junk in the host
	} {
		if r := owner.act("/admin/club/settings", url.Values{"tracking_url": {hostile}}); r.Code != 400 {
			t.Fatalf("hostile tracking address %q accepted: %d", hostile, r.Code)
		}
	}
	owner.act("/admin/club/settings", url.Values{"tracking_url": {""}})
	page = anon.get("/signin")
	if strings.Contains(page.Body, "<script") || strings.Contains(page.Header.Get("Content-Security-Policy"), "script-src") {
		t.Fatal("tracking survived being cleared")
	}
	// The clear checkboxes remove the logo and bring the built-in favicon back.
	if r := owner.act("/admin/club/settings", url.Values{"logo_default": {"1"}, "favicon_default": {"1"}}); r.Code != 200 {
		t.Fatalf("clear brands: %d", r.Code)
	}
	if r := anon.get("/static/logo"); r.Code != 404 {
		t.Fatalf("logo survived being removed: %d", r.Code)
	}
	if page := anon.get("/signin"); strings.Contains(page.Body, `class="masthead"`) {
		t.Fatal("pages still show a removed logo")
	}
	if r := anon.get("/static/favicon"); !strings.Contains(r.Body, `viewBox="0 0 82 56"`) {
		t.Fatalf("built-in favicon did not return: %s", r.Body)
	}
}

// noiseImage builds a deterministic image worth compressing.
func noiseImage(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: uint8(x * y), A: 255})
		}
	}
	return img
}

// hugePNG is a tiny file whose header declares a canvas that would exhaust
// memory if decoded: the upload pipeline must refuse it before decoding.
func hugePNG() []byte {
	data := make([]byte, 13)
	binary.BigEndian.PutUint32(data[0:4], 30000)
	binary.BigEndian.PutUint32(data[4:8], 30000)
	data[8], data[9] = 8, 6 // bit depth, RGBA
	var out bytes.Buffer
	out.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(data)))
	out.Write(n[:])
	out.WriteString("IHDR")
	out.Write(data)
	binary.BigEndian.PutUint32(n[:], crc32.ChecksumIEEE(append(append([]byte{}, "IHDR"...), data...)))
	out.Write(n[:])
	return out.Bytes()
}

// brandUpload posts one file part to the setup form.
func brandUpload(c *client, field, filename, ctype string, data []byte) resp {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	w.WriteField("csrf", c.csrf())
	hdr := textproto.MIMEHeader{}
	hdr.Set("Content-Disposition", fmt.Sprintf("form-data; name=%q; filename=%q", field, filename))
	hdr.Set("Content-Type", ctype)
	fw, _ := w.CreatePart(hdr)
	fw.Write(data)
	w.Close()
	req, _ := http.NewRequest("POST", c.e.srv.URL+"/admin/club/settings", &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	return c.do(req)
}

func TestRootIsTheEditableHomepage(t *testing.T) {
	e := newAppEnv(t)
	anon := e.client()
	r := anon.get("/")
	if r.Code != 200 {
		t.Fatalf("%d", r.Code)
	}
	// The one public indexable page: robots on, description on, no lists named.
	if !strings.Contains(r.Body, `<meta name="description"`) || strings.Contains(r.Body, "noindex") || strings.Contains(r.Body, "The Club") {
		t.Fatalf("default homepage: %s", r.Body)
	}
	if !strings.Contains(r.Body, "Member sign-in") {
		t.Fatalf("no sign-in link: %s", r.Body)
	}
	owner := e.signIn("owner@example.org")
	base := func() url.Values {
		return url.Values{"name": {"The Club"}, "join_policy": {"invite_only"}, "post_policy": {"any_member"}, "non_member_policy": {"reject"},
			"default_mode": {"daily"}, "allowed": {"all", "daily", "weekly", "web_only"}, "timezone": {"Europe/London"}, "digest_hour": {"7"}, "digest_weekday": {"1"},
			"held_days": {"30"}, "moderate_first_n": {"0"}, "max_attachment_mb": {"5"}, "max_per_sender": {"10"}, "max_per_list": {"30"},
			"remote_images": {"block"}, "subject_tag": {"Club"}, "privacy_notice": {"We keep your address."}}
	}
	// The homepage fields are saved and shown; XSS-y text is escaped.
	v := base()
	v.Set("home_title", "Riverside Allotments")
	v.Set("home_description", "Talk about parsnips <script>alert(1)</script>")
	v.Set("home_heading", "Riverside Allotments list")
	if r := owner.act("/admin/club/settings", v); r.Code != 200 {
		t.Fatalf("save homepage: %d", r.Code)
	}
	r = anon.get("/")
	if !strings.Contains(r.Body, "Riverside Allotments list") || !strings.Contains(r.Body, "Talk about parsnips &lt;script&gt;") {
		t.Fatalf("edited homepage: %s", r.Body)
	}
	// Over the limit rejects the form and changes nothing.
	v.Set("home_title", strings.Repeat("x", 101))
	if r := owner.act("/admin/club/settings", v); r.Code != 400 {
		t.Fatalf("over-long title: %d", r.Code)
	}
	if h, _ := e.st.Home(context.Background()); h.Title != "Riverside Allotments" {
		t.Fatalf("over-long save changed the homepage: %+v", h)
	}
	// A form without the homepage fields leaves it alone.
	if r := owner.act("/admin/club/settings", base()); r.Code != 200 {
		t.Fatalf("save without homepage fields: %d", r.Code)
	}
	if !strings.Contains(anon.get("/").Body, "Riverside Allotments list") {
		t.Fatal("a form without the fields cleared the homepage")
	}
}

func TestMembersPageApproveRoleRemoveAndGuards(t *testing.T) {
	e := newAppEnv(t)
	ctx := context.Background()
	e.st.ConfirmJoin(ctx, listcore.ConfirmParams{ListID: e.list.ID, Email: "wait@example.org", Name: "Wanda", RequestedAt: e.now, Policy: listcore.JoinApproval, NoticeVersion: 1})
	wait, _ := e.st.Subscriber(ctx, e.list.ID, "wait@example.org")
	owner := e.signIn("owner@example.org")
	page := owner.get("/admin/club/members").Body
	if !strings.Contains(page, "waiting for approval") || strings.Index(page, "Wanda") > strings.Index(page, "Mel Member") {
		t.Fatalf("pending member not first:\n%s", page)
	}
	id := fmt.Sprint(wait.Member.ID)
	if r := owner.act("/admin/club/members/"+id+"/approve", nil); !strings.Contains(r.Body, "Approved and told") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	s, _ := e.st.Subscriber(ctx, e.list.ID, "wait@example.org")
	if !s.Sub.Active {
		t.Fatal("not approved")
	}
	told := false
	for _, m := range e.fk.Sent() {
		if m.To.Address == "wait@example.org" && strings.Contains(m.Subject, "You're in") {
			told = true
		}
	}
	if !told {
		t.Fatal("the member wasn't told")
	}
	// A moderator can't touch a moderator or an owner.
	mod := e.signIn("mod@example.org")
	if r := mod.act("/admin/club/members/"+fmt.Sprint(e.owner.Member.ID)+"/remove", nil); r.Code != 400 {
		t.Fatalf("moderator removed an owner: %d", r.Code)
	}
	// Owner roles: the last owner can't be demoted or removed.
	if r := owner.act("/admin/club/members/"+fmt.Sprint(e.owner.Member.ID)+"/role", url.Values{"role": {"member"}}); !strings.Contains(r.Body, "needs an owner") {
		t.Fatalf("last owner demoted: %s", r.Body)
	}
	if r := owner.act("/admin/club/members/"+id+"/role", url.Values{"role": {"moderator"}}); r.Code != 200 {
		t.Fatalf("%d", r.Code)
	}
	if s, _ := e.st.Subscriber(ctx, e.list.ID, "wait@example.org"); s.Sub.Role != listcore.RoleModerator {
		t.Fatalf("role = %v", s.Sub.Role)
	}
	if r := owner.act("/admin/club/members/"+id+"/role", url.Values{"role": {"emperor"}}); r.Code != 400 {
		t.Fatalf("junk role: %d", r.Code)
	}
	if r := owner.act("/admin/club/members/"+fmt.Sprint(e.member.Member.ID)+"/remove", nil); r.Code != 200 {
		t.Fatalf("%d", r.Code)
	}
	if s, _ := e.st.Subscriber(ctx, e.list.ID, "mem@example.org"); s.Sub.Active || s.Sub.UnsubscribeReason != listcore.ReasonAdmin {
		t.Fatalf("%+v", s.Sub)
	}
	if r := owner.act("/admin/club/members/999999/approve", nil); r.Code != 404 {
		t.Fatalf("unknown member: %d", r.Code)
	}
}

func TestAddMemberValidatesAndRecordsAdminConsent(t *testing.T) {
	e := newAppEnv(t)
	owner := e.signIn("owner@example.org")
	if r := owner.act("/admin/club/members/add", url.Values{"email": {"not-an-address"}}); r.Code != 400 {
		t.Fatalf("%d", r.Code)
	}
	if r := owner.act("/admin/club/members/add", url.Values{"email": {"new@example.org"}, "name": {"Nia"}}); r.Code != 200 {
		t.Fatalf("%d", r.Code)
	}
	s, err := e.st.Subscriber(context.Background(), e.list.ID, "new@example.org")
	if err != nil || s.Sub.Method != listcore.MethodAdminAdded || !s.Sub.ConfirmedAt.IsZero() {
		t.Fatalf("%+v %v", s.Sub, err)
	}
	if r := owner.act("/admin/club/members/add", url.Values{"email": {"new@example.org"}}); r.Code != 400 {
		t.Fatalf("duplicate: %d", r.Code)
	}
}

func TestEraseNeedsConfirmationAndAnOwnerAndAnonymises(t *testing.T) {
	e := newAppEnv(t)
	owner := e.signIn("owner@example.org")
	path := "/admin/club/members/" + fmt.Sprint(e.member.Member.ID) + "/erase"
	if r := owner.act(path, nil); r.Code != 400 {
		t.Fatalf("erased without confirmation: %d", r.Code)
	}
	if r := owner.act(path, url.Values{"confirm": {"yes"}}); r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	m, _ := e.st.MemberByID(context.Background(), e.member.Member.ID)
	if m.DisplayName != "Former member" || strings.Contains(m.Email, "mem@") {
		t.Fatalf("%+v", m)
	}
	mod := e.signIn("mod@example.org")
	if r := mod.act("/admin/club/members/"+fmt.Sprint(e.owner.Member.ID)+"/erase", url.Values{"confirm": {"yes"}}); r.Code != 400 {
		t.Fatalf("moderator erased an owner: %d", r.Code)
	}
}

func (e *appEnv) post_(from, subject, text string) listcore.IngestResult {
	e.t.Helper()
	e.counter++
	r, err := e.pipe.Ingest(context.Background(), listcore.InboundMessage{
		Recipient: e.list.Address, EnvelopeFrom: from, From: mail.Address{Name: "Sender", Address: from},
		Subject: subject, MessageID: fmt.Sprintf("<m%d@x>", e.counter), ContentType: "text/plain", Text: text, AuthVerified: true,
		Attachments: nil,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func TestModerationQueueShowsEscapedPreviewsAndActsOnThem(t *testing.T) {
	e := newAppEnv(t)
	e.list.NonMemberPolicy = listcore.NonMemberHold
	e.st.UpdateList(context.Background(), e.list)
	a := e.post_("stranger@evil.example", `<script>alert(1)</script>`, "Buy now <img src=x onerror=alert(1)>\n\nOn Mon, Sam wrote:\n> old quoted text")
	b := e.post_("other@evil.example", "Second", "hello")
	if a.Disposition != listcore.Held || b.Disposition != listcore.Held {
		t.Fatalf("%+v %+v", a, b)
	}
	mod := e.signIn("mod@example.org")
	page := mod.get("/admin/club/moderation").Body
	if strings.Contains(page, "<script>alert") || strings.Contains(page, "<img src=x") {
		t.Fatal("held content rendered unescaped")
	}
	if !strings.Contains(page, "&lt;script&gt;") || !strings.Contains(page, "not a member") || strings.Contains(page, "old quoted text") {
		t.Fatalf("preview wrong:\n%s", page)
	}
	if r := mod.act(fmt.Sprintf("/admin/club/moderation/%d/approve", a.MessageID), nil); !strings.Contains(r.Body, "Approved") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if m, _ := e.st.MessageByID(context.Background(), a.MessageID); m.Disposition != listcore.Accepted {
		t.Fatal("not accepted")
	}
	if r := mod.act(fmt.Sprintf("/admin/club/moderation/%d/block", b.MessageID), nil); !strings.Contains(r.Body, "blocked") {
		t.Fatalf("%s", r.Body)
	}
	if ok, _ := e.st.IsDenied(context.Background(), e.list.ID, "other@evil.example"); !ok {
		t.Fatal("sender not denied")
	}
	if r := mod.act(fmt.Sprintf("/admin/club/moderation/%d/approve", a.MessageID), nil); !strings.Contains(r.Body, "already dealt with") {
		t.Fatalf("double approve: %s", r.Body)
	}
	// A block can be undone, by staff alone.
	unblock := url.Values{"email": {"other@evil.example"}}
	if !strings.Contains(mod.get("/admin/club/moderation").Body, "other@evil.example") {
		t.Fatal("the blocked sender is not listed")
	}
	if r := e.signIn("mem@example.org").act("/admin/club/moderation/unblock", unblock); r.Code != 404 {
		t.Fatalf("a member unblocked: %d", r.Code)
	}
	if r := mod.act("/admin/club/moderation/unblock", unblock); r.Code != 200 || strings.Contains(r.Body, "Blocked senders") {
		t.Fatalf("unblock: %d %s", r.Code, r.Body)
	}
	if got := e.post_("other@evil.example", "Third", "hello again"); got.Disposition != listcore.Held {
		t.Fatalf("after unblocking: %+v", got)
	}
}

func TestSettingsValidateAndBumpTheNoticeVersion(t *testing.T) {
	e := newAppEnv(t)
	owner := e.signIn("owner@example.org")
	base := func() url.Values {
		return url.Values{"name": {"The Club"}, "join_policy": {"invite_only"}, "post_policy": {"any_member"}, "non_member_policy": {"reject"},
			"default_mode": {"daily"}, "allowed": {"all", "daily", "weekly", "web_only"}, "timezone": {"Europe/London"}, "digest_hour": {"7"}, "digest_weekday": {"1"},
			"held_days": {"30"}, "moderate_first_n": {"0"}, "max_attachment_mb": {"5"}, "max_per_sender": {"10"}, "max_per_list": {"30"},
			"remote_images": {"block"}, "subject_tag": {"Club"}, "privacy_notice": {"We keep your address."}}
	}
	ctx := context.Background()
	for name, mut := range map[string]func(v url.Values){
		"bad join":            func(v url.Values) { v.Set("join_policy", "free-for-all") },
		"bad timezone":        func(v url.Values) { v.Set("timezone", "Mars/Olympus") },
		"hour 25":             func(v url.Values) { v.Set("digest_hour", "25") },
		"default not allowed": func(v url.Values) { v.Set("default_mode", "weekly"); v["allowed"] = []string{"all"} },
		"open no notice":      func(v url.Values) { v.Set("join_policy", "open"); v.Set("privacy_notice", "") },
		"negative days":       func(v url.Values) { v.Set("held_days", "-3") },
	} {
		v := base()
		mut(v)
		if r := owner.act("/admin/club/settings", v); r.Code != 400 {
			t.Errorf("%s: %d", name, r.Code)
		}
	}
	l, _ := e.st.ListByID(ctx, e.list.ID)
	if l.JoinPolicy != listcore.JoinInviteOnly || l.NoticeVersion != 1 {
		t.Fatalf("a rejected form changed the list: %+v", l)
	}
	// A refused save must say so, and the sign-up note must describe what is
	// saved (invite only), not what the form was showing (open).
	refused := base()
	refused.Set("join_policy", "open")
	refused.Set("privacy_notice", "")
	if r := owner.act("/admin/club/settings", refused); !strings.Contains(r.Body, "Not saved. Write a privacy notice") || !strings.Contains(r.Body, "joining is set to invite only") {
		t.Errorf("refused save is not explained: %s", r.Body)
	}
	v := base()
	v.Set("join_policy", "open")
	v.Set("privacy_notice", "A new, better notice.")
	v.Set("archive_public", "1")
	v.Set("moderate_first_n", "2")
	v.Set("digest_hour", "18")
	if r := owner.act("/admin/club/settings", v); r.Code != 200 || !strings.Contains(r.Body, "Saved") {
		t.Fatalf("%d", r.Code)
	}
	if body := owner.get("/admin/club/settings").Body; !strings.Contains(body, "The form is on.") {
		t.Errorf("an open list with a notice should say its form is on")
	}
	l, _ = e.st.ListByID(ctx, e.list.ID)
	if l.JoinPolicy != listcore.JoinOpen || l.NoticeVersion != 2 || !l.ArchivePublic || l.ModerateFirstN != 2 || l.DigestHour != 18 {
		t.Fatalf("%+v", l)
	}
	v.Set("subject_tag", "Changed")
	owner.act("/admin/club/settings", v)
	if l, _ = e.st.ListByID(ctx, e.list.ID); l.NoticeVersion != 2 {
		t.Fatalf("an unchanged notice bumped the version: %d", l.NoticeVersion)
	}
	if body := owner.get("/admin/club/settings").Body; !strings.Contains(body, e.srv.URL+"/lists/club/subscribe") {
		t.Error("embed snippet missing")
	}
}

func TestSetupSavesTheInstanceTheme(t *testing.T) {
	e := newAppEnv(t)
	owner := e.signIn("owner@example.org")
	anon := e.client()
	ctx := context.Background()
	theme := func() string { return owner.get("/static/theme.css").Body }
	def := theme()
	if !strings.Contains(def, "--accent:") || !strings.Contains(def, "light-dark(") || !strings.Contains(def, "color-scheme:light dark") {
		t.Fatalf("the default theme is not a full token sheet: %s", def)
	}
	// Every page links the token sheet under a URL that changes with the theme.
	link := regexp.MustCompile(`href="(/static/theme\.css\?v=[0-9a-f]+)"`)
	first := link.FindStringSubmatch(anon.get("/signin").Body)
	if first == nil {
		t.Fatal("pages do not link the theme stylesheet")
	}
	if r := owner.get(first[1]); !strings.Contains(r.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("versioned theme is not cacheable: %q", r.Header.Get("Cache-Control"))
	}
	if r := owner.get("/static/theme.css?v=00000000"); r.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("a stale version must not be cached: %q", r.Header.Get("Cache-Control"))
	}
	// A form posted without the theme fields leaves the theme alone.
	if r := owner.act("/admin/club/settings", url.Values{"home_title": {"Hi"}}); r.Code != 200 {
		t.Fatalf("save without theme fields: %d", r.Code)
	}
	if theme() != def {
		t.Fatal("a form without theme fields changed the theme")
	}
	// A custom brand colour and the presets are saved and reach the sheet.
	v := url.Values{"accent_preset": {"custom"}, "accent": {"#2266AA"}, "theme_radius": {"round"}, "theme_font": {"serif"},
		"theme_header": {"brand"}, "theme_neutrals": {"neutral"}, "theme_scheme": {"auto"}}
	if r := owner.act("/admin/club/settings", v); r.Code != 200 || !strings.Contains(r.Body, "Saved") {
		t.Fatalf("save: %d %s", r.Code, r.Body)
	}
	body := theme()
	if !strings.Contains(body, "#2266aa") || !strings.Contains(body, "--r-md:16px") || !strings.Contains(body, "Charter") {
		t.Fatalf("theme after save: %s", body)
	}
	st, _ := e.st.Theme(ctx)
	if st.Accent != "#2266aa" || st.Radius != "round" || st.Font != "serif" || st.Header != "brand" || st.Neutrals != "neutral" {
		t.Fatalf("stored theme: %+v", st)
	}
	if fav := owner.get("/static/favicon").Body; !strings.Contains(fav, `fill="#2266aa"`) {
		t.Fatalf("favicon does not follow the brand colour: %s", fav)
	}
	if again := link.FindStringSubmatch(anon.get("/signin").Body); again == nil || again[1] == first[1] {
		t.Fatalf("the stylesheet URL did not change with the theme: %v", again)
	}
	// A colour with no readable button text is adapted, never refused.
	if r := owner.act("/admin/club/settings", url.Values{"accent_preset": {"custom"}, "accent": {"#7a7a7a"}}); r.Code != 200 {
		t.Fatalf("grey accent: %d", r.Code)
	}
	// Values the form does not offer are refused, and change nothing.
	before := theme()
	for name, bad := range map[string]url.Values{
		"not a hex":      {"accent_preset": {"custom"}, "accent": {"shiny"}},
		"unknown preset": {"accent_preset": {"#123456"}},
		"hostile radius": {"theme_radius": {"0;}body{display:none}"}},
		"unknown font":   {"theme_font": {"comic"}},
		"unknown scheme": {"theme_scheme": {"sepia"}},
	} {
		if r := owner.act("/admin/club/settings", bad); r.Code != 400 {
			t.Errorf("%s accepted: %d", name, r.Code)
		}
	}
	if theme() != before {
		t.Fatal("a refused theme changed the stylesheet")
	}
	// A preset is just a colour.
	if r := owner.act("/admin/club/settings", url.Values{"accent_preset": {"#c8402a"}}); r.Code != 200 {
		t.Fatalf("preset: %d", r.Code)
	}
	if st, _ := e.st.Theme(ctx); st.Accent != "#c8402a" {
		t.Fatalf("preset not stored: %+v", st)
	}
}

func TestVisitorsChooseLightOrDarkUnlessTheOwnerFixedIt(t *testing.T) {
	e := newAppEnv(t)
	owner := e.signIn("owner@example.org")
	anon := e.client()
	html := func(c *client) string { return c.get("/signin").Body }
	if body := html(anon); strings.Contains(body, "data-scheme") || !strings.Contains(body, `action="/appearance"`) {
		t.Fatalf("default page should follow the device and offer the chooser: %s", body)
	}
	// Choosing dark sets a cookie holding only that word, and comes back here.
	r := anon.post("/appearance", url.Values{"scheme": {"dark"}, "next": {"/signin"}})
	if r.Code != http.StatusSeeOther || r.Header.Get("Location") != "/signin" {
		t.Fatalf("appearance: %d %q", r.Code, r.Header.Get("Location"))
	}
	if body := html(anon); !strings.Contains(body, `data-scheme="dark"`) {
		t.Fatalf("the choice was not applied: %s", body)
	}
	// Another visitor is unaffected.
	if body := html(e.client()); strings.Contains(body, "data-scheme") {
		t.Fatal("one visitor's choice leaked to another")
	}
	// Open redirects and junk are refused.
	for _, next := range []string{"//evil.example", "https://evil.example/", "/\\evil.example", ""} {
		if r := anon.post("/appearance", url.Values{"scheme": {"light"}, "next": {next}}); r.Header.Get("Location") != "/" {
			t.Errorf("next %q redirected to %q", next, r.Header.Get("Location"))
		}
	}
	if r := anon.post("/appearance", url.Values{"scheme": {"sepia"}, "next": {"/"}}); r.Code != http.StatusSeeOther {
		t.Fatalf("junk scheme: %d", r.Code)
	}
	if strings.Contains(html(anon), "data-scheme") {
		t.Fatal("a junk scheme must fall back to the device setting")
	}
	// Bearer-token pages never carry their own address into a form.
	if body := anon.get("/c/not-a-real-token").Body; strings.Contains(body, "not-a-real-token") {
		t.Fatalf("a token page echoed its address: %s", body)
	}
	// Once the owner fixes the scheme, nobody chooses and the cookie is ignored.
	if r := owner.act("/admin/club/settings", url.Values{"theme_scheme": {"dark"}}); r.Code != 200 {
		t.Fatalf("fix scheme: %d", r.Code)
	}
	anon.post("/appearance", url.Values{"scheme": {"light"}, "next": {"/"}})
	body := html(anon)
	if strings.Contains(body, "data-scheme") || strings.Contains(body, `action="/appearance"`) {
		t.Fatalf("a fixed scheme still lets visitors choose: %s", body)
	}
	if css := anon.get("/static/theme.css").Body; !strings.Contains(css, "color-scheme:dark;") {
		t.Fatalf("fixed dark scheme missing from the sheet: %s", css)
	}
}

func multipartPost(c *client, path string, fields map[string]string, filename, content string) resp {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		w.WriteField(k, v)
	}
	fw, _ := w.CreateFormFile("file", filename)
	fw.Write([]byte(content))
	w.Close()
	req, _ := http.NewRequest("POST", c.e.srv.URL+path, &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	return c.do(req)
}

func TestImportThroughTheAdminAndExportDownload(t *testing.T) {
	e := newAppEnv(t)
	owner := e.signIn("owner@example.org")
	tok := owner.csrf()
	r := multipartPost(owner, "/admin/club/import", map[string]string{"csrf": tok, "reconfirm": "1"}, "people.csv", "email,name\nann@example.org,Ann\nbad\n")
	if r.Code != 200 || !strings.Contains(r.Body, "Added 1") || !strings.Contains(r.Body, "1 confirmation emails sent") || !strings.Contains(r.Body, "line 3") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	s, _ := e.st.Subscriber(context.Background(), e.list.ID, "ann@example.org")
	if s.Sub.Active || s.Sub.Status != listcore.StatusPendingConfirmation {
		t.Fatalf("%+v", s.Sub)
	}
	if r := multipartPost(owner, "/admin/club/import", map[string]string{"csrf": "wrong"}, "p.csv", "email\nx@y.example\n"); r.Code != 403 {
		t.Fatalf("import without csrf: %d", r.Code)
	}
	if r := multipartPost(owner, "/admin/club/import", map[string]string{"csrf": tok}, "p.csv", "name\nnoemail\n"); r.Code != 400 {
		t.Fatalf("no email column: %d", r.Code)
	}
	csvResp := owner.get("/admin/club/members.csv")
	if csvResp.Code != 200 || !strings.Contains(csvResp.Header.Get("Content-Disposition"), "attachment") ||
		!strings.HasPrefix(csvResp.Header.Get("Content-Type"), "text/csv") || !strings.Contains(csvResp.Body, "ann@example.org") {
		t.Fatalf("%d %v", csvResp.Code, csvResp.Header)
	}
	// The emailed link confirms and the page needs a button press.
	link := e.lastLink(`/r/[A-Za-z0-9_.\-]+`)
	anon := e.client()
	if r := anon.get(link); r.Code != 200 {
		t.Fatalf("%d", r.Code)
	}
	if s, _ := e.st.Subscriber(context.Background(), e.list.ID, "ann@example.org"); s.Sub.Active {
		t.Fatal("GET confirmed")
	}
	if r := anon.post(link, url.Values{}); r.Code != 200 || !strings.Contains(r.Body, "You're subscribed") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

func TestMemberAreaModeLeaveProfileAndData(t *testing.T) {
	e := newAppEnv(t)
	c := e.signIn("mem@example.org")
	if r := c.act("/me/lists/club/mode", url.Values{"mode": {"weekly"}}); r.Code != 200 || !strings.Contains(r.Body, "Saved") {
		t.Fatalf("%d", r.Code)
	}
	if s, _ := e.st.Subscriber(context.Background(), e.list.ID, "mem@example.org"); s.Sub.Mode != listcore.ModeWeekly {
		t.Fatalf("%v", s.Sub.Mode)
	}
	if r := c.act("/me/lists/club/mode", url.Values{"mode": {"carrier-pigeon"}}); r.Code != 400 {
		t.Fatalf("junk mode: %d", r.Code)
	}
	if r := c.act("/me/lists/other/mode", url.Values{"mode": {"all"}}); r.Code != 404 {
		t.Fatalf("a list I'm not on: %d", r.Code)
	}
	if r := c.act("/me/profile", url.Values{"name": {"Melanie"}, "show_address": {"1"}}); r.Code != 200 {
		t.Fatalf("%d", r.Code)
	}
	if m, _ := e.st.MemberByID(context.Background(), e.member.Member.ID); m.DisplayName != "Melanie" || !m.ShowAddress {
		t.Fatalf("%+v", m)
	}
	d := c.get("/me/data")
	if d.Code != 200 || !strings.Contains(d.Header.Get("Content-Disposition"), "attachment") || !strings.Contains(d.Body, "mem@example.org") || strings.Contains(d.Body, "owner@example.org") {
		t.Fatalf("%d %s", d.Code, d.Body)
	}
	if r := c.act("/me/lists/club/leave", nil); r.Code != 200 || !strings.Contains(r.Body, "left The Club") {
		t.Fatalf("%d", r.Code)
	}
	if s, _ := e.st.Subscriber(context.Background(), e.list.ID, "mem@example.org"); s.Sub.Active {
		t.Fatal("still active")
	}
}

func TestAlternateAddressFlowThroughThePages(t *testing.T) {
	e := newAppEnv(t)
	c := e.signIn("mem@example.org")
	if r := c.act("/me/alt", url.Values{"address": {"work@corp.example"}}); r.Code != 200 || !strings.Contains(r.Body, "Confirmation sent") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	link := e.lastLink(`/a/[A-Za-z0-9_.\-]+`)
	anon := e.client()
	if r := anon.get(link); r.Code != 200 || !strings.Contains(r.Body, "work@corp.example") {
		t.Fatalf("%d", r.Code)
	}
	if _, err := e.st.MemberByEmail(context.Background(), "work@corp.example"); err == nil {
		t.Fatal("GET confirmed the address")
	}
	if r := anon.post(link, url.Values{}); r.Code != 200 {
		t.Fatalf("%d", r.Code)
	}
	if _, err := e.st.MemberByEmail(context.Background(), "work@corp.example"); err != nil {
		t.Fatal(err)
	}
	if r := c.act("/me/alt/remove", url.Values{"address": {"work@corp.example"}}); r.Code != 200 {
		t.Fatalf("%d", r.Code)
	}
	if _, err := e.st.MemberByEmail(context.Background(), "work@corp.example"); err == nil {
		t.Fatal("alternate survived removal")
	}
}

func TestArchivePagesReachPostsOlderThanTheFirstPage(t *testing.T) {
	e := newAppEnv(t)
	save := func(i int, subject string) {
		id := fmt.Sprintf("<p%d@x>", i)
		if _, _, err := e.st.SaveMessage(context.Background(), listcore.StoredMessage{ListID: e.list.ID, OriginalMessageID: id, OurMessageID: id,
			FromEmail: "mem@example.org", Subject: subject, Text: "body", Disposition: listcore.Accepted, ReceivedAt: e.now}, nil); err != nil {
			t.Fatal(err)
		}
	}
	save(0, "The very first post")
	for i := 1; i <= 300; i++ {
		save(i, "Later post")
	}
	mem := e.signIn("mem@example.org")
	first := mem.get("/lists/club/archive").Body
	if strings.Contains(first, "The very first post") {
		t.Fatal("the first page holds more than a page")
	}
	m := regexp.MustCompile(`href="(/lists/club/archive\?before=\d+)"`).FindStringSubmatch(first)
	if m == nil {
		t.Fatal("no link to older messages")
	}
	older := mem.get(m[1])
	if older.Code != 200 || !strings.Contains(older.Body, "The very first post") || strings.Contains(older.Body, "Older messages") {
		t.Fatalf("%d\n%s", older.Code, older.Body)
	}
}

func TestArchiveMembersOnlyPublicSearchQuotesAndFiles(t *testing.T) {
	e := newAppEnv(t)
	ctx := context.Background()
	root := e.post_("mem@example.org", "Water <b>rota</b>", "I can do Friday.\n\nOn Mon, Bob wrote:\n> Who can cover the standpipe?\n")
	e.counter++
	reply := listcore.StoredMessage{ListID: e.list.ID, ParentID: root.MessageID, SenderMemberID: e.member.Member.ID, OriginalMessageID: "<r1@x>", OurMessageID: "<o1@x>",
		FromEmail: "mem@example.org", Subject: "Re: Water rota", Text: "Thanks, Friday is fine.", Disposition: listcore.Accepted, ReceivedAt: e.now.Add(time.Minute),
		Attachments: []listcore.Attachment{{Filename: "../../evil.html", ContentType: "text/html", Data: []byte("<script>alert(1)</script>")}}}
	rid, _, _ := e.st.SaveMessage(ctx, reply, nil)
	held := e.post_("stranger@evil.example", "Secret held post", "held body")

	anon := e.client()
	if r := anon.get("/lists/club/archive"); r.Code != 303 || r.Header.Get("Location") != "/signin" {
		t.Fatalf("anonymous members-only: %d", r.Code)
	}
	outsider := e.client()
	e.st.AddMember(ctx, e.list.ID, listcore.Member{Email: "x@example.org", DisplayName: "X"}, listcore.RoleMember, listcore.ModeAll)
	e.st.Unsubscribe(ctx, e.list.ID, func() int64 { s, _ := e.st.Subscriber(ctx, e.list.ID, "x@example.org"); return s.Member.ID }(), listcore.ReasonMember)
	_ = outsider

	mem := e.signIn("mem@example.org")
	idx := mem.get("/lists/club/archive")
	if idx.Code != 200 || !strings.Contains(idx.Body, "Water &lt;b&gt;rota&lt;/b&gt;") || !strings.Contains(idx.Body, "1 reply") || strings.Contains(idx.Body, "Secret held post") {
		t.Fatalf("%d\n%s", idx.Code, idx.Body)
	}
	// Threads show the opening of the first post, and the sender's initials.
	if !strings.Contains(idx.Body, `class="thread-preview"`) || !strings.Contains(idx.Body, `class="avatar av`) {
		t.Errorf("archive list lacks previews or avatars: %s", idx.Body)
	}
	if !strings.Contains(idx.Body, `name="robots" content="noindex"`) {
		t.Error("a members-only archive may be indexed")
	}
	th := mem.get(fmt.Sprintf("/lists/club/archive/%d", rid))
	if th.Code != 200 || !strings.Contains(th.Body, "I can do Friday.") || !strings.Contains(th.Body, "Show quoted text") ||
		!strings.Contains(th.Body, "Thanks, Friday is fine.") || strings.Contains(th.Body, "<b>rota</b>") {
		t.Fatalf("%d\n%s", th.Code, th.Body)
	}
	if strings.Index(th.Body, "Show quoted text") > strings.Index(th.Body, "Who can cover") {
		t.Error("quoted text isn't folded")
	}
	if r := mem.get(fmt.Sprintf("/lists/club/archive/%d", held.MessageID)); r.Code != 404 {
		t.Fatalf("a held post is readable: %d", r.Code)
	}
	if s := mem.get("/lists/club/archive?q=standpipe"); !strings.Contains(s.Body, "1 result") {
		t.Fatalf("search: %s", s.Body)
	}
	if s := mem.get("/lists/club/archive?q=" + url.QueryEscape(`"; DROP TABLE messages; --`)); s.Code != 200 {
		t.Fatalf("hostile search: %d", s.Code)
	}
	var att listcore.Attachment
	if full, _ := e.st.Thread(ctx, e.list.ID, rid); len(full) == 2 {
		att = full[1].Attachments[0]
	}
	f := mem.get(fmt.Sprintf("/lists/club/archive/files/%d/%d", rid, att.ID))
	if f.Code != 200 || f.Header.Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(f.Header.Get("Content-Disposition"), "attachment") ||
		f.Header.Get("X-Content-Type-Options") != "nosniff" || strings.Contains(f.Header.Get("Content-Disposition"), "..") || !strings.Contains(f.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("file headers: %d %v", f.Code, f.Header)
	}
	if r := anon.get(fmt.Sprintf("/lists/club/archive/files/%d/%d", rid, att.ID)); r.Code != 303 {
		t.Fatalf("anonymous file: %d", r.Code)
	}

	// Public archive: readable by anyone, indexable, and still hides addresses.
	l, _ := e.st.ListByID(ctx, e.list.ID)
	l.ArchivePublic = true
	e.st.UpdateList(ctx, l)
	e.st.SetProfile(ctx, e.member.Member.ID, "Mel Member", true)
	pub := anon.get(fmt.Sprintf("/lists/club/archive/%d", rid))
	if pub.Code != 200 || strings.Contains(pub.Body, `name="robots"`) {
		t.Fatalf("public archive: %d noindex=%v", pub.Code, strings.Contains(pub.Body, "robots"))
	}
	if strings.Contains(pub.Body, "mem@example.org") {
		t.Fatal("a public archive showed an address")
	}
	if !strings.Contains(mem.get(fmt.Sprintf("/lists/club/archive/%d", rid)).Body, "mem@example.org") {
		t.Error("a member who chose to show their address isn't shown to members")
	}
	if r := anon.get("/lists/nope/archive"); r.Code != 404 {
		t.Fatalf("%d", r.Code)
	}
	if r := anon.get("/lists/club/archive/abc"); r.Code != 404 {
		t.Fatalf("%d", r.Code)
	}
}

func TestDigestSendNowAndDNSPage(t *testing.T) {
	e := newAppEnv(t)
	owner := e.signIn("owner@example.org")
	if r := owner.act("/admin/club/digest/send", nil); r.Code != 200 || !strings.Contains(r.Body, "digest email") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if r := owner.get("/admin/club/dns"); r.Code != 200 || !strings.Contains(r.Body, "MX") {
		t.Fatalf("%d", r.Code)
	}
}

func TestEveryAppPageIsSelfContainedAndSecure(t *testing.T) {
	e := newAppEnv(t)
	e.list.NonMemberPolicy = listcore.NonMemberHold
	e.st.UpdateList(context.Background(), e.list)
	e.post_("stranger@evil.example", "Held", "x")
	owner := e.signIn("owner@example.org")
	for _, p := range []string{"/me", "/admin/club/members", "/admin/club/moderation", "/admin/club/import", "/admin/club/settings", "/admin/club/dns", "/lists/club/archive"} {
		r := owner.get(p)
		if r.Code != 200 {
			t.Errorf("%s: %d", p, r.Code)
			continue
		}
		for _, bad := range []string{"<script", "style=", "<iframe", "javascript:", "http://"} {
			if strings.Contains(strings.ReplaceAll(r.Body, e.srv.URL, ""), bad) {
				t.Errorf("%s contains %q", p, bad)
			}
		}
		if strings.Count(r.Body, "<h1") != 1 {
			t.Errorf("%s: want one h1, have %d", p, strings.Count(r.Body, "<h1"))
		}
		if p != "/admin/club/moderation" && strings.Count(r.Body, "btn-primary") > 1 {
			t.Errorf("%s: %d coral buttons", p, strings.Count(r.Body, "btn-primary"))
		}
		if !strings.Contains(r.Header.Get("Content-Security-Policy"), "default-src 'none'") || r.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: headers %v", p, r.Header)
		}
	}
}

func TestSessionCookiesAreHostPrefixedOverHTTPS(t *testing.T) {
	e := newAppEnv(t)
	c := e.signIn("mem@example.org")
	var names []string
	for _, ck := range c.c.Jar.Cookies(mustURL(e.srv.URL)) {
		names = append(names, ck.Name)
	}
	if len(names) != 1 || names[0] != "parley_session" {
		t.Fatalf("plain-http dev cookies: %v", names)
	}
}

func TestOrganisersCanOnlyDownloadTheirOwnListsDataAboutAMember(t *testing.T) {
	e := newAppEnv(t)
	ctx := context.Background()
	other, _ := e.st.CreateList(ctx, listcore.NewList("trustees", "Trustees", "trustees@lists.example.org"))
	e.st.AddMember(ctx, other.ID, listcore.Member{Email: "mem@example.org"}, listcore.RoleMember, listcore.ModeAll)
	path := fmt.Sprintf("/admin/club/members/%d/data", e.member.Member.ID)
	if r := e.signIn("mod@example.org").get(path); r.Code != 404 {
		t.Fatalf("a moderator downloaded personal data: %d", r.Code)
	}
	r := e.signIn("owner@example.org").get(path)
	if r.Code != 200 || strings.Contains(r.Body, "Trustees") || !strings.Contains(r.Body, "The Club") {
		t.Fatalf("%d\n%s", r.Code, r.Body)
	}
}

func TestOnlyAnOwnerCanRestartDeliveryAndNeverAfterASpamComplaint(t *testing.T) {
	e := newAppEnv(t)
	ctx := context.Background()
	e.st.SuppressMember(ctx, "mem@example.org", "hard bounce")
	path := fmt.Sprintf("/admin/club/members/%d/unsuppress", e.member.Member.ID)
	if r := e.signIn("mod@example.org").act(path, nil); r.Code != 400 {
		t.Fatalf("moderator: %d", r.Code)
	}
	if ok, _ := e.st.IsSuppressed(ctx, "mem@example.org"); !ok {
		t.Fatal("a moderator cleared a suppression")
	}
	owner := e.signIn("owner@example.org")
	if r := owner.act(path, nil); r.Code != 200 {
		t.Fatalf("owner: %d", r.Code)
	}
	e.st.SuppressMember(ctx, "mem@example.org", "complaint")
	if r := owner.act(path, nil); r.Code != 400 || !strings.Contains(r.Body, "marked a message as spam") {
		t.Fatalf("complaint: %d", r.Code)
	}
	if ok, _ := e.st.IsSuppressed(ctx, "mem@example.org"); !ok {
		t.Fatal("a spam complaint was overridden")
	}
}

func TestTheOnlyOwnerCannotLeaveByAnyRoute(t *testing.T) {
	e := newAppEnv(t)
	owner := e.signIn("owner@example.org")
	if r := owner.act("/me/lists/club/leave", nil); r.Code != 400 || !strings.Contains(r.Body, "only owner") {
		t.Fatalf("%d", r.Code)
	}
	tok := regexp.MustCompile(`/u/[A-Za-z0-9_.\-]+`).FindString(unsubLink(e))
	anon := e.client()
	if r := anon.post(tok, url.Values{}); r.Code != 409 {
		t.Fatalf("unsubscribe link: %d", r.Code)
	}
	if r := anon.post(tok, url.Values{"List-Unsubscribe": {"One-Click"}}); r.Code != 409 {
		t.Fatalf("one-click: %d", r.Code)
	}
	if s, _ := e.st.Subscriber(context.Background(), e.list.ID, "owner@example.org"); !s.Sub.Active {
		t.Fatal("the only owner left")
	}
}

func unsubLink(e *appEnv) string {
	u, _ := e.pipe.Links(e.owner)
	_ = u
	signer, _ := listcore.NewSigner(bytes.Repeat([]byte{8}, 32), nil, nil)
	return "/u/" + signer.Sign(listcore.Claims{Purpose: listcore.PurposeUnsub, ListID: e.list.ID, MemberID: e.owner.Member.ID})
}

func TestBlockButtonIsNotOfferedForUnverifiedSenders(t *testing.T) {
	e := newAppEnv(t)
	e.list.NonMemberPolicy = listcore.NonMemberHold
	e.st.UpdateList(context.Background(), e.list)
	// An unverified post from a member's real address.
	e.counter++
	e.pipe.Ingest(context.Background(), listcore.InboundMessage{Recipient: e.list.Address, EnvelopeFrom: "mem@example.org",
		From: mail.Address{Address: "mem@example.org"}, Subject: "forged", MessageID: "<f@x>", ContentType: "text/plain", Text: "x", AuthResults: ""})
	mod := e.signIn("mod@example.org")
	page := mod.get("/admin/club/moderation").Body
	if !strings.Contains(page, "forged") || strings.Contains(page, "block sender") {
		t.Fatalf("block offered for an unverified post:\n%s", page)
	}
}

func TestNamesNeverFallBackToTheAddress(t *testing.T) {
	e := newAppEnv(t)
	owner := e.signIn("owner@example.org")
	if r := owner.act("/me/profile", url.Values{"name": {"Moderator"}}); r.Code != http.StatusBadRequest || !strings.Contains(r.Body, "That name can") {
		t.Fatalf("role name accepted: %d", r.Code)
	}
	// An organiser adds someone with no name: nothing is made up from the address.
	if r := owner.act("/admin/club/members/add", url.Values{"email": {"jsmith@example.org"}}); r.Code != 200 && r.Code != 303 {
		t.Fatalf("add: %d", r.Code)
	}
	sub, err := e.st.Subscriber(context.Background(), 1, "jsmith@example.org")
	if err != nil {
		t.Fatal(err)
	}
	if sub.Member.DisplayName != "" {
		t.Errorf("name was made up: %q", sub.Member.DisplayName)
	}
	if page := owner.get("/admin/club/members"); !strings.Contains(page.Body, "jsmith@example.org") {
		t.Error("a member with no name is not listed by address in the admin")
	}
}

func TestAdminHomeGoesStraightToTheList(t *testing.T) {
	e := newAppEnv(t)
	owner := e.signIn("owner@example.org")
	if r := owner.get("/admin"); r.Code != http.StatusSeeOther || r.Header.Get("Location") != "/admin/club/members" {
		t.Fatalf("/admin: %d %q", r.Code, r.Header.Get("Location"))
	}
	for _, p := range []string{"/me", "/admin/club/members", "/lists/club/archive"} {
		if body := owner.get(p).Body; strings.Contains(body, "Your lists") || strings.Contains(body, "Run lists") {
			t.Errorf("%s still shows the multi-list navigation", p)
		}
	}
}

func TestTheMenuIsTheSameOnAdminArchiveAndAccountPages(t *testing.T) {
	e := newAppEnv(t)
	owner := e.signIn("owner@example.org")
	member := e.signIn("mem@example.org")
	tabs := []string{">Members<", ">Held posts<", ">Import<", ">Settings<", ">Email setup<", ">Archive<", ">My account<"}
	for page, current := range map[string]string{
		"/admin/club/settings": "Settings", "/lists/club/archive": "Archive", "/me": "My account",
	} {
		body := owner.get(page).Body
		for _, tab := range tabs {
			if !strings.Contains(body, tab) {
				t.Errorf("%s: owner's menu lacks %s", page, tab)
			}
		}
		if !regexp.MustCompile(`aria-current="page">(<svg.*?</svg>)?` + current + "<").MatchString(body) {
			t.Errorf("%s: %q is not marked as the current tab", page, current)
		}
	}
	// A plain member never sees the admin tabs, on any page.
	for _, page := range []string{"/lists/club/archive", "/me"} {
		body := member.get(page).Body
		if !strings.Contains(body, ">Archive<") || !strings.Contains(body, ">My account<") {
			t.Errorf("%s: member's menu is missing Archive or My account", page)
		}
		for _, admin := range []string{">Members<", ">Settings<", ">Held posts<"} {
			if strings.Contains(body, admin) {
				t.Errorf("%s: member sees %s", page, admin)
			}
		}
	}
}

func TestRemoveAndEraseAskForConfirmationOnTheirOwnPage(t *testing.T) {
	e := newAppEnv(t)
	owner := e.signIn("owner@example.org")
	id := fmt.Sprint(e.member.Member.ID)
	base := "/admin/club/members/" + id

	// The members table offers links, not a tick box.
	page := owner.get("/admin/club/members").Body
	if strings.Contains(page, `name="confirm"`) || !strings.Contains(page, base+"/erase/confirm") || !strings.Contains(page, base+"/remove/confirm") {
		t.Fatalf("members page does not lead to the confirmation pages")
	}
	// Following the link changes nothing; the confirmation does.
	for _, action := range []string{"remove", "erase"} {
		r := owner.get(base + "/" + action + "/confirm")
		if r.Code != 200 || !strings.Contains(r.Body, `action="`+base+"/"+action+`"`) || !strings.Contains(r.Body, `name="confirm" value="yes"`) || !strings.Contains(r.Body, "keep them") {
			t.Fatalf("%s confirmation: %d %s", action, r.Code, r.Body)
		}
	}
	if sub, err := e.st.Subscriber(context.Background(), 1, e.member.Member.Email); err != nil || !sub.Sub.Active {
		t.Fatalf("looking at the confirmation removed them: %+v %v", sub, err)
	}
	if r := owner.get(base + "/delete/confirm"); r.Code != 404 {
		t.Errorf("unknown action: %d", r.Code)
	}
	// A moderator is not offered an erase they would be refused.
	mod := e.signIn("mod@example.org")
	if r := mod.get(base + "/erase/confirm"); r.Code != http.StatusBadRequest {
		t.Errorf("moderator offered erase: %d", r.Code)
	}
	// Confirming goes through.
	if r := owner.act(base+"/remove", url.Values{"confirm": {"yes"}}); r.Code != 200 {
		t.Fatalf("remove: %d", r.Code)
	}
}

type stubAccount struct{ st listcore.AccountStatus }

func (s stubAccount) CheckAccount(context.Context) listcore.AccountStatus { return s.st }

func TestEmailSetupPageShowsTheConnectionToResend(t *testing.T) {
	e := newAppEnv(t)
	owner := e.signIn("owner@example.org")
	e.app.Setup = listcore.SetupInfo{BaseURL: "https://lists.example.org", APIKeySet: true, WebhookSecretSet: true, LinkKeySet: true}
	e.app.Account = stubAccount{listcore.AccountStatus{KeyRefused: true, Refusal: "API key is invalid"}}

	page := owner.get("/admin/club/dns")
	for _, want := range []string{"Connection to Resend", "Resend refused the key: API key is invalid", "has not called the webhook yet", "Visitor address header", "DNS records"} {
		if !strings.Contains(page.Body, want) {
			t.Errorf("email setup page lacks %q", want)
		}
	}
	if strings.Contains(page.Body, "re_") {
		t.Error("something key-shaped reached the page")
	}

	// Once Resend has called the webhook and accepts the key, those lines clear.
	if err := e.st.RecordWebhook(context.Background(), e.now.Add(-2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	e.app.Account = stubAccount{listcore.AccountStatus{Domains: []listcore.DomainInfo{{Name: e.list.Domain(), Status: "verified", Sending: "enabled", Receiving: "enabled"}}}}
	page = owner.get("/admin/club/dns")
	for _, want := range []string{"Resend accepted it", "2 minutes ago", "Resend receives mail for " + e.list.Domain()} {
		if !strings.Contains(page.Body, want) {
			t.Errorf("working setup page lacks %q", want)
		}
	}
	if strings.Contains(page.Body, "refused") {
		t.Error("a working setup still shows a refusal")
	}
}

func TestMembersTableHidesAddressesUntilAsked(t *testing.T) {
	e := newAppEnv(t)
	owner := e.signIn("owner@example.org")
	// One person with a name (their address is hidden) and one without (the
	// address is all there is to go by, so it shows).
	if r := owner.act("/admin/club/members/add", url.Values{"email": {"nameless@example.org"}}); r.Code != 200 && r.Code != 303 {
		t.Fatalf("add: %d", r.Code)
	}
	named := e.member.Member.Email
	page := owner.get("/admin/club/members").Body
	if strings.Contains(page, named) {
		t.Errorf("a named member's address is on the page by default")
	}
	if !strings.Contains(page, "nameless@example.org") {
		t.Error("a member with no name is not identifiable")
	}
	if !strings.Contains(page, "?addresses=1") {
		t.Error("no way to show the addresses")
	}
	all := owner.get("/admin/club/members?addresses=1").Body
	if !strings.Contains(all, named) || !strings.Contains(all, "Hide addresses") {
		t.Error("?addresses=1 does not show everyone's address")
	}
}

func TestSettingsEditsTheListAddressAndRefusesAClash(t *testing.T) {
	e := newAppEnv(t)
	owner := e.signIn("owner@example.org")
	ctx := context.Background()
	if _, err := e.st.CreateList(ctx, listcore.NewList("other", "Other", "taken@lists.example.org")); err != nil {
		t.Fatal(err)
	}
	form := func(addr string) url.Values {
		return url.Values{"name": {"The Club"}, "address": {addr}, "join_policy": {"invite_only"}, "post_policy": {"any_member"}, "non_member_policy": {"reject"},
			"default_mode": {"daily"}, "allowed": {"all", "daily", "weekly", "web_only"}, "timezone": {"Europe/London"}, "digest_hour": {"7"}, "digest_weekday": {"1"},
			"held_days": {"30"}, "moderate_first_n": {"0"}, "max_attachment_mb": {"5"}, "max_per_sender": {"10"}, "max_per_list": {"30"},
			"remote_images": {"block"}, "subject_tag": {"[Club]"}, "privacy_notice": {"We keep your address."}}
	}
	if r := owner.act("/admin/club/settings", form("club@new.example.org")); r.Code != 200 || !strings.Contains(r.Body, "Saved") {
		t.Fatalf("change address: %d", r.Code)
	}
	l, _ := e.st.ListBySlug(ctx, "club")
	if l.Address != "club@new.example.org" || l.SubjectTag != "Club" {
		t.Fatalf("saved %q / prefix %q", l.Address, l.SubjectTag)
	}
	if r := owner.act("/admin/club/settings", form("not an address")); r.Code != 400 {
		t.Errorf("bad address: %d", r.Code)
	}
	if r := owner.act("/admin/club/settings", form("taken@lists.example.org")); r.Code != 400 || !strings.Contains(r.Body, "already uses") {
		t.Errorf("clashing address: %d", r.Code)
	}
	if l, _ := e.st.ListBySlug(ctx, "club"); l.Address != "club@new.example.org" {
		t.Errorf("a refused save changed the address to %q", l.Address)
	}
}

func TestMembersPageNudgesAFreshInstallToFinishSetUp(t *testing.T) {
	e := newAppEnv(t)
	owner := e.signIn("owner@example.org")
	ctx := context.Background()
	if body := owner.get("/admin/club/members").Body; strings.Contains(body, "To finish setting up") && strings.Contains(body, "subject prefix") {
		t.Error("a list that has been named is still nudged")
	}
	l, _ := e.st.ListBySlug(ctx, "club")
	l.Name, l.SubjectTag = listcore.DefaultListName, listcore.DefaultListName
	if err := e.st.UpdateList(ctx, l); err != nil {
		t.Fatal(err)
	}
	body := owner.get("/admin/club/members").Body
	if !strings.Contains(body, "To finish setting up") || !strings.Contains(body, "/admin/club/settings") {
		t.Errorf("no nudge to name the list: %s", body)
	}
	l.Name = "The Club"
	e.st.UpdateList(ctx, l)
	if body := owner.get("/admin/club/members").Body; !strings.Contains(body, "subject prefix") {
		t.Error("the nudge disappeared while the prefix still says Main list")
	}
}

func TestImportPageOffersAnExampleAndNoBulkResend(t *testing.T) {
	e := newAppEnv(t)
	owner := e.signIn("owner@example.org")
	page := owner.get("/admin/club/import").Body
	if !strings.Contains(page, "ruth@example.org,Ruth Calder,member,daily") || !strings.Contains(page, `href="/admin/club/import/example.csv"`) {
		t.Fatalf("the import page does not show or offer an example file: %s", page)
	}
	// There is no way to mail every waiting person again in one go.
	if strings.Contains(page, "again to anyone still waiting") || strings.Contains(page, "/import/resend") {
		t.Fatal("the import page still offers a bulk resend")
	}
	if r := owner.act("/admin/club/import/resend", nil); r.Code != 404 && r.Code != 405 {
		t.Fatalf("the bulk resend route still answers: %d", r.Code)
	}
	r := owner.get("/admin/club/import/example.csv")
	if r.Code != 200 || !strings.HasPrefix(r.Header.Get("Content-Type"), "text/csv") ||
		!strings.Contains(r.Header.Get("Content-Disposition"), "attachment") || r.Body != listcore.ImportExampleCSV {
		t.Fatalf("example download: %d %q %q", r.Code, r.Header.Get("Content-Type"), r.Header.Get("Content-Disposition"))
	}
}

func TestMembersAreRemindedOneAtATime(t *testing.T) {
	e := newAppEnv(t)
	owner := e.signIn("owner@example.org")
	ctx := context.Background()
	for _, addr := range []string{"wait1@example.org", "wait2@example.org"} {
		if _, _, err := e.st.ImportMember(ctx, listcore.ImportParams{ListID: e.list.ID, Email: addr, Role: listcore.RoleMember, Mode: listcore.ModeDaily,
			Reconfirm: true, RequestedAt: time.Now(), Origin: "import", NoticeVersion: 1}); err != nil {
			t.Fatal(err)
		}
	}
	page := owner.get("/admin/club/members").Body
	if n := strings.Count(page, "Resend confirmation"); n != 2 {
		t.Fatalf("want a resend button for each of the 2 waiting people and nobody else, got %d: %s", n, page)
	}
	wait1, _ := e.st.Subscriber(ctx, e.list.ID, "wait1@example.org")
	before := len(e.fk.Sent())
	r := owner.act(fmt.Sprintf("/admin/club/members/%d/resend", wait1.Member.ID), nil)
	if r.Code != 200 || !strings.Contains(r.Body, "Confirmation email sent") {
		t.Fatalf("resend: %d %s", r.Code, r.Body)
	}
	sent := e.fk.Sent()
	if len(sent)-before != 1 || sent[len(sent)-1].To.Address != "wait1@example.org" {
		t.Fatalf("exactly that person must be mailed: %+v", sent[before:])
	}
	// Again straight away is refused, and says why.
	if r := owner.act(fmt.Sprintf("/admin/club/members/%d/resend", wait1.Member.ID), nil); r.Code != 400 || !strings.Contains(r.Body, "less than an hour ago") {
		t.Fatalf("a second resend: %d %s", r.Code, r.Body)
	}
	// An active member is not waiting, so there is nothing to resend.
	mem, _ := e.st.Subscriber(ctx, e.list.ID, "mem@example.org")
	if r := owner.act(fmt.Sprintf("/admin/club/members/%d/resend", mem.Member.ID), nil); r.Code != 400 {
		t.Fatalf("resend to an active member: %d", r.Code)
	}
}

func TestSetupIsPartOfSettings(t *testing.T) {
	e := newAppEnv(t)
	owner := e.signIn("owner@example.org")
	r := owner.get("/admin/club/setup")
	if r.Code != http.StatusSeeOther || r.Header.Get("Location") != "/admin/club/settings#look" {
		t.Fatalf("the old Setup address: %d %q", r.Code, r.Header.Get("Location"))
	}
	page := owner.get("/admin/club/settings").Body
	for _, want := range []string{"Who can join and post", "Brand colour", "Homepage", "Logo and favicon", "Web analytics", `enctype="multipart/form-data"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the Settings page lacks %q", want)
		}
	}
	if strings.Contains(page, ">Setup<") {
		t.Error("a Setup tab is still in the menu")
	}
	// One save writes the list and the site together.
	v := url.Values{"name": {"Merged Club"}, "join_policy": {"invite_only"}, "post_policy": {"any_member"}, "non_member_policy": {"reject"},
		"default_mode": {"daily"}, "allowed": {"all", "daily", "weekly", "web_only"}, "timezone": {"Europe/London"}, "digest_hour": {"7"}, "digest_weekday": {"1"},
		"held_days": {"30"}, "moderate_first_n": {"0"}, "max_attachment_mb": {"5"}, "max_per_sender": {"10"}, "max_per_list": {"30"},
		"remote_images": {"block"}, "subject_tag": {"Club"}, "privacy_notice": {"We keep your address."},
		"home_title": {"The Merged Club"}, "accent_preset": {"#1d5fd1"}}
	if r := owner.act("/admin/club/settings", v); r.Code != 200 || !strings.Contains(r.Body, "Saved") {
		t.Fatalf("combined save: %d %s", r.Code, r.Body)
	}
	l, _ := e.st.ListByID(context.Background(), e.list.ID)
	home, _ := e.st.Home(context.Background())
	th, _ := e.st.Theme(context.Background())
	if l.Name != "Merged Club" || home.Title != "The Merged Club" || th.Accent != "#1d5fd1" {
		t.Fatalf("the combined save missed something: %q %q %q", l.Name, home.Title, th.Accent)
	}
	// A bad site value stops the list half from being saved too.
	bad := url.Values{}
	for k, vals := range v {
		bad[k] = vals
	}
	bad.Set("name", "Should Not Stick")
	bad.Set("theme_radius", "0;}x{")
	if r := owner.act("/admin/club/settings", bad); r.Code != 400 {
		t.Fatalf("bad site value: %d", r.Code)
	}
	if l, _ := e.st.ListByID(context.Background(), e.list.ID); l.Name != "Merged Club" {
		t.Fatalf("a refused save changed the list: %q", l.Name)
	}
}

func TestAppearanceOnMyAccountAppliesAtOnce(t *testing.T) {
	e := newAppEnv(t)
	owner := e.signIn("owner@example.org")
	page := owner.get("/me").Body
	if strings.Contains(page, "Use this") {
		t.Fatal("the appearance panel still has a separate confirm button")
	}
	for _, v := range []string{"auto", "light", "dark"} {
		if !strings.Contains(page, `name="scheme" value="`+v+`"`) {
			t.Errorf("no %s button", v)
		}
	}
	r := owner.act("/appearance", url.Values{"scheme": {"dark"}, "next": {"/me"}})
	if r.Code != http.StatusSeeOther || r.Header.Get("Location") != "/me" {
		t.Fatalf("choosing dark: %d %q", r.Code, r.Header.Get("Location"))
	}
	if body := owner.get("/me").Body; !strings.Contains(body, `data-scheme="dark"`) || !strings.Contains(body, `value="dark" aria-pressed="true"`) {
		t.Fatalf("the choice did not stick or is not shown as pressed: %s", body)
	}
}

func TestOrganisersSetAMembersDeliveryAndPickItWhenAdding(t *testing.T) {
	e := newAppEnv(t)
	ctx := context.Background()
	owner, mod := e.signIn("owner@example.org"), e.signIn("mod@example.org")
	digest, err := e.st.AddMember(ctx, e.list.ID, listcore.Member{Email: "dig@example.org", DisplayName: "Dig"}, listcore.RoleMember, listcore.ModeDaily)
	if err != nil {
		t.Fatal(err)
	}
	page := owner.get("/admin/club/members").Body
	if !strings.Contains(page, fmt.Sprintf(`action="/admin/club/members/%d/mode"`, digest.Member.ID)) || !strings.Contains(page, `id="add-mode"`) {
		t.Fatalf("the members page offers no delivery control: %s", page)
	}
	// A moderator can change a plain member, and the change takes effect.
	if r := mod.act(fmt.Sprintf("/admin/club/members/%d/mode", digest.Member.ID), url.Values{"mode": {"all"}}); r.Code != 200 || !strings.Contains(r.Body, "Saved") {
		t.Fatalf("set mode: %d %s", r.Code, r.Body)
	}
	if got, _ := e.st.Subscriber(ctx, e.list.ID, "dig@example.org"); got.Sub.Mode != listcore.ModeAll {
		t.Fatalf("mode = %q", got.Sub.Mode)
	}
	// Not a mode, not allowed: nothing changes. A moderator cannot touch the owner.
	if r := owner.act(fmt.Sprintf("/admin/club/members/%d/mode", digest.Member.ID), url.Values{"mode": {"loud"}}); r.Code != 400 {
		t.Fatalf("a made-up mode: %d", r.Code)
	}
	if r := mod.act(fmt.Sprintf("/admin/club/members/%d/mode", e.owner.Member.ID), url.Values{"mode": {"web"}}); r.Code != 400 {
		t.Fatalf("a moderator changed the owner: %d", r.Code)
	}
	if got, _ := e.st.Subscriber(ctx, e.list.ID, "owner@example.org"); got.Sub.Mode != listcore.ModeAll {
		t.Fatalf("owner mode changed to %q", got.Sub.Mode)
	}
	// Adding someone with a chosen delivery mode, and without one (the list default).
	if r := owner.act("/admin/club/members/add", url.Values{"email": {"fresh@example.org"}, "mode": {"all"}}); r.Code != 200 || !strings.Contains(r.Body, "every message as it arrives") {
		t.Fatalf("add: %d %s", r.Code, r.Body)
	}
	if got, _ := e.st.Subscriber(ctx, e.list.ID, "fresh@example.org"); got.Sub.Mode != listcore.ModeAll {
		t.Fatalf("added member mode = %q", got.Sub.Mode)
	}
	owner.act("/admin/club/members/add", url.Values{"email": {"plain@example.org"}})
	if got, _ := e.st.Subscriber(ctx, e.list.ID, "plain@example.org"); got.Sub.Mode != e.list.DefaultMode {
		t.Fatalf("default mode = %q, want the list's %q", got.Sub.Mode, e.list.DefaultMode)
	}
}

func TestEmailSetupShowsFailedDeliveriesAndTheOwnerCanTryAgain(t *testing.T) {
	e := newAppEnv(t)
	ctx := context.Background()
	owner, mod := e.signIn("owner@example.org"), e.signIn("mod@example.org")
	res := e.post_("mem@example.org", "Water butts", "order by Friday")
	items, _ := e.st.ClaimOutbox(ctx, 50)
	if len(items) == 0 || res.MessageID == 0 {
		t.Fatalf("setup: %d items, %+v", len(items), res)
	}
	for _, it := range items {
		e.st.AbandonOutbox(ctx, it, "daily_quota_exceeded: you have reached your daily email sending quota")
	}
	page := owner.get("/admin/club/dns").Body
	for _, want := range []string{"List email delivery", "Water butts", "daily_quota_exceeded", "100 emails a day", fmt.Sprintf("/admin/club/delivery/%d/retry", res.MessageID)} {
		if !strings.Contains(page, want) {
			t.Fatalf("the delivery check does not show %q: %s", want, page)
		}
	}
	if r := mod.act(fmt.Sprintf("/admin/club/delivery/%d/retry", res.MessageID), nil); r.Code == 200 {
		t.Fatal("a moderator retried deliveries")
	}
	r := owner.act(fmt.Sprintf("/admin/club/delivery/%d/retry", res.MessageID), nil)
	if r.Code != 200 || !strings.Contains(r.Body, "Queued again") || strings.Contains(r.Body, "Posts that could not be delivered") {
		t.Fatalf("retry: %d %s", r.Code, r.Body)
	}
	if again := owner.act(fmt.Sprintf("/admin/club/delivery/%d/retry", res.MessageID), nil); again.Code != 400 {
		t.Fatalf("retrying what is not failed: %d", again.Code)
	}
	if n, _ := e.pipe.Deliver(ctx, 50); n != len(items) {
		t.Fatalf("the retried copies were not sent: %d of %d", n, len(items))
	}
}
