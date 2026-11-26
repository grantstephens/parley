package resend

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/grantstephens/parley/listcore"
)

func msg(id string) listcore.OutboundMessage {
	return listcore.OutboundMessage{
		ID:         id,
		To:         mail.Address{Address: "bob@members.example.org"},
		From:       mail.Address{Name: "Jane via Council", Address: "council@lists.example.org"},
		ReplyTo:    mail.Address{Address: "council@lists.example.org"},
		Subject:    "Hello",
		MessageID:  "<our-1@lists.example.org>",
		InReplyTo:  "<p@x>",
		References: []string{"<a@x>", "<p@x>"},
		Headers:    []listcore.Header{{Name: "List-Id", Value: "Council <council.lists.example.org>"}, {Name: "Message-ID", Value: "<sneaky@x>"}},
		Text:       "body", HTML: "<p>body</p>",
	}
}

type fakeAPI struct {
	mu     sync.Mutex
	reqs   []*http.Request
	bodies []map[string]any
	byKey  map[string]string
	status func(n int) (int, string) // called with the 1-based request count
}

func newAPI(t *testing.T) (*fakeAPI, *httptest.Server) {
	a := &fakeAPI{byKey: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		a.reqs = append(a.reqs, r)
		a.bodies = append(a.bodies, body)
		if a.status != nil {
			if code, payload := a.status(len(a.reqs)); code != 0 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(code)
				w.Write([]byte(payload))
				return
			}
		}
		key := r.Header.Get("Idempotency-Key")
		id, ok := a.byKey[key]
		if !ok {
			id = "re-" + key
			a.byKey[key] = id
		}
		w.Write([]byte(`{"id":"` + id + `"}`))
	}))
	t.Cleanup(srv.Close)
	return a, srv
}

func sender(srv *httptest.Server) *Sender {
	return NewSender(Config{APIKey: "re_secretkey123", BaseURL: srv.URL, RatePerSecond: 1000})
}

func TestSendMapsMessageAndIdempotencyKey(t *testing.T) {
	a, srv := newAPI(t)
	res := sender(srv).SendBatch(context.Background(), []listcore.OutboundMessage{msg("7-2")})
	if len(res) != 1 || res[0].Err != nil || res[0].ID != "7-2" || res[0].ProviderID != "re-7-2" {
		t.Fatalf("%+v", res)
	}
	r, b := a.reqs[0], a.bodies[0]
	if r.Method != "POST" || r.URL.Path != "/emails" {
		t.Errorf("%s %s", r.Method, r.URL.Path)
	}
	if r.Header.Get("Authorization") != "Bearer re_secretkey123" || r.Header.Get("User-Agent") == "" ||
		r.Header.Get("Idempotency-Key") != "7-2" {
		t.Errorf("headers %v", r.Header)
	}
	if !strings.Contains(b["from"].(string), "council@lists.example.org") || b["subject"] != "Hello" ||
		b["text"] != "body" || b["html"] != "<p>body</p>" || b["reply_to"] != "council@lists.example.org" {
		t.Errorf("body %v", b)
	}
	if to := b["to"].([]any); len(to) != 1 || to[0] != "bob@members.example.org" {
		t.Errorf("to %v", b["to"])
	}
	h := b["headers"].(map[string]any)
	if h["In-Reply-To"] != "<p@x>" || h["References"] != "<a@x> <p@x>" || h["List-Id"] != "Council <council.lists.example.org>" {
		t.Errorf("headers %v", h)
	}
	for k := range h {
		if strings.EqualFold(k, "Message-ID") {
			t.Errorf("Message-ID must not be sent (the provider replaces it): %v", h)
		}
	}
}

func TestSendSetsContentIDForInline(t *testing.T) {
	a, srv := newAPI(t)
	m := msg("1-2")
	m.Attachments = []listcore.Attachment{{Filename: "r.pdf", ContentType: "application/pdf", Data: []byte("pdf")}}
	m.Inline = []listcore.Attachment{{Filename: "logo.png", ContentType: "image/png", ContentID: "logo1", Data: []byte("png")}}
	sender(srv).SendBatch(context.Background(), []listcore.OutboundMessage{m})
	atts := a.bodies[0]["attachments"].([]any)
	if len(atts) != 2 {
		t.Fatalf("%v", atts)
	}
	doc, logo := atts[0].(map[string]any), atts[1].(map[string]any)
	if doc["filename"] != "r.pdf" || doc["content"] != "cGRm" || doc["content_id"] != nil {
		t.Errorf("attachment %v", doc)
	}
	if logo["content_id"] != "logo1" || logo["content_type"] != "image/png" {
		t.Errorf("inline %v", logo)
	}
}

func TestSendRetriesAfter429WithinCall(t *testing.T) {
	a, srv := newAPI(t)
	a.status = func(n int) (int, string) {
		if n <= 2 {
			return 429, `{"statusCode":429,"name":"rate_limit_exceeded","message":"slow down"}`
		}
		return 0, ""
	}
	res := sender(srv).SendBatch(context.Background(), []listcore.OutboundMessage{msg("1-2")})
	if res[0].Err != nil || len(a.reqs) != 3 {
		t.Fatalf("err=%v requests=%d", res[0].Err, len(a.reqs))
	}
	for _, r := range a.reqs {
		if r.Header.Get("Idempotency-Key") != "1-2" {
			t.Errorf("retry changed the idempotency key: %v", r.Header)
		}
	}
}

