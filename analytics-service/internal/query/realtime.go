package query

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"hitall.com/middle-platform/analytics-service/internal/ch"
)

type RealtimeSnapshot struct {
	CCU              uint64  `json:"ccu"`
	PCU              uint64  `json:"pcu"`
	ACU              uint64  `json:"acu"`
	DAU              uint64  `json:"dau"`
	NewReg           uint64  `json:"new_reg"`
	EffectiveCreate  uint64  `json:"effective_create"`
	RevenueCent      uint64  `json:"revenue_cent"`
	PaidOrders       uint64  `json:"paid_orders"`
	PayingUsers      uint64  `json:"paying_users"`
	PayRate          float64 `json:"pay_rate"`
	ARPU             float64 `json:"arpu"`
	ARPPU            float64 `json:"arppu"`
	AvgOnlineMinutes float64 `json:"avg_online_minutes"`
}

type RealtimeDeltas struct {
	CCU         *float64 `json:"ccu"`
	PCU         *float64 `json:"pcu"`
	ACU         *float64 `json:"acu"`
	DAU         *float64 `json:"dau"`
	NewReg      *float64 `json:"new_reg"`
	RevenueCent *float64 `json:"revenue_cent"`
	PaidOrders  *float64 `json:"paid_orders"`
	PayingUsers *float64 `json:"paying_users"`
}

type OSBreakdown struct {
	IOS     uint64 `json:"ios"`
	Android uint64 `json:"android"`
	PC      uint64 `json:"pc"`
	H5      uint64 `json:"h5"`
	Other   uint64 `json:"other"`
	Total   uint64 `json:"total"`
}

type TopServerRow struct {
	ServerIdentity
	ServerKey   string `json:"server_key"`
	ServerName  string `json:"server_name"`
	CCU         uint64 `json:"ccu"`
	PCU         uint64 `json:"pcu"`
	RevenueCent uint64 `json:"revenue_cent"`
	PaidOrders  uint64 `json:"paid_orders"`
}

type RealtimeOverview struct {
	Date                  string           `json:"date"`
	CompareDate           string           `json:"compare_date"`
	CompareMode           string           `json:"compare_mode"`
	DAUCompareMode        string           `json:"dau_compare_mode"`
	AsOf                  string           `json:"as_of"`
	LatestOnlineSlot      string           `json:"latest_online_slot"`
	Today                 RealtimeSnapshot `json:"today"`
	Compare               RealtimeSnapshot `json:"compare"`
	Deltas                RealtimeDeltas   `json:"deltas"`
	OSBreakdown           OSBreakdown      `json:"os_breakdown"`
	TopServers            []TopServerRow   `json:"top_servers"`
	ChannelFilterNote     string           `json:"channel_filter_note,omitempty"`
	CompareRestrictedNote string           `json:"compare_restricted_note,omitempty"`
}

type CCUTrendPoint struct {
	Slot    string  `json:"slot"`
	Current *uint64 `json:"current"`
	Compare *uint64 `json:"compare"`
}

type HourlyTrendPoint struct {
	Hour               string  `json:"hour"`
	CurrentNewReg      *uint64 `json:"current_new_reg"`
	CompareNewReg      *uint64 `json:"compare_new_reg"`
	CurrentRevenueCent *uint64 `json:"current_revenue_cent"`
	CompareRevenueCent *uint64 `json:"compare_revenue_cent"`
	CurrentPaidOrders  *uint64 `json:"current_paid_orders"`
	ComparePaidOrders  *uint64 `json:"compare_paid_orders"`
	CurrentPayingUsers *uint64 `json:"current_paying_users"`
	ComparePayingUsers *uint64 `json:"compare_paying_users"`
}

type RealtimeTrend struct {
	Date                  string             `json:"date"`
	CompareDate           string             `json:"compare_date"`
	CompareType           string             `json:"compare_type"`
	CCUSeries             []CCUTrendPoint    `json:"ccu_series"`
	Revenue5mSeries       []CCUTrendPoint    `json:"revenue_5m_series"`
	NewReg5mSeries        []CCUTrendPoint    `json:"new_reg_5m_series"`
	HourlySeries          []HourlyTrendPoint `json:"hourly_series"`
	ChannelFilterNote     string             `json:"channel_filter_note,omitempty"`
	CompareRestrictedNote string             `json:"compare_restricted_note,omitempty"`
}

type onlineAgg struct {
	ccu        uint64
	pcu        uint64
	acu        uint64
	slotCount  uint64
	latestSlot string
	os         OSBreakdown
}

type actMini struct {
	dau             uint64
	effectiveCreate uint64
	totalOnlineSec  uint64
}

type orderMini struct {
	revenueCent uint64
	paidOrders  uint64
	payingUsers uint64
}

func realtimeCompareDate(dateStr, compareType string) (string, error) {
	target, err := time.ParseInLocation("2006-01-02", dateStr, ch.ShanghaiLoc)
	if err != nil {
		return "", badReq("日期格式非法")
	}
	switch compareType {
	case "", "yesterday":
		return target.AddDate(0, 0, -1).Format("2006-01-02"), nil
	case "7d_ago":
		return target.AddDate(0, 0, -7).Format("2006-01-02"), nil
	case "none":
		return "", nil
	default:
		if dt, err := time.ParseInLocation("2006-01-02", compareType, ch.ShanghaiLoc); err == nil && dt.Format("2006-01-02") == compareType {
			return compareType, nil
		}
		return "", badReq("compare 参数仅支持 yesterday、7d_ago、none 或 YYYY-MM-DD 日期")
	}
}

