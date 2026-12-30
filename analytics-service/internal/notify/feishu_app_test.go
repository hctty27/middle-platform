package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNormalizeAndMaskMobile(t *testing.T) {
	got, err := NormalizeMobile(" 138-0000 1234 ")
	if err != nil || got != "13800001234" {
		t.Fatalf("NormalizeMobile cn failed: %q %v", got, err)
	}
	got, err = NormalizeMobile("+852 9123-4567")
	if err != nil || got != "+85291234567" {
		t.Fatalf("NormalizeMobile e164 failed: %q %v", got, err)
	}
	for _, bad := range []string{"", "12345", "12800001234", "abc", "+12"} {
		if _, err := NormalizeMobile(bad); err == nil {
			t.Errorf("expected error for invalid mobile %q", bad)
		}
	}
	if masked := MaskMobile("13800001234"); masked != "138****1234" {
		t.Fatalf("MaskMobile = %q, want 138****1234", masked)
	}
	if masked := MaskMobile("+85291234567"); masked != "+85****567" {
		t.Fatalf("MaskMobile e164 = %q", masked)
	}
}

func TestBuildCardObjectAndTemplate(t *testing.T) {
	if got := TemplateForSeverity("recovered", "critical"); got != "green" {
		t.Fatalf("expected green, got %s", got)
	}
	if got := TemplateForSeverity("firing", "critical"); got != "red" {
		t.Fatalf("expected red, got %s", got)
	}
	card := BuildCardObject(CardMessage{
		Title:        "测试标题",
		Template:     TemplateForSeverity("firing", "warning"),
		Fields:       []CardField{{Label: "游戏", Value: "测试游戏"}},
		SummaryMD:    "正文内容",
		DashboardURL: "https://example.invalid/analytics/",
		FooterNote:   "页脚",
	})
	raw, _ := json.Marshal(card)
	s := string(raw)
	if !strings.Contains(s, "打开运营分析台") || strings.Contains(s, "at id=all") {
		t.Fatalf("unexpected card json: %s", s)
	}
}

func TestFeishuAppTokenCacheAndRetry(t *testing.T) {
	var tokenCalls int32
	var msgCalls int32
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			n := atomic.AddInt32(&tokenCalls, 1)
			_, _ = fmt.Fprintf(w, `{"code":0,"msg":"ok","tenant_access_token":"tok-%d","expire":7200}`, n)
		case "/open-apis/im/v1/messages":
			n := atomic.AddInt32(&msgCalls, 1)
			authHeader := r.Header.Get("Authorization")
			if n == 1 && authHeader == "Bearer tok-1" {
				_, _ = w.Write([]byte(`{"code":99991663,"msg":"tenant access token invalid"}`))
				return
			}
			if r.URL.Query().Get("receive_id_type") != "open_id" {
				t.Errorf("expected receive_id_type=open_id, got %q", r.URL.Query().Get("receive_id_type"))
			}
			var req map[string]any
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode message req: %v", err)
			}
			if req["msg_type"] != "interactive" {
				t.Errorf("expected interactive, got %v", req["msg_type"])
			}
			contentStr, ok := req["content"].(string)
			if !ok {
				t.Fatalf("expected content to be JSON string, got %T", req["content"])
			}
			if strings.Contains(contentStr, "<at id=all>") || strings.Contains(contentStr, `\u003cat id=all\u003e`) {
				t.Fatalf("1:1 DM card must not contain <at id=all>: %s", contentStr)
			}
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"message_id":"om_1"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewFeishuAppClient(FeishuAppConfig{
		AppID:     "cli_dummy",
		AppSecret: "sec_dummy",
		BaseURL:   srv.URL,
	})
	client.HTTPClient = srv.Client()
	client.NowFunc = func() time.Time { return now }

	card := CardMessage{
		Title:     "测试私聊卡片",
		Template:  TemplateForSeverity("firing", "critical"),
		SummaryMD: "线上告警测试",
	}
	if err := client.SendCardToOpenID(context.Background(), "ou_test_1", card, "dedup-1"); err != nil {
		t.Fatalf("first send failed: %v", err)
	}
	if got := atomic.LoadInt32(&tokenCalls); got != 2 {
		t.Fatalf("expected 2 token calls after retry, got %d", got)
	}
	if err := client.SendCardToOpenID(context.Background(), "ou_test_1", card, "dedup-2"); err != nil {
		t.Fatalf("second send failed: %v", err)
	}
	if got := atomic.LoadInt32(&tokenCalls); got != 2 {
		t.Fatalf("expected cached token reuse (2 calls), got %d", got)
	}
	now = now.Add(7000 * time.Second)
	if err := client.SendCardToOpenID(context.Background(), "ou_test_1", card, "dedup-3"); err != nil {
		t.Fatalf("third send after expiry failed: %v", err)
	}
	if got := atomic.LoadInt32(&tokenCalls); got != 3 {
		t.Fatalf("expected token refresh after expiry (3 calls), got %d", got)
	}
}

