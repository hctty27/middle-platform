package query

import (
	"context"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/meta"
)

// 在发送给 ClickHouse 之前检查整条 SQL，包括报表导出间接触发的查询及分母、同期等辅助查询。
type metricTestDB struct{ conn driver.Conn }

func (db metricTestDB) Conn() driver.Conn { return db.conn }
func (metricTestDB) Database() string     { return "metric_test" }

type metricTestConn struct {
	driver.Conn
	check func(string)
}

func (c metricTestConn) Query(_ context.Context, sql string, _ ...any) (driver.Rows, error) {
	c.check(sql)
	// 让区服榜返回一行，触发开服名称补查。
	return &metricTestRows{one: strings.Contains(sql, "ORDER BY ccu DESC")}, nil
}

func (c metricTestConn) QueryRow(_ context.Context, sql string, _ ...any) driver.Row {
	c.check(sql)
	return &metricTestRows{slot: strings.Contains(sql, "AS slot_cnt")}
}

type metricTestRows struct {
	driver.Rows
	one, slot bool
}

func (r *metricTestRows) Next() bool {
	ok := r.one
	r.one = false
	return ok
}
func (*metricTestRows) Err() error   { return nil }
func (*metricTestRows) Close() error { return nil }
func (r *metricTestRows) Scan(dst ...any) error {
	if r.slot {
		*dst[0].(*uint64) = 1 // 触发同期精确时间槽查询。
	}
	return nil
}

var metricBindings = []meta.ChannelBinding{
	{GameID: 7, RegionID: 12, GroupID: 32, Env: "prod", AppID: 3},
	{GameID: 7, RegionID: 13, GroupID: 35, Env: "test", AppID: 4},
	{GameID: 7, RegionID: 13, GroupID: 36, Env: "test", AppID: 3},
}

func TestBusinessSQLScope(t *testing.T) {
	f := Filter{GameID: 7, Env: "all", Bindings: metricBindings, Scope: auth.DataScope{GameID: 7, RegionIDs: []int64{12}, ServerGroupIDs: []int64{35}}}
	env, _ := appendEnvFilter(nil, nil, "env", f.Env)
	if len(env) != 1 || strings.Contains(env[0], "@env") || f.ScopeClause("") == "1" {
		t.Fatal("expected a restricted scope and explicit prod/test environment filter")
	}
	var queries, tables atomic.Int64
	conn := metricTestConn{check: func(sql string) {
		// 每个业务数据源都应独立限制环境和数据范围，不能仅在 JOIN 的一侧过滤。
		if strings.Contains(sql, "%!") || strings.Contains(sql, "SELECT env, server_id FROM") {
			t.Errorf("malformed or obsolete scope: %s", sql)
		}
		sources := strings.Count(sql, "FROM metric_test.")
		queries.Add(1)
		tables.Add(int64(sources))
		direct := strings.Count(sql, "FROM metric_test.dwd_server_") + strings.Count(sql, "FROM metric_test.v_server_open")
		mapped := 0
		for _, col := range []string{
			"original_server_id", "a.original_server_id", "o.original_server_id", "first_srv", "r_orig_srv",
			"argMinMerge(first_server_id)", "argMinMerge(first_pay_server_id)", "argMaxMerge(original_server_id)",
		} {
			mapped += strings.Count(sql, f.ScopeClause(col))
		}
		if sources == 0 || strings.Count(sql, env[0]) != sources || strings.Count(sql, f.ScopeClause("")) != direct || mapped != sources-direct {
			t.Errorf("missing environment or scope for %d sources (%d direct, %d mapped): %s", sources, direct, mapped, sql)
		}
	}}
	s := &Service{
		ch:  metricTestDB{conn},
		now: func() time.Time { return time.Date(2026, 12, 10, 4, 0, 0, 0, time.UTC) },
	}
	ctx := context.Background()
	const start, end = "2026-12-01", "2026-12-10"
	for _, report := range []string{
		ReportOverviewDaily, ReportRetentionCohort, ReportRetentionPayBuckets, ReportLTVCohort, ReportLTVPayBuckets,
		ReportRevenueProducts, ReportChannelRevenue, ReportMonthlyRevenue, ReportBehaviorLevels, ReportBehaviorStages, ReportBehaviorProfessions,
	} {
		_, err := s.BuildExportCSV(ctx, f, ExportParams{
			Report: report, StartDate: start, EndDate: end, MonthList: []string{"2026-12"},
			EntityType: EntityRoleID, CohortType: CohortRollingReg, RetentionType: RetentionPayingRepurchase,
			Granularity: ProductGranularityDaily, Scope: BehaviorScopeActive, ChurnDays: 7, BucketSize: 10,
		})
		if err != nil {
			t.Fatalf("%s: %v", report, err)
		}
	}
	if err := s.WriteAIBundleZip(ctx, io.Discard, f, start, end); err != nil {
		t.Fatal(err)
	}
	check := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(s.GetRealtimeOverview(ctx, f, end, "yesterday"))
	check(s.GetRealtimeTrend(ctx, f, end, "yesterday"))
	check(s.GetOnlineDuration(ctx, f, start, end))
	check(s.GetPayTiers(ctx, f, start, end, TierModeOrder))
	check(s.GetPayTiers(ctx, f, start, end, TierModeUser))
	check(s.GetRetentionCohortWithOptions(ctx, f, start, end, CohortNewReg, EntityRoleID, RetentionPayingActive))
	check(s.getLegacyRetentionCohort(ctx, f, start, end, CohortRollingReg))
	t.Logf("validated %d SQL queries, %d business table references", queries.Load(), tables.Load())
}
