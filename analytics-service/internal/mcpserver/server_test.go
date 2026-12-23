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
)

type memResolver struct {
	mu     sync.Mutex
	keys   map[string]APIKey
	audits []AuditLog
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

func (m *memResolver) TouchUsage(_ context.Context, _ uint64, _ string) {}

func (m *memResolver) InsertAudit(_ context.Context, log AuditLog) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.audits = append(m.audits, log)
	return nil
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
	ts := httptest.NewServer(svc.HTTPHandler())
	defer ts.Close()

	// 1. 缺 Bearer Token -> 401
	code, _ := postRPC(t, ts.URL, "", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-11-25"}})
	if code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", code)
	}

	// 2. readonly Key -> tools/list 不含 create_monitor_rule
	code, body := postRPC(t, ts.URL, roRaw, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	if code != http.StatusOK {
		t.Fatalf("expected 200 for readonly tools/list, got %d body=%s", code, body)
	}
	if strings.Contains(body, `"create_monitor_rule"`) {
		t.Fatalf("readonly key should not see create_monitor_rule: %s", body)
	}
	if !strings.Contains(body, `"get_schema_guide"`) || !strings.Contains(body, `"get_realtime"`) {
		t.Fatalf("readonly key missing expected tools: %s", body)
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

	// 4. readonly Key 越权访问 game_id=99 -> isError=true
	code, body = postRPC(t, ts.URL, roRaw, map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params":  map[string]any{"name": "query_semantic_sql", "arguments": map[string]any{"game_id": 99, "sql": "SELECT 1"}},
	})
	if code != http.StatusOK || !strings.Contains(body, `"isError":true`) {
		t.Fatalf("expected tool-level isError for game scope denial (%d): %s", code, body)
	}

	// 5. monitor_admin Key -> tools/list 包含 create_monitor_rule 且触发限流 429
	code, body = postRPC(t, ts.URL, adRaw, map[string]any{"jsonrpc": "2.0", "id": 5, "method": "tools/list"})
	if code != http.StatusOK || !strings.Contains(body, `"create_monitor_rule"`) || !strings.Contains(body, `"preview_monitor_rule"`) {
		t.Fatalf("admin key should see monitor write tools (%d): %s", code, body)
	}
	code, _ = postRPC(t, ts.URL, adRaw, map[string]any{"jsonrpc": "2.0", "id": 6, "method": "tools/list"})
	if code != http.StatusOK {
		t.Fatalf("2nd request within limit should succeed, got %d", code)
	}
	code, _ = postRPC(t, ts.URL, adRaw, map[string]any{"jsonrpc": "2.0", "id": 7, "method": "tools/list"})
	if code != http.StatusTooManyRequests {
		t.Fatalf("3rd request exceeding rate limit=2 should return 429, got %d", code)
	}
}
