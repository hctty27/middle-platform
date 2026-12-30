package monitor

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/meta"
	"hitall.com/middle-platform/analytics-service/internal/query"
	"hitall.com/middle-platform/analytics-service/internal/sqlguard"
)

type Evaluator struct {
	ch      *ch.Client
	query   *query.Service
	meta    *meta.Cache
	sqlExec sqlguard.SQLExecutor
}

func NewEvaluator(chClient *ch.Client, querySvc *query.Service, metaCache *meta.Cache, sqlExec sqlguard.SQLExecutor) *Evaluator {
	return &Evaluator{
		ch:      chClient,
		query:   querySvc,
		meta:    metaCache,
		sqlExec: sqlExec,
	}
}

func (e *Evaluator) AllowedViews() []string {
	type viewsProvider interface{ AllowedViews() []string }
	if vp, ok := e.sqlExec.(viewsProvider); ok {
		return vp.AllowedViews()
	}
	return append([]string(nil), sqlguard.AllowedViews...)
}

func (e *Evaluator) Evaluate(ctx context.Context, r MonitorRule, now time.Time) (EvalOutput, error) {
	if err := r.ValidateNode(e.meta); err != nil {
		return EvalOutput{}, err
	}
	started := time.Now()
	nowSH := now.In(ch.ShanghaiLoc)
	var out EvalOutput
	var err error
	if r.RuleType == RuleTypeSemanticSQL {
		out, err = e.evalSemanticSQL(ctx, r, nowSH)
	} else {
		switch r.TemplateCode {
		case TplBurstRegistration:
			out, err = e.evalBurstRegistration(ctx, r, nowSH)
		case TplOnlineZeroOrDrop:
			out, err = e.evalOnlineZeroOrDrop(ctx, r, nowSH)
		case TplRevenueStallOrDrop:
			out, err = e.evalRevenueStallOrDrop(ctx, r, nowSH)
		case TplBigOrder:
			out, err = e.evalBigOrder(ctx, r, nowSH)
		case TplIngestHealth:
			out, err = e.evalIngestHealth(ctx, r, nowSH)
		case TplDailyDigest:
			out, err = e.evalDailyDigest(ctx, r, nowSH)
		default:
			err = badReq(fmt.Sprintf("未知监控模板: %q", r.TemplateCode))
		}
	}
	out.DurationMs = time.Since(started).Milliseconds()
	if err != nil {
		return out, err
	}
	out.Triggered = Compare(out.MetricValue, r.Comparator, r.Threshold)
	return out, nil
}

func (e *Evaluator) Preview(ctx context.Context, r MonitorRule, now time.Time) (PreviewResult, error) {
	out, err := e.Evaluate(ctx, r, now)
	if err != nil {
		return PreviewResult{}, err
	}
	res := PreviewResult{EvalOutput: out}
	nowSH := now.In(ch.ShanghaiLoc)
	if r.RuleType == RuleTypeTemplate {
		slots, hits, peak, note, ok, bErr := e.backtest24h(ctx, r, nowSH)
		if bErr != nil {
			res.BacktestNote = "24h 回测跳过: " + bErr.Error()
		} else if ok {
			res.BacktestSupported = true
			res.Backtest24hSlots = slots
			res.Backtest24hHits = hits
			res.Backtest24hPeak = peak
			res.BacktestNote = note
		}
	}
	return res, nil
}

// 在线快照自带大区和服组；订单和角色事件按环境及渠道包限定范围。明细、对比窗口与回测共用此条件。
func baseRuleClauses(r MonitorRule, cache *meta.Cache, serverCol string) ([]string, []any) {
	clauses := []string{"game_id = @game_id"}
	args := []any{clickhouse.Named("game_id", r.GameID)}
	f := query.Filter{GameID: r.GameID, Env: r.Env, Scope: r.DataScope(), Bindings: cache.Bindings(r.GameID), ServerIDs: r.ServerIDs}
	if f.Scope.Restricted() {
		clauses = append(clauses, f.ScopeClause(serverCol))
	}
	switch r.Env {
	case "": // 旧规则不限制环境
	case "all":
		clauses = append(clauses, "env IN ('prod', 'test')")
	default:
		clauses = append(clauses, "env = @env")
		args = append(args, clickhouse.Named("env", r.Env))
	}
	if serverCol == "" {
		serverCol = "server_id"
	} else if len(r.ChannelAppIDs) > 0 {
		clauses = append(clauses, "channel_app_id IN @ch_ids")
		args = append(args, clickhouse.Named("ch_ids", r.ChannelAppIDs))
	}
	if len(r.ServerIDs) > 0 {
		clauses = append(clauses, f.ServerClause(serverCol))
	}
	return clauses, args
}

