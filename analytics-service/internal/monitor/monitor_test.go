package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/notify"
	"hitall.com/middle-platform/analytics-service/internal/query"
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

type fakeUserLookup struct {
	users []auth.User
}

func (f fakeUserLookup) Users(_ context.Context, id int64) ([]auth.User, error) {
	if id == 0 {
		return append([]auth.User(nil), f.users...), nil
	}
	for _, u := range f.users {
		if u.SSOUserID == id {
			return []auth.User{u}, nil
		}
	}
	return []auth.User{}, nil
}

func (f fakeUserLookup) UsersBySSOIDs(_ context.Context, ids []int64) ([]auth.User, error) {
	want := make(map[int64]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	var out []auth.User
	for _, u := range f.users {
		if want[u.SSOUserID] {
			out = append(out, u)
		}
	}
	return out, nil
}

type fakeAppNotifier struct {
	configured  bool
	openIDs     map[string]string
	sentTo      []string
	failOpenID  string
	invalidated int
}

func (f *fakeAppNotifier) Configured() bool       { return f.configured }
func (f *fakeAppNotifier) InvalidateOpenIDCache() { f.invalidated++ }
func (f *fakeAppNotifier) ResolveOpenIDsByMobile(_ context.Context, _ []string) (map[string]string, error) {
	return f.openIDs, nil
}
func (f *fakeAppNotifier) SendCardToOpenID(_ context.Context, openID string, _ notify.CardMessage, _ string) error {
	if openID == f.failOpenID {
		return errors.New("mock send failed")
	}
	f.sentTo = append(f.sentTo, openID)
	return nil
}

func TestCanReceiveRule(t *testing.T) {
	rule := MonitorRule{GameID: 1, RegionID: 10, ServerGroupID: 101}
	activeUser := auth.User{
		SSOUserID: 42, Status: "active", SSOStatus: "normal",
		Permissions: []string{"monitor.read"}, AllowedGameIDs: []int64{1},
		DataScopes: []auth.DataScope{{GameID: 1, RegionIDs: []int64{10}}},
	}
	if ok, reason := CanReceiveRule(activeUser, rule); !ok {
		t.Fatalf("expected active scoped user allowed, got reason=%q", reason)
	}
	resigned := activeUser
	resigned.SSOStatus = "resigned"
	if ok, _ := CanReceiveRule(resigned, rule); ok {
		t.Fatal("resigned user must be blocked")
	}
	disabled := activeUser
	disabled.Status = "disabled"
	if ok, _ := CanReceiveRule(disabled, rule); ok {
		t.Fatal("disabled user must be blocked")
	}
	pending := activeUser
	pending.Status = "pending"
	if ok, _ := CanReceiveRule(pending, rule); ok {
		t.Fatal("pending user must be blocked")
	}
	expired := activeUser
	expired.Expired = true
	if ok, reason := CanReceiveRule(expired, rule); ok || reason != "账号已过期" {
		t.Fatalf("expired user must be blocked with reason, got ok=%v reason=%q", ok, reason)
	}
	wrongRegion := activeUser
	wrongRegion.DataScopes = []auth.DataScope{{GameID: 1, RegionIDs: []int64{20}}}
	if ok, _ := CanReceiveRule(wrongRegion, rule); ok {
		t.Fatal("wrong region user must be blocked")
	}
	superAdmin := auth.User{
		SSOUserID: 1, Status: "active", SSOStatus: "normal",
		Permissions: []string{"monitor.read"}, AllGames: true,
	}
	if ok, _ := CanReceiveRule(superAdmin, rule); !ok {
		t.Fatal("super admin with AllGames must be allowed")
	}
}

func TestEngineDispatchFeishuAppDedupAndScope(t *testing.T) {
	app := &fakeAppNotifier{
		configured: true,
		openIDs: map[string]string{
			"13800000001": "ou_1",
			"13800000002": "ou_2",
			"13800000003": "ou_3",
			"13800000004": "ou_4",
			"13900000005": "ou_5",
		},
		failOpenID: "ou_4",
	}
	lookup := fakeUserLookup{users: []auth.User{
		{SSOUserID: 1, Username: "13800000001", Name: "张三", Status: "active", SSOStatus: "normal", AllGames: true, Permissions: []string{"monitor.read"}},
		{SSOUserID: 2, Username: "13800000002", Name: "李四", Status: "active", SSOStatus: "resigned", AllGames: true, Permissions: []string{"monitor.read"}},
		{SSOUserID: 3, Username: "13800000003", Name: "王五", Status: "active", SSOStatus: "normal", AllowedGameIDs: []int64{2}, Permissions: []string{"monitor.read"}},
		{SSOUserID: 4, Username: "13800000004", Name: "赵六", Status: "active", SSOStatus: "normal", AllowedGameIDs: []int64{1}, Permissions: []string{"monitor.read"}},
		{SSOUserID: 5, Username: "", Name: "预授权", Status: "active", SSOStatus: "normal", AllGames: true, Permissions: []string{"monitor.read"}},
	}}
	e := NewEngine(nil, nil, nil, EngineConfig{})
	e.SetFeishuApp(app)
	e.SetUserLookup(lookup)

	rule := MonitorRule{
		ID:                 7,
		GameID:             1,
		Name:               "test",
		NotifySSOUserIDs:   []int64{1, 1, 2, 3, 4},
		NotifyExtraMobiles: []string{"13800000001", "13900000005", "13900000006"},
	}
	status, nErr := e.dispatch(context.Background(), rule, MonitorEvent{EventType: EventFiring}, EvalOutput{Summary: "s"}, time.Now())
	if status != NotifySent {
		t.Fatalf("expected NotifySent on partial success, got %s err=%s", status, nErr)
	}
	// 张三 (ou_1) deduped across SSO + extra mobile; 13900000005 (ou_5) sent; 13900000006 out of scope.
	if len(app.sentTo) != 2 || app.sentTo[0] != "ou_1" || app.sentTo[1] != "ou_5" {
		t.Fatalf("unexpected sentTo: %v", app.sentTo)
	}
	if !strings.Contains(nErr, "李四") || !strings.Contains(nErr, "王五") || !strings.Contains(nErr, "赵六") || !strings.Contains(nErr, "139****0006") {
		t.Fatalf("expected partial skip/fail summary: %s", nErr)
	}
	if strings.Contains(nErr, "13800000") || strings.Contains(nErr, "13900000006") {
		t.Fatalf("must not leak mobile numbers in notify error: %s", nErr)
	}

	// ListRecipients filters by game scope and flags out-of-scope / no_mobile users.
	recs, cfg, err := e.ListRecipients(context.Background(), MonitorRule{GameID: 1}, true)
	if err != nil || !cfg || app.invalidated != 1 {
		t.Fatalf("ListRecipients failed: cfg=%v invalidated=%d err=%v", cfg, app.invalidated, err)
	}
	if len(recs) != 3 { // 张三, 赵六, 预授权 (李四 resigned, 王五 game 2)
		t.Fatalf("expected 3 scoped recipients, got %+v", recs)
	}
	if recs[0].FeishuStatus != FeishuStatusOK || recs[2].FeishuStatus != FeishuStatusNoMobile {
		t.Fatalf("unexpected recipient statuses: %+v", recs)
	}

	// CheckExtraMobiles flags invalid, ok, and out_of_scope.
	checks, _ := e.CheckExtraMobiles(context.Background(), []string{"13900000005", "13900000006", "bad-phone"}, false)
	if len(checks) != 3 || checks[0].FeishuStatus != FeishuStatusOK || checks[1].FeishuStatus != FeishuStatusOutOfScope || checks[2].FeishuStatus != FeishuStatusInvalid {
		t.Fatalf("unexpected mobile checks: %+v", checks)
	}

	// TestNotifyUser sends to active user and errors on missing mobile.
	if err := e.TestNotifyUser(context.Background(), 1); err != nil {
		t.Fatalf("TestNotifyUser(1) failed: %v", err)
	}
	if err := e.TestNotifyUser(context.Background(), 5); err == nil || !strings.Contains(err.Error(), "手机号") {
		t.Fatalf("expected no-mobile error for user 5, got %v", err)
	}
}

func TestBuildDigestCardJSON2(t *testing.T) {
	sh := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 30, 9, 30, 5, 0, sh)
	e := &Engine{
		cfg: EngineConfig{DashboardURL: "https://mp.skybluek.com/analytics/"},
	}
	dRev := 12.34
	dDAU := -5.67
	dReg := 0.0
	dPayRate := 3.21
	dRet10 := 1.5
	rule := MonitorRule{
		ID:           7,
		Name:         "每日核心日报",
		GameID:       532,
		RegionID:     10,
		Env:          "prod",
		RuleType:     RuleTypeTemplate,
		TemplateCode: TplDailyDigest,
		Severity:     SeverityInfo,
	}
	ev := MonitorEvent{EventType: EventDigest}
	out := EvalOutput{
		MetricValue: 4257,
		Unit:        "元",
		Digest: &DailyDigestSnapshot{
			StatDate: "2026-12-29",
			PrevDate: "2026-12-28",
			Current: query.OverviewRow{
				DAU:           1506,
				NewReg:        1505,
				NewRoles:      1553,
				RevenueCent:   425700,
				PaidOrders:    178,
				PayingUsers:   127,
				PayRate:       8.43,
				ARPU:          2.83,
				ARPPU:         33.52,
				NewRegPayRate: 8.37,
				Ret10mRate:    42.92,
				Ret30mRate:    26.71,
			},
			Previous: query.OverviewRow{DAU: 1596},
			Deltas: query.OverviewDeltas{
				RevenueCent: &dRev,
				DAU:         &dDAU,
				NewReg:      &dReg,
				PayRate:     &dPayRate,
				Ret10mRate:  &dRet10,
			},
			TopProducts: []DailyDigestProduct{
				{Rank: 1, ProductName: "金钻特权卡", RevenueYuan: 1386.0, PaidOrders: 7, RevenueSharePct: 32.6},
			},
		},
	}

	msg := e.buildCard(rule, ev, out, now)
	obj := notify.BuildCardObject(msg)
	raw, err := json.Marshal(obj)
	if err != nil {
		t.Fatalf("marshal digest card: %v", err)
	}
	s := string(raw)

	if obj["schema"] != "2.0" {
		t.Fatalf("expected schema 2.0, got %v", obj["schema"])
	}
	if len(msg.Tags) != 3 || msg.Tags[1].Text != "正式服" || msg.Tags[2].Text != "2026-12-29" {
		t.Fatalf("unexpected tags: %+v", msg.Tags)
	}
	if len(msg.Metrics) != 4 || msg.Metrics[0].Value != "¥4,257.00" || msg.Metrics[1].Value != "1,506" {
		t.Fatalf("unexpected metrics: %+v", msg.Metrics)
	}
	if !strings.Contains(msg.Metrics[0].Subtext, "↑ +12.34%") || !strings.Contains(msg.Metrics[1].Subtext, "↓ -5.67%") || !strings.Contains(msg.Metrics[2].Subtext, "持平 0.00%") {
		t.Fatalf("unexpected delta formatting: %+v", msg.Metrics)
	}
	if !strings.Contains(msg.SummaryMD, "无前日基期") || !strings.Contains(msg.SummaryMD, "↑ +1.50%") {
		t.Fatalf("unexpected retention summary: %s", msg.SummaryMD)
	}
	if msg.Table == nil || len(msg.Table.Rows) != 1 || msg.Table.Columns[1].Symbol != "¥" {
		t.Fatalf("unexpected digest table: %+v", msg.Table)
	}
	if len(msg.Actions) != 2 {
		t.Fatalf("expected 2 actions, got %d", len(msg.Actions))
	}
	if !strings.Contains(msg.Actions[0].URL, "nav=reference") || !strings.Contains(msg.Actions[0].URL, "tab=overview") ||
		!strings.Contains(msg.Actions[0].URL, "game_id=532") || !strings.Contains(msg.Actions[0].URL, "start=2026-12-29") ||
		!strings.Contains(msg.Actions[0].URL, "region_id=10") {
		t.Fatalf("unexpected overview deep link: %s", msg.Actions[0].URL)
	}
	if !strings.Contains(msg.Actions[1].URL, "nav=monitor") || !strings.Contains(msg.Actions[1].URL, "rule_id=7") {
		t.Fatalf("unexpected monitor rule deep link: %s", msg.Actions[1].URL)
	}
	if strings.Contains(s, `"tag":"note"`) || strings.Contains(s, `"tag":"action"`) {
		t.Fatalf("must not emit deprecated 1.0 tags: %s", s)
	}
}

