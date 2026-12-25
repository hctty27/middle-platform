package query

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

const (
	ReportOverviewDaily       = "overview_daily"
	ReportRetentionCohort     = "retention_cohort"
	ReportRetentionPayBuckets = "retention_pay_buckets"
	ReportLTVCohort           = "ltv_cohort"
	ReportLTVPayBuckets       = "ltv_pay_buckets"
	ReportRevenueProducts     = "revenue_products"
	ReportChannelRevenue      = "channel_revenue"
	ReportMonthlyRevenue      = "monthly_revenue"
	ReportBehaviorLevels      = "behavior_levels"
	ReportBehaviorStages      = "behavior_stages"
	ReportBehaviorProfessions = "behavior_professions"
)

// ParseExportReport 校验并规范化服务端 CSV 导出报表枚举。
func ParseExportReport(raw string) (string, error) {
	switch strings.TrimSpace(raw) {
	case ReportOverviewDaily,
		ReportRetentionCohort,
		ReportRetentionPayBuckets,
		ReportLTVCohort,
		ReportLTVPayBuckets,
		ReportRevenueProducts,
		ReportChannelRevenue,
		ReportMonthlyRevenue,
		ReportBehaviorLevels,
		ReportBehaviorStages,
		ReportBehaviorProfessions:
		return strings.TrimSpace(raw), nil
	default:
		return "", badReq("不支持的 export report 类型")
	}
}

type ExportParams struct {
	Report        string
	StartDate     string
	EndDate       string
	CohortType    string
	EntityType    string
	RetentionType string
	Granularity   string
	StartMonth    string
	EndMonth      string
	MonthList     []string
	Scope         string
	ChurnDays     int
	BucketSize    int32
	Search        string
}

type ExportCSVSpec struct {
	Filename string
	Headers  []string
	Rows     [][]string
}

// sanitizeCSVText 防范 Excel CSV 公式注入（仅用于来自外部/名称的文本列）。
func sanitizeCSVText(s string) string {
	if s == "" {
		return ""
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	default:
		return s
	}
}

func fmtYuanFromCent(cent uint64) string {
	return fmt.Sprintf("%.2f", float64(cent)/100.0)
}

func fmtFloat2(v float64) string {
	return fmt.Sprintf("%.2f", round2(v))
}

func fmtUint(v uint64) string {
	return strconv.FormatUint(v, 10)
}