func (e *Evaluator) evalBurstRegistration(ctx context.Context, r MonitorRule, nowSH time.Time) (EvalOutput, error) {
	winMin := cfgInt(r.Config, "window_minutes", 5, 1, 120)
	mode := cfgString(r.Config, "entity_mode", "role_create")
	startTS := nowSH.Add(-time.Duration(winMin) * time.Minute).Format("2006-01-02 15:04:05")
	endTS := nowSH.Format("2006-01-02 15:04:05")

	clauses, args := baseRuleClauses(r, e.meta, "original_server_id")
	clauses = append(clauses, "event_type = 'role_create'", "event_time >= @start_ts", "event_time <= @end_ts")
	args = append(args, clickhouse.Named("start_ts", startTS), clickhouse.Named("end_ts", endTS))
	where := strings.Join(clauses, " AND ")

	metricExpr := "count()"
	label := "创角次数"
	if mode == "unique_open_id" {
		metricExpr = "uniqExactIf(open_id, open_id != '')"
		label = "去重账号数"
	}
	var cnt uint64
	q := fmt.Sprintf("SELECT %s FROM %s.dwd_role_event WHERE %s", metricExpr, e.ch.Database(), where)
	if err := e.ch.Conn().QueryRow(ctx, q, args...).Scan(&cnt); err != nil {
		return EvalOutput{}, err
	}

	details := make([]map[string]any, 0, 5)
	if cnt > 0 {
		dq := fmt.Sprintf(`
			SELECT env, original_server_id, channel_app_id, ip, count() AS cnt, uniqExact(open_id) AS open_ids
			FROM %s.dwd_role_event
			WHERE %s
			GROUP BY env, original_server_id, channel_app_id, ip
			ORDER BY cnt DESC
			LIMIT 5`, e.ch.Database(), where)
		if rows, err := e.ch.Conn().Query(ctx, dq, args...); err == nil {
			defer rows.Close()
			for rows.Next() {
				var env, srvID, ip string
				var chID int64
				var c, o uint64
				if err := rows.Scan(&env, &srvID, &chID, &ip, &c, &o); err == nil {
					chName := strconv.FormatInt(chID, 10)
					if e.meta != nil {
						if info, ok := e.meta.ChannelApp(chID); ok && info.Name != "" {
							chName = info.Name
						}
					}
					details = append(details, map[string]any{
						"env": env, "channel_app_id": chID, "server_id": srvID,
						"channel":  chName,
						"ip":       ip,
						"creates":  c,
						"open_ids": o,
					})
				}
			}
		}
	}

	summary := fmt.Sprintf("最近 %d 分钟%s为 %d（阈值 %s %.0f）", winMin, label, cnt, ComparatorLabel(r.Comparator), r.Threshold)
	return EvalOutput{
		MetricValue: float64(cnt),
		Unit:        "个",
		Summary:     summary,
		Details:     details,
	}, nil
}

