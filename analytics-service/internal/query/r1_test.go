package query

import (
	"testing"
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
	row := OverviewRow{
		NewReg:            100,
		NewRegPayingUsers: 20,
		NewRegRevenueCent: 60000, // 600 元
		Ret10mUsers:       65,
		Ret30mUsers:       42,
		DAU:               200,
		PayingUsers:       25,
		RevenueCent:       100000,
	}
	finalizeOverviewRow(&row)
	if row.NewRegPayRate != 20 {
		t.Fatalf("NewRegPayRate = %v, want 20", row.NewRegPayRate)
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
