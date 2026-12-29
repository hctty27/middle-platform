package monitor

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/shared/bootstrap"
)

func TestCompare(t *testing.T) {
	cases := []struct {
		v    float64
		comp string
		th   float64
		want bool
	}{
		{10, "gt", 10, false},
		{10.1, "gt", 10, true},
		{10, "gte", 10, true},
		{0, "lte", 0, true},
		{1, "lte", 0, false},
		{5, "eq", 5, true},
		{5, "neq", 5, false},
		{0, "always", 999, true},
	}
	for _, tc := range cases {
		if got := Compare(tc.v, tc.comp, tc.th); got != tc.want {
			t.Fatalf("Compare(%v, %q, %v) = %v, want %v", tc.v, tc.comp, tc.th, got, tc.want)
		}
	}
}

func TestDecideTransitionStateMachine(t *testing.T) {
	now := time.Date(2026, 12, 23, 11, 0, 0, 0, time.UTC)

	// 连续命中 2 次才报警
	r := MonitorRule{State: StateOK, ConsecutiveHits: 2, CooldownMinutes: 30, NotifyOnRecover: true}
	tr1 := DecideTransition(r, true, now, false)
	if tr1.NewState != StateOK || tr1.NewConsecutive != 1 || tr1.ShouldNotify {
		t.Fatalf("hit 1 should stay ok without notify: %+v", tr1)
	}
	r.State, r.ConsecutiveCount = tr1.NewState, tr1.NewConsecutive
	tr2 := DecideTransition(r, true, now.Add(time.Minute), false)
	if tr2.NewState != StateFiring || tr2.EventType != EventFiring || !tr2.ShouldNotify {
		t.Fatalf("hit 2 should fire and notify: %+v", tr2)
	}

	// 冷却期内持续命中跳过推送
	notifiedAt := now.Add(time.Minute)
	r.State, r.ConsecutiveCount, r.LastNotifiedAt = StateFiring, 2, &notifiedAt
	tr3 := DecideTransition(r, true, now.Add(5*time.Minute), false)
	if tr3.ShouldNotify || tr3.SkippedReason != NotifySkippedCooldown {
		t.Fatalf("cooldown hit should skip notify: %+v", tr3)
	}

	// 静默期间跳过推送
	mutedUntil := now.Add(time.Hour)
	r.MutedUntil = &mutedUntil
	r.LastNotifiedAt = nil
	trMuted := DecideTransition(r, true, now.Add(2*time.Minute), false)
	if trMuted.ShouldNotify || trMuted.SkippedReason != NotifySkippedMuted {
		t.Fatalf("muted rule should skip notify: %+v", trMuted)
	}

	// 恢复自动通知
	r.MutedUntil = nil
	trRec := DecideTransition(r, false, now.Add(10*time.Minute), false)
	if trRec.NewState != StateOK || trRec.EventType != EventRecovered || !trRec.ShouldNotify {
		t.Fatalf("recover should transition ok and notify: %+v", trRec)
	}
}

func TestIsDigestDue(t *testing.T) {
	sh := time.FixedZone("CST", 8*3600)
	r := MonitorRule{TemplateCode: TplDailyDigest, Config: map[string]any{"schedule_time": "09:30"}}

	before := time.Date(2026, 12, 23, 9, 29, 0, 0, sh)
	if isDigestDue(r, before) {
		t.Fatal("should not be due before schedule_time")
	}
	atTime := time.Date(2026, 12, 23, 9, 30, 0, 0, sh)
	if !isDigestDue(r, atTime) {
		t.Fatal("should be due at schedule_time")
	}
	firedToday := time.Date(2026, 12, 23, 9, 31, 0, 0, sh)
	r.LastFiredAt = &firedToday
	if isDigestDue(r, atTime.Add(time.Hour)) {
		t.Fatal("should not fire twice on the same day")
	}
	nextDay := time.Date(2026, 12, 24, 9, 35, 0, 0, sh)
	if !isDigestDue(r, nextDay) {
		t.Fatal("should be due next day")
	}
}

