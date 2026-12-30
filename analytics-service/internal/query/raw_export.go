package query

import (
	"archive/zip"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"hitall.com/middle-platform/analytics-service/internal/ch"
)

const (
	RawTableRoles         = "v_roles"
	RawTableOrders        = "v_orders"
	RawTableDailyActivity = "v_daily_activity"
	RawTableServerOpen    = "v_server_open"

	DefaultRawExportMaxRows = 200000
	MaxRawExportDays        = 90
)

// ParseRawTable 校验明细底表导出白名单视图名。
func ParseRawTable(raw string) (string, error) {
	switch strings.TrimSpace(raw) {
	case RawTableRoles, RawTableOrders, RawTableDailyActivity, RawTableServerOpen:
		return strings.TrimSpace(raw), nil
	default:
		return "", badReq("table 仅支持 v_roles、v_orders、v_daily_activity 或 v_server_open")
	}
}

func ValidateRawDateSpan(startDate, endDate string) error {
	s, err1 := time.ParseInLocation("2006-01-02", startDate, ch.ShanghaiLoc)
	e, err2 := time.ParseInLocation("2006-01-02", endDate, ch.ShanghaiLoc)
	if err1 != nil || err2 != nil || e.Before(s) {
		return badReq("日期范围不合法")
	}
	days := int(e.Sub(s).Hours()/24) + 1
	if days > MaxRawExportDays {
		return badReq(fmt.Sprintf("明细导出单次最多支持 %d 天，请缩小日期范围", MaxRawExportDays))
	}
	return nil
}

type rawTableSpec struct {
	table      string
	fileName   string
	headers    []string
	selectCols string
	dateCol    string // 空表示不按日期过滤（如 v_server_open）
	hasChannel bool
	orderBy    string
	primaryKey string
	desc       string
}

func getRawTableSpec(table string) rawTableSpec {
	switch table {
	case RawTableRoles:
		return rawTableSpec{
			table:      RawTableRoles,
			fileName:   "roles.csv",
			headers:    []string{"env", "role_id", "open_id", "channel_app_id", "original_server_id", "current_server_id", "role_name", "profession_id", "last_stage_id", "created_at", "created_date", "last_active_at", "last_active_date", "max_role_level", "max_vip_level", "max_stage_num", "recharge_total_yuan"},
			selectCols: "env, role_id, open_id, channel_app_id, original_server_id, current_server_id, role_name, profession_id, last_stage_id, toString(created_at), toString(created_date), toString(last_active_at), toString(last_active_date), max_role_level, max_vip_level, max_stage_num, recharge_total_yuan",
			dateCol:    "created_date",
			hasChannel: true,
			orderBy:    "created_at DESC",
			primaryKey: "(env, role_id)",
			desc:       "角色宽表（1 行 = 1 角色，同时包含账号 open_id 与角色 role_id）",
		}
	case RawTableOrders:
		return rawTableSpec{
			table:      RawTableOrders,
			fileName:   "orders.csv",
			headers:    []string{"order_id", "env", "channel_app_id", "appid", "game_order_id", "platform_order_no", "open_id", "role_id", "original_server_id", "current_server_id", "product_id", "product_name", "order_amount_yuan", "paid_amount_yuan", "currency", "created_at", "paid_at", "paid_date"},
			selectCols: "order_id, env, channel_app_id, appid, game_order_id, platform_order_no, open_id, role_id, original_server_id, current_server_id, product_id, product_name, order_amount_yuan, paid_amount_yuan, currency, toString(created_at), toString(paid_at), toString(paid_date)",
			dateCol:    "paid_date",
			hasChannel: true,
			orderBy:    "paid_at DESC",
			primaryKey: "order_id",
			desc:       "成功充值订单明细（已去重、仅 payment_status=1 且 paid_at IS NOT NULL，金额单位元）",
		}
	case RawTableDailyActivity:
		return rawTableSpec{
			table:      RawTableDailyActivity,
			fileName:   "daily_activity.csv",
			headers:    []string{"env", "stat_date", "channel_app_id", "original_server_id", "open_id", "has_create", "has_effective_create", "has_login", "has_active", "login_count", "online_duration_sec", "online_minutes", "max_role_level", "max_stage_num", "active_role_count"},
			selectCols: "env, toString(stat_date), channel_app_id, original_server_id, open_id, has_create, has_effective_create, has_login, has_active, login_count, online_duration_sec, online_minutes, max_role_level, max_stage_num, active_role_count",
			dateCol:    "stat_date",
			hasChannel: true,
			orderBy:    "stat_date DESC",
			primaryKey: "(env, stat_date, channel_app_id, original_server_id, open_id)",
			desc:       "每日活跃汇总（按 日期 × 渠道 × 创角服 × 账号 open_id）",
		}
	default:
		return rawTableSpec{
			table:      RawTableServerOpen,
			fileName:   "server_open.csv",
			headers:    []string{"env", "region_id", "server_group_id", "server_id", "server_name", "server_open_type", "open_time", "open_date"},
			selectCols: "env, region_id, server_group_id, server_id, server_name, server_open_type, toString(open_time), toString(open_date)",
			dateCol:    "",
			hasChannel: false,
			orderBy:    "open_time DESC",
			primaryKey: "(env, region_id, server_group_id, server_id)",
			desc:       "开服记录与区服名称映射",
		}
	}
}