func resolveRealtimeCompareDate(f Filter, dateStr, compareType string, now time.Time) (string, string, error) {
	minDate, maxDays, limited := f.MinQueryDate(now)
	if limited && dateStr < minDate {
		return "", "", lookbackDeniedErr(maxDays, minDate)
	}
	compareDateStr, err := realtimeCompareDate(dateStr, compareType)
	if err != nil {
		return "", "", err
	}
	if limited && compareDateStr != "" && compareDateStr < minDate {
		if compareType == "" || compareType == "yesterday" || compareType == "7d_ago" {
			return "", fmt.Sprintf("对比日期（%s）超出账号可查期限（近 %d 天，%s 起），已自动关闭对比", compareDateStr, maxDays, minDate), nil
		}
		return "", "", forbiddenErr(fmt.Sprintf("对比日期超出账号可查期限，仅可查询最近 %d 天（%s 起）的数据", maxDays, minDate))
	}
	return compareDateStr, "", nil
}

func (s *Service) GetRealtimeOverview(ctx context.Context, f Filter, dateStr, compareType string) (RealtimeOverview, error) {
	key := s.buildCacheKey("realtime_overview", f, dateStr, compareType)
	return cachedDo(ctx, s, key, realtimeCacheTTL, func(cCtx context.Context) (RealtimeOverview, error) {
		return s.getRealtimeOverviewUncached(cCtx, f, dateStr, compareType)
	})
}

func (s *Service) getRealtimeOverviewUncached(ctx context.Context, f Filter, dateStr, compareType string) (RealtimeOverview, error) {
	now := s.nowShanghai()
	isToday := dateStr == now.Format("2006-01-02")
	compareDateStr, compareNote, err := resolveRealtimeCompareDate(f, dateStr, compareType, now)
	if err != nil {
		return RealtimeOverview{}, err
	}

	compareMode := "full_day"
	currCutoff := dateStr + " 23:59:59"
	cmpCutoff := compareDateStr + " 23:59:59"
	currSlotEnd := dateStr + " 23:55:00"
	cmpSlotEnd := compareDateStr + " 23:55:00"
	if isToday {
		compareMode = "same_time"
		hhmmss := now.Format("15:04:05")
		currCutoff = dateStr + " " + hhmmss
		cmpCutoff = compareDateStr + " " + hhmmss
		slotMM := (now.Minute() / 5) * 5
		slotSuffix := fmt.Sprintf(" %02d:%02d:00", now.Hour(), slotMM)
		currSlotEnd = dateStr + slotSuffix
		cmpSlotEnd = compareDateStr + slotSuffix
	}

	qCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	var (
		todayOnline onlineAgg
		cmpOnline   onlineAgg
		todayAct    actMini
		cmpAct      actMini
		todayNewReg uint64
		cmpNewReg   uint64
		todayOrd    orderMini
		cmpOrd      orderMini
		topServers  []TopServerRow
		firstErr    error
		errOnce     sync.Once
		wg          sync.WaitGroup
	)
	recordErr := func(err error) {
		if err != nil {
			errOnce.Do(func() {
				firstErr = err
				cancel()
			})
		}
	}

	run := func(fn func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			recordErr(fn())
		}()
	}

	runCompare := func(fn func() error) {
		if compareDateStr != "" {
			run(fn)
		}
	}
	run(func() error {
		res, err := s.queryOnlineWindow(qCtx, f, dateStr+" 00:00:00", currSlotEnd, "")
		if err != nil {
			return err
		}
		todayOnline = res
		return nil
	})
	runCompare(func() error {
		exactSlot := ""
		if isToday {
			exactSlot = cmpSlotEnd
		}
		res, err := s.queryOnlineWindow(qCtx, f, compareDateStr+" 00:00:00", cmpSlotEnd, exactSlot)
		if err != nil {
			return err
		}
		cmpOnline = res
		return nil
	})
	run(func() error {
		res, err := s.queryActivityMini(qCtx, f, dateStr)
		if err != nil {
			return err
		}
		todayAct = res
		return nil
	})
	runCompare(func() error {
		res, err := s.queryActivityMini(qCtx, f, compareDateStr)
		if err != nil {
			return err
		}
		cmpAct = res
		return nil
	})
	run(func() error {
		v, err := s.queryNewRegWindow(qCtx, f, dateStr+" 00:00:00", currCutoff)
		if err != nil {
			return err
		}
		todayNewReg = v
		return nil
	})
	runCompare(func() error {
		v, err := s.queryNewRegWindow(qCtx, f, compareDateStr+" 00:00:00", cmpCutoff)
		if err != nil {
			return err
		}
		cmpNewReg = v
		return nil
	})
	run(func() error {
		res, err := s.queryOrderMini(qCtx, f, dateStr+" 00:00:00", currCutoff)
		if err != nil {
			return err
		}
		todayOrd = res
		return nil
	})
	runCompare(func() error {
		res, err := s.queryOrderMini(qCtx, f, compareDateStr+" 00:00:00", cmpCutoff)
		if err != nil {
			return err
		}
		cmpOrd = res
		return nil
	})
	run(func() error {
		rows, err := s.queryTopServers(qCtx, f, dateStr, currSlotEnd, currCutoff)
		if err != nil {
			return err
		}
		topServers = rows
		return nil
	})

	wg.Wait()
	if firstErr != nil {
		return RealtimeOverview{}, firstErr
	}

	todaySnap := buildRealtimeSnapshot(todayOnline, todayAct, todayNewReg, todayOrd)
	cmpSnap := buildRealtimeSnapshot(cmpOnline, cmpAct, cmpNewReg, cmpOrd)
	if topServers == nil {
		topServers = []TopServerRow{}
	}

	result := RealtimeOverview{
		Date:             dateStr,
		CompareDate:      compareDateStr,
		CompareMode:      compareMode,
		DAUCompareMode:   "full_day",
		AsOf:             now.Format("2006-01-02 15:04:05"),
		LatestOnlineSlot: todayOnline.latestSlot,
		Today:            todaySnap,
		Compare:          cmpSnap,
		Deltas: RealtimeDeltas{
			CCU:         calcDeltaPct(float64(todaySnap.CCU), float64(cmpSnap.CCU)),
			PCU:         calcDeltaPct(float64(todaySnap.PCU), float64(cmpSnap.PCU)),
			ACU:         calcDeltaPct(float64(todaySnap.ACU), float64(cmpSnap.ACU)),
			DAU:         calcDeltaPct(float64(todaySnap.DAU), float64(cmpSnap.DAU)),
			NewReg:      calcDeltaPct(float64(todaySnap.NewReg), float64(cmpSnap.NewReg)),
			RevenueCent: calcDeltaPct(float64(todaySnap.RevenueCent), float64(cmpSnap.RevenueCent)),
			PaidOrders:  calcDeltaPct(float64(todaySnap.PaidOrders), float64(cmpSnap.PaidOrders)),
			PayingUsers: calcDeltaPct(float64(todaySnap.PayingUsers), float64(cmpSnap.PayingUsers)),
		},
		OSBreakdown:           todayOnline.os,
		TopServers:            topServers,
		ChannelFilterNote:     channelNote(f),
		CompareRestrictedNote: compareNote,
	}
	if compareDateStr == "" {
		result.CompareMode, result.DAUCompareMode = "none", "none"
		result.Deltas = RealtimeDeltas{}
	}
	return result, nil
}