// WriteCSV 输出带 UTF-8 BOM 的 RFC 4180 CSV（CRLF 换行，兼容 Excel 中文）。
func WriteCSV(w io.Writer, spec ExportCSVSpec) error {
	if _, err := w.Write([]byte("\xEF\xBB\xBF")); err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(spec.Headers); err != nil {
		return err
	}
	for _, row := range spec.Rows {
		if err := cw.Write(row); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// BuildExportCSV 复用现有 query.Service 构造全量导出数据（单一指标口径）。
func (s *Service) BuildExportCSV(ctx context.Context, f Filter, p ExportParams) (ExportCSVSpec, error) {
	stamp := s.nowShanghai().In(time.FixedZone("CST", 8*3600)).Format("20060102_150405")

	switch p.Report {
	case ReportOverviewDaily:
		et := normalizeOverviewEntityType(p.EntityType)
		data, err := s.GetOverviewDailyWithOptions(ctx, f, p.StartDate, p.EndDate, et)
		if err != nil {
			return ExportCSVSpec{}, err
		}
		entityLabel := "账号"
		if et == EntityRoleID {
			entityLabel = "角色"
		}
		headers := []string{
			"日期", "活跃" + entityLabel + "数(DAU)", "新增" + entityLabel, "去新活跃", "滚服新增", "滚服活跃", "新增角色数",
			"有效创角数", "有效创角率(%)", "充值金额(元)", "付费订单数", "付费" + entityLabel + "数",
			"新增付费" + entityLabel + "数", "新户首日付费" + entityLabel + "数", "新户首日充值(元)", "去新付费(元)", "新户付费率(%)", "新户ARPU(元)", "新户ARPPU(元)", "10分钟留存率(%)", "30分钟留存率(%)",
			"付费率(%)", "ARPU(元)", "ARPPU(元)", "PCU", "ACU", "人均在线(分钟)",
		}
		appendRow := func(r OverviewRow) []string {
			return []string{
				r.StatDate, fmtUint(r.DAU), fmtUint(r.NewReg), fmtUint(r.OldActive), fmtUint(r.RollingReg), fmtUint(r.RollingDAU), fmtUint(r.NewRoles),
				fmtUint(r.EffectiveCreate), fmtFloat2(r.EffectiveCreateRate), fmtYuanFromCent(r.RevenueCent), fmtUint(r.PaidOrders), fmtUint(r.PayingUsers),
				fmtUint(r.NewPayingUsers), fmtUint(r.NewRegPayingUsers), fmtYuanFromCent(r.NewRegRevenueCent), fmtYuanFromCent(r.OldRevenueCent), fmtFloat2(r.NewRegPayRate), fmtFloat2(r.NewRegARPU), fmtFloat2(r.NewRegARPPU), fmtFloat2(r.Ret10mRate), fmtFloat2(r.Ret30mRate),
				fmtFloat2(r.PayRate), fmtFloat2(r.ARPU), fmtFloat2(r.ARPPU), fmtUint(r.PCU), fmtUint(r.ACU), fmtFloat2(r.AvgOnlineMinutes),
			}
		}
		rows := make([][]string, 0, len(data.Rows)+1)
		sum := data.Summary
		sum.StatDate = "合计(精确去重)"
		rows = append(rows, appendRow(sum))
		for _, r := range data.Rows {
			rows = append(rows, appendRow(r))
		}
		return ExportCSVSpec{
			Filename: fmt.Sprintf("overview_daily_%s_g%d_%s_%s_%s.csv", et, f.GameID, p.StartDate, p.EndDate, stamp),
			Headers:  headers,
			Rows:     rows,
		}, nil

	case ReportRetentionCohort:
		et := p.EntityType
		if et == "" {
			et = EntityOpenID
		}
		rt := p.RetentionType
		if rt == "" {
			rt = RetentionActive
		}
		data, err := s.GetRetentionCohortWithOptions(ctx, f, p.StartDate, p.EndDate, p.CohortType, et, rt)
		if err != nil {
			return ExportCSVSpec{}, err
		}
		headers := []string{"分群日期", "分群规模"}
		for _, d := range data.Horizons {
			headers = append(headers, fmt.Sprintf("D%d留存率(%%)", d), fmt.Sprintf("D%d留存/基数", d))
		}
		buildRow := func(r RetentionCohortRow, label string) []string {
			row := []string{label, fmtUint(r.CohortSize)}
			for _, c := range r.Cells {
				if c.Matured && c.Rate != nil {
					row = append(row, fmtFloat2(*c.Rate), fmt.Sprintf("%d/%d", c.Retained, c.Base))
				} else {
					row = append(row, "", "未到期")
				}
			}
			return row
		}
		rows := make([][]string, 0, len(data.Rows)+1)
		rows = append(rows, buildRow(data.Summary, "加权汇总"))
		for _, r := range data.Rows {
			rows = append(rows, buildRow(r, r.CohortDate))
		}
		return ExportCSVSpec{
			Filename: fmt.Sprintf("retention_%s_%s_%s_g%d_%s_%s_%s.csv", p.CohortType, data.EntityType, data.RetentionType, f.GameID, p.StartDate, p.EndDate, stamp),
			Headers:  headers,
			Rows:     rows,
		}, nil

	case ReportRetentionPayBuckets:
		et := p.EntityType
		if et == "" {
			et = EntityOpenID
		}
		rt := p.RetentionType
		if rt == "" {
			rt = RetentionActive
		}
		data, err := s.GetRetentionByPayBucket(ctx, f, p.StartDate, p.EndDate, p.CohortType, et, rt)
		if err != nil {
			return ExportCSVSpec{}, err
		}
		headers := []string{"D0付费区间", "分群规模", "人数占比(%)"}
		for _, d := range data.Horizons {
			headers = append(headers, fmt.Sprintf("D%d留存率(%%)", d), fmt.Sprintf("D%d留存/基数", d))
		}
		buildBucketRow := func(r RetentionPayBucketRow) []string {
			row := []string{r.BucketLabel, fmtUint(r.CohortSize), fmtFloat2(r.SharePct)}
			for _, c := range r.Cells {
				if c.Matured && c.Rate != nil {
					row = append(row, fmtFloat2(*c.Rate), fmt.Sprintf("%d/%d", c.Retained, c.Base))
				} else {
					row = append(row, "", "未到期")
				}
			}
			return row
		}
		rows := make([][]string, 0, len(data.Rows)+1)
		rows = append(rows, buildBucketRow(data.Summary))
		for _, r := range data.Rows {
			rows = append(rows, buildBucketRow(r))
		}
		return ExportCSVSpec{
			Filename: fmt.Sprintf("retention_pay_buckets_%s_%s_g%d_%s_%s_%s.csv", et, rt, f.GameID, p.StartDate, p.EndDate, stamp),
			Headers:  headers,
			Rows:     rows,
		}, nil

	case ReportRevenueProducts:
		gran := p.Granularity
		if gran == "" {
			gran = ProductGranularitySummary
		}
		data, err := s.GetAllProductRevenue(ctx, f, p.StartDate, p.EndDate, gran, p.Search)
		if err != nil {
			return ExportCSVSpec{}, err
		}
		return productExportCSV(data, f.GameID, stamp), nil

	case ReportLTVCohort:
		et := normalizeOverviewEntityType(p.EntityType)
		data, err := s.GetLTVCohortWithOptions(ctx, f, p.StartDate, p.EndDate, p.CohortType, et)
		if err != nil {
			return ExportCSVSpec{}, err
		}
		entityLabel := "账号"
		if et == EntityRoleID {
			entityLabel = "角色"
		}
		headers := []string{"分群日期", "分群规模", "付费" + entityLabel + "数", "分群付费率(%)", "首日充值(元)"}
		for _, d := range data.Horizons {
			headers = append(headers, fmt.Sprintf("LTV%d(元)", d), fmt.Sprintf("LTV%d倍数", d))
		}
		headers = append(headers, "累计LTV(元)", "累计倍数", "累计充值(元)")
		fmtMul := func(m *float64) string {
			if m == nil {
				return ""
			}
			return fmtFloat2(*m) + "x"
		}
		buildRow := func(r LTVCohortRow, label string) []string {
			row := []string{label, fmtUint(r.CohortSize), fmtUint(r.PayingUsers), fmtFloat2(r.PayRate), fmtYuanFromCent(r.D0RevenueCent)}
			for _, c := range r.Cells {
				if c.Matured && c.LTVYuan != nil {
					row = append(row, fmtFloat2(*c.LTVYuan), fmtMul(c.Multiple))
				} else {
					row = append(row, "", "")
				}
			}
			totVal := ""
			if r.Total.LTVYuan != nil {
				totVal = fmtFloat2(*r.Total.LTVYuan)
			}
			row = append(row, totVal, fmtMul(r.Total.Multiple), fmtYuanFromCent(r.Total.RevenueCent))
			return row
		}
		rows := make([][]string, 0, len(data.Rows)+1)
		rows = append(rows, buildRow(data.Summary, "加权汇总"))
		for _, r := range data.Rows {
			rows = append(rows, buildRow(r, r.CohortDate))
		}
		return ExportCSVSpec{
			Filename: fmt.Sprintf("ltv_%s_%s_g%d_%s_%s_%s.csv", p.CohortType, et, f.GameID, p.StartDate, p.EndDate, stamp),
			Headers:  headers,
			Rows:     rows,
		}, nil

	case ReportLTVPayBuckets:
		et := normalizeOverviewEntityType(p.EntityType)
		data, err := s.GetLTVByPayBucket(ctx, f, p.StartDate, p.EndDate, p.CohortType, et)
		if err != nil {
			return ExportCSVSpec{}, err
		}
		headers := []string{"D0付费区间", "分群规模", "人数占比(%)", "首日充值(元)"}
		for _, d := range data.Horizons {
			headers = append(headers, fmt.Sprintf("LTV%d(元)", d), fmt.Sprintf("LTV%d倍数", d))
		}
		headers = append(headers, "累计LTV(元)", "累计倍数", "累计充值(元)")
		fmtMul := func(m *float64) string {
			if m == nil {
				return ""
			}
			return fmtFloat2(*m) + "x"
		}
		buildBucketRow := func(r LTVPayBucketRow) []string {
			row := []string{r.BucketLabel, fmtUint(r.CohortSize), fmtFloat2(r.SharePct), fmtYuanFromCent(r.D0RevenueCent)}
			for _, c := range r.Cells {
				if c.Matured && c.LTVYuan != nil {
					row = append(row, fmtFloat2(*c.LTVYuan), fmtMul(c.Multiple))
				} else {
					row = append(row, "", "")
				}
			}
			totVal := ""
			if r.Total.LTVYuan != nil {
				totVal = fmtFloat2(*r.Total.LTVYuan)
			}
			row = append(row, totVal, fmtMul(r.Total.Multiple), fmtYuanFromCent(r.Total.RevenueCent))
			return row
		}
		rows := make([][]string, 0, len(data.Rows)+1)
		rows = append(rows, buildBucketRow(data.Summary))
		for _, r := range data.Rows {
			rows = append(rows, buildBucketRow(r))
		}
		return ExportCSVSpec{
			Filename: fmt.Sprintf("ltv_pay_buckets_%s_%s_g%d_%s_%s_%s.csv", p.CohortType, et, f.GameID, p.StartDate, p.EndDate, stamp),
			Headers:  headers,
			Rows:     rows,
		}, nil

	case ReportChannelRevenue:
		data, err := s.GetChannelRevenue(ctx, f, p.StartDate, p.EndDate)
		if err != nil {
			return ExportCSVSpec{}, err
		}
		headers := []string{
			"渠道包ID", "渠道包编码", "渠道包名称", "活跃账号数(DAU)", "新增注册",
			"滚服新增", "充值金额(元)", "营收占比(%)", "付费订单数", "付费账号数",
			"新增付费账号数", "新注付费账号数", "新注付费率(%)",
			"付费率(%)", "ARPU(元)", "ARPPU(元)",
		}
		rows := make([][]string, 0, len(data.Rows)+1)
		sum := data.Summary
		rows = append(rows, []string{
			"ALL", "", "全部渠道汇总(精确去重)", fmtUint(sum.DAU), fmtUint(sum.NewReg),
			fmtUint(sum.RollingReg), fmtYuanFromCent(sum.RevenueCent), "100.00", fmtUint(sum.PaidOrders), fmtUint(sum.PayingUsers),
			fmtUint(sum.NewPayingUsers), fmtUint(sum.NewRegPayingUsers), fmtFloat2(sum.NewRegPayRate),
			fmtFloat2(sum.PayRate), fmtFloat2(sum.ARPU), fmtFloat2(sum.ARPPU),
		})
		for _, r := range data.Rows {
			rows = append(rows, []string{
				strconv.FormatInt(r.ChannelAppID, 10), sanitizeCSVText(r.ChannelAppCode), sanitizeCSVText(r.ChannelAppName),
				fmtUint(r.DAU), fmtUint(r.NewReg), fmtUint(r.RollingReg), fmtYuanFromCent(r.RevenueCent),
				fmtFloat2(r.RevenueShare), fmtUint(r.PaidOrders), fmtUint(r.PayingUsers),
				fmtUint(r.NewPayingUsers), fmtUint(r.NewRegPayingUsers), fmtFloat2(r.NewRegPayRate),
				fmtFloat2(r.PayRate), fmtFloat2(r.ARPU), fmtFloat2(r.ARPPU),
			})
		}
		return ExportCSVSpec{
			Filename: fmt.Sprintf("channel_revenue_g%d_%s_%s_%s.csv", f.GameID, p.StartDate, p.EndDate, stamp),
			Headers:  headers,
			Rows:     rows,
		}, nil

	case ReportMonthlyRevenue:
		data, err := s.GetMonthlyRevenue(ctx, f, p.StartMonth, p.EndMonth, p.StartDate, p.EndDate, p.MonthList)
		if err != nil {
			return ExportCSVSpec{}, err
		}
		headers := []string{
			"月份", "渠道包ID", "渠道包编码", "渠道包名称", "活跃账号数(DAU)", "新增注册",
			"充值金额(元)", "月营收占比(%)", "付费订单数", "付费账号数",
			"付费率(%)", "ARPU(元)", "ARPPU(元)",
		}
		rows := make([][]string, 0, len(data.MonthlyTotals)+len(data.Rows))
		for _, t := range data.MonthlyTotals {
			rows = append(rows, []string{
				t.Month, "ALL", "", "月度汇总(精确去重)", fmtUint(t.DAU), fmtUint(t.NewReg),
				fmtYuanFromCent(t.RevenueCent), "100.00", fmtUint(t.PaidOrders), fmtUint(t.PayingUsers),
				fmtFloat2(t.PayRate), fmtFloat2(t.ARPU), fmtFloat2(t.ARPPU),
			})
		}
		for _, r := range data.Rows {
			rows = append(rows, []string{
				r.Month, strconv.FormatInt(r.ChannelAppID, 10), sanitizeCSVText(r.ChannelAppCode), sanitizeCSVText(r.ChannelAppName),
				fmtUint(r.DAU), fmtUint(r.NewReg), fmtYuanFromCent(r.RevenueCent), fmtFloat2(r.RevenueShare),
				fmtUint(r.PaidOrders), fmtUint(r.PayingUsers), fmtFloat2(r.PayRate), fmtFloat2(r.ARPU), fmtFloat2(r.ARPPU),
			})
		}
		return ExportCSVSpec{
			Filename: fmt.Sprintf("monthly_revenue_g%d_%s_%s_%s.csv", f.GameID, p.StartMonth, p.EndMonth, stamp),
			Headers:  headers,
			Rows:     rows,
		}, nil

	case ReportBehaviorLevels:
		summary, allRows, err := s.queryAllLevelBuckets(ctx, f, p.StartDate, p.EndDate, p.Scope, p.ChurnDays, p.BucketSize)
		if err != nil {
			return ExportCSVSpec{}, err
		}
		headers := []string{
			"等级段", "最小等级", "最大等级", "角色数", "角色占比(%)", "仍活跃角色数",
			fmt.Sprintf("流失角色数(%d天未活)", p.ChurnDays), "段内流失率(%)", "占总流失比(%)",
			"付费角色数", "付费角色占比(%)",
		}
		rows := make([][]string, 0, len(allRows)+1)
		rows = append(rows, []string{
			"合计", "", strconv.Itoa(int(summary.MaxLevel)), fmtUint(summary.TotalRoles), "100.00",
			fmtUint(summary.ActiveRoles), fmtUint(summary.ChurnedRoles), fmtFloat2(summary.OverallChurnRate), "100.00",
			"", "",
		})
		for _, r := range allRows {
			rows = append(rows, []string{
				sanitizeCSVText(r.BucketLabel), strconv.Itoa(int(r.MinLevel)), strconv.Itoa(int(r.MaxLevel)),
				fmtUint(r.RoleCount), fmtFloat2(r.RoleShare), fmtUint(r.ActiveRoles),
				fmtUint(r.ChurnedRoles), fmtFloat2(r.ChurnRate), fmtFloat2(r.ChurnShare),
				fmtUint(r.PayingRoles), fmtFloat2(r.PayingShare),
			})
		}
		return ExportCSVSpec{
			Filename: fmt.Sprintf("behavior_levels_g%d_%s_%s_%s.csv", f.GameID, p.StartDate, p.EndDate, stamp),
			Headers:  headers,
			Rows:     rows,
		}, nil

	case ReportBehaviorStages:
		summary, _, allRows, err := s.queryAllStageRows(ctx, f, p.StartDate, p.EndDate, p.Scope, p.ChurnDays, p.Search)
		if err != nil {
			return ExportCSVSpec{}, err
		}
		headers := []string{
			"关卡ID", "关卡名称", "是否数值关", "到达角色数", "停留角色数",
			"总体到达率(%)", "单关通过率(%)", "本关滞留率(%)",
			fmt.Sprintf("停留流失数(%d天未活)", p.ChurnDays), "停留流失率(%)",
		}
		rows := make([][]string, 0, len(allRows)+1)
		rows = append(rows, []string{
			"__summary__", fmt.Sprintf("口径总角色数=%d / 未通关=%d", summary.TotalRoles, summary.NoStageRoles),
			"", fmtUint(summary.ProgressedRoles), fmtUint(summary.NoStageRoles),
			fmtFloat2(summary.ProgressRate), "", "", "", "",
		})
		for _, r := range allRows {
			isNum := "否"
			if r.IsNumeric {
				isNum = "是"
			}
			rows = append(rows, []string{
				sanitizeCSVText(r.StageID), sanitizeCSVText(r.StageLabel), isNum,
				fmtUint(r.ReachedRoles), fmtUint(r.StoppedRoles), fmtFloat2(r.ReachRate),
				fmtFloat2(r.StepPassRate), fmtFloat2(r.DropoffRate), fmtUint(r.ChurnedRoles), fmtFloat2(r.ChurnRate),
			})
		}
		return ExportCSVSpec{
			Filename: fmt.Sprintf("behavior_stages_g%d_%s_%s_%s.csv", f.GameID, p.StartDate, p.EndDate, stamp),
			Headers:  headers,
			Rows:     rows,
		}, nil

	case ReportBehaviorProfessions:
		data, err := s.GetProfessionStats(ctx, f, p.StartDate, p.EndDate, p.Scope, p.ChurnDays)
		if err != nil {
			return ExportCSVSpec{}, err
		}
		headers := []string{
			"职业ID", "职业名称", "角色数", "角色占比(%)", "仍活跃角色数",
			fmt.Sprintf("流失角色数(%d天未活)", p.ChurnDays), "流失率(%)", "平均等级",
			"付费角色数", "角色付费率(%)", "充值金额(元)", "营收占比(%)", "付费订单数",
			"ARPU(元)", "ARPPU(元)",
		}
		rows := make([][]string, 0, len(data.Rows)+1)
		sum := data.Summary
		rows = append(rows, []string{
			"ALL", "全部职业汇总", fmtUint(sum.RoleCount), fmtFloat2(sum.RoleShare), fmtUint(sum.ActiveRoles),
			fmtUint(sum.ChurnedRoles), fmtFloat2(sum.ChurnRate), fmtFloat2(sum.AvgLevel),
			fmtUint(sum.PayingRoles), fmtFloat2(sum.PayRate), fmtYuanFromCent(sum.RevenueCent), fmtFloat2(sum.RevenueShare),
			fmtUint(sum.PaidOrders), fmtFloat2(sum.ARPU), fmtFloat2(sum.ARPPU),
		})
		for _, r := range data.Rows {
			rows = append(rows, []string{
				sanitizeCSVText(r.ProfessionID), sanitizeCSVText(r.ProfessionName),
				fmtUint(r.RoleCount), fmtFloat2(r.RoleShare), fmtUint(r.ActiveRoles),
				fmtUint(r.ChurnedRoles), fmtFloat2(r.ChurnRate), fmtFloat2(r.AvgLevel),
				fmtUint(r.PayingRoles), fmtFloat2(r.PayRate), fmtYuanFromCent(r.RevenueCent), fmtFloat2(r.RevenueShare),
				fmtUint(r.PaidOrders), fmtFloat2(r.ARPU), fmtFloat2(r.ARPPU),
			})
		}
		return ExportCSVSpec{
			Filename: fmt.Sprintf("behavior_professions_g%d_%s_%s_%s.csv", f.GameID, p.StartDate, p.EndDate, stamp),
			Headers:  headers,
			Rows:     rows,
		}, nil

	default:
		return ExportCSVSpec{}, badReq("不支持的 export report 类型")
	}
}

func productExportCSV(data ProductRevenueResult, gameID int64, stamp string) ExportCSVSpec {
	gran := data.Granularity
	headers := []string{"商品ID", "商品名称", "订单次数", "次数占比(%)", "付费人数", "人数占比(%)", "人均次数", "充值金额(元)", "金额占比(%)", "均单(元)"}
	if gran == ProductGranularityDaily {
		headers = append([]string{"日期"}, headers...)
	}
	rows := make([][]string, 0, len(data.Rows)+1)
	sumRow := []string{
		"ALL", data.Summary.ProductName, fmtUint(data.Summary.PaidOrders), "100.00",
		fmtUint(data.Summary.PayingUsers), "100.00", fmtFloat2(data.Summary.OrdersPerPayer),
		fmtYuanFromCent(data.Summary.RevenueCent), "100.00", fmtFloat2(data.Summary.AvgOrderYuan),
	}
	if gran == ProductGranularityDaily {
		sumRow = append([]string{"全盘汇总"}, sumRow...)
	}
	rows = append(rows, sumRow)
	for _, r := range data.Rows {
		row := []string{
			sanitizeCSVText(r.ProductID), sanitizeCSVText(r.ProductName), fmtUint(r.PaidOrders), fmtFloat2(r.OrderSharePct),
			fmtUint(r.PayingUsers), fmtFloat2(r.PayerSharePct), fmtFloat2(r.OrdersPerPayer),
			fmtYuanFromCent(r.RevenueCent), fmtFloat2(r.RevenueSharePct), fmtFloat2(r.AvgOrderYuan),
		}
		if gran == ProductGranularityDaily {
			row = append([]string{r.StatDate}, row...)
		}
		rows = append(rows, row)
	}
	return ExportCSVSpec{
		Filename: fmt.Sprintf("revenue_products_%s_g%d_%s_%s_%s.csv", gran, gameID, data.StartDate, data.EndDate, stamp),
		Headers:  headers,
		Rows:     rows,
	}
}
