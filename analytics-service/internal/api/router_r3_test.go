package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/workspace"
)

func TestR3RoutesValidationAndUninitialized(t *testing.T) {
	secret := "0123456789abcdef0123456789abcdef"
	h := Router(auth.NewHMAC(secret), StatusProvider{AuthMode: "hmac"})

	// 未初始化 workspace store 返回 503
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, signReq(t, secret, "/api/analytics/v1/workspace/pinned?game_id=1", "0000000000000aa1"))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil workspace pinned = %d, want 503", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, signReq(t, secret, "/api/analytics/v1/workspace/sessions?game_id=1", "0000000000000aa2"))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil workspace sessions = %d, want 503", rec.Code)
	}

	h = Router(auth.NewHMAC(secret), StatusProvider{AllowSharedHMAC: true, Workspace: workspace.NewStore(nil)})
	// 无效 game_id 返回 400
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, signReq(t, secret, "/api/analytics/v1/workspace/pinned", "0000000000000aa3"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing game_id = %d, want 400", rec.Code)
	}

	// POST pinned 校验拒绝非法 SQL（即使 workspace 未初始化也先被 sqlguard 拦截）
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, signPostJSON(t, secret, "/api/analytics/v1/workspace/pinned", "0000000000000aa4",
		[]byte(`{"game_id":1,"title":"恶意","source_type":"semantic_sql","tool_name":"query_semantic_sql","payload":{"sql":"DROP TABLE v_orders"}}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unsafe pinned SQL = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}

	// raw export / ai-bundle 在无 queryService 时返回 503
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, signReq(t, secret, "/api/analytics/v1/export/raw?table=v_orders&game_id=1", "0000000000000aa5"))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("raw export nil query = %d, want 503", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, signReq(t, secret, "/api/analytics/v1/export/ai-bundle?game_id=1", "0000000000000aa6"))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("ai-bundle nil query = %d, want 503", rec.Code)
	}
}