func TestValidateRuleSemanticSQL(t *testing.T) {
	bad := MonitorRule{
		Name:            "坏 SQL",
		GameID:          1,
		RuleType:        RuleTypeSemanticSQL,
		CustomSQL:       "DROP TABLE v_roles",
		Comparator:      "gt",
		IntervalSeconds: 300,
	}
	if err := ValidateRule(&bad, 60, nil); err == nil {
		t.Fatal("expected DROP SQL to be rejected")
	}

	good := MonitorRule{
		Name:            "在线降 0",
		GameID:          1,
		RuleType:        RuleTypeSemanticSQL,
		CustomSQL:       "SELECT sum(online_count) AS metric_value FROM v_server_online",
		Comparator:      "lte",
		Threshold:       0,
		IntervalSeconds: 300,
	}
	if err := ValidateRule(&good, 60, nil); err != nil {
		t.Fatalf("expected valid v_server_online SQL, got: %v", err)
	}
}

func TestMonitorRuleBinding(t *testing.T) {
	r := MonitorRule{Name: "scope", GameID: 7, RuleType: RuleTypeTemplate, TemplateCode: TplBigOrder, Comparator: "gt"}
	if r.DataScope().Restricted() {
		t.Fatal("legacy game rule must remain game-wide")
	}
	for _, pair := range [][2]int64{{0, 101}, {-1, 0}, {10, -1}} {
		r.RegionID, r.ServerGroupID = pair[0], pair[1]
		if !errors.Is(ValidateRule(&r, 60, nil), ErrBadRequest) {
			t.Errorf("accepted invalid rule binding %v", pair)
		}
	}
	r.RegionID, r.ServerGroupID = 10, 0
	if scope := r.DataScope(); !scope.Allows(10, 101) || scope.Allows(20, 201) || scope.Allows(0, 0) {
		t.Fatalf("wrong region scope: %+v", scope)
	}
	r.ServerGroupID = 101
	if scope := r.DataScope(); !scope.Allows(10, 101) || scope.Allows(10, 102) || scope.Allows(10, 0) {
		t.Fatalf("group must not include its parent region: %+v", scope)
	}
	if _, err := NewEvaluator(nil, nil, nil, nil).Evaluate(context.Background(), r, time.Now()); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("should reject unverified node before evaluation: %v", err)
	}
}

func TestMonitorTemplateAndSQLFilters(t *testing.T) {
	r := MonitorRule{Name: "scope", GameID: 7, RegionID: 10, ServerGroupID: 101, ServerIDs: []string{"s1"}, ChannelAppIDs: []int64{3}, RuleType: RuleTypeTemplate, TemplateCode: TplBigOrder, Comparator: "gt"}
	for _, env := range []string{"", "prod", "test", "all"} {
		r.Env = env
		if err := ValidateRule(&r, 60, nil); err != nil {
			t.Fatal(err)
		}
		s := r.sqlScope(time.Now())
		if s.Env != env || len(s.ServerIDs) != 1 || s.ServerIDs[0] != "s1" || len(s.ChannelAppIDs) != 1 || s.ChannelAppIDs[0] != 3 {
			t.Fatalf("missing SQL filters: %+v", s)
		}
		for _, col := range []string{"", "original_server_id"} {
			clauses, _ := baseRuleClauses(r, nil, col)
			where := strings.Join(clauses, " AND ")
			wantScope := r.DataScope().ServerPredicate()
			if col != "" {
				wantScope = " AND 0 AND "
			}
			if !strings.Contains(where, wantScope) || !strings.Contains(where, "server_id = unhex('7331')") || strings.Contains(where, "channel_app_id IN @ch_ids") != (col != "") {
				t.Errorf("wrong template scope: %s", where)
			}
			if strings.Contains(where, "env = @env") != (env == "prod" || env == "test") || strings.Contains(where, "env IN ('prod', 'test')") != (env == "all") {
				t.Errorf("wrong env %q: %s", env, where)
			}
		}
	}
}