func TestFeishuAppOutOfScopeErrorTranslation(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   int
	}{
		{http.StatusBadRequest, 230013},
		{http.StatusOK, 232024},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
				_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"tok","expire":7200}`))
				return
			}
			w.WriteHeader(tc.status)
			_, _ = fmt.Fprintf(w, `{"code":%d,"msg":"user out of availability"}`, tc.code)
		}))
		client := NewFeishuAppClient(FeishuAppConfig{AppID: "cli_dummy", AppSecret: "sec_dummy", BaseURL: srv.URL})
		client.HTTPClient = srv.Client()
		err := client.SendCardToOpenID(context.Background(), "ou_1", CardMessage{Title: "t"}, "d1")
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), "BI 数据后台") || !strings.Contains(err.Error(), "可用范围") {
			t.Fatalf("status=%d code=%d: expected friendly out-of-scope error, got %v", tc.status, tc.code, err)
		}
	}
}

func TestFeishuAppResolveOpenIDsChunkAndCache(t *testing.T) {
	var batchCalls int32
	var batchSizes []int
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"tok","expire":7200}`))
		case "/open-apis/contact/v3/users/batch_get_id":
			atomic.AddInt32(&batchCalls, 1)
			if r.URL.Query().Get("user_id_type") != "open_id" {
				t.Errorf("expected user_id_type=open_id, got %q", r.URL.Query().Get("user_id_type"))
			}
			var req struct {
				Mobiles         []string `json:"mobiles"`
				IncludeResigned bool     `json:"include_resigned"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode batch_get_id: %v", err)
			}
			if req.IncludeResigned {
				t.Error("expected include_resigned=false")
			}
			batchSizes = append(batchSizes, len(req.Mobiles))
			list := make([]map[string]any, 0, len(req.Mobiles))
			for _, m := range req.Mobiles {
				switch m {
				case "13800000099":
					list = append(list, map[string]any{"mobile": m, "user_id": "ou_resigned", "status": map[string]bool{"is_resigned": true}})
				case "13800000098":
					list = append(list, map[string]any{"mobile": m})
				default:
					list = append(list, map[string]any{"mobile": m, "user_id": "ou_" + m})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"user_list": list},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewFeishuAppClient(FeishuAppConfig{
		AppID:     "cli_dummy",
		AppSecret: "sec_dummy",
		BaseURL:   srv.URL,
	})
	client.HTTPClient = srv.Client()
	client.NowFunc = func() time.Time { return now }

	mobiles := make([]string, 0, 55)
	for i := 0; i < 53; i++ {
		mobiles = append(mobiles, fmt.Sprintf("1380000%04d", i))
	}
	mobiles = append(mobiles, "13800000099", "13800000098", "13800000000")

	got, err := client.ResolveOpenIDsByMobile(context.Background(), mobiles)
	if err != nil {
		t.Fatalf("ResolveOpenIDsByMobile failed: %v", err)
	}
	if len(batchSizes) != 2 || batchSizes[0] != 50 || batchSizes[1] != 5 {
		t.Fatalf("unexpected chunk sizes: %v", batchSizes)
	}
	if len(got) != 53 {
		t.Fatalf("expected 53 resolved open_ids, got %d", len(got))
	}
	if _, exists := got["13800000099"]; exists {
		t.Fatal("resigned user should not be returned")
	}
	if _, exists := got["13800000098"]; exists {
		t.Fatal("unmatched user should not be returned")
	}

	before := atomic.LoadInt32(&batchCalls)
	got2, err := client.ResolveOpenIDsByMobile(context.Background(), []string{"13800000001"})
	if err != nil || got2["13800000001"] != "ou_13800000001" {
		t.Fatalf("cached lookup failed: %v %v", got2, err)
	}
	if atomic.LoadInt32(&batchCalls) != before {
		t.Fatal("expected cache hit with no extra API call")
	}

	// InvalidateOpenIDCache must force fresh lookup.
	client.InvalidateOpenIDCache()
	_, err = client.ResolveOpenIDsByMobile(context.Background(), []string{"13800000001"})
	if err != nil {
		t.Fatalf("lookup after invalidate failed: %v", err)
	}
	if atomic.LoadInt32(&batchCalls) != before+1 {
		t.Fatal("expected API call after InvalidateOpenIDCache")
	}

	// Unmatched user must not be cached.
	_, err = client.ResolveOpenIDsByMobile(context.Background(), []string{"13800000098"})
	if err != nil {
		t.Fatalf("retry unmatched failed: %v", err)
	}
	if atomic.LoadInt32(&batchCalls) != before+2 {
		t.Fatal("expected unmatched mobile to NOT be cached")
	}
}