func (e *Evaluator) evalOnlineZeroOrDrop(ctx context.Context, r MonitorRule, nowSH time.Time) (EvalOutput, error) {
	mode := cfgString(r.Config, "mode", "total_zero")
	compareMin := cfgInt(r.Config, "compare_minutes", 15, 5, 180)
	staleMin := cfgInt(r.Config, "stale_minutes", 15, 5, 180)
	clauses, args := baseRuleClauses(r, e.meta, "")
	where := strings.Join(clauses, " AND ")

	var latestTS time.Time
	latestQ := fmt.Sprintf("SELECT max(stat_time_5m) FROM %s.dwd_server_online FINAL WHERE %s", e.ch.Database(), where)
	if err := e.ch.Conn().QueryRow(ctx, latestQ, args...).Scan(&latestTS); err != nil {
		return EvalOutput{}, err
	}
	if latestTS.IsZero() || latestTS.Year() <= 1971 {
		if mode == "stale_minutes" {
			return EvalOutput{MetricValue: 999999, Unit: "分钟", Summary: "该范围内从未收到在线快照上报"}, nil
		}
		return EvalOutput{MetricValue: 0, Unit: "人", Summary: "该范围内暂无任何在线快照记录（视为 0）"}, nil
	}
	latestSH := latestTS.In(ch.ShanghaiLoc)
	ageMin := math.Max(0, nowSH.Sub(latestSH).Minutes())

	if mode == "stale_minutes" {
		return EvalOutput{
			MetricValue: math.Round(ageMin*10) / 10,
			Unit:        "分钟",
			Summary:     fmt.Sprintf("最新在线快照时间为 %s，距今 %.1f 分钟", latestSH.Format("01-02 15:04"), ageMin),
		}, nil
	}

	if mode == "total_zero" && ageMin > float64(staleMin) {
		return EvalOutput{
			MetricValue: 0,
			Unit:        "人",
			Summary:     fmt.Sprintf("已连续 %.0f 分钟无在线快照上报（最后快照 %s），按降 0 告警", ageMin, latestSH.Format("01-02 15:04")),
		}, nil
	}

	slotStr := latestSH.Format("2006-01-02 15:04:05")
	slotClauses := append(append([]string(nil), clauses...), "stat_time_5m = @slot")
	slotArgs := append(append([]any(nil), args...), clickhouse.Named("slot", slotStr))

	var totalOnline uint64
	var srvCount uint64
	var zeroServers uint64
	q := fmt.Sprintf(`
		SELECT
			sum(online_count),
			count(),
			countIf(online_count = 0)
		FROM %s.dwd_server_online FINAL
		WHERE %s`, e.ch.Database(), strings.Join(slotClauses, " AND "))
	if err := e.ch.Conn().QueryRow(ctx, q, slotArgs...).Scan(&totalOnline, &srvCount, &zeroServers); err != nil {
		return EvalOutput{}, err
	}

	details := make([]map[string]any, 0, 5)
	if mode == "any_server_zero" {
		dq := fmt.Sprintf(`
			SELECT env, region_id, server_group_id, server_id, server_name, toUInt64(online_count)
			FROM %s.dwd_server_online FINAL
			WHERE %s AND online_count = 0
			LIMIT 10`, e.ch.Database(), strings.Join(slotClauses, " AND "))
		if rows, err := e.ch.Conn().Query(ctx, dq, slotArgs...); err == nil {
			defer rows.Close()
			for rows.Next() {
				var id query.ServerIdentity
				var sname string
				var oc uint64
				if err := rows.Scan(&id.Env, &id.RegionID, &id.ServerGroupID, &id.ServerID, &sname, &oc); err == nil {
					details = append(details, map[string]any{"env": id.Env, "region_id": id.RegionID, "server_group_id": id.ServerGroupID, "server_id": id.ServerID, "server_key": id.Key(), "server_name": sname, "online_count": oc})
				}
			}
		}
		return EvalOutput{
			MetricValue: float64(zeroServers),
			Unit:        "服",
			Summary:     fmt.Sprintf("快照 %s：共 %d 个区服，其中 %d 个区服在线为 0（总在线 %d）", latestSH.Format("15:04"), srvCount, zeroServers, totalOnline),
			Details:     details,
		}, nil
	}

	if mode == "drop_pct_vs_prev" || mode == "drop_pct_vs_yesterday" {
		var cmpTime time.Time
		cmpLabel := ""
		if mode == "drop_pct_vs_prev" {
			cmpTime = latestSH.Add(-time.Duration(compareMin) * time.Minute)
			cmpLabel = fmt.Sprintf("前 %d 分钟", compareMin)
		} else {
			cmpTime = latestSH.AddDate(0, 0, -1)
			cmpLabel = "昨日同刻"
		}
		cmpArgs := append(append([]any(nil), args...),
			clickhouse.Named("cstart", cmpTime.Add(-5*time.Minute).Format("2006-01-02 15:04:05")),
			clickhouse.Named("cend", cmpTime.Add(5*time.Minute).Format("2006-01-02 15:04:05")))
		cmpClauses := append(append([]string(nil), clauses...), "stat_time_5m >= @cstart", "stat_time_5m <= @cend")
		var prevOnline uint64
		cmpQ := fmt.Sprintf(`
			SELECT ifNull(avg(slot_sum), 0)
			FROM (
				SELECT stat_time_5m, sum(online_count) AS slot_sum
				FROM %s.dwd_server_online FINAL
				WHERE %s
				GROUP BY stat_time_5m
			)`, e.ch.Database(), strings.Join(cmpClauses, " AND "))
		var prevFloat float64
		if err := e.ch.Conn().QueryRow(ctx, cmpQ, cmpArgs...).Scan(&prevFloat); err != nil {
			return EvalOutput{}, err
		}
		prevOnline = uint64(math.Round(prevFloat))
		dropPct := 0.0
		if prevFloat > 0 {
			dropPct = (prevFloat - float64(totalOnline)) / prevFloat * 100
			dropPct = math.Round(dropPct*100) / 100
		}
		return EvalOutput{
			MetricValue: dropPct,
			Unit:        "%",
			Summary:     fmt.Sprintf("快照 %s：当前在线 %d，对比%s（%d）变化 %.2f%%（正数为跌幅）", latestSH.Format("15:04"), totalOnline, cmpLabel, prevOnline, dropPct),
		}, nil
	}

	// default: total_zero
	dq := fmt.Sprintf(`
		SELECT env, region_id, server_group_id, server_id, server_name, toUInt64(online_count)
		FROM %s.dwd_server_online FINAL
		WHERE %s
		ORDER BY online_count DESC
		LIMIT 5`, e.ch.Database(), strings.Join(slotClauses, " AND "))
	if rows, err := e.ch.Conn().Query(ctx, dq, slotArgs...); err == nil {
		defer rows.Close()
		for rows.Next() {
			var id query.ServerIdentity
			var sname string
			var oc uint64
			if err := rows.Scan(&id.Env, &id.RegionID, &id.ServerGroupID, &id.ServerID, &sname, &oc); err == nil {
				details = append(details, map[string]any{"env": id.Env, "region_id": id.RegionID, "server_group_id": id.ServerGroupID, "server_id": id.ServerID, "server_key": id.Key(), "server_name": sname, "online_count": oc})
			}
		}
	}
	return EvalOutput{
		MetricValue: float64(totalOnline),
		Unit:        "人",
		Summary:     fmt.Sprintf("快照 %s（%d 服）：汇总在线 %d 人", latestSH.Format("15:04"), srvCount, totalOnline),
		Details:     details,
	}, nil
}