func (s *Service) buildRawSQL(f Filter, spec rawTableSpec, startDate, endDate string, maxRows int) (string, []any) {
	where := []string{"game_id = @game_id"}
	args := []any{clickhouse.Named("game_id", f.GameID)}
	if spec.dateCol != "" {
		where = append(where, spec.dateCol+" >= toDate(@start_date)", spec.dateCol+" <= toDate(@end_date)")
		args = append(args, clickhouse.Named("start_date", startDate), clickhouse.Named("end_date", endDate))
	}
	where, args = appendEnvFilter(where, args, "env", f.Env)
	if spec.hasChannel {
		where, args = appendInt64SliceFilter(where, args, "channel_app_id", "ch", f.ChannelAppIDs)
	}
	srvCol := "original_server_id"
	if spec.table == RawTableServerOpen {
		srvCol = "server_id"
		where = append(where, f.ScopeClause(""))
	} else {
		where = append(where, f.ScopeClause(srvCol))
	}
	where, args = f.appendServerFilter(where, args, srvCol)

	sqlText := fmt.Sprintf(
		"SELECT %s FROM %s.%s WHERE %s ORDER BY %s LIMIT %d",
		spec.selectCols, s.ch.Database(), spec.table, strings.Join(where, " AND "), spec.orderBy, maxRows+1,
	)
	return sqlText, args
}

// StreamRawTableCSV 流式导出指定语义视图的明细 CSV（UTF-8 BOM，防公式注入）。
func (s *Service) StreamRawTableCSV(ctx context.Context, w io.Writer, f Filter, table, startDate, endDate string, maxRows int) (int, bool, error) {
	spec := getRawTableSpec(table)
	if spec.dateCol != "" {
		if err := ValidateRawDateSpan(startDate, endDate); err != nil {
			return 0, false, err
		}
	}
	if maxRows <= 0 {
		maxRows = DefaultRawExportMaxRows
	}
	if _, err := w.Write([]byte("\xEF\xBB\xBF")); err != nil {
		return 0, false, err
	}
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(spec.headers); err != nil {
		return 0, false, err
	}

	sqlText, args := s.buildRawSQL(f, spec, startDate, endDate, maxRows)
	qCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()

	rows, err := s.ch.Conn().Query(qCtx, sqlText, args...)
	if err != nil {
		return 0, false, fmt.Errorf("查询明细底表 %s 失败: %w", table, err)
	}
	defer rows.Close()

	colCount := len(spec.headers)
	written := 0
	truncated := false
	for rows.Next() {
		if written >= maxRows {
			truncated = true
			break
		}
		record, err := scanRawRowToStrings(rows, table, colCount)
		if err != nil {
			return written, truncated, err
		}
		if err := cw.Write(record); err != nil {
			return written, truncated, err
		}
		written++
	}
	if err := rows.Err(); err != nil {
		return written, truncated, err
	}
	cw.Flush()
	return written, truncated, cw.Error()
}

