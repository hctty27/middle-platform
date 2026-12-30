package mcpserver

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/sqlguard"
)

type guardedSQL struct{}

func (guardedSQL) Execute(_ context.Context, raw string, scope sqlguard.Scope) (sqlguard.QueryResult, error) {
	_, display, err := sqlguard.ValidateAndRewrite(raw, scope, 500)
	return sqlguard.QueryResult{ExecutedSQL: display}, err
}

func TestPersonalTools(t *testing.T) {
	const raw = "oap_test"
	key := APIKey{ID: 8, SSOUserID: 91, Enabled: true, Role: RoleReadonly, AllowSemanticSQL: true, AllowedGameIDs: []int64{2, 3}, RateLimitPerMin: 60}
	resolver := &memResolver{keys: map[string]APIKey{HashKey(raw): key}}
	svc := NewService(Config{Enabled: true}, resolver, nil, nil, guardedSQL{}, nil, nil, nil)
	ts := httptest.NewServer(svc.HTTPHandler())
	defer ts.Close()
	rpc := func(method string, params any) string {
		t.Helper()
		req := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
		if params != nil {
			req["params"] = params
		}
		code, body := postRPC(t, ts.URL, raw, req)
		if code != 200 {
			t.Fatalf("RPC %s: %d", method, code)
		}
		return body
	}
	tools := rpc("tools/list", nil)
	for _, name := range []string{"query_semantic_sql", "get_schema_guide"} {
		if !strings.Contains(tools, `"name":"`+name+`"`) {
			t.Errorf("missing %s", name)
		}
	}
	for _, name := range []string{"list_monitor_rules", "get_alert_history", "list_monitor_templates", "list_monitor_recipients", "create_monitor_rule", "delete_monitor_rule"} {
		if strings.Contains(tools, `"name":"`+name+`"`) {
			t.Errorf("unexpected %s", name)
		}
	}
	key.CanReadMonitor = true
	resolver.mu.Lock()
	resolver.keys[HashKey(raw)] = key
	resolver.mu.Unlock()
	monTools := rpc("tools/list", nil)
	for _, name := range []string{"list_monitor_rules", "get_alert_history"} {
		if !strings.Contains(monTools, `"name":"`+name+`"`) {
			t.Errorf("missing monitor read tool %s", name)
		}
	}
	key.CanReadMonitor = false
	resolver.mu.Lock()
	resolver.keys[HashKey(raw)] = key
	resolver.mu.Unlock()
	sql := func(id int, query string) string {
		return rpc("tools/call", map[string]any{"name": "query_semantic_sql", "arguments": map[string]any{"game_id": id, "sql": query}})
	}
	if body := sql(2, "SELECT count() FROM v_roles"); !strings.Contains(body, "game_id = 2") || strings.Contains(body, `"isError":true`) {
		t.Fatalf("query not scoped: %s", body)
	}
	for _, body := range []string{sql(9, "SELECT count() FROM v_roles"), sql(2, "DELETE FROM v_roles")} {
		if !strings.Contains(body, `"isError":true`) {
			t.Errorf("unexpected SQL success: %s", body)
		}
	}
	set := func() { resolver.mu.Lock(); defer resolver.mu.Unlock(); resolver.keys[HashKey(raw)] = key }
	key.DataScopes = []auth.DataScope{{GameID: 2, ServerGroupIDs: []int64{27}}}
	set()
	if body := sql(2, "SELECT count() FROM v_orders"); !strings.Contains(body, "AND 0") || !strings.Contains(body, "env = 'prod'") {
		t.Fatalf("missing personal scope: %s", body)
	}
	if body := sql(3, "SELECT count() FROM v_orders"); strings.Contains(body, "AND 0") || strings.Contains(body, `"isError":true`) {
		t.Fatalf("scope leaked to whole game: %s", body)
	}
	if body := rpc("tools/call", map[string]any{"name": "query_semantic_sql", "arguments": map[string]any{"game_id": 2, "server_group_ids": []int64{28}, "sql": "SELECT * FROM v_roles"}}); !strings.Contains(body, `"isError":true`) {
		t.Fatal("unverified node accepted")
	}
	key.DataScopes = nil
	key.Role = RoleMonitorAdmin
	key.AllGames = true
	key.AllowedGameIDs = nil
	set()
	if !strings.Contains(rpc("tools/list", nil), `"name":"create_monitor_rule"`) || !strings.Contains(sql(9, "SELECT count() FROM v_roles"), "game_id = 9") {
		t.Fatal("same Key failed to pick up monitor or all games")
	}
	key.Role = RoleReadonly
	key.AllGames = false
	set()
	if !strings.Contains(sql(2, "SELECT count() FROM v_roles"), `"isError":true`) {
		t.Fatal("empty personal scope granted all games")
	}
	if body := rpc("tools/call", map[string]any{"name": "delete_monitor_rule", "arguments": map[string]any{"rule_id": 1}}); !strings.Contains(body, `"error"`) && !strings.Contains(body, `"isError":true`) {
		t.Fatal("cached monitor tool still usable after downgrade")
	}
}