func (e *Evaluator) evalRevenueStallOrDrop(ctx context.Context, r MonitorRule, nowSH time.Time) (EvalOutput, error) {
	winMin := cfgInt(r.Config, "window_minutes", 60, 5, 1440)
	mode := cfgString(r.Config, "mode", "amount_yuan")
	endTS := nowSH
	startTS := nowSH.Add(-time.Duration(winMin) * time.Minute)

	sumWindow := func(s, ed time.Time) (float64, uint64, error) {
		clauses, args := baseRuleClauses(r, e.meta, "original_server_id")
		clauses = append(clauses, "payment_status = 1", "paid_at IS NOT NULL",
			"created_at >= toDateTime(@start_ts, 'Asia/Shanghai') - INTERVAL 30 DAY",
			"created_at <= toDateTime(@end_ts, 'Asia/Shanghai')",
			"assumeNotNull(paid_at) >= @start_ts", "assumeNotNull(paid_at) <= @end_ts")
		args = append(args,
			clickhouse.Named("start_ts", s.Format("2006-01-02 15:04:05")),
			clickhouse.Named("end_ts", ed.Format("2006-01-02 15:04:05")))
		q := fmt.Sprintf(`
			SELECT ifNull(sum(if(paid_amount_cent > 0, paid_amount_cent, amount_cent)), 0), count()
			FROM %s.dwd_game_order FINAL
			WHERE %s`, e.ch.Database(), strings.Join(clauses, " AND "))
		var cent, cnt uint64
		if err := e.ch.Conn().QueryRow(ctx, q, args...).Scan(&cent, &cnt); err != nil {
			return 0, 0, err
		}
		return math.Round(float64(cent)) / 100.0, cnt, nil
	}

	currYuan, currCnt, err := sumWindow(startTS, endTS)
	if err != nil {
		return EvalOutput{}, err
	}
	if mode == "drop_pct_vs_yesterday" {
		prevYuan, prevCnt, err := sumWindow(startTS.AddDate(0, 0, -1), endTS.AddDate(0, 0, -1))
		if err != nil {
			return EvalOutput{}, err
		}
		dropPct := 0.0
		if prevYuan > 0 {
			dropPct = math.Round((prevYuan-currYuan)/prevYuan*10000) / 100
		}
		return EvalOutput{
			MetricValue: dropPct,
			Unit:        "%",
			Summary:     fmt.Sprintf("近 %d 分钟实付 ¥%.2f（%d 单），较昨日同窗 ¥%.2f（%d 单）变化 %.2f%%（正数为跌幅）", winMin, currYuan, currCnt, prevYuan, prevCnt, dropPct),
		}, nil
	}
	return EvalOutput{
		MetricValue: currYuan,
		Unit:        "元",
		Summary:     fmt.Sprintf("最近 %d 分钟实付金额 ¥%.2f（%d 笔订单）", winMin, currYuan, currCnt),
	}, nil
}