func buildRealtimeSnapshot(on onlineAgg, act actMini, newReg uint64, ord orderMini) RealtimeSnapshot {
	return RealtimeSnapshot{
		CCU:              on.ccu,
		PCU:              on.pcu,
		ACU:              on.acu,
		DAU:              act.dau,
		NewReg:           newReg,
		EffectiveCreate:  act.effectiveCreate,
		RevenueCent:      ord.revenueCent,
		PaidOrders:       ord.paidOrders,
		PayingUsers:      ord.payingUsers,
		PayRate:          safePct(ord.payingUsers, act.dau),
		ARPU:             safeYuanRatio(ord.revenueCent, act.dau),
		ARPPU:            safeYuanRatio(ord.revenueCent, ord.payingUsers),
		AvgOnlineMinutes: safeMinutes(act.totalOnlineSec, act.dau),
	}
}

func (s *Service) queryOnlineWindow(ctx context.Context, f Filter, startTS, endTS, exactSlot string) (onlineAgg, error) {
	clauses := []string{
		"game_id = @game_id",
		f.ScopeClause(""),
		"stat_time_5m >= toDateTime(@start_ts, 'Asia/Shanghai')",
		"stat_time_5m <= toDateTime(@end_ts, 'Asia/Shanghai')",
	}
	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_ts", startTS),
		clickhouse.Named("end_ts", endTS),
	}
	clauses, args = appendEnvFilter(clauses, args, "env", f.Env)
	clauses, args = f.appendServerFilter(clauses, args, "server_id")

	sqlText := fmt.Sprintf(`
		SELECT
			toUInt64(count()) AS slot_cnt,
			if(count() > 0, toUInt64(max(total_online)), toUInt64(0)) AS pcu,
			if(count() > 0, toUInt64(round(avg(total_online))), toUInt64(0)) AS acu,
			if(count() > 0, formatDateTime(max(stat_time_5m), '%%Y-%%m-%%d %%H:%%i:%%S'), '') AS latest_slot,
			if(count() > 0, toUInt64(argMax(total_online, stat_time_5m)), toUInt64(0)) AS ccu,
			if(count() > 0, toUInt64(argMax(ios_online, stat_time_5m)), toUInt64(0)) AS ios_ccu,
			if(count() > 0, toUInt64(argMax(android_online, stat_time_5m)), toUInt64(0)) AS android_ccu,
			if(count() > 0, toUInt64(argMax(pc_online, stat_time_5m)), toUInt64(0)) AS pc_ccu,
			if(count() > 0, toUInt64(argMax(h5_online, stat_time_5m)), toUInt64(0)) AS h5_ccu,
			if(count() > 0, toUInt64(argMax(other_online, stat_time_5m)), toUInt64(0)) AS other_ccu
		FROM (
			SELECT
				stat_time_5m,
				sum(toUInt64(online_count)) AS total_online,
				sum(toUInt64(ios_online_count)) AS ios_online,
				sum(toUInt64(android_online_count)) AS android_online,
				sum(toUInt64(pc_online_count)) AS pc_online,
				sum(toUInt64(h5_online_count)) AS h5_online,
				sum(toUInt64(other_online_count)) AS other_online
			FROM %s.dwd_server_online FINAL
			WHERE %s
			GROUP BY stat_time_5m
		)`, s.ch.Database(), strings.Join(clauses, " AND "))

	var out onlineAgg
	err := s.ch.Conn().QueryRow(ctx, sqlText, args...).Scan(
		&out.slotCount,
		&out.pcu,
		&out.acu,
		&out.latestSlot,
		&out.ccu,
		&out.os.IOS,
		&out.os.Android,
		&out.os.PC,
		&out.os.H5,
		&out.os.Other,
	)
	if err != nil {
		return onlineAgg{}, fmt.Errorf("查询实时在线概览失败: %w", err)
	}
	out.os.Total = out.os.IOS + out.os.Android + out.os.PC + out.os.H5 + out.os.Other

	if exactSlot != "" && out.slotCount > 0 {
		slotArgs := append(append([]any{}, args...), clickhouse.Named("exact_slot", exactSlot))
		slotSQL := fmt.Sprintf(`
			SELECT toUInt64(count()), if(count() > 0, toUInt64(sum(online_count)), toUInt64(0))
			FROM %s.dwd_server_online FINAL
			WHERE %s AND stat_time_5m = toDateTime(@exact_slot, 'Asia/Shanghai')`,
			s.ch.Database(), strings.Join(clauses, " AND "))
		var cnt, sumVal uint64
		if err := s.ch.Conn().QueryRow(ctx, slotSQL, slotArgs...).Scan(&cnt, &sumVal); err == nil && cnt > 0 {
			out.ccu = sumVal
		}
	}
	return out, nil
}

