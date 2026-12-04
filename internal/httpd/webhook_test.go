package httpd

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/grantstephens/parley/listcore"
	"github.com/grantstephens/parley/provider/fake"
	"github.com/grantstephens/parley/provider/resend"
	"github.com/grantstephens/parley/store/sqlite"
)

var now = time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)

const secret = "whsec_" + "c2VjcmV0LWtleS1mb3ItdGVzdHM="

func sign(id string, ts time.Time, body string) http.Header {
	key, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + strconv.FormatInt(ts.Unix(), 10) + "." + body))
	h := http.Header{}
	h.Set("Svix-Id", id)
	h.Set("Svix-Timestamp", strconv.FormatInt(ts.Unix(), 10))
	h.Set("Svix-Signature", "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	return h
}

type env struct {
	t       *testing.T
	st      *sqlite.Store
	p       *listcore.Pipeline
	fk      *fake.Sender
	h       http.Handler
	list    listcore.List
	jane    listcore.Subscriber
	bob     listcore.Subscriber
	mu      sync.Mutex
	apiHits []string
	apiCode int // when non-zero the fake API answers this status
}

func newEnv(t *testing.T) *env {
	e := &env{t: t}
	var err error
	e.st, err = sqlite.Open(filepath.Join(t.TempDir(), "t.db"), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.st.Close() })
	ctx := context.Background()
	e.list, _ = e.st.CreateList(ctx, listcore.NewList("council", "Council", "council@lists.example.org"))
	e.jane, _ = e.st.AddMember(ctx, e.list.ID, listcore.Member{Email: "jane@members.example.org", DisplayName: "Jane"}, listcore.RoleMember, listcore.ModeAll)
	e.bob, _ = e.st.AddMember(ctx, e.list.ID, listcore.Member{Email: "bob@members.example.org", DisplayName: "Bob"}, listcore.RoleMember, listcore.ModeAll)

	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "From: Jane <jane@members.example.org>\r\nMessage-ID: <orig-1@members.example.org>\r\nContent-Type: text/plain\r\n\r\nbody\r\n")
	}))
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		e.apiHits = append(e.apiHits, r.URL.Path)
		code := e.apiCode
		e.mu.Unlock()
		if code != 0 {
			w.WriteHeader(code)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"id": "e1", "from": "jane@members.example.org", "to": []string{"council@lists.example.org"},
			"subject": "Agenda", "message_id": "<orig-1@members.example.org>", "text": "Hello all",
			"received_for":   []string{"council@lists.example.org"},
			"authentication": map[string]string{"spf": "pass", "dkim": "pass", "dmarc": "pass"},
			"raw":            map[string]string{"download_url": cdn.URL + "/raw"}, "attachments": []any{},
		})
	}))
	t.Cleanup(api.Close)
	t.Cleanup(cdn.Close)
	cdnHost := cdn.Listener.Addr().String()

	v, err := resend.NewVerifier(secret, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	d := resend.NewDecoder(resend.Config{APIKey: "re_k", BaseURL: api.URL, AllowURL: func(u *url.URL) bool { return u.Host == cdnHost }}, v)
	e.fk = fake.New()
	var n int
	e.p = &listcore.Pipeline{Store: e.st, Sender: e.fk, Now: func() time.Time { return now },
		NewID: func() string { n++; return fmt.Sprintf("our-%d", n) },
		Links: func(s listcore.Subscriber) (string, string) { return "https://x/u", "https://x/m" }}
	e.h = &Webhook{V: v, D: d, P: e.p, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return now }}
	return e
}

func (e *env) post(id string, ts time.Time, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/webhooks/resend", strings.NewReader(body))
	r.Header = sign(id, ts, body)
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	return w
}

func received() string {
	return `{"type":"email.received","created_at":"2026-11-26T12:00:00Z","data":{"email_id":"e1"}}`
}

func event(typ string, created time.Time, data string) string {
	return fmt.Sprintf(`{"type":%q,"created_at":%q,"data":%s}`, typ, created.Format(time.RFC3339), data)
}

func (e *env) queued() int {
	items, err := e.st.ClaimOutbox(context.Background(), 100)
	if err != nil {
		e.t.Fatal(err)
	}
	return len(items)
}

func TestReceivedWebhookIngestsAndQueues(t *testing.T) {
	e := newEnv(t)
	if w := e.post("msg_1", now, received()); w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if _, err := e.st.FindByMessageID(context.Background(), e.list.ID, "<orig-1@members.example.org>"); err != nil {
		t.Fatalf("message not stored: %v", err)
	}
	if n := e.queued(); n != 1 {
		t.Fatalf("queued %d, want 1 (Bob)", n)
	}
}

