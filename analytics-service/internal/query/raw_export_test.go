package query

import (
	"strings"
	"testing"
	"time"
)

func TestParseRawTableAndDateSpan(t *testing.T) {
	for _, tbl := range []string{RawTableRoles, RawTableOrders, RawTableDailyActivity, RawTableServerOpen} {
		got, err := ParseRawTable(tbl)
		if err != nil || got != tbl {
			t.Fatalf("ParseRawTable(%q) = (%q, %v)", tbl, got, err)
		}
	}
	if _, err := ParseRawTable("dwd_game_order"); err == nil {
		t.Fatal("must reject raw physical table")
	}
	if err := ValidateRawDateSpan("2026-12-01", "2026-12-22"); err != nil {
		t.Fatalf("valid range rejected: %v", err)
	}
	if err := ValidateRawDateSpan("2026-01-01", "2026-06-01"); err == nil {
		t.Fatal("must reject > 90 day raw export")
	}
}

func TestBuildDataGuideMarkdown(t *testing.T) {
	rate := 42.5
	d1 := &RetentionCell{Day: 1, Retained: 85, Base: 200, Rate: &rate, Matured: true}
	md := buildDataGuideMarkdown(
		Filter{GameID: 7, Env: "prod", RegionIDs: []int64{12}, ServerGroupIDs: []int64{35}},
		"测试游戏",
		"2026-12-01",
		"2026-12-14",
		time.Date(2026, 12, 22, 18, 0, 0, 0, time.FixedZone("CST", 8*3600)),
		OverviewRow{RevenueCent: 123456, PaidOrders: 88, DAU: 500, NewReg: 200, Ret10mRate: 60.5, Ret10mUsers: 121},
		d1,
		nil,
		[]BundleExportStat{
			{FileName: "orders.csv", Table: RawTableOrders, Rows: 88, Truncated: false, Limit: 100000},
		},
	)
	for _, want := range []string{"大区筛选**：`[12]`", "区服组筛选**：`[35]`", "¥1234.56", "88", "42.50% (85/200)", "未到期 / 无数据", "orders.csv", "encoding='utf-8-sig'", "dtype=str"} {
		if !strings.Contains(md, want) {
			t.Fatalf("DATA_GUIDE.md missing %q:\n%s", want, md)
		}
	}
}