func TestMonitorScopeIntegration(t *testing.T) {
	dsn := os.Getenv("ANALYTICS_MCP_TEST_DSN")
	if dsn == "" {
		t.Skip("set ANALYTICS_MCP_TEST_DSN for a disposable migrated database")
	}
	cfg, err := bootstrap.ParseMySQLUTC(dsn)
	if err != nil || !strings.HasPrefix(cfg.DBName, "analytics_sso_test_") {
		t.Fatal("需要 analytics_sso_test_ 前缀的临时库")
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("mysql", cfg.FormatDSN())
	check(err)
	defer db.Close()
	store := NewStore(db)
	ctx := context.Background()
	game := time.Now().UnixNano()
	defer db.ExecContext(ctx, `DELETE FROM analytics_monitor_rule WHERE game_id = ?`, game)
	defer db.ExecContext(ctx, `DELETE FROM analytics_monitor_event WHERE game_id = ?`, game)
	create := func(region, group int64) MonitorRule {
		t.Helper()
		r := MonitorRule{Name: "scope", GameID: game, RegionID: region, ServerGroupID: group, Env: "all", RuleType: RuleTypeTemplate, TemplateCode: TplBigOrder, Comparator: "gt"}
		if group == 101 {
			r.Env = "prod"
		}
		check(ValidateRule(&r, 60, nil))
		saved, err := store.CreateRule(ctx, r)
		check(err)
		if saved.RegionID != region || saved.ServerGroupID != group {
			t.Fatalf("wrong binding: %+v", saved)
		}
		check(store.InsertEvent(ctx, MonitorEvent{RuleID: saved.ID, RuleName: saved.Name, GameID: game, RegionID: region, ServerGroupID: group, Env: r.Env, EventType: EventFiring, Severity: SeverityInfo, NotifyStatus: NotifyNone}))
		return saved
	}
	allowed := create(10, 101)
	create(10, 102)
	create(10, 0)
	create(0, 0)
	prodScope := GameScope{IDs: []int64{game}, Env: "prod"}
	prodRules, err := store.ListRulesInScope(ctx, prodScope, false)
	check(err)
	prodEvents, err := store.ListEventsInScope(ctx, prodScope, 0, 10)
	check(err)
	if len(prodEvents) != 1 || len(prodRules) != 1 || prodRules[0].ID != allowed.ID || prodEvents[0].Env != "prod" {
		t.Fatal("prod filter included mixed environment")
	}
	scope := GameScope{IDs: []int64{game}, DataScopes: []auth.DataScope{{GameID: game, ServerGroupIDs: []int64{101}}}}
	rules, err := store.ListRulesInScope(ctx, scope, false)
	check(err)
	if len(rules) != 1 || rules[0].ID != allowed.ID {
		t.Fatalf("group sees wrong rules: %+v", rules)
	}
	changed := allowed
	changed.ServerGroupID = 102
	if _, err := store.UpdateRule(ctx, changed); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rebind accepted: %v", err)
	}
	if err := store.DeleteRuleInScope(ctx, changed); !errors.Is(err, ErrNotFound) {
		t.Fatalf("wrong group delete: %v", err)
	}
	allowed.LastSummary = "scoped metric"
	check(store.UpdateRuleRuntimeState(ctx, allowed))
	allowed, err = store.UpdateRule(ctx, allowed)
	check(err)
	if allowed.LastSummary != "scoped metric" {
		t.Fatal("lost runtime state")
	}
	check(store.DeleteRuleInScope(ctx, allowed))
	events, err := store.ListEventsInScope(ctx, scope, 0, 1)
	check(err)
	if len(events) != 1 || events[0].RuleID != allowed.ID || events[0].RegionID != 10 || events[0].ServerGroupID != 101 {
		t.Fatalf("event scope must precede limit and survive deletion: %+v", events)
	}
}
