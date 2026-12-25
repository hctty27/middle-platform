package query

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestPhase4Parsers(t *testing.T) {
	if got, err := ParseBehaviorScope(""); err != nil || got != BehaviorScopeCreated {
		t.Fatalf("default scope = %q, %v", got, err)
	}
	if got, err := ParseBehaviorScope("active"); err != nil || got != BehaviorScopeActive {
		t.Fatalf("active scope = %q, %v", got, err)
	}
	if _, err := ParseBehaviorScope("role"); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("invalid scope want ErrBadRequest, got %v", err)
	}

	if got, err := ParseChurnDays(""); err != nil || got != 7 {
		t.Fatalf("default churn_days = %d, %v", got, err)
	}
	if got, err := ParseChurnDays("30"); err != nil || got != 30 {
		t.Fatalf("churn_days 30 = %d, %v", got, err)
	}
	for _, bad := range []string{"0", "-1", "91", "abc"} {
		if _, err := ParseChurnDays(bad); !errors.Is(err, ErrBadRequest) {
			t.Fatalf("churn_days %q want ErrBadRequest, got %v", bad, err)
		}
	}

	if got, err := ParseLevelBucketSize(""); err != nil || got != 10 {
		t.Fatalf("default bucket_size = %d, %v", got, err)
	}
	for _, ok := range []string{"1", "5", "10", "20", "50"} {
		if _, err := ParseLevelBucketSize(ok); err != nil {
			t.Fatalf("bucket_size %q unexpected err: %v", ok, err)
		}
	}
	for _, bad := range []string{"0", "3", "100", "x"} {
		if _, err := ParseLevelBucketSize(bad); !errors.Is(err, ErrBadRequest) {
			t.Fatalf("bucket_size %q want ErrBadRequest, got %v", bad, err)
		}
	}

	if p, s, err := ParsePagination("", "", 20, 200); err != nil || p != 1 || s != 20 {
		t.Fatalf("default pagination = %d/%d, %v", p, s, err)
	}
	if _, _, err := ParsePagination("0", "20", 20, 200); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("page=0 want ErrBadRequest, got %v", err)
	}
	if _, _, err := ParsePagination("1", "201", 20, 200); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("page_size=201 want ErrBadRequest, got %v", err)
	}

	for _, r := range []string{
		ReportOverviewDaily, ReportRetentionCohort, ReportRetentionPayBuckets, ReportLTVCohort, ReportLTVPayBuckets,
		ReportChannelRevenue, ReportMonthlyRevenue,
		ReportBehaviorLevels, ReportBehaviorStages, ReportBehaviorProfessions,
	} {
		if got, err := ParseExportReport(r); err != nil || got != r {
			t.Fatalf("ParseExportReport(%q) = %q, %v", r, got, err)
		}
	}
	if _, err := ParseExportReport("nope"); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("invalid report want ErrBadRequest, got %v", err)
	}
}

func TestLevelBucketsAndPagination(t *testing.T) {
	summary, rows := buildLevelBucketRows([]rawLevelBucket{
		{bucketIdx: 1, roleCount: 2, churned: 1, paying: 1, levelSum: 30, bucketMaxLv: 16},
		{bucketIdx: -1, roleCount: 1, churned: 0, paying: 0, levelSum: 0, bucketMaxLv: 0},
		{bucketIdx: 0, roleCount: 3, churned: 2, paying: 0, levelSum: 15, bucketMaxLv: 8},
	}, 10)
	if summary.TotalRoles != 6 || summary.ChurnedRoles != 3 || summary.ActiveRoles != 3 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if summary.OverallChurnRate != 50 || summary.MaxLevel != 16 || summary.PeakChurnBucket != "Lv.1-10" {
		t.Fatalf("unexpected summary metrics: %+v", summary)
	}
	if len(rows) != 3 || rows[0].BucketLabel != "Lv.0 (未上报)" || rows[1].BucketLabel != "Lv.1-10" || rows[2].BucketLabel != "Lv.11-20" {
		t.Fatalf("unexpected labels: %+v", rows)
	}
	if rows[1].ChurnShare != 66.67 || rows[2].ChurnShare != 33.33 {
		t.Fatalf("unexpected churn shares: %+v", rows)
	}
	_, singleRows := buildLevelBucketRows([]rawLevelBucket{{bucketIdx: 4, roleCount: 1}}, 1)
	if singleRows[0].BucketLabel != "Lv.5" {
		t.Fatalf("bucketSize=1 label = %q, want Lv.5", singleRows[0].BucketLabel)
	}
	page2 := paginateSlice(rows, 2, 2)
	if len(page2) != 1 || page2[0].BucketKey != "lv_11_20" {
		t.Fatalf("unexpected page2: %+v", page2)
	}
	page9 := paginateSlice(rows, 9, 2)
	if len(page9) != 0 {
		t.Fatalf("out-of-range page should be empty, got %d", len(page9))
	}
}

