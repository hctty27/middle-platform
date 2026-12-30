package auth

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/settings"
)

type testSessions struct {
	user   User
	hash   []byte
	banned bool
}

func (m *testSessions) Login(_ context.Context, p Profile, hash, ticket, old []byte) error {
	if m.banned {
		return ErrDenied
	}
	m.hash = hash
	m.user.SSOUserID = p.ID
	return nil
}
func (m *testSessions) Session(_ context.Context, hash []byte) (User, error) {
	if !bytes.Equal(hash, m.hash) {
		return User{}, sql.ErrNoRows
	}
	m.user.applyRole()
	return m.user, nil
}
func (m *testSessions) Logout(_ context.Context, _ []byte, _ User) error { m.hash = nil; return nil }
func (m *testSessions) Ban(_ context.Context, e Event) error             { m.banned = true; return nil }

func TestSSOSignMatchesPlatform(t *testing.T) {
	if sign("example-secret", "1720000000", "37ab890123456789") != "26ef9c6950a3beb0460db636c479550aeccc77d1" {
		t.Fatal("signature mismatch")
	}
}

func TestTicketLogin(t *testing.T) {
	const origin = "https://local.test"
	const secret = "unit-test-secret"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ts, nonce := r.Header.Get("x-oauth-timestamp"), r.Header.Get("x-oauth-nonce")
		var req map[string]string
		if r.URL.Path != "/oauth/ticket" || r.Method != "POST" || r.Header.Get("x-oauth-app") != "test" || !webhookNonce.MatchString(nonce) || r.Header.Get("x-oauth-sign") != sign(secret, ts, nonce) || json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("unexpected exchange request")
			w.WriteHeader(400)
			return
		}
		switch req["ticket"] {
		case "bad":
			fmt.Fprint(w, `{"code":-1,"data":{"id":1,"username":"x"}}`)
		case "missing":
			fmt.Fprint(w, `{"data":{"id":1,"username":"x"}}`)
		case "valid":
			fmt.Fprint(w, `{"code":0,"data":{"id":42,"username":"local","name":"<script>"}}`)
		default:
			w.WriteHeader(400)
		}
	}))
	defer upstream.Close()
	store := &testSessions{user: User{Role: Viewer, Status: "active", SSOStatus: "normal"}}
	a := NewSSO(settings.SSO{BaseURL: upstream.URL, LoginURL: upstream.URL + "/login?state={STATE}", AppCode: "test", AppSecret: secret, Expire: time.Hour}, store)
	h := a.Middleware(http.NotFoundHandler(), []string{"/api/analytics/v1"})
	call := func(method, path string, cookie *http.Cookie, form string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, origin+publicPath+path, strings.NewReader(form))
		if cookie != nil {
			r.AddCookie(cookie)
		}
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	for _, q := range []string{"", "?tk=bad", "?tk=missing", "?tk=valid&state=wrong", "?tk=valid&tk=bad"} {
		rec := call("GET", "callback"+q, nil, "")
		if rec.Header().Get("Location") != "/analytics/?sso=failed" || store.hash != nil {
			t.Fatalf("accepted %s", q)
		}
	}
	start := call("GET", "login", nil, "")
	state := start.Result().Cookies()[0]
	if !strings.HasSuffix(start.Header().Get("Location"), state.Value) {
		t.Fatal("state missing")
	}
	res := call("GET", "callback?tk=valid&state="+state.Value, state, "")
	if res.Code != 303 || res.Header().Get("Location") != "/analytics/" || res.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("unsafe redirect")
	}
	c := res.Result().Cookies()[1]
	if c.Name != sessionName || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/api/analytics/" || !bytes.Equal(store.hash, digest(c.Value)) || store.user.SSOUserID != 42 {
		t.Fatal("session not issued safely")
	}
	store.hash = nil
	res = call("GET", "callback?tk=valid", nil, "")
	if res.Code != 303 || res.Header().Get("Location") != "/analytics/" || res.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("direct portal login failed")
	}
	c = res.Result().Cookies()[1]
	if c.Name != sessionName || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/api/analytics/" || !bytes.Equal(store.hash, digest(c.Value)) || store.user.SSOUserID != 42 {
		t.Fatal("direct portal session not issued safely")
	}
	if call("GET", "confirm", nil, "").Code != 404 || call("POST", "confirm", nil, "").Code != 404 {
		t.Fatal("confirm route should be removed")
	}
}

