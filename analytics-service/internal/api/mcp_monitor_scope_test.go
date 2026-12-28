package api

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/monitor"
)

type monitorTestDB struct {
	query func(string, []driver.NamedValue) (driver.Rows, error)
	exec  func(string, []driver.NamedValue) (driver.Result, error)
}

func (d *monitorTestDB) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d *monitorTestDB) Driver() driver.Driver                        { return d }
func (d *monitorTestDB) Open(string) (driver.Conn, error)             { return d, nil }
func (d *monitorTestDB) Close() error                                 { return nil }
func (d *monitorTestDB) Begin() (driver.Tx, error)                    { return nil, errors.New("unexpected transaction") }
func (d *monitorTestDB) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected prepare")
}
func (d *monitorTestDB) QueryContext(_ context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	return d.query(q, args)
}
func (d *monitorTestDB) ExecContext(_ context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	return d.exec(q, args)
}

type monitorRows [][]driver.Value

func (rows *monitorRows) Columns() []string { return make([]string, len((*rows)[0])) }
func (rows *monitorRows) Close() error      { return nil }
func (rows *monitorRows) Next(dest []driver.Value) error {
	if len(*rows) == 0 {
		return io.EOF
	}
	copy(dest, (*rows)[0])
	*rows = (*rows)[1:]
	return nil
}

func monitorTestRoutes(t *testing.T, stub *monitorTestDB) (*http.ServeMux, *monitor.Store) {
	db := sql.OpenDB(stub)
	t.Cleanup(func() { db.Close() })
	store := monitor.NewStore(db)
	eval := monitor.NewEvaluator(nil, nil, nil, nil)
	mux := http.NewServeMux()
	registerMCPMonitorRoutes(mux, StatusProvider{MonitorStore: store, MonitorEval: eval,
		Monitor: monitor.NewEngine(store, eval, nil, nil, monitor.EngineConfig{})})
	return mux, store
}

func monitorPrincipal(role string, ids ...int64) auth.Principal {
	return auth.Principal{User: &auth.User{Role: role, Status: "active", SSOStatus: "normal", AllowedGameIDs: ids}, AllowedGameIDs: ids}
}

func monitorRequest(mux *http.ServeMux, p auth.Principal, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/analytics/v1/monitor/"+path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, r.WithContext(auth.WithPrincipal(r.Context(), p)))
	return rec
}

func TestMonitorResourceAccess(t *testing.T) {
	mux, _ := monitorTestRoutes(t, &monitorTestDB{query: func(q string, args []driver.NamedValue) (driver.Rows, error) {
		if !strings.HasPrefix(q, "SELECT game_id FROM analytics_monitor_rule") || len(args) != 1 || args[0].Value != int64(9) {
			t.Fatalf("unexpected access: %s %v", q, args)
		}
		return &monitorRows{{int64(2)}}, nil
	}})
	p := monitorPrincipal(auth.Operator, 1)
	both := monitorPrincipal(auth.Operator, 1, 2)
	empty := monitorPrincipal(auth.Viewer)
	for _, tc := range []struct {
		p                  auth.Principal
		method, path, body string
		want               int
	}{
		{empty, "GET", "rules", "", 403},
		{empty, "GET", "events", "", 403},
		{p, "GET", "rules?game_id=0", "", 403},
		{p, "GET", "events?game_id=abc", "", 400},
		{p, "GET", "rules?game_id=2", "", 403},
		{p, "GET", "events?game_id=2", "", 403},
		{p, "GET", "events?rule_id=9", "", 403},
		{p, "GET", "events?game_id=1&rule_id=9", "", 403},
		{p, "POST", "rules", `{"game_id":2}`, 403},
		{p, "POST", "rules/preview", `{"game_id":2,"rule_type":"semantic_sql"}`, 403},
		{p, "PUT", "rules/9", `{"game_id":1}`, 403},
		{p, "PUT", "rules/9", `{"game_id":2}`, 403},
		{both, "PUT", "rules/9", `{"game_id":1}`, 400},
		{p, "DELETE", "rules/9?game_id=1", "", 403},
		{p, "POST", "rules/9/run?notify=true&game_id=1", "", 403},
	} {
		if rec := monitorRequest(mux, tc.p, tc.method, tc.path, tc.body); rec.Code != tc.want {
			t.Errorf("%s %s: %d want %d: %s", tc.method, tc.path, rec.Code, tc.want, rec.Body)
		}
	}
}