func TestStageFunnelSuffixSumAndLabels(t *testing.T) {
	summary, chart, all := buildStageFunnel([]rawStageGroup{
		{stageNum: 0, stageID: "", stopped: 2, churned: 1},
		{stageNum: 101, stageID: "101", stopped: 1, churned: 1},
		{stageNum: 105, stageID: "105", stopped: 2, churned: 1},
		{stageNum: 110, stageID: "110", stopped: 1, churned: 0},
		{stageNum: 0, stageID: "boss_1", stopped: 1, churned: 1},
	})
	if summary.TotalRoles != 7 || summary.NoStageRoles != 2 || summary.ProgressedRoles != 5 {
		t.Fatalf("unexpected stage summary: %+v", summary)
	}
	if summary.MaxStageLabel != "关卡 #110" {
		t.Fatalf("max stage label = %q, want 关卡 #110", summary.MaxStageLabel)
	}
	if len(chart) != 3 || len(all) != 4 {
		t.Fatalf("len(chart)=%d len(all)=%d, want 3/4", len(chart), len(all))
	}
	if all[0].StageLabel != "关卡 #101" || all[0].ReachedRoles != 4 || all[0].StoppedRoles != 1 || all[0].DropoffRate != 25 {
		t.Fatalf("unexpected stage 101: %+v", all[0])
	}
	if all[1].StageLabel != "关卡 #105" || all[1].ReachedRoles != 3 || all[1].StepPassRate != 75 {
		t.Fatalf("unexpected stage 105: %+v", all[1])
	}
	if all[2].StageLabel != "关卡 #110" || all[2].ReachedRoles != 1 || all[2].DropoffRate != 100 {
		t.Fatalf("unexpected stage 110: %+v", all[2])
	}
	if all[3].StageLabel != "关卡 #boss_1" || all[3].IsNumeric {
		t.Fatalf("unexpected non-numeric stage: %+v", all[3])
	}
}

func TestDisplayProfessionAndCSVExportHelpers(t *testing.T) {
	if got := displayProfessionName("", "忽略"); got != "未上报职业" {
		t.Fatalf("got %q", got)
	}
	if got := displayProfessionName("1", "战士"); got != "战士" {
		t.Fatalf("got %q", got)
	}
	if got := displayProfessionName("2", ""); got != "职业 #2" {
		t.Fatalf("got %q", got)
	}

	if got := sanitizeCSVText("=cmd|'/c calc'!A0"); !strings.HasPrefix(got, "'=") {
		t.Fatalf("formula injection not escaped: %q", got)
	}
	if got := sanitizeCSVText("关卡 #105"); got != "关卡 #105" {
		t.Fatalf("safe text altered: %q", got)
	}

	var buf bytes.Buffer
	err := WriteCSV(&buf, ExportCSVSpec{
		Filename: "test.csv",
		Headers:  []string{"关卡", "人数"},
		Rows:     [][]string{{"关卡 #105", "12"}},
	})
	if err != nil {
		t.Fatalf("WriteCSV failed: %v", err)
	}
	out := buf.Bytes()
	if !bytes.HasPrefix(out, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("missing UTF-8 BOM prefix")
	}
	if !strings.Contains(string(out[3:]), "关卡,人数\r\n关卡 #105,12\r\n") {
		t.Fatalf("unexpected CSV body: %q", string(out[3:]))
	}
}
