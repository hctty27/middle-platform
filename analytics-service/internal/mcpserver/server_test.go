package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/auth"
)

type memResolver struct {
	mu         sync.Mutex
	keys       map[string]APIKey
	audits     []AuditLog
	touchCount int
}

func (m *memResolver) LookupByHash(_ context.Context, hash string) (APIKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.keys[hash]
	if !ok {
		return APIKey{}, ErrNotFound
	}
	return k, nil
}

func (m *memResolver) TouchUsage(_ context.Context, _ uint64, _ string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.touchCount++
}

func (m *memResolver) InsertAudit(_ context.Context, log AuditLog) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.audits = append(m.audits, log)
	return nil
}

func (m *memResolver) waitAudits(t *testing.T, want int) []AuditLog {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		if len(m.audits) >= want {
			out := append([]AuditLog(nil), m.audits...)
			m.mu.Unlock()
			return out
		}
		m.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]AuditLog(nil), m.audits...)
}

func postRPC(t *testing.T, url, bearer string, body map[string]any) (int, string) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("http post failed: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func TestMCPServerAuthAndRoles(t *testing.T) {
	roRaw, _, roHash, _ := GenerateRawKey()
	adRaw, _, adHash, _ := GenerateRawKey()
	resolver := &memResolver{
		keys: map[string]APIKey{
			roHash: {ID: 1, Name: "ops-ro", KeyHash: roHash, Role: RoleReadonly, AllowedGameIDs: []int64{1}, AllowSemanticSQL: false, RateLimitPerMin: 30, Enabled: true},
			adHash: {ID: 2, Name: "ops-admin", KeyHash: adHash, Role: RoleMonitorAdmin, AllowedGameIDs: []int64{}, AllowSemanticSQL: true, RateLimitPerMin: 2, Enabled: true},
		},
	}

	svc := NewService(Config{Enabled: true}, resolver, nil, nil, nil, nil, nil, nil)
	svc.SetIngestStatusProvider(func() map[string]any {
		return map[string]any{"auth_mode": "hmac", "nats": map[string]any{"enabled": true}}
	})
	ts := httptest.NewServer(svc.HTTPHandler())
	defer ts.Close()

	// 1. 缺 Bearer Token -> 401
	code, _ := postRPC(t, ts.URL, "", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-11-25"}})
	if code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", code)
	}

	// 2. readonly Key -> tools/list 不含 create_monitor_rule / query_semantic_sql / get_ingest_status，但含新增标准查询工具与只读 Annotations
	code, body := postRPC(t, ts.URL, roRaw, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	if code != http.StatusOK {
		t.Fatalf("expected 200 for readonly tools/list, got %d body=%s", code, body)
	}
	for _, forbidden := range []string{`"create_monitor_rule"`, `"query_semantic_sql"`, `"get_ingest_status"`} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("readonly key should not see %s: %s", forbidden, body)
		}
	}
	for _, expected := range []string{`"get_schema_guide"`, `"get_realtime"`, `"get_ltv_pay_buckets"`, `"get_pay_tiers"`, `"get_monthly_revenue"`, `"readOnlyHint":true`} {
		if !strings.Contains(body, expected) {
			t.Fatalf("readonly key missing expected %s: %s", expected, body)
		}
	}

	// 3. readonly Key 调用 get_schema_guide -> 正常返回字段说明
	code, body = postRPC(t, ts.URL, roRaw, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params":  map[string]any{"name": "get_schema_guide", "arguments": map[string]any{}},
	})
	if code != http.StatusOK || !strings.Contains(body, "v_roles") || !strings.Contains(body, "original_server_id") {
		t.Fatalf("unexpected get_schema_guide response (%d): %s", code, body)
	}

	// 4. readonly Key 越权访问 game_id=99 -> isError=true 且记录 denied 审计
	code, body = postRPC(t, ts.URL, roRaw, map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params":  map[string]any{"name": "get_overview", "arguments": map[string]any{"game_id": 99}},
	})
	if code != http.StatusOK || !strings.Contains(body, `"isError":true`) {
		t.Fatalf("expected tool-level isError for game scope denial (%d): %s", code, body)
	}
	audits := resolver.waitAudits(t, 2)
	foundDenied := false
	for _, a := range audits {
		if a.ToolName == "get_overview" && a.Status == "denied" && a.GameID == 99 {
			foundDenied = true
		}
	}
	if !foundDenied {
		t.Fatalf("expected denied audit for get_overview game_id=99, got %+v", audits)
	}

	// 5. monitor_admin Key -> tools/list 包含监控写工具、get_ingest_status、destructiveHint，且触发限流 429
	code, body = postRPC(t, ts.URL, adRaw, map[string]any{"jsonrpc": "2.0", "id": 5, "method": "tools/list"})
	if code != http.StatusOK || !strings.Contains(body, `"create_monitor_rule"`) || !strings.Contains(body, `"preview_monitor_rule"`) || !strings.Contains(body, `"get_ingest_status"`) || !strings.Contains(body, `"destructiveHint":true`) {
		t.Fatalf("admin key missing expected tools/annotations (%d): %s", code, body)
	}
	if strings.Contains(body, `"query_semantic_sql"`) {
		t.Fatalf("query_semantic_sql should stay hidden when sqlExec is nil: %s", body)
	}
	code, body = postRPC(t, ts.URL, adRaw, map[string]any{
		"jsonrpc": "2.0",
		"id":      6,
		"method":  "tools/call",
		"params":  map[string]any{"name": "get_ingest_status", "arguments": map[string]any{}},
	})
	if code != http.StatusOK || !strings.Contains(body, "auth_mode") {
		t.Fatalf("admin get_ingest_status failed (%d): %s", code, body)
	}
	code, _ = postRPC(t, ts.URL, adRaw, map[string]any{"jsonrpc": "2.0", "id": 7, "method": "tools/list"})
	if code != http.StatusTooManyRequests {
		t.Fatalf("3rd request exceeding rate limit=2 should return 429, got %d", code)
	}
}