func TestMonitorListsEnforceScope(t *testing.T) {
	p := monitorPrincipal(auth.Viewer, 1, 3)
	now := time.Now()
	rule := func(game int64, sql string) []driver.Value {
		return []driver.Value{int64(9), "rule", "", game, "", "[]", "[]", "semantic_sql", "", "{}", sql,
			"gt", 0, "info", 300, 1, 30, 0, "[]", 1, nil, "ok", 0, nil, nil, "", "", nil, nil, "", now, now}
	}
	event := func(game int64, msg string) []driver.Value {
		return []driver.Value{int64(4), int64(9), "rule", game, "test", "info", nil, nil, msg, "[]", "failed", "Post https://example.com/private-token", now}
	}
	mux, _ := monitorTestRoutes(t, &monitorTestDB{query: func(q string, args []driver.NamedValue) (driver.Rows, error) {
		if strings.HasPrefix(q, "SELECT game_id FROM") {
			return nil, sql.ErrNoRows
		}
		if !strings.Contains(q, " WHERE game_id IN (?,?)") || len(args) < 2 || args[0].Value != int64(1) || args[1].Value != int64(3) {
			t.Fatalf("unscoped list: %s %v", q, args)
		}
		// 即使返回混合结果，也必须逐项检查，不能泄露其他游戏的 SQL 和事件。
		if strings.Contains(q, "FROM analytics_monitor_rule") {
			return &monitorRows{rule(1, "allowed"), rule(2, "private-sql")}, nil
		}
		return &monitorRows{event(3, "allowed"), event(2, "private-event")}, nil
	}})
	for _, path := range []string{"rules", "events", "events?rule_id=9"} {
		rec := monitorRequest(mux, p, "GET", path, "")
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "allowed") || strings.Contains(rec.Body.String(), "private-") {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
}

func TestMonitorAllGamesAndHMAC(t *testing.T) {
	all := monitorPrincipal(auth.Operator)
	all.User.AllGames = true
	for _, p := range []auth.Principal{all, {}} {
		for _, filter := range []string{"", "?game_id=7"} {
			r := httptest.NewRequest("GET", "/"+filter, nil)
			scope, err := monitorListScope(r.WithContext(auth.WithPrincipal(r.Context(), p)))
			if err != nil || scope.All != (filter == "") || !scope.All && (len(scope.IDs) != 1 || scope.IDs[0] != 7) {
				t.Errorf("filter %q: %+v, %v", filter, scope, err)
			}
		}
	}
}

func TestMonitorOperatorChannelProjection(t *testing.T) {
	mux, _ := monitorTestRoutes(t, &monitorTestDB{query: func(string, []driver.NamedValue) (driver.Rows, error) {
		return &monitorRows{{int64(4), "alias", "channel", "feishu_webhook", "https://example.com/open-apis/bot/v2/hook/private-token", "private-key", 1, "notes", time.Now(), time.Now()}}, nil
	}})
	for _, p := range []auth.Principal{monitorPrincipal(auth.Operator), monitorPrincipal(auth.SuperAdmin), {}} {
		rec := monitorRequest(mux, p, "GET", "channels", "")
		var res struct {
			Data struct {
				Channels []map[string]any `json:"channels"`
			} `json:"data"`
		}
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &res) != nil || len(res.Data.Channels) != 1 || strings.Contains(rec.Body.String(), "private-") {
			t.Fatalf("unsafe channel response: %s", rec.Body)
		}
		c := res.Data.Channels[0]
		if p.User != nil && p.User.Role == auth.Operator {
			if len(c) != 3 || c["id"] != float64(4) || c["name"] != "channel" || c["enabled"] != true {
				t.Errorf("operator: %v", c)
			}
		} else if c["code"] != "alias" || c["has_secret"] != true {
			t.Errorf("admin: %v", c)
		}
	}
}

func TestMonitorRuleWritesStayInAuthorizedGame(t *testing.T) {
	// 模拟通过权限检查后原记录消失；写入和回读均不能回退到只匹配 ID。
	check := func(q string, args []driver.NamedValue) {
		t.Helper()
		n := len(args)
		if !strings.HasSuffix(q, "WHERE id = ? AND game_id = ?") || strings.Count(q, "game_id = ?") != 1 || n < 2 || args[n-2].Value != int64(9) || args[n-1].Value != int64(1) {
			t.Fatalf("unscoped rule access: %s %v", q, args)
		}
	}
	mux, store := monitorTestRoutes(t, &monitorTestDB{
		query: func(q string, args []driver.NamedValue) (driver.Rows, error) {
			if strings.HasPrefix(q, "SELECT game_id FROM") {
				return &monitorRows{{int64(1)}}, nil
			}
			check(q, args)
			return nil, sql.ErrNoRows
		},
		exec: func(q string, args []driver.NamedValue) (driver.Result, error) {
			check(q, args)
			return driver.RowsAffected(0), nil
		},
	})
	p := monitorPrincipal(auth.Operator, 1)
	for _, tc := range []struct{ method, path, body string }{
		{"PUT", "rules/9", `{"game_id":1,"name":"test","rule_type":"template","template_code":"big_order","comparator":"gt"}`},
		{"DELETE", "rules/9", ""},
		{"POST", "rules/9/run", ""},
	} {
		if rec := monitorRequest(mux, p, tc.method, tc.path, tc.body); rec.Code != 404 {
			t.Errorf("%s: %d %s", tc.path, rec.Code, rec.Body)
		}
	}
	// MCP 直接调用存储层，同样不能借原 ID 写入或拿到改绑后的记录。
	r := monitor.MonitorRule{ID: 9, GameID: 1}
	if _, err := store.UpdateRule(context.Background(), r); !errors.Is(err, monitor.ErrNotFound) {
		t.Fatal(err)
	}
	if err := store.UpdateRuleRuntimeState(context.Background(), r); err != nil {
		t.Fatal(err)
	}
}