func TestBuildAlertCardsDeterministicTablesAndLinks(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	e := &Engine{
		cfg: EngineConfig{DashboardURL: "https://mp.skybluek.com/analytics/"},
	}

	cases := []struct {
		name        string
		rule        MonitorRule
		out         EvalOutput
		wantCols    []string
		wantSecond  string
		wantBlocked string
	}{
		{
			name: "burst_registration",
			rule: MonitorRule{ID: 1, Name: "创角突发", GameID: 532, Env: "prod", RuleType: RuleTypeTemplate, TemplateCode: TplBurstRegistration, Comparator: "gt", Threshold: 100, Severity: SeverityCritical, ConsecutiveHits: 2, CooldownMinutes: 30},
			out: EvalOutput{
				MetricValue: 150, Unit: "个", Summary: "最近 5 分钟创角次数为 150",
				Details: []map[string]any{{"server_id": "101", "channel": "官方", "channel_app_id": 12, "ip": "1.2.3.4", "creates": 80, "open_ids": 20}},
			},
			wantCols:    []string{"区服", "渠道", "IP", "创角数", "账号数"},
			wantSecond:  "tab=realtime",
			wantBlocked: "channel_app_id=",
		},
		{
			name: "online_zero_or_drop",
			rule: MonitorRule{ID: 2, Name: "在线归零", GameID: 532, Env: "test", RuleType: RuleTypeTemplate, TemplateCode: TplOnlineZeroOrDrop, Comparator: "eq", Threshold: 0, Severity: SeverityWarning},
			out: EvalOutput{
				MetricValue: 0, Unit: "人", Summary: "在线为 0",
				Details: []map[string]any{{"server_id": "201", "server_name": "", "online_count": 0}},
			},
			wantCols:   []string{"区服", "服ID", "在线人数"},
			wantSecond: "env=all",
		},
		{
			name: "big_order",
			rule: MonitorRule{ID: 3, Name: "大额订单", GameID: 532, Env: "prod", RuleType: RuleTypeTemplate, TemplateCode: TplBigOrder, Comparator: "gte", Threshold: 648, Severity: SeverityWarning},
			out: EvalOutput{
				MetricValue: 1296, Unit: "元", Summary: "最大单笔 ¥1296.00",
				Details: []map[string]any{{"product_name": "豪礼", "amount_yuan": 1296.0, "server_id": "101", "role_id": "r_1"}},
			},
			wantCols:   []string{"商品/礼包", "金额", "区服", "角色ID"},
			wantSecond: "tab=realtime",
		},
		{
			name: "semantic_sql_sorted",
			rule: MonitorRule{ID: 4, Name: "自定义告警", GameID: 532, Env: "prod", RuleType: RuleTypeSemanticSQL, Comparator: "gt", Threshold: 10, Severity: SeverityWarning},
			out: EvalOutput{
				MetricValue: 25, Summary: "SQL 命中",
				Details: []map[string]any{{"z_col": 1, "a_col": "x", "summary": "ignored", "m_col": 2}},
			},
			wantCols:   []string{"a_col", "m_col", "z_col"},
			wantSecond: "tab=rules",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg := e.buildCard(tc.rule, MonitorEvent{EventType: EventFiring}, tc.out, now)
			if msg.Table == nil {
				t.Fatalf("expected table for %s", tc.name)
			}
			gotCols := make([]string, 0, len(msg.Table.Columns))
			for _, c := range msg.Table.Columns {
				gotCols = append(gotCols, c.DisplayName)
			}
			if strings.Join(gotCols, ",") != strings.Join(tc.wantCols, ",") {
				t.Fatalf("cols = %v, want %v", gotCols, tc.wantCols)
			}
			if tc.wantBlocked != "" && strings.Contains(msg.SummaryMD, tc.wantBlocked) {
				t.Fatalf("summary leaked raw key %q: %s", tc.wantBlocked, msg.SummaryMD)
			}
			if len(msg.Actions) != 2 || !strings.Contains(msg.Actions[0].URL, "nav=monitor") || !strings.Contains(msg.Actions[0].URL, "tab=events") {
				t.Fatalf("unexpected primary action: %+v", msg.Actions)
			}
			if !strings.Contains(msg.Actions[1].URL, tc.wantSecond) {
				t.Fatalf("secondary action %q missing %q", msg.Actions[1].URL, tc.wantSecond)
			}
		})
	}
}