func scanRawRowToStrings(rows interface{ Scan(...any) error }, table string, colCount int) ([]string, error) {
	switch table {
	case RawTableRoles:
		var env, roleID, openID, origSrv, currSrv, roleName, profID, stageID, createdAt, createdDate, lastAt, lastDate string
		var chID int64
		var lv, vip int32
		var stageNum int64
		var rev float64
		if err := rows.Scan(&env, &roleID, &openID, &chID, &origSrv, &currSrv, &roleName, &profID, &stageID, &createdAt, &createdDate, &lastAt, &lastDate, &lv, &vip, &stageNum, &rev); err != nil {
			return nil, err
		}
		return []string{
			sanitizeCSVText(env), sanitizeCSVText(roleID), sanitizeCSVText(openID), strconv.FormatInt(chID, 10),
			sanitizeCSVText(origSrv), sanitizeCSVText(currSrv), sanitizeCSVText(roleName), sanitizeCSVText(profID), sanitizeCSVText(stageID),
			createdAt, createdDate, lastAt, lastDate,
			strconv.FormatInt(int64(lv), 10), strconv.FormatInt(int64(vip), 10), strconv.FormatInt(stageNum, 10), fmt.Sprintf("%.2f", rev),
		}, nil

	case RawTableOrders:
		var orderID uint64
		var chID int64
		var env, appid, gOrder, pNo, openID, roleID, origSrv, currSrv, prodID, prodName, currency, createdAt, paidAt, paidDate string
		var ordAmt, paidAmt float64
		if err := rows.Scan(&orderID, &env, &chID, &appid, &gOrder, &pNo, &openID, &roleID, &origSrv, &currSrv, &prodID, &prodName, &ordAmt, &paidAmt, &currency, &createdAt, &paidAt, &paidDate); err != nil {
			return nil, err
		}
		return []string{
			strconv.FormatUint(orderID, 10), sanitizeCSVText(env), strconv.FormatInt(chID, 10), sanitizeCSVText(appid),
			sanitizeCSVText(gOrder), sanitizeCSVText(pNo), sanitizeCSVText(openID), sanitizeCSVText(roleID),
			sanitizeCSVText(origSrv), sanitizeCSVText(currSrv), sanitizeCSVText(prodID), sanitizeCSVText(prodName),
			fmt.Sprintf("%.2f", ordAmt), fmt.Sprintf("%.2f", paidAmt), sanitizeCSVText(currency), createdAt, paidAt, paidDate,
		}, nil

	case RawTableDailyActivity:
		var env, statDate, origSrv, openID string
		var chID int64
		var hc, hec, hl, ha uint8
		var loginCnt, durSec, roleCnt uint64
		var onlineMin float64
		var maxLv int32
		var maxStage int64
		if err := rows.Scan(&env, &statDate, &chID, &origSrv, &openID, &hc, &hec, &hl, &ha, &loginCnt, &durSec, &onlineMin, &maxLv, &maxStage, &roleCnt); err != nil {
			return nil, err
		}
		return []string{
			sanitizeCSVText(env), statDate, strconv.FormatInt(chID, 10), sanitizeCSVText(origSrv), sanitizeCSVText(openID),
			strconv.FormatUint(uint64(hc), 10), strconv.FormatUint(uint64(hec), 10), strconv.FormatUint(uint64(hl), 10), strconv.FormatUint(uint64(ha), 10),
			strconv.FormatUint(loginCnt, 10), strconv.FormatUint(durSec, 10), fmt.Sprintf("%.2f", onlineMin),
			strconv.FormatInt(int64(maxLv), 10), strconv.FormatInt(maxStage, 10), strconv.FormatUint(roleCnt, 10),
		}, nil

	default:
		var env, srvID, srvName, openTime, openDate string
		var regID, grpID int64
		var openType uint8
		if err := rows.Scan(&env, &regID, &grpID, &srvID, &srvName, &openType, &openTime, &openDate); err != nil {
			return nil, err
		}
		return []string{
			sanitizeCSVText(env), strconv.FormatInt(regID, 10), strconv.FormatInt(grpID, 10),
			sanitizeCSVText(srvID), sanitizeCSVText(srvName), strconv.FormatUint(uint64(openType), 10), openTime, openDate,
		}, nil
	}
}

type BundleExportStat struct {
	FileName  string
	Table     string
	Rows      int
	Truncated bool
	Limit     int
}