func (e *Evaluator) evalBigOrder(ctx context.Context, r MonitorRule, nowSH time.Time) (EvalOutput, error) {
	winMin := cfgInt(r.Config, "window_minutes", 5, 1, 120)
	startTS := nowSH.Add(-time.Duration(winMin) * time.Minute).Format("2006-01-02 15:04:05")
	endTS := nowSH.Format("2006-01-02 15:04:05")
	clauses, args := baseRuleClauses(r, e.meta, "original_server_id")
	clauses = append(clauses, "payment_status = 1", "paid_at IS NOT NULL",
		"created_at >= toDateTime(@start_ts, 'Asia/Shanghai') - INTERVAL 30 DAY",
		"created_at <= toDateTime(@end_ts, 'Asia/Shanghai')",
		"assumeNotNull(paid_at) >= @start_ts", "assumeNotNull(paid_at) <= @end_ts")
	args = append(args, clickhouse.Named("start_ts", startTS), clickhouse.Named("end_ts", endTS))
	where := strings.Join(clauses, " AND ")

	q := fmt.Sprintf(`
		SELECT toString(order_id), env, channel_app_id, role_id, original_server_id, product_name,
		       round(if(paid_amount_cent > 0, paid_amount_cent, amount_cent) / 100.0, 2) AS amt
		FROM %s.dwd_game_order FINAL
		WHERE %s
		ORDER BY amt DESC
		LIMIT 5`, e.ch.Database(), where)
	rows, err := e.ch.Conn().Query(ctx, q, args...)
	if err != nil {
		return EvalOutput{}, err
	}
	defer rows.Close()

	var maxAmt float64
	details := make([]map[string]any, 0, 5)
	for rows.Next() {
		var oid, env, roleID, srvID, pname string
		var channel int64
		var amt float64
		if err := rows.Scan(&oid, &env, &channel, &roleID, &srvID, &pname, &amt); err != nil {
			return EvalOutput{}, err
		}
		if amt > maxAmt {
			maxAmt = amt
		}
		details = append(details, map[string]any{
			"order_id": oid,
			"env":      env, "channel_app_id": channel,
			"role_id":      roleID,
			"server_id":    srvID,
			"product_name": pname,
			"amount_yuan":  amt,
		})
	}
	if err := rows.Err(); err != nil {
		return EvalOutput{}, err
	}
	return EvalOutput{
		MetricValue: maxAmt,
		Unit:        "元",
		Summary:     fmt.Sprintf("最近 %d 分钟最大单笔充值 ¥%.2f（共列出 Top %d 笔）", winMin, maxAmt, len(details)),
		Details:     details,
	}, nil
}

func (e *Evaluator) evalIngestHealth(ctx context.Context, r MonitorRule, nowSH time.Time) (EvalOutput, error) {
	clauses, args := baseRuleClauses(r, e.meta, "original_server_id")
	q := fmt.Sprintf("SELECT max(event_time) FROM %s.dwd_role_event WHERE %s", e.ch.Database(), strings.Join(clauses, " AND "))
	var latest time.Time
	if err := e.ch.Conn().QueryRow(ctx, q, args...).Scan(&latest); err != nil {
		return EvalOutput{}, err
	}
	if latest.IsZero() || latest.Year() <= 1971 {
		return EvalOutput{
			MetricValue: 999999,
			Unit:        "分钟",
			Summary:     "该范围内未查询到任何角色行为上报事件",
		}, nil
	}
	lagMin := math.Max(0, nowSH.Sub(latest.In(ch.ShanghaiLoc)).Minutes())
	lagMin = math.Round(lagMin*10) / 10
	return EvalOutput{
		MetricValue: lagMin,
		Unit:        "分钟",
		Summary:     fmt.Sprintf("最新事件上报时间为 %s，距今 %.1f 分钟", latest.In(ch.ShanghaiLoc).Format("01-02 15:04:05"), lagMin),
	}, nil
}