func TestMCPPromptsAndListGamesHints(t *testing.T) {
	const raw = "oap_prompt_test"
	lookback := 45
	key := APIKey{
		ID:               12,
		SSOUserID:        108,
		Name:             "sso:108",
		Enabled:          true,
		Role:             RoleReadonly,
		AllowSemanticSQL: true,
		AllowedGameIDs:   []int64{10},
		DataScopes:       []auth.DataScope{{GameID: 10, RegionIDs: []int64{100}, ServerGroupIDs: []int64{1001}}},
		MaxLookbackDays:  &lookback,
		RateLimitPerMin:  60,
	}
	resolver := &memResolver{keys: map[string]APIKey{HashKey(raw): key}}
	svc := NewService(Config{Enabled: true}, resolver, nil, nil, guardedSQL{}, nil, nil, nil)
	ts := httptest.NewServer(svc.HTTPHandler())
	defer ts.Close()

	// 1. prompts/list 对只读用户隐藏监控创建工作流
	code, body := postRPC(t, ts.URL, raw, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "prompts/list"})
	if code != http.StatusOK || !strings.Contains(body, `"daily_overview_diagnosis"`) || strings.Contains(body, `"create_monitor_rule_guide"`) {
		t.Fatalf("unexpected readonly prompts/list (%d): %s", code, body)
	}

	// 2. prompts/get 正确渲染参数
	code, body = postRPC(t, ts.URL, raw, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "prompts/get",
		"params":  map[string]any{"name": "daily_overview_diagnosis", "arguments": map[string]any{"game": "西游", "days": "14"}},
	})
	if code != http.StatusOK || !strings.Contains(body, "西游") || !strings.Contains(body, "14") {
		t.Fatalf("unexpected prompts/get (%d): %s", code, body)
	}

	// 3. list_games 返回 data_scopes 与 max_lookback_days 提示
	code, body = postRPC(t, ts.URL, raw, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params":  map[string]any{"name": "list_games", "arguments": map[string]any{}},
	})
	if code != http.StatusOK || !strings.Contains(body, "data_scopes") || !strings.Contains(body, "max_lookback_days") || !strings.Contains(body, "min_query_date") {
		t.Fatalf("list_games missing scope/lookback hints (%d): %s", code, body)
	}

	// 4. TouchUsage 节流：连续 3 次同 IP 请求只触发 1 次 TouchUsage
	time.Sleep(50 * time.Millisecond)
	resolver.mu.Lock()
	touches := resolver.touchCount
	resolver.mu.Unlock()
	if touches != 1 {
		t.Fatalf("expected TouchUsage to be throttled to 1 call within 60s, got %d", touches)
	}
}

func TestUsageThrottle(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	th := newUsageThrottle(time.Minute)
	th.nowFunc = func() time.Time { return now }

	if !th.ShouldTouch(1, "10.0.0.1") {
		t.Fatal("first touch should pass")
	}
	if th.ShouldTouch(1, "10.0.0.1") {
		t.Fatal("duplicate touch within window should be suppressed")
	}
	if !th.ShouldTouch(1, "10.0.0.2") {
		t.Fatal("IP change should trigger touch")
	}
	now = now.Add(61 * time.Second)
	if !th.ShouldTouch(1, "10.0.0.2") {
		t.Fatal("touch after window expiry should pass")
	}
}