func buildDataGuideMarkdown(f Filter, gameName, startDate, endDate string, generatedAt time.Time, overview OverviewRow, d1Cell, d7Cell *RetentionCell, stats []BundleExportStat) string {
	var b strings.Builder
	envLabel := f.Env
	if envLabel == "" || envLabel == "all" {
		envLabel = "全部环境"
	}
	if gameName == "" {
		gameName = fmt.Sprintf("游戏 #%d", f.GameID)
	}
	fmtCell := func(c *RetentionCell) string {
		if c == nil || !c.Matured || c.Rate == nil {
			return "未到期 / 无数据"
		}
		return fmt.Sprintf("%.2f%% (%d/%d)", *c.Rate, c.Retained, c.Base)
	}

	b.WriteString("# 运营分析 AI-Ready 数据包说明（DATA_GUIDE）\n\n")
	b.WriteString("## 1. 导出范围与元数据\n")
	b.WriteString(fmt.Sprintf("- **游戏**：%s（`game_id=%d`）\n", gameName, f.GameID))
	b.WriteString(fmt.Sprintf("- **环境**：%s\n", envLabel))
	b.WriteString(fmt.Sprintf("- **日期范围**：`%s` 至 `%s`（时区：`Asia/Shanghai`）\n", startDate, endDate))
	if len(f.ChannelAppIDs) > 0 {
		b.WriteString(fmt.Sprintf("- **渠道包筛选**：`%v`\n", f.ChannelAppIDs))
	}
	if len(f.RegionIDs) > 0 {
		b.WriteString(fmt.Sprintf("- **大区筛选**：`%v`\n", f.RegionIDs))
	}
	if len(f.ServerGroupIDs) > 0 {
		b.WriteString(fmt.Sprintf("- **区服组筛选**：`%v`\n", f.ServerGroupIDs))
	}
	if len(f.ServerIDs) > 0 {
		b.WriteString(fmt.Sprintf("- **区服筛选**：`%s`\n", strings.Join(f.ServerIDs, ", ")))
	}
	if len(f.ServerRanges) > 0 {
		b.WriteString(fmt.Sprintf("- **区服区间筛选**：`%s`\n", strings.Join(f.ServerRanges, ", ")))
	}
	b.WriteString(fmt.Sprintf("- **导出时间**：`%s`\n\n", generatedAt.Format("2006-01-02 15:04:05")))

	b.WriteString("## 2. 后台标准 SQL 对账基准值（Ground Truth）\n")
	b.WriteString("> 在开始任何细分分析前，**请先用代码核对下列基准数字**。若你的汇总结果与此处不一致，先排查口径/过滤/截断问题，严禁估算或编造。\n\n")
	b.WriteString("| 指标 | 后台标准值 |\n| :--- | ---: |\n")
	b.WriteString(fmt.Sprintf("| 周期总充值 (元) | ¥%.2f |\n", float64(overview.RevenueCent)/100.0))
	b.WriteString(fmt.Sprintf("| 成功付费订单数 | %d |\n", overview.PaidOrders))
	b.WriteString(fmt.Sprintf("| 去重活跃账号 (DAU) | %d |\n", overview.DAU))
	b.WriteString(fmt.Sprintf("| 新增注册账号 (open_id 首创) | %d |\n", overview.NewReg))
	b.WriteString(fmt.Sprintf("| 新增角色数 | %d |\n", overview.NewRoles))
	b.WriteString(fmt.Sprintf("| 去重付费账号数 | %d |\n", overview.PayingUsers))
	b.WriteString(fmt.Sprintf("| 活跃付费率 | %.2f%% |\n", overview.PayRate))
	b.WriteString(fmt.Sprintf("| ARPU (元) | ¥%.2f |\n", overview.ARPU))
	b.WriteString(fmt.Sprintf("| ARPPU (元) | ¥%.2f |\n", overview.ARPPU))
	b.WriteString(fmt.Sprintf("| 新用户付费率 | %.2f%% |\n", overview.NewRegPayRate))
	b.WriteString(fmt.Sprintf("| 新用户 ARPU (元) | ¥%.2f |\n", overview.NewRegARPU))
	b.WriteString(fmt.Sprintf("| 新用户 ARPPU (元) | ¥%.2f |\n", overview.NewRegARPPU))
	b.WriteString(fmt.Sprintf("| 10 分钟留存率 (D0>=600s) | %.2f%% (%d/%d) |\n", overview.Ret10mRate, overview.Ret10mUsers, overview.NewReg))
	b.WriteString(fmt.Sprintf("| 30 分钟留存率 (D0>=1800s) | %.2f%% (%d/%d) |\n", overview.Ret30mRate, overview.Ret30mUsers, overview.NewReg))
	b.WriteString(fmt.Sprintf("| 加权次日留存 (D1 / 账号) | %s |\n", fmtCell(d1Cell)))
	b.WriteString(fmt.Sprintf("| 加权 7 日留存 (D7 / 账号) | %s |\n\n", fmtCell(d7Cell)))

	b.WriteString("## 3. 文件清单与行数\n")
	b.WriteString("| 文件 | 对应语义视图 | 主键 | 导出行数 | 是否截断 |\n| :--- | :--- | :--- | ---: | :--- |\n")
	for _, st := range stats {
		sp := getRawTableSpec(st.Table)
		truncText := "否"
		if st.Truncated {
			truncText = fmt.Sprintf("是（上限 %d 行）", st.Limit)
		}
		b.WriteString(fmt.Sprintf("| `%s` | `%s` | `%s` | %d | %s |\n", st.FileName, st.Table, sp.primaryKey, st.Rows, truncText))
	}
	b.WriteString("\n## 4. 字段字典\n")
	for _, tbl := range []string{RawTableRoles, RawTableOrders, RawTableDailyActivity, RawTableServerOpen} {
		sp := getRawTableSpec(tbl)
		b.WriteString(fmt.Sprintf("### `%s`（%s）\n", sp.fileName, sp.desc))
		b.WriteString(fmt.Sprintf("- **表头**：`%s`\n\n", strings.Join(sp.headers, "`, `")))
	}
	b.WriteString("## 5. 给外部 AI 的推荐校验提示\n")
	b.WriteString("```text\n")
	b.WriteString("请先阅读 DATA_GUIDE.md，并用 Python/Pandas 检查 orders.csv 的 paid_amount_yuan 求和、订单行数、\n")
	b.WriteString("以及 daily_activity.csv 的 open_id 去重数是否与第 2 节基准值一致；\n")
	b.WriteString("注意 roles.csv/orders.csv/daily_activity.csv 均为 UTF-8 BOM CSV，请用 encoding='utf-8-sig' 读取，\n")
	b.WriteString("并将 open_id、role_id、original_server_id、product_id 强制按字符串读取（dtype=str）避免精度丢失。\n")
	b.WriteString("```\n")
	return b.String()
}