func (s *Service) queryActivityMini(ctx context.Context, f Filter, dateStr string) (actMini, error) {
	clauses := []string{
		"game_id = @game_id",
		f.ScopeClause("original_server_id"),
		"stat_date = toDate(@stat_date)",
	}
	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("stat_date", dateStr),
	}
	clauses, args = appendEnvFilter(clauses, args, "env", f.Env)
	clauses, args = appendInt64SliceFilter(clauses, args, "channel_app_id", "ch", f.ChannelAppIDs)
	clauses, args = f.appendServerFilter(clauses, args, "original_server_id")

	sqlText := fmt.Sprintf(`
		SELECT
			toUInt64(count()) AS dau,
			toUInt64(sum(has_eff)) AS eff_cnt
		FROM (
			SELECT
				env,
				open_id,
				max(has_effective_create) AS has_eff
			FROM %s.dwd_user_daily_activity
			WHERE %s
			GROUP BY env, open_id
		)`, s.ch.Database(), strings.Join(clauses, " AND "))

	var (
		out      actMini
		durSec   uint64
		firstErr error
		errOnce  sync.Once
		wg       sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		if err := s.ch.Conn().QueryRow(ctx, sqlText, args...).Scan(&out.dau, &out.effectiveCreate); err != nil {
			errOnce.Do(func() { firstErr = fmt.Errorf("查询实时活跃指标失败: %w", err) })
		}
	}()
	go func() {
		defer wg.Done()
		m, err := s.queryOnlineDurationSecByDate(ctx, f, dateStr, dateStr, false)
		if err != nil {
			errOnce.Do(func() { firstErr = fmt.Errorf("查询实时在线时长失败: %w", err) })
			return
		}
		durSec = m["__total__"]
	}()
	wg.Wait()
	if firstErr != nil {
		return actMini{}, firstErr
	}
	out.totalOnlineSec = durSec
	return out, nil
}

func (s *Service) queryNewRegWindow(ctx context.Context, f Filter, startTS, endTS string) (uint64, error) {
	innerClauses := []string{"game_id = @game_id"}
	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_ts", startTS),
		clickhouse.Named("end_ts", endTS),
	}
	innerClauses, args = appendEnvFilter(innerClauses, args, "env", f.Env)

	having := []string{
		f.ScopeClause("first_srv"),
		"reg_time >= toDateTime64(@start_ts, 3, 'Asia/Shanghai')",
		"reg_time <= toDateTime64(@end_ts, 3, 'Asia/Shanghai')",
	}
	having, args = appendInt64SliceFilter(having, args, "first_ch", "ch", f.ChannelAppIDs)
	having, args = f.appendServerFilter(having, args, "first_srv")

	sqlText := fmt.Sprintf(`
		SELECT toUInt64(count())
		FROM (
			SELECT
				env,
				open_id,
				min(first_reg_time) AS reg_time,
				argMinMerge(first_channel_app_id) AS first_ch,
				argMinMerge(first_server_id) AS first_srv
			FROM %s.dim_user_first_seen
			WHERE %s
			GROUP BY env, open_id
			HAVING %s
		)`, s.ch.Database(), strings.Join(innerClauses, " AND "), strings.Join(having, " AND "))

	var cnt uint64
	if err := s.ch.Conn().QueryRow(ctx, sqlText, args...).Scan(&cnt); err != nil {
		return 0, fmt.Errorf("查询新增注册失败: %w", err)
	}
	return cnt, nil
}

func (s *Service) queryOrderMini(ctx context.Context, f Filter, startTS, endTS string) (orderMini, error) {
	clauses := []string{
		"game_id = @game_id",
		f.ScopeClause("original_server_id"),
		"payment_status = 1",
		"paid_at IS NOT NULL",
		"created_at >= toDateTime(@start_ts, 'Asia/Shanghai') - INTERVAL 30 DAY",
		"created_at <= toDateTime(@end_ts, 'Asia/Shanghai')",
		"assumeNotNull(paid_at) >= toDateTime(@start_ts, 'Asia/Shanghai')",
		"assumeNotNull(paid_at) <= toDateTime(@end_ts, 'Asia/Shanghai')",
	}
	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_ts", startTS),
		clickhouse.Named("end_ts", endTS),
	}
	clauses, args = appendEnvFilter(clauses, args, "env", f.Env)
	clauses, args = appendInt64SliceFilter(clauses, args, "channel_app_id", "ch", f.ChannelAppIDs)
	clauses, args = f.appendServerFilter(clauses, args, "original_server_id")

	sqlText := fmt.Sprintf(`
		SELECT
			toUInt64(sum(if(paid_amount_cent > 0, paid_amount_cent, amount_cent))) AS rev,
			toUInt64(count()) AS ord_cnt,
			toUInt64(uniqExactIf(open_id, open_id != '')) AS payers
		FROM %s.dwd_game_order FINAL
		WHERE %s`, s.ch.Database(), strings.Join(clauses, " AND "))

	var out orderMini
	if err := s.ch.Conn().QueryRow(ctx, sqlText, args...).Scan(&out.revenueCent, &out.paidOrders, &out.payingUsers); err != nil {
		return orderMini{}, fmt.Errorf("查询实时充值概览失败: %w", err)
	}
	return out, nil
}

