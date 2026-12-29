package query

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"strings"
	"testing"

	"hitall.com/middle-platform/analytics-service/internal/auth"
)

func TestParseEntityAndRetentionType(t *testing.T) {
	entityCases := map[string]string{
		"":        EntityOpenID,
		"open_id": EntityOpenID,
		"role_id": EntityRoleID,
	}
	for in, want := range entityCases {
		got, err := ParseEntityType(in)
		if err != nil || got != want {
			t.Fatalf("ParseEntityType(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}
	if _, err := ParseEntityType("device_id"); err == nil {
		t.Fatal("expected error for invalid entity_type")
	}

	retCases := map[string]string{
		"":                  RetentionActive,
		"active":            RetentionActive,
		"paying_active":     RetentionPayingActive,
		"paying_repurchase": RetentionPayingRepurchase,
	}
	for in, want := range retCases {
		got, err := ParseRetentionType(in)
		if err != nil || got != want {
			t.Fatalf("ParseRetentionType(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}
	if _, err := ParseRetentionType("vip_only"); err == nil {
		t.Fatal("expected error for invalid retention_type")
	}
}

func TestClassifyPayBucketBoundaries(t *testing.T) {
	cases := []struct {
		cent uint64
		want string
	}{
		{0, "unpaid"},
		{1, "0_6"},
		{600, "0_6"},
		{601, "7_49"},
		{4999, "7_49"},
		{5000, "50_100"},
		{10000, "50_100"},
		{10001, "101_200"},
		{20000, "101_200"},
		{20001, "201_500"},
		{50000, "201_500"},
		{50001, "501_1000"},
		{100000, "501_1000"},
		{100001, "1000_plus"},
		{648000, "1000_plus"},
	}
	for _, tc := range cases {
		if got := ClassifyPayBucket(tc.cent); got != tc.want {
			t.Fatalf("ClassifyPayBucket(%d) = %q, want %q", tc.cent, got, tc.want)
		}
	}
	if len(RetentionPayBuckets) != 8 {
		t.Fatalf("expected 8 pay buckets, got %d", len(RetentionPayBuckets))
	}
}

func TestFinalizeOverviewNewUserMetrics(t *testing.T) {
	row := OverviewRow{NewReg: 100, Ret10mUsers: 65, Ret30mUsers: 42, DAU: 200}
	ord := orderAgg{
		newRegPayingUsers: 24, // 其中 4 名新用户在注册次日才支付
		newRegRevenueCent: 80000,
		d0PayingUsers:     20,
		d0RevenueCent:     60000,
		payingUsers:       25,
		revenueCent:       100000,
	}
	finalizeOverviewRow(&row, ord)
	if row.NewRegPayRate != 20 || row.NewRegPayingUsers != 20 || row.NewRegRevenueCent != 60000 || row.OldRevenueCent != 40000 {
		t.Fatalf("unified D0 metrics mismatch: %+v", row)
	}
	if row.NewRegARPU != 6 {
		t.Fatalf("NewRegARPU = %v, want 6", row.NewRegARPU)
	}
	if row.NewRegARPPU != 30 {
		t.Fatalf("NewRegARPPU = %v, want 30", row.NewRegARPPU)
	}
	if row.Ret10mRate != 65 || row.Ret30mRate != 42 {
		t.Fatalf("short retention = (%v, %v), want (65, 42)", row.Ret10mRate, row.Ret30mRate)
	}
}

func TestRoleNewRegUsesAccountFirstRole(t *testing.T) {
	f := Filter{GameID: 7, Env: "prod", ChannelAppIDs: []int64{3}, ServerIDs: []string{"s1"}}
	cte, args := buildEntityCohortCTE("ops_analytics", f, "2026-12-01", "2026-12-10", CohortNewReg, EntityRoleID)
	for _, want := range []string{
		".dim_user_first_seen", "argMinMerge(first_role_id) AS entity_id", "toDate(min(first_reg_time)) AS cohort_date",
		"argMinMerge(first_channel_app_id) AS first_ch", "argMinMerge(first_server_id) AS first_srv",
		"GROUP BY env, open_id", "HAVING entity_id != ''", "first_ch IN (@ch_0)", "first_srv IN (@srv_0)",
	} {
		if !strings.Contains(cte, want) {
			t.Fatalf("missing %q in new role cohort: %s", want, cte)
		}
	}
	if len(args) != 6 || strings.Contains(cte, "dwd_role_event") {
		t.Fatalf("unexpected new registration filters: %v, %s", args, cte)
	}
	all, _ := buildEntityCohortCTE("ops_analytics", f, "2026-12-01", "2026-12-10", CohortAllCreate, EntityRoleID)
	rolling, _ := buildEntityCohortCTE("ops_analytics", f, "2026-12-01", "2026-12-10", CohortRollingReg, EntityRoleID)
	if !strings.Contains(all, "GROUP BY env, role_id") || !strings.Contains(rolling, "rc.first_srv != fs.first_srv") {
		t.Fatalf("all and rolling cohorts must retain subsequent roles: %s / %s", all, rolling)
	}
}

func TestCohortScopeSQL(t *testing.T) {
	f := Filter{GameID: 7, Env: "all", Bindings: metricBindings, Scope: auth.DataScope{GameID: 7, RegionIDs: []int64{12}}}
	for _, tc := range []struct {
		entity, cohort, firstServer, eventServer string
	}{
		{EntityOpenID, CohortNewReg, "argMinMerge(first_server_id)", ""},
		{EntityRoleID, CohortNewReg, "first_srv", ""},
		{EntityOpenID, CohortRollingReg, "first_srv", "a.original_server_id"},
		{EntityRoleID, CohortRollingReg, "first_srv", "original_server_id"},
		{EntityOpenID, CohortAllCreate, "", "original_server_id"},
		{EntityRoleID, CohortAllCreate, "", "original_server_id"},
	} {
		sql, _ := buildEntityCohortCTE("db", f, "2026-12-01", "2026-12-10", tc.cohort, tc.entity)
		if tc.firstServer != "" {
			_, having, grouped := strings.Cut(sql, "GROUP BY env, open_id")
			if !grouped || !strings.Contains(having, f.ScopeClause(tc.firstServer)) {
				t.Fatalf("%s/%s: unscoped first registration: %s", tc.entity, tc.cohort, sql)
			}
		}
		if tc.eventServer != "" && !strings.Contains(sql, f.ScopeClause(tc.eventServer)) {
			t.Fatalf("%s/%s: unscoped cohort activity: %s", tc.entity, tc.cohort, sql)
		}
	}
}

func TestRetentionBucketD0Membership(t *testing.T) {
	for mode, join := range map[string]string{
		RetentionActive: "LEFT JOIN", RetentionPayingActive: "INNER JOIN", RetentionPayingRepurchase: "INNER JOIN",
	} {
		cte := buildRetentionBucketCTE(mode)
		if !strings.Contains(cte, join+" d0_pay AS p ON c.env = p.env AND c.entity_id = p.entity_id AND c.cohort_date = p.pay_date") {
			t.Fatalf("wrong D0 membership for %s: %s", mode, cte)
		}
	}
}

func TestOverviewD0RevenueAndPayers(t *testing.T) {
	for _, entityType := range []string{EntityOpenID, EntityRoleID} {
		for _, byDate := range []bool{true, false} {
			query, _ := buildOverviewOrdersSQLWithEntity("db", Filter{GameID: 1}, "2026-12-01", "2026-12-10", entityType, byDate)
			for _, col := range []string{"d0_payers", "d0_rev", "new_reg_payers", "new_reg_rev"} {
				condition := "toDate(fs.reg_time) = toDate(assumeNotNull(o.paid_at))"
				if !strings.Contains(query, condition+")) AS "+col) {
					t.Fatalf("entity=%s byDate=%t: incorrect condition for %s: %s", entityType, byDate, col, query)
				}
			}
			if entityType == EntityRoleID && !strings.Contains(query, "dim_role_profile") {
				t.Fatalf("role entity must use dim_role_profile: %s", query)
			}
		}
	}
	row := OverviewRow{NewReg: 10}
	finalizeOverviewRow(&row, orderAgg{newRegPayingUsers: 1, newRegRevenueCent: 500})
	if row.NewRegARPU != 0 || row.NewRegARPPU != 0 || row.NewRegPayRate != 0 || row.NewRegRevenueCent != 0 {
		t.Fatalf("only post-registration payments should be excluded from D0 metrics: %+v", row)
	}
}

func TestOverviewOrdersScopeSQL(t *testing.T) {
	f := Filter{
		GameID: 7, Env: "all", Bindings: metricBindings, ServerIDs: []string{"s1"}, ChannelAppIDs: []int64{3},
		Scope: auth.DataScope{GameID: 7, RegionIDs: []int64{12}, ServerGroupIDs: []int64{35}},
	}
	for _, entity := range []string{EntityOpenID, EntityRoleID} {
		sql, _ := buildOverviewOrdersSQLWithEntity("db", f, "2026-12-01", "2026-12-10", entity, true)
		want := []string{f.ScopeClause("o.original_server_id"), "o.original_server_id IN (@srv_0)", "o.channel_app_id IN (@ch_0)"}
		if entity == EntityOpenID {
			want = append(want, "HAVING "+f.ScopeClause("argMinMerge(first_pay_server_id)"), "HAVING "+f.ScopeClause("argMinMerge(first_server_id)"))
		} else {
			want = append(want, f.ScopeClause("original_server_id"), "HAVING "+f.ScopeClause("argMaxMerge(original_server_id)"))
		}
		for _, condition := range want {
			if !strings.Contains(sql, condition) {
				t.Fatalf("%s: missing %s in %s", entity, condition, sql)
			}
		}
	}
}

func TestProductRowsSQL(t *testing.T) {
	for _, granularity := range []string{ProductGranularitySummary, ProductGranularityDaily} {
		query := buildProductRowsSQL("db", "payment_status = 1", granularity, "test", ProductSortPayers, ProductOrderDesc)
		for _, want := range []string{
			"uniqExactIf(open_id, open_id != '')", "multiIf(product_id != '', concat('id:', product_id)",
			"argMaxIf(product_name, tuple(assumeNotNull(paid_at), order_id), product_name != '') AS latest_name",
			"latest_name != '' AS has_name", "GROUP BY stat_date, product_key", "positionCaseInsensitiveUTF8(display_name, @kw)",
		} {
			if !strings.Contains(query, want) {
				t.Fatalf("missing %q in %s query: %s", want, granularity, query)
			}
		}
		// 避免在 ClickHouse 26.8 内层 GROUP BY 子查询中引用 tuple 聚合别名，否则触发 Code 572。
		outer, inner, ok := strings.Cut(query, "FROM (")
		if !ok || !strings.Contains(outer, "AS display_name") || strings.Contains(inner, "AS display_name") {
			t.Fatalf("display_name must be computed in outer SELECT to avoid CH 572: %s", query)
		}
		if strings.Contains(query, "LIMIT") || strings.Contains(query, "tuple(env, open_id)") {
			t.Fatalf("unexpected row cap or payer key: %s", query)
		}
	}
}

func TestProductExportAndPagedRows(t *testing.T) {
	full := ProductRevenueResult{Rows: make([]ProductRevenueRow, 451), Total: 451}
	full.Rows[450].ProductID = "last"
	first := full.paginated(1, 999)
	last := full.paginated(3, 200)
	if first.PageSize != 200 || len(first.Rows) != 200 || len(last.Rows) != 51 || last.Rows[50].ProductID != "last" {
		t.Fatalf("unexpected page sizes: %d / %d", len(first.Rows), len(last.Rows))
	}
	if len(full.Rows) != 451 || full.Rows[450].ProductID != "last" || last.Total != full.Total {
		t.Fatal("interactive pagination truncated full export or changed totals")
	}
}

func TestDailyProductTotalsPreferLatestReportedName(t *testing.T) {
	totals := dailyProductTotals{}
	for _, day := range []struct {
		date, name string
		reported   bool
	}{
		{"2026-12-04", "sku", false}, // ID 回退不能覆盖已上报的名称
		{"2026-12-02", "旧名", true},
		{"2026-12-03", "新名", true},
		{"2026-12-01", "最早", true},
	} {
		totals.add("id:sku", ProductRevenueRow{StatDate: day.date, ProductID: "sku", ProductName: day.name, PaidOrders: 1, RevenueCent: 500}, day.reported)
	}
	totals.add("name:新名", ProductRevenueRow{StatDate: "2026-12-03", ProductName: "新名", PaidOrders: 1}, true)
	got := totals["id:sku"]
	if len(totals) != 2 || got.ProductName != "新名" || got.PaidOrders != 4 || got.RevenueCent != 2000 {
		t.Fatalf("renamed SKU split or stale: %+v", totals)
	}
}

func TestFilteredProductPieIncludesRemainder(t *testing.T) {
	rows := []ProductRevenueRow{{ProductName: "a", RevenueCent: 2500, PaidOrders: 3}}
	chart := buildProductTopChart(rows, 10, 10000)
	if len(chart.Bar) != 1 || len(chart.Pie) != 2 {
		t.Fatalf("expected one matched item and a remainder: %+v", chart)
	}
	if other := chart.Pie[1]; !other.IsOthers || other.RevenueCent != 7500 || other.PaidOrders != 7 || other.RevenueSharePct != 75 || other.OrderSharePct != 70 || other.ItemCount != 0 {
		t.Fatalf("incorrect remainder: %+v", other)
	}
	if pie := buildProductTopChart(nil, 10, 10000).Pie; len(pie) != 1 || !pie[0].IsOthers || pie[0].RevenueSharePct != 100 {
		t.Fatalf("expected unmatched revenue for zero hits: %+v", pie)
	}
	if pie := buildProductTopChart(rows, 3, 2500).Pie; len(pie) != 1 || pie[0].IsOthers {
		t.Fatalf("unexpected remainder when all products match: %+v", pie)
	}
}

func TestProductParsersAndTopChart(t *testing.T) {
	if g, err := ParseProductGranularity(""); err != nil || g != ProductGranularitySummary {
		t.Fatalf("default granularity = (%q, %v)", g, err)
	}
	if g, err := ParseProductGranularity("daily"); err != nil || g != ProductGranularityDaily {
		t.Fatalf("daily granularity = (%q, %v)", g, err)
	}
	if _, err := ParseProductGranularity("weekly"); err == nil {
		t.Fatal("expected error for invalid granularity")
	}
	if sb, so, err := ParseProductSort("orders", "ASC"); err != nil || sb != ProductSortOrders || so != ProductOrderAsc {
		t.Fatalf("ParseProductSort = (%q, %q, %v)", sb, so, err)
	}
	if _, _, err := ParseProductSort("bad", "desc"); err == nil {
		t.Fatal("expected error for invalid sort_by")
	}
	if _, _, err := ParseProductSort("revenue", "sideways"); err == nil {
		t.Fatal("expected error for invalid sort_order")
	}

	rows := make([]ProductRevenueRow, 12)
	var totalRev, totalOrd uint64
	for i := range rows {
		rev := uint64((12 - i) * 1000)
		ord := uint64(12 - i)
		rows[i] = ProductRevenueRow{
			ProductID:   "p",
			ProductName: "商品",
			RevenueCent: rev,
			PaidOrders:  ord,
		}
		totalRev += rev
		totalOrd += ord
	}
	chart := buildProductTopChart(rows, totalOrd, totalRev)
	if len(chart.Bar) != 10 {
		t.Fatalf("bar len = %d, want 10", len(chart.Bar))
	}
	if len(chart.Pie) != 9 || !chart.Pie[8].IsOthers || chart.Pie[8].ItemCount != 4 {
		t.Fatalf("unexpected pie tail: %+v", chart.Pie[len(chart.Pie)-1])
	}

	// Verify new export report enums
	for _, rep := range []string{ReportRetentionPayBuckets, ReportRevenueProducts} {
		if got, err := ParseExportReport(rep); err != nil || got != rep {
			t.Fatalf("ParseExportReport(%q) = (%q, %v)", rep, got, err)
		}
	}
}

func TestDailyProductCSVIncludesAllDays(t *testing.T) {
	data := ProductRevenueResult{Granularity: ProductGranularityDaily, StartDate: "2026-01-01", EndDate: "2026-01-30"}
	for day := 1; day <= 30; day++ {
		for sku := 1; sku <= 10; sku++ {
			data.Rows = append(data.Rows, ProductRevenueRow{StatDate: fmt.Sprintf("2026-01-%02d", day), ProductID: fmt.Sprintf("p%d", sku)})
		}
	}
	var b bytes.Buffer
	if err := WriteCSV(&b, productExportCSV(data, 1, "test")); err != nil {
		t.Fatal(err)
	}
	records, err := csv.NewReader(&b).ReadAll()
	if err != nil || len(records) != 302 || records[301][0] != "2026-01-30" || records[301][1] != "p10" {
		t.Fatalf("expected headers, summary and all 300 rows, got %d records: %v", len(records), err)
	}
}
