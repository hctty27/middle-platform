package api

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/meta"
	"hitall.com/middle-platform/analytics-service/internal/monitor"
	"hitall.com/middle-platform/analytics-service/internal/sqlguard"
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
		Monitor: monitor.NewEngine(store, eval, nil, monitor.EngineConfig{})})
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
		if !strings.HasPrefix(q, "SELECT game_id, region_id, server_group_id FROM analytics_monitor_rule") || len(args) != 1 || args[0].Value != int64(9) {
			t.Fatalf("unexpected access: %s %v", q, args)
		}
		return &monitorRows{{int64(2), 0, 0}}, nil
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

func monitorRuleRow(game, region, group int64, customSQL string) []driver.Value {
	now := time.Now()
	return []driver.Value{int64(9), "rule", "", game, region, group, "all", "[]", "[]", "semantic_sql", "", "{}", customSQL, nil,
		"gt", 0, "info", 300, 1, 30, 0, "[]", "[]", 1, nil, "ok", 0, nil, nil, "", "", nil, nil, "", now, now}
}

func monitorEventRow(game, region, group int64, msg string) []driver.Value {
	return []driver.Value{int64(4), int64(9), "rule", game, region, group, "prod", "test", "info", nil, nil, msg, "[]", "failed", "Post https://example.com/private-token", time.Now()}
}