func (s *Service) queryTopServers(ctx context.Context, f Filter, dateStr, slotEnd, paidEnd string) ([]TopServerRow, error) {
	merged := map[ServerIdentity]*TopServerRow{}
	onlineNames := map[ServerIdentity]string{}
	ensure := func(id ServerIdentity) *TopServerRow {
		if r, ok := merged[id]; ok {
			return r
		}
		r := &TopServerRow{ServerIdentity: id, ServerKey: id.Key()}
		merged[id] = r
		return r
	}

	onClauses := []string{
		"game_id = @game_id",
		f.ScopeClause(""),
		"server_id != ''",
		"stat_time_5m >= toDateTime(@start_ts, 'Asia/Shanghai')",
		"stat_time_5m <= toDateTime(@slot_end, 'Asia/Shanghai')",
	}
	onArgs := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_ts", dateStr+" 00:00:00"),
		clickhouse.Named("slot_end", slotEnd),
	}
	onClauses, onArgs = appendEnvFilter(onClauses, onArgs, "env", f.Env)
	onClauses, onArgs = f.appendServerFilter(onClauses, onArgs, "server_id")

	onSQL := fmt.Sprintf(`
		SELECT
			env, region_id, server_group_id, server_id,
			argMaxIf(server_name, stat_time_5m, server_name != '') AS srv_name,
			toUInt64(argMax(online_count, stat_time_5m)) AS ccu,
			toUInt64(max(online_count)) AS pcu
		FROM %s.dwd_server_online FINAL
		WHERE %s
		GROUP BY env, region_id, server_group_id, server_id
		ORDER BY ccu DESC, pcu DESC
		LIMIT 50`, s.ch.Database(), strings.Join(onClauses, " AND "))

	ordClauses := []string{
		"game_id = @game_id",
		f.ScopeClause("original_server_id"),
		"payment_status = 1",
		"paid_at IS NOT NULL",
		"original_server_id != ''",
		"created_at >= toDateTime(@start_ts, 'Asia/Shanghai') - INTERVAL 30 DAY",
		"created_at <= toDateTime(@paid_end, 'Asia/Shanghai')",
		"assumeNotNull(paid_at) >= toDateTime(@start_ts, 'Asia/Shanghai')",
		"assumeNotNull(paid_at) <= toDateTime(@paid_end, 'Asia/Shanghai')",
	}
	ordArgs := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_ts", dateStr+" 00:00:00"),
		clickhouse.Named("paid_end", paidEnd),
	}
	ordClauses, ordArgs = appendEnvFilter(ordClauses, ordArgs, "env", f.Env)
	ordClauses, ordArgs = appendInt64SliceFilter(ordClauses, ordArgs, "channel_app_id", "ch", f.ChannelAppIDs)
	ordClauses, ordArgs = f.appendServerFilter(ordClauses, ordArgs, "original_server_id")

	ordSQL := fmt.Sprintf(`
		SELECT
			env, %s AS bound_group, original_server_id,
			toUInt64(sum(if(paid_amount_cent > 0, paid_amount_cent, amount_cent))) AS rev,
			toUInt64(count()) AS ord_cnt
		FROM %s.dwd_game_order FINAL
		WHERE %s
		GROUP BY env, bound_group, original_server_id
		HAVING bound_group > 0
		ORDER BY rev DESC
		LIMIT 50`, f.groupExpr("env", "channel_app_id"), s.ch.Database(), strings.Join(ordClauses, " AND "))

	type onRowItem struct {
		id       ServerIdentity
		name     string
		ccu, pcu uint64
	}
	type ordRowItem struct {
		id       ServerIdentity
		rev, cnt uint64
	}
	var (
		onList   []onRowItem
		ordList  []ordRowItem
		firstErr error
		errOnce  sync.Once
		wg       sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		onRows, err := s.ch.Conn().Query(ctx, onSQL, onArgs...)
		if err != nil {
			errOnce.Do(func() { firstErr = fmt.Errorf("查询实时区服在线榜失败: %w", err) })
			return
		}
		defer onRows.Close()
		for onRows.Next() {
			var it onRowItem
			if err := onRows.Scan(&it.id.Env, &it.id.RegionID, &it.id.ServerGroupID, &it.id.ServerID, &it.name, &it.ccu, &it.pcu); err != nil {
				errOnce.Do(func() { firstErr = err })
				return
			}
			onList = append(onList, it)
		}
		if err := onRows.Err(); err != nil {
			errOnce.Do(func() { firstErr = err })
		}
	}()
	go func() {
		defer wg.Done()
		ordRows, err := s.ch.Conn().Query(ctx, ordSQL, ordArgs...)
		if err != nil {
			errOnce.Do(func() { firstErr = fmt.Errorf("查询实时区服充值榜失败: %w", err) })
			return
		}
		defer ordRows.Close()
		for ordRows.Next() {
			var it ordRowItem
			if err := ordRows.Scan(&it.id.Env, &it.id.ServerGroupID, &it.id.ServerID, &it.rev, &it.cnt); err != nil {
				errOnce.Do(func() { firstErr = err })
				return
			}
			ordList = append(ordList, it)
		}
		if err := ordRows.Err(); err != nil {
			errOnce.Do(func() { firstErr = err })
		}
	}()
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	for _, it := range onList {
		item := ensure(it.id)
		item.CCU = it.ccu
		item.PCU = it.pcu
		if strings.TrimSpace(it.name) != "" {
			onlineNames[it.id] = strings.TrimSpace(it.name)
		}
	}
	for _, it := range ordList {
		item := ensure(f.withRegion(it.id))
		item.RevenueCent = it.rev
		item.PaidOrders = it.cnt
	}

	if len(merged) == 0 {
		return []TopServerRow{}, nil
	}

	list := make([]TopServerRow, 0, len(merged))
	for _, item := range merged {
		list = append(list, *item)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].CCU != list[j].CCU {
			return list[i].CCU > list[j].CCU
		}
		if list[i].PCU != list[j].PCU {
			return list[i].PCU > list[j].PCU
		}
		if list[i].RevenueCent != list[j].RevenueCent {
			return list[i].RevenueCent > list[j].RevenueCent
		}
		return list[i].ServerKey < list[j].ServerKey
	})
	if len(list) > 15 {
		list = list[:15]
	}

	ids := make([]string, len(list))
	for i := range list {
		ids[i] = list[i].ServerID
	}
	openClauses := []string{"game_id = @game_id", f.ScopeClause("")}
	openArgs := []any{clickhouse.Named("game_id", f.GameID)}
	openClauses, openArgs = appendEnvFilter(openClauses, openArgs, "env", f.Env)
	openClauses, openArgs = appendStringSliceFilter(openClauses, openArgs, "server_id", "top_srv", ids)

	openNames := map[ServerIdentity]string{}
	nameSQL := fmt.Sprintf(`
		SELECT env, region_id, server_group_id, server_id, argMax(server_name, open_time) AS srv_name
		FROM %s.dwd_server_open FINAL
		WHERE %s
		GROUP BY env, region_id, server_group_id, server_id`, s.ch.Database(), strings.Join(openClauses, " AND "))
	nRows, err := s.ch.Conn().Query(ctx, nameSQL, openArgs...)
	if err == nil {
		for nRows.Next() {
			var id ServerIdentity
			var name string
			if scanErr := nRows.Scan(&id.Env, &id.RegionID, &id.ServerGroupID, &id.ServerID, &name); scanErr == nil {
				openNames[id] = strings.TrimSpace(name)
			}
		}
		nRows.Close()
	}

	for i := range list {
		id := list[i].ServerIdentity
		list[i].ServerName = displayServerName(id.ServerID, openNames[id], onlineNames[id])
	}
	return list, nil
}

