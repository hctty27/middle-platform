package api

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hitall.com/middle-platform/analytics-service/internal/ai"
	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/query"
	"hitall.com/middle-platform/analytics-service/internal/settings"
	"hitall.com/middle-platform/analytics-service/internal/workspace"
	"hitall.com/middle-platform/shared/signature"
)

func TestWorkspaceRequiresGameAndIdentity(t *testing.T) {
	mux := http.NewServeMux()
	status := StatusProvider{AuthMode: "hmac", Workspace: workspace.NewStore(nil)}
	registerR3Routes(mux, status, nil)
	req := httptest.NewRequest("GET", "/api/analytics/v1/workspace/sessions?game_id=1", nil)
	req = req.WithContext(auth.WithPrincipal(req.Context(), auth.Principal{Subject: "shared"}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 503 || !strings.Contains(rec.Body.String(), "共享") {
		t.Fatalf("unexpected shared access: %v", rec)
	}
	status.AllowSharedHMAC = true
	if status.workspaceMode(req) != "shared" {
		t.Fatal("shared workspace should be explicit")
	}
	status.AuthMode = "sso_jwt"
	mux = http.NewServeMux()
	registerR3Routes(mux, status, nil)
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		{"GET", "sessions/one", "", 400},
		{"GET", "sessions/one?game_id=1", "", 403},
		{"DELETE", "sessions/one?game_id=1", "", 403},
		{"DELETE", "pinned/1?game_id=1", "", 403},
		{"POST", "pinned/1/run", `{"game_id":1}`, 403},
		{"POST", "pinned/1/run", `{}`, 400},
		{"PUT", "sessions/one", `{"game_id":1}`, 403},
		{"PUT", "sessions/one", strings.Repeat("x", signature.AdminBodyLimit+1), 413},
	} {
		r := httptest.NewRequest(tc.method, "/api/analytics/v1/workspace/"+tc.path, strings.NewReader(tc.body))
		if status.workspaceMode(r) != "disabled" {
			t.Fatal("missing subject must be denied")
		}
		r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Subject: "user", AllowedGameIDs: []int64{2}}))
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		if rec.Code != tc.want {
			t.Errorf("%s %s: %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
	}
}

func TestExportDoesNotCommitPartialFiles(t *testing.T) {
	for _, fail := range []bool{true, false} {
		rec := httptest.NewRecorder()
		serveExport(rec, httptest.NewRequest("GET", "/", nil), "test.csv", "text/csv", func(w io.Writer) error {
			_, err := io.WriteString(w, "row1")
			if fail {
				return errors.New("second row failed")
			}
			return err
		})
		if fail {
			if rec.Code != 500 || rec.Header().Get("Content-Disposition") != "" || strings.Contains(rec.Body.String(), "row1") {
				t.Fatalf("partial file: %v", rec)
			}
		} else if rec.Code != 200 || rec.Body.String() != "row1" || rec.Header().Get("Content-Length") != "4" {
			t.Fatalf("unexpected download: %v", rec)
		}
	}
	mux := http.NewServeMux()
	registerR3Routes(mux, StatusProvider{Query: query.NewService(nil, nil)}, func(http.ResponseWriter) bool { return true })
	for _, path := range []string{"ai-bundle", "raw"} {
		r := httptest.NewRequest("GET", "/api/analytics/v1/export/"+path+"?game_id=1&table=v_orders&start_date=2026-01-01&end_date=2026-04-01", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		if rec.Code != 400 || rec.Header().Get("Content-Disposition") != "" || !strings.Contains(rec.Body.String(), "90") {
			t.Fatalf("%s: %v", path, rec)
		}
	}
}

func TestChatCharacterLimitBeforeSSE(t *testing.T) {
	secret := "0123456789abcdef0123456789abcdef"
	h := Router(auth.NewHMAC(secret), StatusProvider{AI: ai.NewServiceWithClient(settings.AI{Enabled: true}, fakeRouterLLM{}, nil, nil, nil)})
	for _, n := range []int{1500, 4000, 4001} {
		rec := httptest.NewRecorder()
		body := []byte(fmt.Sprintf(`{"context":{"game_id":1},"message":"%s"}`, strings.Repeat("中", n)))
		h.ServeHTTP(rec, signPostJSON(t, secret, "/api/analytics/v1/ai/chat/stream", fmt.Sprintf("%016x", n+90000), body))
		if n > 4000 {
			if rec.Code != 400 || !strings.Contains(rec.Body.String(), "4000") || strings.Contains(rec.Header().Get("Content-Type"), "event-stream") {
				t.Fatalf("over limit: %v", rec)
			}
		} else if rec.Code != 200 || !strings.Contains(rec.Body.String(), "event: done") {
			t.Fatalf("%d: %v", n, rec)
		}
	}
}
