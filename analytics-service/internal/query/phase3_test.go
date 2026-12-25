package query

import (
	"testing"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/ch"
)

func TestParseCohortType(t *testing.T) {
	cases := map[string]string{
		"":            CohortNewReg,
		"new_reg":     CohortNewReg,
		"rolling_reg": CohortRollingReg,
		"all_create":  CohortAllCreate,
	}
	for in, want := range cases {
		got, err := ParseCohortType(in)
		if err != nil || got != want {
			t.Fatalf("ParseCohortType(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}
	if _, err := ParseCohortType("unknown"); err == nil {
		t.Fatal("expected error for invalid cohort_type")
	}
}

func TestParseTierMode(t *testing.T) {
	cases := map[string]string{
		"":      TierModeOrder,
		"order": TierModeOrder,
		"user":  TierModeUser,
	}
	for in, want := range cases {
		got, err := ParseTierMode(in)
		if err != nil || got != want {
			t.Fatalf("ParseTierMode(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}
	if _, err := ParseTierMode("vip"); err == nil {
		t.Fatal("expected error for invalid tier mode")
	}
}

func TestParseMonthRange(t *testing.T) {
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, ch.ShanghaiLoc)

	sm, em, sd, ed, list, err := ParseMonthRange("", "", "3", now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sm != "2026-10" || em != "2026-12" || sd != "2026-10-01" || ed != "2026-12-31" {
		t.Fatalf("unexpected range: %s %s %s %s", sm, em, sd, ed)
	}
	if len(list) != 3 || list[1] != "2026-11" {
		t.Fatalf("unexpected monthList: %v", list)
	}

	if _, _, _, _, _, err := ParseMonthRange("2026-12", "2026-10", "", now); err == nil {
		t.Fatal("expected error when start_month > end_month")
	}
	if _, _, _, _, _, err := ParseMonthRange("", "", "25", now); err == nil {
		t.Fatal("expected error when months > 24")
	}
	if _, _, _, _, _, err := ParseMonthRange("2024-01", "2026-02", "", now); err == nil {
		t.Fatal("expected error when explicit range exceeds 24 months")
	}
}

func TestBuildRetentionResultWeightedAndMaturity(t *testing.T) {
	today := time.Date(2026, 12, 10, 12, 0, 0, 0, ch.ShanghaiLoc)
	raw := map[string]retentionRawRow{
		"2026-12-08": {cohortSize: 100, retained: map[int]uint64{1: 50, 2: 20}},
		"2026-12-09": {cohortSize: 300, retained: map[int]uint64{1: 90}},
		// 2026-12-10 has cohortSize=50, D1 is NOT matured yet (12-10+1 > 12-10)
		"2026-12-10": {cohortSize: 50, retained: map[int]uint64{1: 10}},
	}
	res := buildRetentionResult("2026-12-08", "2026-12-10", CohortNewReg, today, raw)
	if len(res.Rows) != 3 {
		t.Fatalf("expected 3 rows, got %d", len(res.Rows))
	}
	if res.Summary.CohortSize != 450 {
		t.Fatalf("expected total cohort 450, got %d", res.Summary.CohortSize)
	}
	// D1 weighted across ONLY matured 12-08 & 12-09: (50+90)/(100+300) = 140/400 = 35.00%
	d1 := res.Summary.Cells[0]
	if !d1.Matured || d1.Retained != 140 || d1.Base != 400 || d1.Rate == nil || *d1.Rate != 35.0 {
		t.Fatalf("unexpected D1 summary: %+v", d1)
	}
	// D2 matured ONLY on 12-08: 20/100 = 20.00%
	d2 := res.Summary.Cells[1]
	if !d2.Matured || d2.Retained != 20 || d2.Base != 100 || d2.Rate == nil || *d2.Rate != 20.0 {
		t.Fatalf("unexpected D2 summary: %+v", d2)
	}
	// D3 not matured for any row
	d3 := res.Summary.Cells[2]
	if d3.Matured || d3.Rate != nil {
		t.Fatalf("expected D3 unmatured, got %+v", d3)
	}
	// Today D1 unmatured
	if res.Rows[2].Cells[0].Matured || res.Rows[2].Cells[0].Rate != nil {
		t.Fatalf("expected 12-10 D1 unmatured, got %+v", res.Rows[2].Cells[0])
	}
}

func TestBuildLTVResultWeightedAndMaturity(t *testing.T) {
	today := time.Date(2026, 12, 10, 12, 0, 0, 0, ch.ShanghaiLoc)
	raw := map[string]ltvRawRow{
		"2026-12-09": {cohortSize: 100, payingUsers: 10, revByDay: map[int]uint64{1: 1000, 2: 2500}, totalRev: 2500},
		// 2026-12-10: LTV1 (D0 only) IS matured, LTV2 (D0..D1) is NOT matured
		"2026-12-10": {cohortSize: 100, payingUsers: 5, revByDay: map[int]uint64{1: 500, 2: 9999}, totalRev: 500},
	}
	res := buildLTVResult("2026-12-09", "2026-12-10", CohortNewReg, today, raw)
	// LTV1 weighted: (1000+500)/100/200 = 0.08 yuan (1500/100/200 = 0.075 -> 0.08)
	ltv1 := res.Summary.Cells[0]
	if !ltv1.Matured || ltv1.RevenueCent != 1500 || ltv1.Base != 200 || ltv1.LTVYuan == nil || *ltv1.LTVYuan != 0.08 {
		t.Fatalf("unexpected LTV1 summary: %+v", ltv1)
	}
	// LTV2 matured only on 12-09: 2500/100/100 = 0.25
	ltv2 := res.Summary.Cells[1]
	if !ltv2.Matured || ltv2.RevenueCent != 2500 || ltv2.Base != 100 || ltv2.LTVYuan == nil || *ltv2.LTVYuan != 0.25 {
		t.Fatalf("unexpected LTV2 summary: %+v", ltv2)
	}
	// Horizon count aligned to legacy 2.0 (1..30 + 45..600 = 43)
	if len(res.Horizons) != 43 || res.Horizons[len(res.Horizons)-1] != 600 {
		t.Fatalf("expected 43 horizons ending at 600, got len=%d last=%d", len(res.Horizons), res.Horizons[len(res.Horizons)-1])
	}
	// Multiples: LTV1 summary=1.00, LTV2 summary=2500/1000=2.50 (matured-aligned D0!), Total=3000/1500=2.00
	if ltv1.Multiple == nil || *ltv1.Multiple != 1.0 {
		t.Fatalf("unexpected LTV1 summary multiple: %+v", ltv1)
	}
	if ltv2.Multiple == nil || *ltv2.Multiple != 2.5 {
		t.Fatalf("unexpected LTV2 summary multiple (want 2.50): %+v", ltv2)
	}
	// Total: (2500+500)/100/200 = 0.15, multiple = 3000/1500 = 2.00
	if !res.Summary.Total.Matured || res.Summary.Total.LTVYuan == nil || *res.Summary.Total.LTVYuan != 0.15 || res.Summary.Total.Multiple == nil || *res.Summary.Total.Multiple != 2.0 {
		t.Fatalf("unexpected total LTV summary: %+v", res.Summary.Total)
	}
	if res.Summary.D0RevenueCent != 1500 {
		t.Fatalf("expected D0RevenueCent 1500, got %d", res.Summary.D0RevenueCent)
	}
	if res.Summary.PayRate != 7.5 {
		t.Fatalf("expected PayRate 7.5, got %v", res.Summary.PayRate)
	}
}

func TestBuildLTVPayBucketResultMultiplesAndUnpaid(t *testing.T) {
	today := time.Date(2026, 12, 10, 12, 0, 0, 0, ch.ShanghaiLoc)
	raw := []ltvBucketRawRow{
		{
			cohortDate: "2026-12-09", bucketKey: "unpaid", cohortSize: 80, payingUsers: 2,
			revByDay: map[int]uint64{1: 0, 2: 400}, totalRev: 400,
		},
		{
			cohortDate: "2026-12-09", bucketKey: "0_6", cohortSize: 20, payingUsers: 20,
			revByDay: map[int]uint64{1: 1000, 2: 2100}, totalRev: 2100,
		},
		{
			cohortDate: "2026-12-10", bucketKey: "0_6", cohortSize: 10, payingUsers: 10,
			revByDay: map[int]uint64{1: 500, 2: 9999}, totalRev: 500,
		},
	}
	res := buildLTVPayBucketResult("2026-12-09", "2026-12-10", CohortNewReg, EntityOpenID, today, raw)
	if len(res.Rows) != 8 {
		t.Fatalf("expected 8 pay buckets, got %d", len(res.Rows))
	}
	unpaid := res.Rows[0]
	if unpaid.BucketKey != "unpaid" || unpaid.D0RevenueCent != 0 {
		t.Fatalf("unexpected unpaid row: %+v", unpaid)
	}
	if unpaid.Cells[1].LTVYuan == nil || *unpaid.Cells[1].LTVYuan != 0.05 || unpaid.Cells[1].Multiple != nil {
		t.Fatalf("unpaid bucket LTV2 should show 0.05 yuan and nil multiple, got %+v", unpaid.Cells[1])
	}
	b06 := res.Rows[1]
	// b06 LTV2 matured only on 12-09: rev=2100, d0=1000 -> multiple=2.10, ltv=2100/100/20=1.05
	if b06.Cells[1].LTVYuan == nil || *b06.Cells[1].LTVYuan != 1.05 || b06.Cells[1].Multiple == nil || *b06.Cells[1].Multiple != 2.1 {
		t.Fatalf("unexpected 0_6 LTV2 cell: %+v", b06.Cells[1])
	}
	// Summary LTV2 matured only on 12-09: rev=(400+2100)=2500, d0=(0+1000)=1000 -> multiple=2.50
	if res.Summary.Cells[1].Multiple == nil || *res.Summary.Cells[1].Multiple != 2.5 {
		t.Fatalf("unexpected summary LTV2 multiple: %+v", res.Summary.Cells[1])
	}
}

func TestBuildPayTiersResultZeroPadAndShares(t *testing.T) {
	raw := map[string]PayTierRow{
		"tier_1": {TierKey: "tier_1", Orders: 2, PayingUsers: 2, RevenueCent: 1200},
		"tier_3": {TierKey: "tier_3", Orders: 1, PayingUsers: 1, RevenueCent: 6800},
	}
	// In order mode, exact dedup payers = 2 (one user paid in both tiers)
	res := buildPayTiersResult("2026-12-01", "2026-12-10", TierModeOrder, raw, 2)
	if len(res.Rows) != 6 {
		t.Fatalf("expected 6 order tiers, got %d", len(res.Rows))
	}
	if res.Summary.TotalOrders != 3 || res.Summary.TotalPayingUsers != 2 || res.Summary.TotalRevenueCent != 8000 {
		t.Fatalf("unexpected summary: %+v", res.Summary)
	}
	if res.Rows[1].Orders != 0 || res.Rows[1].RevenueShare != 0 {
		t.Fatalf("expected zero-padded tier_2, got %+v", res.Rows[1])
	}
	if res.Rows[0].RevenueShare != 15.0 || res.Rows[2].RevenueShare != 85.0 {
		t.Fatalf("unexpected revenue shares: %v / %v", res.Rows[0].RevenueShare, res.Rows[2].RevenueShare)
	}
	if res.Rows[0].UserShare != 100.0 || res.Rows[2].UserShare != 50.0 {
		t.Fatalf("unexpected user shares: %v / %v", res.Rows[0].UserShare, res.Rows[2].UserShare)
	}
}