func TestSSOPolicy(t *testing.T) {
	token := randomToken(32)
	store := &testSessions{user: User{SSOUserID: 7, SSOStatus: "normal", Status: "active"}, hash: digest(token)}
	a := NewSSO(settings.SSO{}, store)
	h := a.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := FromContext(r.Context())
		if !ok || p.Subject != "sso:7" {
			t.Error("wrong identity")
		}
		w.WriteHeader(204)
	}), []string{"/api/analytics/v1"})
	for _, tc := range []struct {
		method, path            string
		viewer, operator, admin int
	}{
		{"GET", "auth/me", 204, 204, 204}, {"GET", "users", 403, 403, 204}, {"GET", "auth/audits", 403, 403, 204},
		{"GET", "overview/summary", 204, 204, 204}, {"GET", "export/csv", 204, 204, 204}, {"GET", "export/raw", 403, 204, 204},
		{"GET", "export/ai-bundle", 403, 204, 204}, {"POST", "ai/chat/stream", 403, 403, 403}, {"GET", "workspace/sessions", 403, 403, 403},
		{"POST", "mcp/me", 204, 204, 204}, {"POST", "mcp/me/reset", 204, 204, 204}, {"GET", "mcp/me/audit", 204, 204, 204}, {"POST", "mcp/me/audit", 403, 403, 403}, {"GET", "mcp/audit", 403, 403, 204},
		{"PUT", "users/1/mcp-key", 403, 403, 204}, {"POST", "mcp/keys", 403, 403, 403}, {"PUT", "mcp/keys/1", 403, 403, 403},
		{"GET", "meta/filters", 204, 204, 204},
		{"GET", "chat/status", 403, 403, 204}, {"GET", "chat/records", 403, 403, 204}, {"GET", "chat/records/export", 403, 403, 204},
		{"GET", "monitor/events", 403, 204, 204}, {"GET", "monitor/recipients", 403, 204, 204}, {"POST", "monitor/recipients/check-mobiles", 403, 403, 204}, {"POST", "monitor/test-self", 403, 204, 204},
		{"POST", "monitor/rules/5/run", 403, 204, 204}, {"GET", "mcp/keys", 403, 403, 403}, {"HEAD", "mcp/keys", 403, 403, 403}, {"DELETE", "mcp/keys/1", 403, 403, 403},
		{"GET", "meta/schema-guide", 204, 204, 204}, {"GET", "workspace/pinned", 403, 403, 403},
		{"GET", "unknown", 403, 403, 403},
	} {
		for role, want := range map[string]int{Viewer: tc.viewer, Operator: tc.operator, SuperAdmin: tc.admin} {
			store.user.Role = role
			store.user.Features = nil
			r := httptest.NewRequest(tc.method, "https://local.test"+apiPath+tc.path, nil)
			r.AddCookie(&http.Cookie{Name: sessionName, Value: token})
			r.Header.Set("X-Analytics-User", "7")
			r.Header.Set("X-Analytics-Request", "1")
			r.Header.Set("Origin", "https://local.test")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			if rec.Code != want {
				t.Errorf("%s %s %s: %d, want %d", role, tc.method, tc.path, rec.Code, want)
			}
		}
	}
	for _, tc := range []struct {
		status, origin, marker, user string
		want                         int
	}{
		{"pending", "https://local.test", "1", "7", 403}, {"active", "https://other.test", "1", "7", 403}, {"active", "https://local.test", "", "7", 403}, {"active", "https://local.test", "1", "8", 401},
	} {
		store.user.Role = SuperAdmin
		store.user.Features = nil
		store.user.Status = tc.status
		r := httptest.NewRequest("POST", "https://local.test"+apiPath+"users/2/revoke", nil)
		r.AddCookie(&http.Cookie{Name: sessionName, Value: token})
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("X-Analytics-Request", tc.marker)
		r.Header.Set("X-Analytics-User", tc.user)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != tc.want {
			t.Errorf("unsafe request: %d, want %d", rec.Code, tc.want)
		}
	}
}

func TestWebhookValidation(t *testing.T) {
	const payload = `{"event_id":"01901234-1234-7123-8123-123456789abc","event":"user_banned","event_time":1720000000,"data":{"user_id":7,"reason":"resigned"}}`
	store := &testSessions{}
	a := NewSSO(settings.SSO{AppSecret: "test"}, store)
	call := func(secret, nonce, body string, offset int64) int {
		r := httptest.NewRequest("POST", publicPath+"webhook", strings.NewReader(body))
		ts := strconv.FormatInt(time.Now().Unix()+offset, 10)
		r.Header.Set("x-webhook-timestamp", ts)
		r.Header.Set("x-webhook-nonce", nonce)
		r.Header.Set("x-webhook-sign", sign(secret, ts, nonce))
		rec := httptest.NewRecorder()
		a.webhook(rec, r)
		return rec.Code
	}
	nonce := randomToken(8)
	if call("wrong", nonce, payload, 0) != 401 || call("test", nonce, payload, -60) != 401 || call("test", randomToken(8), strings.Replace(payload, "resigned", "unknown", 1), 0) != 400 || store.banned {
		t.Fatal("invalid webhook accepted")
	}
	if call("test", nonce, payload, 0) != 200 || !store.banned || call("test", nonce, payload, 0) != 401 {
		t.Fatal("webhook replay check failed")
	}
}