// GetRealtimeTrend 返回 288 点 5 分钟 CCU 曲线与 24 小时分时注册/充值/付费人数趋势。
func (s *Service) GetRealtimeTrend(ctx context.Context, f Filter, dateStr, compareType string) (RealtimeTrend, error) {
	if compareType == "" {
		compareType = "yesterday"
	}
	key := s.buildCacheKey("realtime_trend", f, dateStr, compareType)
	return cachedDo(ctx, s, key, realtimeCacheTTL, func(cCtx context.Context) (RealtimeTrend, error) {
		return s.getRealtimeTrendUncached(cCtx, f, dateStr, compareType)
	})
}

func (s *Service) getRealtimeTrendUncached(ctx context.Context, f Filter, dateStr, compareType string) (RealtimeTrend, error) {
	now := s.nowShanghai()
	compareDate, compareNote, err := resolveRealtimeCompareDate(f, dateStr, compareType, now)
	if err != nil {
		return RealtimeTrend{}, err
	}

	isToday := dateStr == now.Format("2006-01-02")
	currentMaxSlot := 287
	currentMaxHour := 23
	if isToday {
		currentMaxSlot = now.Hour()*12 + now.Minute()/5
		currentMaxHour = now.Hour()
	}

	dates := []string{dateStr}
	if compareDate != "" {
		dates = append(dates, compareDate)
	}

	qCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	var (
		ccuMap   map[string]map[int]uint64
		reg5mMap map[string]map[int]uint64
		rev5mMap map[string]map[int]uint64
		orderMap map[string]map[int]orderMini
		firstErr error
		errOnce  sync.Once
		wg       sync.WaitGroup
	)
	run := func(fn func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fn(); err != nil {
				errOnce.Do(func() {
					firstErr = err
					cancel()
				})
			}
		}()
	}

	run(func() error {
		m, err := s.queryCCUSlots(qCtx, f, dates)
		if err != nil {
			return err
		}
		ccuMap = m
		return nil
	})
	run(func() error {
		m, err := s.queryNewRegSlots(qCtx, f, dates)
		if err != nil {
			return err
		}
		reg5mMap = m
		return nil
	})
	run(func() error {
		m, err := s.queryRevenueSlots(qCtx, f, dates)
		if err != nil {
			return err
		}
		rev5mMap = m
		return nil
	})
	run(func() error {
		m, err := s.queryHourlyOrders(qCtx, f, dates)
		if err != nil {
			return err
		}
		orderMap = m
		return nil
	})

	wg.Wait()
	if firstErr != nil {
		return RealtimeTrend{}, firstErr
	}

	buildSlotSeries := func(src map[string]map[int]uint64) []CCUTrendPoint {
		out := make([]CCUTrendPoint, 288)
		for i := 0; i < 288; i++ {
			hh := (i * 5) / 60
			mm := (i * 5) % 60
			pt := CCUTrendPoint{Slot: fmt.Sprintf("%02d:%02d", hh, mm)}
			if !isToday || i <= currentMaxSlot {
				v := src[dateStr][i]
				pt.Current = &v
			}
			if compareDate != "" {
				v := src[compareDate][i]
				pt.Compare = &v
			}
			out[i] = pt
		}
		return out
	}

	ccuSeries := buildSlotSeries(ccuMap)
	revenue5mSeries := buildSlotSeries(rev5mMap)
	newReg5mSeries := buildSlotSeries(reg5mMap)

	// 由 5 分钟新增注册槽直接汇总出 24 小时注册，避免重复扫描 dim_user_first_seen。
	regMap := map[string]map[int]uint64{}
	for d, slots := range reg5mMap {
		hourly := map[int]uint64{}
		for slotIdx, v := range slots {
			hourly[slotIdx/12] += v
		}
		regMap[d] = hourly
	}

	hourlySeries := make([]HourlyTrendPoint, 24)
	for h := 0; h < 24; h++ {
		pt := HourlyTrendPoint{Hour: fmt.Sprintf("%02d:00", h)}
		if !isToday || h <= currentMaxHour {
			reg := regMap[dateStr][h]
			ord := orderMap[dateStr][h]
			rev, cnt, pay := ord.revenueCent, ord.paidOrders, ord.payingUsers
			pt.CurrentNewReg = &reg
			pt.CurrentRevenueCent = &rev
			pt.CurrentPaidOrders = &cnt
			pt.CurrentPayingUsers = &pay
		}
		if compareDate != "" {
			reg := regMap[compareDate][h]
			ord := orderMap[compareDate][h]
			rev, cnt, pay := ord.revenueCent, ord.paidOrders, ord.payingUsers
			pt.CompareNewReg = &reg
			pt.CompareRevenueCent = &rev
			pt.ComparePaidOrders = &cnt
			pt.ComparePayingUsers = &pay
		}
		hourlySeries[h] = pt
	}

	return RealtimeTrend{
		Date:                  dateStr,
		CompareDate:           compareDate,
		CompareType:           compareType,
		CCUSeries:             ccuSeries,
		Revenue5mSeries:       revenue5mSeries,
		NewReg5mSeries:        newReg5mSeries,
		HourlySeries:          hourlySeries,
		ChannelFilterNote:     channelNote(f),
		CompareRestrictedNote: compareNote,
	}, nil
}