// WriteAIBundleZip 打包 4 张明细底表 CSV + 含对账基准值的 DATA_GUIDE.md 为 ZIP。
func (s *Service) WriteAIBundleZip(ctx context.Context, w io.Writer, f Filter, startDate, endDate string) error {
	if err := ValidateRawDateSpan(startDate, endDate); err != nil {
		return err
	}

	var (
		sumRes   OverviewSummaryResult
		retRes   RetentionCohortResult
		firstErr error
		errOnce  sync.Once
		wg       sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		res, err := s.GetOverviewSummary(ctx, f, startDate, endDate)
		if err != nil {
			errOnce.Do(func() { firstErr = err })
			return
		}
		sumRes = res
	}()
	go func() {
		defer wg.Done()
		res, err := s.GetRetentionCohortWithOptions(ctx, f, startDate, endDate, CohortNewReg, EntityOpenID, RetentionActive)
		if err != nil {
			errOnce.Do(func() { firstErr = err })
			return
		}
		retRes = res
	}()
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}

	var d1, d7 *RetentionCell
	for i := range retRes.Summary.Cells {
		if retRes.Summary.Cells[i].Day == 1 {
			d1 = &retRes.Summary.Cells[i]
		} else if retRes.Summary.Cells[i].Day == 7 {
			d7 = &retRes.Summary.Cells[i]
		}
	}

	zw := zip.NewWriter(w)
	targets := []struct {
		table string
		limit int
	}{
		{RawTableRoles, 50000},
		{RawTableOrders, 100000},
		{RawTableDailyActivity, 100000},
		{RawTableServerOpen, 10000},
	}

	stats := make([]BundleExportStat, 0, len(targets))
	for _, tgt := range targets {
		sp := getRawTableSpec(tgt.table)
		fw, err := zw.Create(sp.fileName)
		if err != nil {
			_ = zw.Close()
			return err
		}
		rows, truncated, err := s.StreamRawTableCSV(ctx, fw, f, tgt.table, startDate, endDate, tgt.limit)
		if err != nil {
			_ = zw.Close()
			return err
		}
		stats = append(stats, BundleExportStat{
			FileName:  sp.fileName,
			Table:     tgt.table,
			Rows:      rows,
			Truncated: truncated,
			Limit:     tgt.limit,
		})
	}

	gameName := ""
	if s.meta != nil {
		if g, ok := s.meta.Game(f.GameID); ok {
			gameName = g.Name
		}
	}
	guideContent := buildDataGuideMarkdown(f, gameName, startDate, endDate, s.nowShanghai(), sumRes.Current, d1, d7, stats)
	gw, err := zw.Create("DATA_GUIDE.md")
	if err != nil {
		_ = zw.Close()
		return err
	}
	if _, err := io.WriteString(gw, guideContent); err != nil {
		_ = zw.Close()
		return err
	}
	return zw.Close()
}