func TestSendClassifiesErrors(t *testing.T) {
	for _, tc := range []struct {
		name      string
		code      int
		body      string
		permanent bool
	}{
		{"validation", 422, `{"name":"validation_error","message":"bad to"}`, true},
		{"body changed", 409, `{"name":"invalid_idempotent_request","message":"x"}`, true},
		{"bad request", 400, `{"name":"validation_error","message":"x"}`, true},
		{"revoked key", 401, `{"name":"invalid_api_key","message":"x"}`, false},
		{"unverified domain or no user agent", 403, `{"name":"forbidden","message":"x"}`, false},
		{"server", 500, `{"name":"internal_server_error","message":"x"}`, false},
		{"daily quota", 429, `{"name":"daily_quota_exceeded","message":"x"}`, false},
		{"concurrent", 409, `{"name":"concurrent_idempotent_requests","message":"x"}`, false},
		{"unparseable body", 502, `<html>bad gateway</html>`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, srv := newAPI(t)
			a.status = func(int) (int, string) { return tc.code, tc.body }
			res := sender(srv).SendBatch(context.Background(), []listcore.OutboundMessage{msg("1-2")})
			if res[0].Err == nil || res[0].Permanent != tc.permanent {
				t.Fatalf("err=%v permanent=%v, want permanent=%v", res[0].Err, res[0].Permanent, tc.permanent)
			}
			if tc.name == "daily quota" && len(a.reqs) != 1 {
				t.Errorf("a quota error must not be retried in-call: %d requests", len(a.reqs))
			}
		})
	}
	t.Run("connection error", func(t *testing.T) {
		_, srv := newAPI(t)
		s := sender(srv)
		srv.Close()
		res := s.SendBatch(context.Background(), []listcore.OutboundMessage{msg("1-2")})
		if res[0].Err == nil || res[0].Permanent {
			t.Fatalf("err=%v permanent=%v, want transient", res[0].Err, res[0].Permanent)
		}
	})
}

func TestSendPacesRequests(t *testing.T) {
	_, srv := newAPI(t)
	s := NewSender(Config{APIKey: "k", BaseURL: srv.URL, RatePerSecond: 20})
	var batch []listcore.OutboundMessage
	for i := 0; i < 10; i++ {
		batch = append(batch, msg(string(rune('a'+i))+"-2"))
	}
	start := time.Now()
	s.SendBatch(context.Background(), batch)
	if d := time.Since(start); d < 400*time.Millisecond {
		t.Fatalf("10 sends at 20/s took %v, want at least 450ms of pacing", d)
	}
}

func TestSameIDGivesSameProviderIDOnRetry(t *testing.T) {
	_, srv := newAPI(t)
	s := sender(srv)
	r1 := s.SendBatch(context.Background(), []listcore.OutboundMessage{msg("9-2")})
	r2 := s.SendBatch(context.Background(), []listcore.OutboundMessage{msg("9-2")})
	if r1[0].ProviderID == "" || r1[0].ProviderID != r2[0].ProviderID {
		t.Fatalf("%+v %+v", r1, r2)
	}
}

func TestErrorsNeverContainTheAPIKey(t *testing.T) {
	a, srv := newAPI(t)
	a.status = func(int) (int, string) {
		return 401, `{"name":"invalid_api_key","message":"API key re_secretkey123 is invalid"}`
	}
	res := sender(srv).SendBatch(context.Background(), []listcore.OutboundMessage{msg("1-2")})
	if res[0].Err == nil || strings.Contains(res[0].Err.Error(), "re_secretkey123") {
		t.Fatalf("err = %v", res[0].Err)
	}
}

func TestSendStopsWhenContextIsCancelled(t *testing.T) {
	_, srv := newAPI(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res := sender(srv).SendBatch(ctx, []listcore.OutboundMessage{msg("1-2"), msg("2-2")})
	if len(res) != 2 || res[0].Err == nil || res[1].Err == nil {
		t.Fatalf("%+v", res)
	}
}

func TestAccountLevelErrorStopsTheBatch(t *testing.T) {
	a, srv := newAPI(t)
	a.status = func(int) (int, string) { return 401, `{"name":"invalid_api_key","message":"revoked"}` }
	res := sender(srv).SendBatch(context.Background(), []listcore.OutboundMessage{msg("1-2"), msg("2-2"), msg("3-2")})
	if len(a.reqs) != 1 {
		t.Fatalf("%d requests: a rejected key must not be hammered once per recipient", len(a.reqs))
	}
	for i, r := range res {
		if r.Err == nil || r.Permanent {
			t.Errorf("result %d: err=%v permanent=%v, want a transient error", i, r.Err, r.Permanent)
		}
	}
}