func TestBadSignatureIs401AndFetchesNothing(t *testing.T) {
	e := newEnv(t)
	r := httptest.NewRequest("POST", "/webhooks/resend", strings.NewReader(received()))
	r.Header = sign("msg_1", now, "a different body")
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	if w.Code != 401 || len(e.apiHits) != 0 {
		t.Fatalf("status %d, api hits %v", w.Code, e.apiHits)
	}
}

func TestStaleTimestampIs401(t *testing.T) {
	e := newEnv(t)
	if w := e.post("msg_1", now.Add(-10*time.Minute), received()); w.Code != 401 {
		t.Fatalf("status %d", w.Code)
	}
}

func TestRetryOfSameEventStoresOneMessage(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 2; i++ {
		if w := e.post("msg_1", now.Add(time.Duration(i)*5*time.Second), received()); w.Code != 200 {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	if n := e.queued(); n != 1 {
		t.Fatalf("queued %d after a retry, want 1", n)
	}
}

func TestSentEventRecordsMailboxID(t *testing.T) {
	e := newEnv(t)
	e.post("msg_1", now, received())
	if n, err := e.p.Deliver(context.Background(), 10); err != nil || n != 1 {
		t.Fatalf("deliver %d %v", n, err)
	}
	body := event("email.sent", now, `{"email_id":"fake-1","message_id":"<c1@amazonses.example>","to":["bob@members.example.org"]}`)
	if w := e.post("msg_2", now, body); w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	m, _ := e.st.FindByMessageID(context.Background(), e.list.ID, "<orig-1@members.example.org>")
	got, _ := e.st.MailboxMessageIDs(context.Background(), e.bob.Member.ID, []int64{m.ID})
	if got[m.ID] != "<c1@amazonses.example>" {
		t.Fatalf("mailbox ids = %v", got)
	}
}

func TestSentEventBeforeCompleteIsRetriedThenRecorded(t *testing.T) {
	e := newEnv(t)
	e.post("msg_1", now, received())
	body := event("email.sent", now, `{"email_id":"fake-1","message_id":"<c1@amazonses.example>","to":["bob@members.example.org"]}`)
	if w := e.post("msg_2", now, body); w.Code != 500 {
		t.Fatalf("early event status %d, want 500 so Resend retries", w.Code)
	}
	e.p.Deliver(context.Background(), 10)
	if w := e.post("msg_2", now.Add(5*time.Second), body); w.Code != 200 {
		t.Fatalf("retry status %d", w.Code)
	}
	m, _ := e.st.FindByMessageID(context.Background(), e.list.ID, "<orig-1@members.example.org>")
	if got, _ := e.st.MailboxMessageIDs(context.Background(), e.bob.Member.ID, []int64{m.ID}); got[m.ID] != "<c1@amazonses.example>" {
		t.Fatalf("the retried event recorded nothing: %v", got)
	}
}

func TestRevokedKeyThenRestoredStillDelivers(t *testing.T) {
	e := newEnv(t)
	var mu sync.Mutex
	status, keys := 401, []string{}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		if status != 200 {
			w.WriteHeader(status)
			io.WriteString(w, `{"name":"invalid_api_key","message":"API key is invalid"}`)
			return
		}
		io.WriteString(w, `{"id":"re-1"}`)
	}))
	defer api.Close()
	e.p.Sender = resend.NewSender(resend.Config{APIKey: "re_k", BaseURL: api.URL, RatePerSecond: 1000})
	e.post("msg_1", now, received())

	if n, _ := e.p.Deliver(context.Background(), 10); n != 0 {
		t.Fatalf("sent %d with a revoked key", n)
	}
	saved := now
	t.Cleanup(func() { now = saved })
	now = now.Add(2 * time.Hour) // past the first backoff
	mu.Lock()
	status = 200
	mu.Unlock()
	if n, err := e.p.Deliver(context.Background(), 10); err != nil || n != 1 {
		t.Fatalf("after the key was restored: sent %d, err %v; a rotated key must not lose the outbox", n, err)
	}
	if len(keys) != 2 || keys[0] != keys[1] {
		t.Fatalf("idempotency keys across the retry: %v", keys)
	}
}

func TestReceivedProcessingSurvivesClientDisconnect(t *testing.T) {
	e := newEnv(t)
	body := received()
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Svix hung up before we answered
	r := httptest.NewRequest("POST", "/webhooks/resend", strings.NewReader(body)).WithContext(ctx)
	r.Header = sign("msg_1", now, body)
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	if _, err := e.st.FindByMessageID(context.Background(), e.list.ID, "<orig-1@members.example.org>"); err != nil {
		t.Fatalf("a disconnected sender aborted ingest (status %d): %v", w.Code, err)
	}
}

