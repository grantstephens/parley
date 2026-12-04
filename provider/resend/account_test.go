package resend

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func accountServer(t *testing.T, code int, body string) *Sender {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/domains" || r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer re_secretkey123" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(code)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return NewSender(Config{APIKey: "re_secretkey123", BaseURL: srv.URL, RatePerSecond: 1000})
}

func TestCheckAccountReadsDomainsAndCapabilities(t *testing.T) {
	s := accountServer(t, 200, `{"object":"list","has_more":false,"data":[{"id":"d1","name":"lists.example.org","status":"verified","capabilities":{"sending":"enabled","receiving":"disabled"}}]}`)
	st := s.CheckAccount(context.Background())
	if st.Err != "" || st.KeyRefused || st.KeyRestricted || len(st.Domains) != 1 {
		t.Fatalf("%+v", st)
	}
	if d := st.Domains[0]; d.Name != "lists.example.org" || d.Status != "verified" || d.Sending != "enabled" || d.Receiving != "disabled" {
		t.Errorf("%+v", d)
	}
}

func TestCheckAccountTellsARefusedKeyFromARestrictedOne(t *testing.T) {
	refused := accountServer(t, 400, `{"statusCode":400,"message":"API key is invalid","name":"validation_error"}`).CheckAccount(context.Background())
	if !refused.KeyRefused || refused.Refusal != "API key is invalid" || refused.KeyRestricted {
		t.Errorf("refused: %+v", refused)
	}
	restricted := accountServer(t, 401, `{"statusCode":401,"name":"restricted_api_key","message":"This API key is restricted to only send emails"}`).CheckAccount(context.Background())
	if !restricted.KeyRestricted || restricted.KeyRefused {
		t.Errorf("restricted: %+v", restricted)
	}
	down := accountServer(t, 500, `{"message":"boom"}`).CheckAccount(context.Background())
	if down.Err == "" || down.KeyRefused || down.KeyRestricted {
		t.Errorf("server error: %+v", down)
	}
}

func TestRequestsCarryTheConfiguredUserAgent(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("User-Agent")
		w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()
	NewSender(Config{APIKey: "re_x", BaseURL: srv.URL, UserAgent: "parley/9.9.9"}).CheckAccount(context.Background())
	if got != "parley/9.9.9" {
		t.Errorf("User-Agent = %q", got)
	}
}