func (e *Evaluator) evalDailyDigest(ctx context.Context, r MonitorRule, nowSH time.Time) (EvalOutput, error) {
	if e.query == nil {
		return EvalOutput{}, fmt.Errorf("查询服务未初始化")
	}
	yDate := nowSH.AddDate(0, 0, -1).Format("2006-01-02")
	f := query.Filter{
		GameID:        r.GameID,
		Scope:         r.DataScope(),
		Bindings:      e.meta.Bindings(r.GameID),
		Env:           r.Env,
		ChannelAppIDs: r.ChannelAppIDs,
		ServerIDs:     r.ServerIDs,
	}
	ov, err := e.query.GetOverviewSummary(ctx, f, yDate, yDate)
	if err != nil {
		return EvalOutput{}, err
	}
	c := ov.Current
	revYuan := float64(c.RevenueCent) / 100.0
	summary := fmt.Sprintf(
		"**%s 运营日报**\n- DAU：**%d** · 新增注册：**%d** · 新增创角：**%d**\n- 总充值：**¥%.2f**（%d 单 / %d 付费人）\n- 付费率：%.2f%% · ARPU：¥%.2f · ARPPU：¥%.2f\n- 新户付费率：%.2f%% · 10m留存：%.2f%% · 30m留存：%.2f%%",
		yDate, c.DAU, c.NewReg, c.NewRoles,
		revYuan, c.PaidOrders, c.PayingUsers,
		c.PayRate, c.ARPU, c.ARPPU,
		c.NewRegPayRate, c.Ret10mRate, c.Ret30mRate,
	)
	details := make([]map[string]any, 0, 5)
	topProducts := make([]DailyDigestProduct, 0, 5)
	if prod, pErr := e.query.GetProductRevenue(ctx, f, yDate, yDate, query.ProductGranularitySummary, "", query.ProductSortRevenue, query.ProductOrderDesc, 1, 5); pErr == nil && len(prod.Rows) > 0 {
		summary += "\n\n**Top 商品/礼包**"
		for i, row := range prod.Rows {
			yuan := float64(row.RevenueCent) / 100.0
			summary += fmt.Sprintf("\n%d. %s：¥%.2f（%d 单 / %.1f%%）", i+1, row.ProductName, yuan, row.PaidOrders, row.RevenueSharePct)
			details = append(details, map[string]any{
				"rank":         i + 1,
				"product":      row.ProductName,
				"revenue_yuan": yuan,
				"orders":       row.PaidOrders,
			})
			topProducts = append(topProducts, DailyDigestProduct{
				Rank:            i + 1,
				ProductName:     row.ProductName,
				RevenueYuan:     yuan,
				PaidOrders:      row.PaidOrders,
				RevenueSharePct: row.RevenueSharePct,
			})
		}
	}
	return EvalOutput{
		MetricValue: revYuan,
		Unit:        "元",
		Summary:     summary,
		Details:     details,
		Digest: &DailyDigestSnapshot{
			StatDate:    yDate,
			PrevDate:    ov.PrevStartDate,
			Current:     ov.Current,
			Previous:    ov.Previous,
			Deltas:      ov.Deltas,
			TopProducts: topProducts,
		},
	}, nil
}

func (e *Evaluator) evalSemanticSQL(ctx context.Context, r MonitorRule, now time.Time) (EvalOutput, error) {
	if e.sqlExec == nil {
		return EvalOutput{}, fmt.Errorf("自定义语义 SQL 执行器未启用（请先配置 clickhouse.readOnlyDsn）")
	}
	scope := r.sqlScope(now)
	scope.Bindings = e.meta.Bindings(r.GameID)
	qRes, err := e.sqlExec.Execute(ctx, r.CustomSQL, scope)
	if err != nil {
		return EvalOutput{}, err
	}
	if len(qRes.Rows) == 0 {
		return EvalOutput{
			MetricValue: 0,
			Summary:     "SQL 执行成功但返回 0 行（metric_value 视为 0）",
			SQL:         qRes.ExecutedSQL,
		}, nil
	}
	first := qRes.Rows[0]
	var rawVal any
	if v, ok := first["metric_value"]; ok {
		rawVal = v
	} else if len(qRes.Columns) > 0 {
		rawVal = first[qRes.Columns[0]]
	}
	val, err := toFloat(rawVal)
	if err != nil {
		return EvalOutput{}, fmt.Errorf("自定义 SQL 首行需返回数值列 metric_value（或首列为数值）: %w", err)
	}
	summary := fmt.Sprintf("自定义 SQL 返回值 %.4g（共 %d 行）", val, len(qRes.Rows))
	if s, ok := first["summary"].(string); ok && strings.TrimSpace(s) != "" {
		summary = strings.TrimSpace(s)
	}
	details := qRes.Rows
	if len(details) > 5 {
		details = details[:5]
	}
	return EvalOutput{
		MetricValue: val,
		Summary:     summary,
		Details:     details,
		SQL:         qRes.ExecutedSQL,
	}, nil
}