func TestStaleSentEventForUnknownMailIs200(t *testing.T) {
	e := newEnv(t)
	body := event("email.sent", now.Add(-10*time.Minute), `{"email_id":"never-ours","message_id":"<z@amazonses.example>","to":["bob@members.example.org"]}`)
	if w := e.post("msg_1", now, body); w.Code != 200 {
		t.Fatalf("status %d: mail we did not send must not make Resend retry", w.Code)
	}
}

func TestPermanentBounceSuppresses(t *testing.T) {
	e := newEnv(t)
	body := event("email.bounced", now, `{"email_id":"x","to":["bob@members.example.org"],"bounce":{"type":"Permanent"}}`)
	for i := 0; i < 2; i++ {
		if w := e.post("msg_1", now.Add(time.Duration(i)*time.Second), body); w.Code != 200 {
			t.Fatalf("status %d", w.Code)
		}
	}
	act, _ := e.st.ActiveSubscribers(context.Background(), e.list.ID)
	if len(act) != 1 || act[0].Member.ID != e.jane.Member.ID {
		t.Fatalf("active = %+v", act)
	}
}

func TestUnknownListIs200AndStoresNothing(t *testing.T) {
	e := newEnv(t)
	e.p.Store = &noLists{Store: e.st}
	if w := e.post("msg_1", now, received()); w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	if n := e.queued(); n != 0 {
		t.Fatalf("queued %d for an unknown list", n)
	}
}

// noLists makes every list lookup miss, as for an address nobody hosts.
type noLists struct{ listcore.Store }

func (noLists) ListByAddress(context.Context, string) (listcore.List, error) {
	return listcore.List{}, listcore.ErrNotFound
}

func TestStoreFailureIs500(t *testing.T) {
	e := newEnv(t)
	e.st.Close()
	if w := e.post("msg_1", now, received()); w.Code != 500 {
		t.Fatalf("status %d, want 500 so Resend retries", w.Code)
	}
}

func TestResendAPIFailureIs500(t *testing.T) {
	e := newEnv(t)
	e.apiCode = 503
	if w := e.post("msg_1", now, received()); w.Code != 500 {
		t.Fatalf("status %d", w.Code)
	}
}

func TestUnknownEventTypeIs200(t *testing.T) {
	e := newEnv(t)
	for _, typ := range []string{"email.opened", "contact.created", "totally.new"} {
		if w := e.post("msg_"+typ, now, event(typ, now, `{}`)); w.Code != 200 {
			t.Errorf("%s: %d", typ, w.Code)
		}
	}
}

func TestOversizedBodyIs413(t *testing.T) {
	e := newEnv(t)
	if w := e.post("msg_1", now, strings.Repeat("x", 1<<20+1)); w.Code != 413 {
		t.Fatalf("status %d", w.Code)
	}
}

func TestOnlyPostIsAllowed(t *testing.T) {
	e := newEnv(t)
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, httptest.NewRequest("GET", "/webhooks/resend", nil))
	if w.Code != 405 {
		t.Fatalf("status %d", w.Code)
	}
}

func TestHealthzIsOpenAndSilent(t *testing.T) {
	h := Healthz()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/healthz", nil))
	if w.Code != 200 || w.Body.Len() != 0 {
		t.Fatalf("status %d body %q: a health check must be 200 and reveal nothing", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/healthz", nil))
	if w.Code != 405 {
		t.Fatalf("POST status %d", w.Code)
	}
}

func TestOnlyAValidlySignedCallIsRemembered(t *testing.T) {
	e := newEnv(t)
	bad := httptest.NewRequest("POST", "/webhooks/resend", strings.NewReader(received()))
	bad.Header = sign("msg_bad", now, "a different body")
	if w := httptest.NewRecorder(); func() int { e.h.ServeHTTP(w, bad); return w.Code }() != 401 {
		t.Fatal("setup: a bad signature was not refused")
	}
	if got, _ := e.st.LastWebhook(context.Background()); !got.IsZero() {
		t.Fatalf("an unsigned call was recorded: %v", got)
	}
	if w := e.post("msg_ok", now, received()); w.Code != 200 {
		t.Fatalf("valid call: %d", w.Code)
	}
	if got, _ := e.st.LastWebhook(context.Background()); got.IsZero() {
		t.Error("a valid call was not recorded")
	}
}
