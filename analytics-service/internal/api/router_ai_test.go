package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/ai"
	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/settings"
	"hitall.com/middle-platform/shared/signature"
)

type fakeRouterLLM struct{}

func (fakeRouterLLM) ChatStream(_ context.Context, _ ai.ChatCompletionRequest, onDelta func(ai.StreamDelta) error) (ai.ChatCompletionResponse, error) {
	if onDelta != nil {
		_ = onDelta(ai.StreamDelta{Content: "测试回复"})
	}
	return ai.ChatCompletionResponse{Content: "测试回复"}, nil
}

func signPostJSON(t *testing.T, secret, path, nonce string, body []byte) *http.Request {
	t.Helper()
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	sig := signature.SignHMACRequest(secret, http.MethodPost, path, "", ts, nonce, body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Timestamp", ts)
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Signature", sig)
	return req
}

func TestAIRoutesStatusDisabledAndStream(t *testing.T) {
	secret := "0123456789abcdef0123456789abcdef"

	// 未启用 AI：status 返回 enabled=false，stream 返回 503
	hDisabled := Router(auth.NewHMAC(secret), StatusProvider{
		AuthMode: "hmac",
		AI:       ai.NewService(settings.AI{Enabled: false}, nil, nil, nil),
	})
	rec := httptest.NewRecorder()
	hDisabled.ServeHTTP(rec, signReq(t, secret, "/api/analytics/v1/ai/status", "00000000000000f1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("ai status = %d, want 200", rec.Code)
	}
	var stBody struct {
		Data ai.StatusInfo `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &stBody); err != nil {
		t.Fatal(err)
	}
	if stBody.Data.Enabled || len(stBody.Data.AllowedViews) != 4 {
		t.Fatalf("unexpected status: %+v", stBody.Data)
	}

	rec = httptest.NewRecorder()
	hDisabled.ServeHTTP(rec, signPostJSON(t, secret, "/api/analytics/v1/ai/chat/stream", "00000000000000f2", []byte(`{"context":{"game_id":1},"message":"hi"}`)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled stream = %d, want 503", rec.Code)
	}

	// 已启用 AI：bad request 返回 400，合法请求返回 SSE 流
	hEnabled := Router(auth.NewHMAC(secret), StatusProvider{
		AuthMode: "hmac",
		AI:       ai.NewServiceWithClient(settings.AI{Enabled: true, Model: "mock-m", Timeout: "10s", MaxSteps: 3, MaxTokens: 512}, fakeRouterLLM{}, nil, nil, nil),
	})
	rec = httptest.NewRecorder()
	hEnabled.ServeHTTP(rec, signPostJSON(t, secret, "/api/analytics/v1/ai/chat/stream", "00000000000000f3", []byte(`{"context":{"game_id":0},"message":""}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad stream = %d, want 400", rec.Code)
	}

	rec = httptest.NewRecorder()
	hEnabled.ServeHTTP(rec, signPostJSON(t, secret, "/api/analytics/v1/ai/chat/stream", "00000000000000f4", []byte(`{"context":{"game_id":1},"message":"分析大盘"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("stream status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected content-type: %s", rec.Header().Get("Content-Type"))
	}
	body := rec.Body.String()
	if !strings.Contains(body, "event: delta") || !strings.Contains(body, "测试回复") || !strings.Contains(body, "event: done") {
		t.Fatalf("unexpected SSE body: %s", body)
	}
}