func TestMonitorListsEnforceScope(t *testing.T) {
	p := monitorPrincipal(auth.Viewer, 1, 3)
	mux, _ := monitorTestRoutes(t, &monitorTestDB{query: func(q string, args []driver.NamedValue) (driver.Rows, error) {
		if strings.HasPrefix(q, "SELECT game_id, region_id, server_group_id FROM") {
			return nil, sql.ErrNoRows
		}
		if !strings.Contains(q, " WHERE game_id IN (?,?)") || len(args) < 2 || args[0].Value != int64(1) || args[1].Value != int64(3) {
			t.Fatalf("unscoped list: %s %v", q, args)
		}
		// 即使返回混合结果，也必须逐项检查，不能泄露其他游戏的 SQL 和事件。
		if strings.Contains(q, "FROM analytics_monitor_rule") {
			return &monitorRows{monitorRuleRow(1, 0, 0, "allowed"), monitorRuleRow(2, 0, 0, "private-sql")}, nil
		}
		return &monitorRows{monitorEventRow(3, 0, 0, "allowed"), monitorEventRow(2, 0, 0, "private-event")}, nil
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

func TestMonitorRuleWritesStayInAuthorizedGame(t *testing.T) {
	// 模拟通过权限检查后原记录消失；写入和回读均不能回退到只匹配 ID。
	check := func(q string, args []driver.NamedValue) {
		t.Helper()
		n := len(args)
		if !strings.HasSuffix(q, "WHERE id = ? AND game_id = ? AND region_id = ? AND server_group_id = ?") || strings.Count(q, "game_id = ?") != 1 ||
			n < 4 || args[n-4].Value != int64(9) || args[n-3].Value != int64(1) || args[n-2].Value != int64(0) || args[n-1].Value != int64(0) {
			t.Fatalf("unscoped rule access: %s %v", q, args)
		}
	}
	mux, store := monitorTestRoutes(t, &monitorTestDB{
		query: func(q string, args []driver.NamedValue) (driver.Rows, error) {
			if strings.HasPrefix(q, "SELECT game_id, region_id, server_group_id FROM") {
				return &monitorRows{{int64(1), 0, 0}}, nil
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

func TestMonitorRejectsUnauthorizedNodesAndRebinding(t *testing.T) {
	mux, _ := monitorTestRoutes(t, &monitorTestDB{query: func(q string, args []driver.NamedValue) (driver.Rows, error) {
		if !strings.HasPrefix(q, "SELECT game_id, region_id, server_group_id FROM") {
			t.Fatalf("read unauthorized data: %s", q)
		}
		return &monitorRows{{1, 10, 101}}, nil
	}})
	group := monitorPrincipal(auth.Operator, 1)
	group.User.DataScopes = []auth.DataScope{{GameID: 1, ServerGroupIDs: []int64{102}}}
	region := monitorPrincipal(auth.Operator, 1)
	region.User.DataScopes = []auth.DataScope{{GameID: 1, RegionIDs: []int64{10}}}
	for _, tc := range []struct {
		p                  auth.Principal
		method, path, body string
		want               int
	}{
		{group, "GET", "rules?region_ids=-1", "", 400},
		{group, "GET", "events?server_group_ids=101,x", "", 400},
		{group, "GET", "events?rule_id=9", "", 403},
		{group, "POST", "rules", `{"game_id":1}`, 403},
		{group, "POST", "rules/preview", `{"game_id":1,"region_id":10}`, 403},
		{group, "POST", "rules/preview", `{"game_id":1,"region_id":10,"server_group_id":101,"rule_type":"semantic_sql"}`, 403},
		{group, "PUT", "rules/9", `{"game_id":1,"region_id":10,"server_group_id":102}`, 403},
		{group, "DELETE", "rules/9?server_group_id=102", "", 403},
		{group, "POST", "rules/9/run?notify=true", "", 403},
		{region, "PUT", "rules/9", `{"game_id":1,"region_id":10}`, 400},
		{region, "PUT", "rules/9", `{"game_id":1,"region_id":10,"server_group_id":102}`, 400},
		{region, "POST", "rules", `{"game_id":1,"region_id":11}`, 403},
		{monitorPrincipal(auth.Operator, 1), "PUT", "rules/9", `{"game_id":1,"region_id":11,"server_group_id":101}`, 400},
	} {
		if rec := monitorRequest(mux, tc.p, tc.method, tc.path, tc.body); rec.Code != tc.want {
			t.Errorf("%s %s: %d want %d: %s", tc.method, tc.path, rec.Code, tc.want, rec.Body)
		}
	}
}

func TestMonitorNodesBeforeLimitAndDeletedRuleHistory(t *testing.T) {
	p := monitorPrincipal(auth.Viewer, 1, 3)
	p.User.DataScopes = []auth.DataScope{{GameID: 1, RegionIDs: []int64{10}, ServerGroupIDs: []int64{201}}}
	mux, _ := monitorTestRoutes(t, &monitorTestDB{query: func(q string, args []driver.NamedValue) (driver.Rows, error) {
		if strings.HasPrefix(q, "SELECT game_id, region_id, server_group_id FROM") {
			return nil, sql.ErrNoRows // 删除规则后，不能从现存规则推断事件权限
		}
		want := " WHERE game_id IN (?,?) AND (game_id <> ? OR region_id = ? OR (region_id > 0 AND server_group_id = ?)) AND region_id IN (?,?) AND server_group_id IN (?,?)"
		if !strings.Contains(q, want) || strings.Index(q, want) > strings.Index(q, " LIMIT ") || len(args) < 9 {
			t.Fatalf("missing scope before limit: %s %v", q, args)
		}
		for i, id := range []int64{1, 3, 1, 10, 201, 10, 20, 101, 201} {
			if args[i].Value != id {
				t.Fatalf("arg %d: %v", i, args)
			}
		}
		row := monitorRuleRow
		if strings.Contains(q, "FROM analytics_monitor_event") {
			row = monitorEventRow
		}
		return &monitorRows{row(1, 10, 101, "allowed-region"), row(1, 20, 201, "allowed-group"), row(1, 0, 0, "private-game"), row(1, 20, 0, "private-region"), row(1, 20, 202, "private-group"), row(1, 10, 102, "private-filtered")}, nil
	}})
	for _, path := range []string{"rules?", "events?limit=2&rule_id=9&"} {
		rec := monitorRequest(mux, p, "GET", path+"region_ids=10,20&server_group_ids=101,201", "")
		body := rec.Body.String()
		if rec.Code != 200 || !strings.Contains(body, "allowed-region") || !strings.Contains(body, "allowed-group") || strings.Contains(body, "private-") {
			t.Errorf("%s: %d %s", path, rec.Code, body)
		}
	}
}

type monitorSQLProbe struct {
	scopes []sqlguard.Scope
}

func (probe *monitorSQLProbe) Execute(_ context.Context, _ string, scope sqlguard.Scope) (sqlguard.QueryResult, error) {
	probe.scopes = append(probe.scopes, scope)
	return sqlguard.QueryResult{Rows: []map[string]any{{"metric_value": 5}}}, nil
}

type monitorInsert struct{}

func (monitorInsert) LastInsertId() (int64, error) { return 9, nil }
func (monitorInsert) RowsAffected() (int64, error) { return 1, nil }

func TestMonitorScopeFromCreationThroughExecution(t *testing.T) {
	const customSQL = "SELECT count() AS metric_value FROM v_roles"
	var created, recorded bool
	db := sql.OpenDB(&monitorTestDB{
		query: func(q string, args []driver.NamedValue) (driver.Rows, error) {
			switch {
			case strings.Contains(q, "node_type = 'game'"):
				return &monitorRows{{1, "g", "game", "", 1}}, nil
			case strings.Contains(q, "FROM config_node"):
				return &monitorRows{{10, 1, 0, "region", "r", "region", "prod"}, {101, 1, 10, "server_group", "sg", "group", ""}}, nil
			case strings.Contains(q, "FROM sdk_channel_app"):
				return &monitorRows{{5, 1, "a", "app", 1, 101, 0}}, nil
			case strings.HasPrefix(q, "SELECT game_id, region_id, server_group_id FROM"):
				return &monitorRows{{1, 10, 101}}, nil
			}
			if !strings.HasSuffix(q, "WHERE id = ? AND game_id = ? AND region_id = ? AND server_group_id = ?") || len(args) != 4 || args[2].Value != int64(10) || args[3].Value != int64(101) {
				t.Fatalf("unbound read: %s %v", q, args)
			}
			return &monitorRows{monitorRuleRow(1, 10, 101, customSQL)}, nil
		},
		exec: func(q string, args []driver.NamedValue) (driver.Result, error) {
			if strings.Count(q, "?") != len(args) {
				t.Fatalf("placeholder mismatch: %s %v", q, args)
			}
			if strings.Contains(q, "UPDATE analytics_monitor_rule") {
				if !strings.HasSuffix(q, "AND region_id = ? AND server_group_id = ?") || args[len(args)-2].Value != int64(10) || args[len(args)-1].Value != int64(101) {
					t.Fatalf("unbound state update: %s %v", q, args)
				}
				return driver.RowsAffected(1), nil
			}
			if !strings.Contains(q, "game_id, region_id, server_group_id") || args[2].Value != int64(1) || args[3].Value != int64(10) || args[4].Value != int64(101) {
				t.Fatalf("unbound insert: %s %v", q, args)
			}
			if strings.Contains(q, "INSERT INTO analytics_monitor_rule") {
				created = true
				return monitorInsert{}, nil
			}
			if strings.Contains(q, "INSERT INTO analytics_monitor_event") {
				recorded = true
				return driver.RowsAffected(1), nil
			}
			t.Fatalf("unexpected write: %s", q)
			return nil, nil
		},
	})
	defer db.Close()
	cache := meta.NewCache(db)
	if err := cache.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	store := monitor.NewStore(db)
	probe := &monitorSQLProbe{}
	eval := monitor.NewEvaluator(nil, nil, cache, probe)
	mux := http.NewServeMux()
	registerMCPMonitorRoutes(mux, StatusProvider{MetaCache: cache, MonitorStore: store, MonitorEval: eval, Monitor: monitor.NewEngine(store, eval, cache, monitor.EngineConfig{})})
	p := monitorPrincipal(auth.Operator, 1)
	p.User.DataScopes = []auth.DataScope{{GameID: 1, ServerGroupIDs: []int64{101}}}
	body := `{"name":"rule","game_id":1,"region_id":10,"server_group_id":101,"env":"all","rule_type":"semantic_sql","custom_sql":"` + customSQL + `","comparator":"gt"}`
	if rec := monitorRequest(mux, p, "POST", "rules", strings.Replace(body, `"region_id":10`, `"region_id":11`, 1)); rec.Code != 400 || created {
		t.Fatalf("accepted wrong parent: %d %s", rec.Code, rec.Body)
	}
	for _, path := range []string{"rules/preview", "rules", "rules/9/run"} {
		if rec := monitorRequest(mux, p, "POST", path, body); rec.Code != 200 {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	if !created || !recorded || len(probe.scopes) != 2 {
		t.Fatalf("created=%t recorded=%t scopes=%+v", created, recorded, probe.scopes)
	}
	for _, s := range probe.scopes {
		sql, _, err := sqlguard.ValidateAndRewrite(customSQL, s, 100)
		if err != nil || !strings.Contains(sql, "env = 'prod' AND channel_app_id IN (5)") || strings.Contains(sql, "env = 'test' AND channel_app_id") {
			t.Fatalf("wrong channel scope: %s %v", sql, err)
		}
		if s.GameID != 1 || s.Env != "all" || s.DataScope.GameID != 1 || !s.DataScope.Allows(10, 101) || s.DataScope.Allows(10, 102) {
			t.Errorf("wrong execution scope: %+v", s)
		}
	}
}

func TestMonitorLookbackEnforcement(t *testing.T) {
	probe := &monitorSQLProbe{}
	var savedMaxLookback any
	var eventQueryHasMinCreated bool
	db := sql.OpenDB(&monitorTestDB{
		query: func(q string, args []driver.NamedValue) (driver.Rows, error) {
			switch {
			case strings.Contains(q, "node_type = 'game'"):
				return &monitorRows{{1, "g", "game", "", 1}}, nil
			case strings.Contains(q, "FROM config_node"):
				return &monitorRows{{10, 1, 0, "region", "r", "region", "prod"}, {101, 1, 10, "server_group", "sg", "group", ""}}, nil
			case strings.Contains(q, "FROM sdk_channel_app"):
				return &monitorRows{{5, 1, "a", "app", 1, 101, 0}}, nil
			case strings.HasPrefix(q, "SELECT game_id, region_id, server_group_id FROM"):
				return &monitorRows{{1, 0, 0}}, nil
			case strings.Contains(q, "FROM analytics_monitor_event"):
				eventQueryHasMinCreated = strings.Contains(q, "created_at >= ?")
				oldEv := monitorEventRow(1, 0, 0, "too-old")
				oldEv[len(oldEv)-1] = time.Now().AddDate(0, 0, -60)
				freshEv := monitorEventRow(1, 0, 0, "fresh")
				return &monitorRows{oldEv, freshEv}, nil
			}
			return &monitorRows{monitorRuleRow(1, 0, 0, "SELECT count() AS metric_value FROM v_orders")}, nil
		},
		exec: func(q string, args []driver.NamedValue) (driver.Result, error) {
			if strings.Contains(q, "INSERT INTO analytics_monitor_rule") {
				savedMaxLookback = args[12].Value
				return monitorInsert{}, nil
			}
			return driver.RowsAffected(1), nil
		},
	})
	defer db.Close()
	cache := meta.NewCache(db)
	if err := cache.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	store := monitor.NewStore(db)
	eval := monitor.NewEvaluator(nil, nil, cache, probe)
	mux := http.NewServeMux()
	registerMCPMonitorRoutes(mux, StatusProvider{MetaCache: cache, MonitorStore: store, MonitorEval: eval, Monitor: monitor.NewEngine(store, eval, cache, monitor.EngineConfig{})})

	p := monitorPrincipal(auth.Operator, 1)
	p.User.MaxLookbackDays = auth.IntPtr(45)
	body := `{"name":"sql-rule","game_id":1,"env":"prod","rule_type":"semantic_sql","custom_sql":"SELECT count() AS metric_value FROM v_orders","comparator":"gt","threshold":0}`

	if rec := monitorRequest(mux, p, "POST", "rules/preview", body); rec.Code != 200 {
		t.Fatalf("preview failed: %d %s", rec.Code, rec.Body)
	}
	if len(probe.scopes) != 1 || probe.scopes[0].MinDate == "" {
		t.Fatalf("preview did not inject MinDate: %+v", probe.scopes)
	}
	if rec := monitorRequest(mux, p, "POST", "rules", body); rec.Code != 200 {
		t.Fatalf("create failed: %d %s", rec.Code, rec.Body)
	}
	if savedMaxLookback != int64(45) {
		t.Fatalf("saved max_lookback_days = %#v, want 45", savedMaxLookback)
	}
	if rec := monitorRequest(mux, p, "POST", "rules/9/run", ""); rec.Code != 200 {
		t.Fatalf("run failed: %d %s", rec.Code, rec.Body)
	}
	if len(probe.scopes) != 2 || probe.scopes[1].MinDate == "" {
		t.Fatalf("manual run of unlimited rule did not enforce caller MinDate: %+v", probe.scopes)
	}
	rec := monitorRequest(mux, p, "GET", "events?game_id=1", "")
	if rec.Code != 200 || !eventQueryHasMinCreated || strings.Contains(rec.Body.String(), "too-old") || !strings.Contains(rec.Body.String(), "fresh") {
		t.Fatalf("events lookback filter failed: code=%d hasMin=%v body=%s", rec.Code, eventQueryHasMinCreated, rec.Body)
	}
}

func TestMonitorDirectRecipientsAuthorization(t *testing.T) {
	mux, _ := monitorTestRoutes(t, &monitorTestDB{
		query: func(q string, args []driver.NamedValue) (driver.Rows, error) {
			if strings.HasPrefix(q, "SELECT game_id, region_id, server_group_id FROM analytics_monitor_rule") {
				return &monitorRows{{int64(1), 0, 0}}, nil
			}
			row := monitorRuleRow(1, 0, 0, "SELECT 1 AS metric_value")
			row[22] = `["13900000088"]` // notify_extra_mobiles_json
			return &monitorRows{row}, nil
		},
		exec: func(q string, args []driver.NamedValue) (driver.Result, error) {
			return monitorInsert{}, nil
		},
	})
	op := monitorPrincipal(auth.Operator, 1)
	op.User.SSOUserID = 42
	admin := monitorPrincipal(auth.SuperAdmin, 1)
	admin.User.AllGames = true
	admin.User.SSOUserID = 1

	// Operator cannot see raw extra mobiles on GET rules, only count.
	rec := monitorRequest(mux, op, "GET", "rules?game_id=1", "")
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "13900000088") || !strings.Contains(rec.Body.String(), `"notify_extra_mobile_count":1`) {
		t.Fatalf("operator rule projection leaked or dropped count: code=%d body=%s", rec.Code, rec.Body)
	}
	// Super admin sees raw extra mobiles.
	rec = monitorRequest(mux, admin, "GET", "rules?game_id=1", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "13900000088") {
		t.Fatalf("super admin should see extra mobiles: code=%d body=%s", rec.Code, rec.Body)
	}
	// Operator cannot set extra mobiles on create or call check-mobiles.
	rec = monitorRequest(mux, op, "POST", "rules", `{"name":"r","game_id":1,"env":"prod","rule_type":"template","template_code":"big_order","comparator":"gt","threshold":100,"notify_extra_mobiles":["13900000099"]}`)
	if rec.Code != 403 {
		t.Fatalf("expected 403 when operator sets extra mobiles, got %d: %s", rec.Code, rec.Body)
	}
	rec = monitorRequest(mux, op, "POST", "recipients/check-mobiles", `{"mobiles":["13900000099"]}`)
	if rec.Code != 403 {
		t.Fatalf("expected 403 when operator calls check-mobiles, got %d: %s", rec.Code, rec.Body)
	}
	// Super admin can call check-mobiles and save valid extra mobiles.
	rec = monitorRequest(mux, admin, "POST", "recipients/check-mobiles", `{"mobiles":["13900000099","invalid"]}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"invalid"`) {
		t.Fatalf("expected 200 check-mobiles for super admin, got %d: %s", rec.Code, rec.Body)
	}
	// HMAC mode cannot set notify_sso_user_ids, and cannot call test-self.
	rec = monitorRequest(mux, auth.Principal{}, "POST", "rules", `{"name":"r","game_id":1,"env":"prod","rule_type":"template","template_code":"big_order","comparator":"gt","threshold":100,"notify_sso_user_ids":[42]}`)
	if rec.Code != 400 {
		t.Fatalf("expected 400 in HMAC mode for notify_sso_user_ids, got %d: %s", rec.Code, rec.Body)
	}
	rec = monitorRequest(mux, auth.Principal{}, "POST", "test-self", "")
	if rec.Code != 400 {
		t.Fatalf("expected 400 in HMAC mode for test-self, got %d: %s", rec.Code, rec.Body)
	}
	// GET recipients works without leaking phones.
	rec = monitorRequest(mux, op, "GET", "recipients?game_id=1", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"recipients":[]`) {
		t.Fatalf("expected 200 empty recipients without user store, got %d: %s", rec.Code, rec.Body)
	}
}