func toFloat(v any) (float64, error) {
	switch x := v.(type) {
	case float64:
		return x, nil
	case float32:
		return float64(x), nil
	case int:
		return float64(x), nil
	case int32:
		return float64(x), nil
	case int64:
		return float64(x), nil
	case uint:
		return float64(x), nil
	case uint32:
		return float64(x), nil
	case uint64:
		return float64(x), nil
	case string:
		return strconv.ParseFloat(strings.TrimSpace(x), 64)
	default:
		return 0, fmt.Errorf("无法将 %T(%v) 转为数值", v, v)
	}
}

func (e *Evaluator) backtest24h(ctx context.Context, r MonitorRule, nowSH time.Time) (slots int, hits int, peak *float64, note string, ok bool, err error) {
	startTS := nowSH.Add(-24 * time.Hour).Format("2006-01-02 15:04:05")
	endTS := nowSH.Format("2006-01-02 15:04:05")

	switch r.TemplateCode {
	case TplBurstRegistration:
		winMin := cfgInt(r.Config, "window_minutes", 5, 1, 120)
		mode := cfgString(r.Config, "entity_mode", "role_create")
		clauses, args := baseRuleClauses(r, e.meta, "original_server_id")
		clauses = append(clauses, "event_type = 'role_create'", "event_time >= @start_ts", "event_time <= @end_ts")
		args = append(args, clickhouse.Named("start_ts", startTS), clickhouse.Named("end_ts", endTS))
		metricExpr := "count()"
		if mode == "unique_open_id" {
			metricExpr = "uniqExactIf(open_id, open_id != '')"
		}
		q := fmt.Sprintf(`
			SELECT toStartOfInterval(event_time, INTERVAL %d MINUTE) AS bucket, %s AS v
			FROM %s.dwd_role_event
			WHERE %s
			GROUP BY bucket`, winMin, metricExpr, e.ch.Database(), strings.Join(clauses, " AND "))
		rows, err := e.ch.Conn().Query(ctx, q, args...)
		if err != nil {
			return 0, 0, nil, "", false, err
		}
		defer rows.Close()
		var maxV float64
		for rows.Next() {
			var b time.Time
			var v uint64
			if err := rows.Scan(&b, &v); err != nil {
				return 0, 0, nil, "", false, err
			}
			slots++
			fv := float64(v)
			if fv > maxV {
				maxV = fv
			}
			if Compare(fv, r.Comparator, r.Threshold) {
				hits++
			}
		}
		p := maxV
		return slots, hits, &p, fmt.Sprintf("过去 24h 按 %d 分钟桶回测：%d 个有数据桶中命中 %d 次（峰值 %.0f）", winMin, slots, hits, maxV), true, rows.Err()

	case TplOnlineZeroOrDrop:
		mode := cfgString(r.Config, "mode", "total_zero")
		if mode != "total_zero" {
			return 0, 0, nil, "当前在线检测模式仅展示实时值，暂不做 24h 分桶回测", false, nil
		}
		clauses, args := baseRuleClauses(r, e.meta, "")
		clauses = append(clauses, "stat_time_5m >= @start_ts", "stat_time_5m <= @end_ts")
		args = append(args, clickhouse.Named("start_ts", startTS), clickhouse.Named("end_ts", endTS))
		q := fmt.Sprintf(`
			SELECT stat_time_5m, sum(online_count) AS v
			FROM %s.dwd_server_online FINAL
			WHERE %s
			GROUP BY stat_time_5m`, e.ch.Database(), strings.Join(clauses, " AND "))
		rows, err := e.ch.Conn().Query(ctx, q, args...)
		if err != nil {
			return 0, 0, nil, "", false, err
		}
		defer rows.Close()
		var maxV float64
		for rows.Next() {
			var b time.Time
			var v uint64
			if err := rows.Scan(&b, &v); err != nil {
				return 0, 0, nil, "", false, err
			}
			slots++
			fv := float64(v)
			if fv > maxV {
				maxV = fv
			}
			if Compare(fv, r.Comparator, r.Threshold) {
				hits++
			}
		}
		p := maxV
		return slots, hits, &p, fmt.Sprintf("过去 24h 共 %d 个 5 分钟快照，命中 %d 次（峰值 %.0f 人）", slots, hits, maxV), true, rows.Err()

	case TplBigOrder:
		winMin := cfgInt(r.Config, "window_minutes", 5, 1, 120)
		clauses, args := baseRuleClauses(r, e.meta, "original_server_id")
		clauses = append(clauses, "payment_status = 1", "paid_at IS NOT NULL",
			"created_at >= toDateTime(@start_ts, 'Asia/Shanghai') - INTERVAL 30 DAY",
			"created_at <= toDateTime(@end_ts, 'Asia/Shanghai')",
			"assumeNotNull(paid_at) >= @start_ts", "assumeNotNull(paid_at) <= @end_ts")
		args = append(args, clickhouse.Named("start_ts", startTS), clickhouse.Named("end_ts", endTS))
		q := fmt.Sprintf(`
			SELECT toStartOfInterval(assumeNotNull(paid_at), INTERVAL %d MINUTE) AS bucket,
			       round(max(if(paid_amount_cent > 0, paid_amount_cent, amount_cent)) / 100.0, 2) AS v
			FROM %s.dwd_game_order FINAL
			WHERE %s
			GROUP BY bucket`, winMin, e.ch.Database(), strings.Join(clauses, " AND "))
		rows, err := e.ch.Conn().Query(ctx, q, args...)
		if err != nil {
			return 0, 0, nil, "", false, err
		}
		defer rows.Close()
		var maxV float64
		for rows.Next() {
			var b time.Time
			var fv float64
			if err := rows.Scan(&b, &fv); err != nil {
				return 0, 0, nil, "", false, err
			}
			slots++
			if fv > maxV {
				maxV = fv
			}
			if Compare(fv, r.Comparator, r.Threshold) {
				hits++
			}
		}
		p := maxV
		return slots, hits, &p, fmt.Sprintf("过去 24h 按 %d 分钟桶回测：%d 个有订单桶中命中 %d 次（最高单笔 ¥%.2f）", winMin, slots, hits, maxV), true, rows.Err()

	case TplRevenueStallOrDrop:
		mode := cfgString(r.Config, "mode", "amount_yuan")
		if mode != "amount_yuan" {
			return 0, 0, nil, "同比跌幅模式暂不做 24h 分桶回测", false, nil
		}
		winMin := cfgInt(r.Config, "window_minutes", 60, 5, 1440)
		clauses, args := baseRuleClauses(r, e.meta, "original_server_id")
		clauses = append(clauses, "payment_status = 1", "paid_at IS NOT NULL",
			"created_at >= toDateTime(@start_ts, 'Asia/Shanghai') - INTERVAL 30 DAY",
			"created_at <= toDateTime(@end_ts, 'Asia/Shanghai')",
			"assumeNotNull(paid_at) >= @start_ts", "assumeNotNull(paid_at) <= @end_ts")
		args = append(args, clickhouse.Named("start_ts", startTS), clickhouse.Named("end_ts", endTS))
		q := fmt.Sprintf(`
			SELECT toStartOfInterval(assumeNotNull(paid_at), INTERVAL %d MINUTE) AS bucket,
			       round(sum(if(paid_amount_cent > 0, paid_amount_cent, amount_cent)) / 100.0, 2) AS v
			FROM %s.dwd_game_order FINAL
			WHERE %s
			GROUP BY bucket`, winMin, e.ch.Database(), strings.Join(clauses, " AND "))
		rows, err := e.ch.Conn().Query(ctx, q, args...)
		if err != nil {
			return 0, 0, nil, "", false, err
		}
		defer rows.Close()
		var maxV float64
		for rows.Next() {
			var b time.Time
			var fv float64
			if err := rows.Scan(&b, &fv); err != nil {
				return 0, 0, nil, "", false, err
			}
			slots++
			if fv > maxV {
				maxV = fv
			}
			if Compare(fv, r.Comparator, r.Threshold) {
				hits++
			}
		}
		p := maxV
		return slots, hits, &p, fmt.Sprintf("过去 24h 有充值记录的 %d 个 %d 分钟桶中命中 %d 次（峰值 ¥%.2f；完全无充值桶未计入）", slots, winMin, hits, maxV), true, rows.Err()
	}
	return 0, 0, nil, "", false, nil
}