func (s *Service) queryCCUSlots(ctx context.Context, f Filter, dates []string) (map[string]map[int]uint64, error) {
	dateClauses := make([]string, len(dates))
	args := []any{clickhouse.Named("game_id", f.GameID)}
	for i, d := range dates {
		p := fmt.Sprintf("dt_%d", i)
		dateClauses[i] = fmt.Sprintf("toDate(@%s)", p)
		args = append(args, clickhouse.Named(p, d))
	}
	clauses := []string{
		"game_id = @game_id",
		f.ScopeClause(""),
		fmt.Sprintf("toDate(stat_time_5m) IN (%s)", strings.Join(dateClauses, ", ")),
	}
	clauses, args = appendEnvFilter(clauses, args, "env", f.Env)
	clauses, args = f.appendServerFilter(clauses, args, "server_id")

	sqlText := fmt.Sprintf(`
		SELECT
			toString(toDate(stat_time_5m)) AS d,
			toInt32(toHour(stat_time_5m) * 12 + intDiv(toMinute(stat_time_5m), 5)) AS slot_idx,
			toUInt64(sum(online_count)) AS total_online
		FROM %s.dwd_server_online FINAL
		WHERE %s
		GROUP BY d, slot_idx`, s.ch.Database(), strings.Join(clauses, " AND "))

	out := map[string]map[int]uint64{}
	rows, err := s.ch.Conn().Query(ctx, sqlText, args...)
	if err != nil {
		return nil, fmt.Errorf("查询 5 分钟在线曲线失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		var idx int32
		var val uint64
		if err := rows.Scan(&d, &idx, &val); err != nil {
			return nil, err
		}
		if idx < 0 || idx >= 288 {
			continue
		}
		if out[d] == nil {
			out[d] = map[int]uint64{}
		}
		out[d][int(idx)] = val
	}
	return out, rows.Err()
}

func (s *Service) queryNewRegSlots(ctx context.Context, f Filter, dates []string) (map[string]map[int]uint64, error) {
	innerClauses := []string{"game_id = @game_id"}
	args := []any{clickhouse.Named("game_id", f.GameID)}
	innerClauses, args = appendEnvFilter(innerClauses, args, "env", f.Env)

	dateClauses := make([]string, len(dates))
	for i, d := range dates {
		p := fmt.Sprintf("dt_%d", i)
		dateClauses[i] = fmt.Sprintf("toDate(@%s)", p)
		args = append(args, clickhouse.Named(p, d))
	}
	having := []string{
		f.ScopeClause("first_srv"),
		fmt.Sprintf("toDate(reg_time) IN (%s)", strings.Join(dateClauses, ", ")),
	}
	having, args = appendInt64SliceFilter(having, args, "first_ch", "ch", f.ChannelAppIDs)
	having, args = f.appendServerFilter(having, args, "first_srv")

	sqlText := fmt.Sprintf(`
		SELECT
			toString(toDate(reg_time)) AS d,
			toInt32(toHour(reg_time) * 12 + intDiv(toMinute(reg_time), 5)) AS slot_idx,
			toUInt64(count()) AS cnt
		FROM (
			SELECT
				env,
				open_id,
				min(first_reg_time) AS reg_time,
				argMinMerge(first_channel_app_id) AS first_ch,
				argMinMerge(first_server_id) AS first_srv
			FROM %s.dim_user_first_seen
			WHERE %s
			GROUP BY env, open_id
			HAVING %s
		)
		GROUP BY d, slot_idx`, s.ch.Database(), strings.Join(innerClauses, " AND "), strings.Join(having, " AND "))

	out := map[string]map[int]uint64{}
	rows, err := s.ch.Conn().Query(ctx, sqlText, args...)
	if err != nil {
		return nil, fmt.Errorf("查询 5 分钟新增注册失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		var idx int32
		var val uint64
		if err := rows.Scan(&d, &idx, &val); err != nil {
			return nil, err
		}
		if idx < 0 || idx >= 288 {
			continue
		}
		if out[d] == nil {
			out[d] = map[int]uint64{}
		}
		out[d][int(idx)] = val
	}
	return out, rows.Err()
}

func (s *Service) queryRevenueSlots(ctx context.Context, f Filter, dates []string) (map[string]map[int]uint64, error) {
	dateClauses := make([]string, len(dates))
	args := []any{clickhouse.Named("game_id", f.GameID)}
	for i, d := range dates {
		p := fmt.Sprintf("dt_%d", i)
		dateClauses[i] = fmt.Sprintf("toDate(@%s)", p)
		args = append(args, clickhouse.Named(p, d))
	}
	createdClauses, createdArgs := orderCreatedAtDateListClauses("created_at", dates)
	args = append(args, createdArgs...)
	clauses := append([]string{
		"game_id = @game_id",
		f.ScopeClause("original_server_id"),
		"payment_status = 1",
		"paid_at IS NOT NULL",
		fmt.Sprintf("toDate(assumeNotNull(paid_at)) IN (%s)", strings.Join(dateClauses, ", ")),
	}, createdClauses...)
	clauses, args = appendEnvFilter(clauses, args, "env", f.Env)
	clauses, args = appendInt64SliceFilter(clauses, args, "channel_app_id", "ch", f.ChannelAppIDs)
	clauses, args = f.appendServerFilter(clauses, args, "original_server_id")

	sqlText := fmt.Sprintf(`
		SELECT
			toString(toDate(assumeNotNull(paid_at))) AS d,
			toInt32(toHour(assumeNotNull(paid_at)) * 12 + intDiv(toMinute(assumeNotNull(paid_at)), 5)) AS slot_idx,
			toUInt64(sum(if(paid_amount_cent > 0, paid_amount_cent, amount_cent))) AS rev
		FROM %s.dwd_game_order FINAL
		WHERE %s
		GROUP BY d, slot_idx`, s.ch.Database(), strings.Join(clauses, " AND "))

	out := map[string]map[int]uint64{}
	rows, err := s.ch.Conn().Query(ctx, sqlText, args...)
	if err != nil {
		return nil, fmt.Errorf("查询 5 分钟充值曲线失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		var idx int32
		var val uint64
		if err := rows.Scan(&d, &idx, &val); err != nil {
			return nil, err
		}
		if idx < 0 || idx >= 288 {
			continue
		}
		if out[d] == nil {
			out[d] = map[int]uint64{}
		}
		out[d][int(idx)] = val
	}
	return out, rows.Err()
}

func (s *Service) queryHourlyOrders(ctx context.Context, f Filter, dates []string) (map[string]map[int]orderMini, error) {
	dateClauses := make([]string, len(dates))
	args := []any{clickhouse.Named("game_id", f.GameID)}
	for i, d := range dates {
		p := fmt.Sprintf("dt_%d", i)
		dateClauses[i] = fmt.Sprintf("toDate(@%s)", p)
		args = append(args, clickhouse.Named(p, d))
	}
	createdClauses, createdArgs := orderCreatedAtDateListClauses("created_at", dates)
	args = append(args, createdArgs...)
	clauses := append([]string{
		"game_id = @game_id",
		f.ScopeClause("original_server_id"),
		"payment_status = 1",
		"paid_at IS NOT NULL",
		fmt.Sprintf("toDate(assumeNotNull(paid_at)) IN (%s)", strings.Join(dateClauses, ", ")),
	}, createdClauses...)
	clauses, args = appendEnvFilter(clauses, args, "env", f.Env)
	clauses, args = appendInt64SliceFilter(clauses, args, "channel_app_id", "ch", f.ChannelAppIDs)
	clauses, args = f.appendServerFilter(clauses, args, "original_server_id")

	sqlText := fmt.Sprintf(`
		SELECT
			toString(toDate(assumeNotNull(paid_at))) AS d,
			toInt32(toHour(assumeNotNull(paid_at))) AS hr,
			toUInt64(sum(if(paid_amount_cent > 0, paid_amount_cent, amount_cent))) AS rev,
			toUInt64(count()) AS ord_cnt,
			toUInt64(uniqExactIf(open_id, open_id != '')) AS payers
		FROM %s.dwd_game_order FINAL
		WHERE %s
		GROUP BY d, hr`, s.ch.Database(), strings.Join(clauses, " AND "))

	out := map[string]map[int]orderMini{}
	rows, err := s.ch.Conn().Query(ctx, sqlText, args...)
	if err != nil {
		return nil, fmt.Errorf("查询分时充值趋势失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		var hr int32
		var m orderMini
		if err := rows.Scan(&d, &hr, &m.revenueCent, &m.paidOrders, &m.payingUsers); err != nil {
			return nil, err
		}
		if out[d] == nil {
			out[d] = map[int]orderMini{}
		}
		out[d][int(hr)] = m
	}
	return out, rows.Err()
}
