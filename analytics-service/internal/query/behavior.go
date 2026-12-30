package query

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
)

const (
	BehaviorScopeCreated = "created"
	BehaviorScopeActive  = "active"
	maxLevelChartBuckets = 40
	maxStageChartItems   = 24
	defaultPageSize      = 20
	maxPageSize          = 200
)

var onlineDurationBuckets = []struct {
	Key   string
	Label string
}{
	{Key: "0_5m", Label: "≤5 分钟"},
	{Key: "5_15m", Label: "5-15 分钟"},
	{Key: "15_30m", Label: "15-30 分钟"},
	{Key: "30_60m", Label: "30-60 分钟"},
	{Key: "1_2h", Label: "1-2 小时"},
	{Key: "2_4h", Label: "2-4 小时"},
	{Key: "4h_plus", Label: ">4 小时"},
}

// ParseBehaviorScope 解析角色行为/流失统计口径：created（创角）或 active（最近活跃）。
func ParseBehaviorScope(raw string) (string, error) {
	switch strings.TrimSpace(raw) {
	case "", BehaviorScopeCreated:
		return BehaviorScopeCreated, nil
	case BehaviorScopeActive:
		return BehaviorScopeActive, nil
	default:
		return "", badReq("scope 仅支持 created 或 active")
	}
}

// ParseChurnDays 解析连续未活跃流失判定天数（默认 7，支持 1..90）。
func ParseChurnDays(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 7, nil
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < 1 || v > 90 {
		return 0, badReq("churn_days 必须为 1 到 90 之间的整数")
	}
	return v, nil
}

// ParseLevelBucketSize 解析等级分桶步长（默认 10，支持 1/5/10/20/50）。
func ParseLevelBucketSize(raw string) (int32, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 10, nil
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, badReq("bucket_size 仅支持 1、5、10、20 或 50")
	}
	switch v {
	case 1, 5, 10, 20, 50:
		return int32(v), nil
	default:
		return 0, badReq("bucket_size 仅支持 1、5、10、20 或 50")
	}
}

// ParsePagination 解析分页参数。
func ParsePagination(pageRaw, sizeRaw string, defSize, maxSize int) (int, int, error) {
	if defSize <= 0 {
		defSize = defaultPageSize
	}
	if maxSize <= 0 {
		maxSize = maxPageSize
	}
	page := 1
	if s := strings.TrimSpace(pageRaw); s != "" {
		v, err := strconv.Atoi(s)
		if err != nil || v < 1 {
			return 0, 0, badReq("page 必须为大于等于 1 的整数")
		}
		page = v
	}
	pageSize := defSize
	if s := strings.TrimSpace(sizeRaw); s != "" {
		v, err := strconv.Atoi(s)
		if err != nil || v < 1 || v > maxSize {
			return 0, 0, badReq(fmt.Sprintf("page_size 必须为 1 到 %d 之间的整数", maxSize))
		}
		pageSize = v
	}
	return page, pageSize, nil
}

// buildRoleProfileCTE 构建按 (env, role_id) 合并的最新角色画像 CTE（不含前导 WITH）。
func buildRoleProfileCTE(db string, f Filter, startDate, endDate, scope string) (string, []any) {
	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_date", startDate),
		clickhouse.Named("end_date", endDate),
	}
	where := []string{"game_id = @game_id"}
	where, args = appendEnvFilter(where, args, "env", f.Env)

	timeCol := "toDate(r_created_at)"
	if scope == BehaviorScopeActive {
		timeCol = "toDate(r_last_active_at)"
	}
	having := []string{
		f.ScopeClause("r_orig_srv"),
		timeCol + " >= toDate(@start_date)",
		timeCol + " <= toDate(@end_date)",
	}
	having, args = appendInt64SliceFilter(having, args, "r_ch_id", "ch", f.ChannelAppIDs)
	having, args = f.appendServerFilter(having, args, "r_orig_srv")

	cte := fmt.Sprintf(`roles AS (
    SELECT
        env AS r_env,
        role_id AS r_role_id,
        argMaxMerge(open_id) AS r_open_id,
        argMaxMerge(channel_app_id) AS r_ch_id,
        argMaxMerge(original_server_id) AS r_orig_srv,
        argMaxIfMerge(profession_id) AS r_prof_id,
        argMaxIfMerge(last_stage_id) AS r_last_stage_id,
        min(created_at) AS r_created_at,
        max(last_active_at) AS r_last_active_at,
        max(max_role_level) AS r_level,
        max(max_stage_num) AS r_stage_num,
        max(max_recharge_total_cent) AS r_recharge_cent
    FROM %s.dim_role_profile
    WHERE %s
    GROUP BY env, role_id
    HAVING %s
)`, db, strings.Join(where, " AND "), strings.Join(having, " AND "))
	return cte, args
}

// ============================================================
// 1. 在线时长分布
// ============================================================

type OnlineDurationSummary struct {
	TotalActiveUserDays uint64  `json:"total_active_user_days"`
	RecordedUserDays    uint64  `json:"recorded_user_days"`
	UnrecordedUserDays  uint64  `json:"unrecorded_user_days"`
	TotalOnlineSec      uint64  `json:"total_online_sec"`
	AvgOnlineMinutes    float64 `json:"avg_online_minutes"`
	RecordedAvgMinutes  float64 `json:"recorded_avg_minutes"`
	MedianOnlineMinutes float64 `json:"median_online_minutes"`
	P90OnlineMinutes    float64 `json:"p90_online_minutes"`
	AvgDailyLogins      float64 `json:"avg_daily_logins"`
}

type OnlineDurationBucket struct {
	Key            string  `json:"key"`
	Label          string  `json:"label"`
	UserDays       uint64  `json:"user_days"`
	Share          float64 `json:"share"`
	TotalOnlineSec uint64  `json:"total_online_sec"`
	AvgMinutes     float64 `json:"avg_minutes"`
	AvgLogins      float64 `json:"avg_logins"`
}

type OnlineDurationDailyRow struct {
	StatDate           string  `json:"stat_date"`
	ActiveUsers        uint64  `json:"active_users"`
	RecordedUsers      uint64  `json:"recorded_users"`
	AvgOnlineMinutes   float64 `json:"avg_online_minutes"`
	RecordedAvgMinutes float64 `json:"recorded_avg_minutes"`
	AvgLogins          float64 `json:"avg_logins"`
}

type OnlineDurationResult struct {
	StartDate string                   `json:"start_date"`
	EndDate   string                   `json:"end_date"`
	Summary   OnlineDurationSummary    `json:"summary"`
	Buckets   []OnlineDurationBucket   `json:"buckets"`
	Daily     []OnlineDurationDailyRow `json:"daily"`
}

func (s *Service) GetOnlineDuration(ctx context.Context, f Filter, startDate, endDate string) (OnlineDurationResult, error) {
	key := s.buildCacheKey("online_duration", f, startDate, endDate)
	return cachedDo(ctx, s, key, s.rangeCacheTTL(endDate), func(cCtx context.Context) (OnlineDurationResult, error) {
		return s.getOnlineDurationUncached(cCtx, f, startDate, endDate)
	})
}

func (s *Service) getOnlineDurationUncached(ctx context.Context, f Filter, startDate, endDate string) (OnlineDurationResult, error) {
	qCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	buildUserDayCTE := func() (string, []any) {
		args := []any{
			clickhouse.Named("game_id", f.GameID),
			clickhouse.Named("start_date", startDate),
			clickhouse.Named("end_date", endDate),
		}
		where := []string{
			"game_id = @game_id",
			f.ScopeClause("original_server_id"),
			"stat_date >= toDate(@start_date)",
			"stat_date <= toDate(@end_date)",
			"open_id != ''",
		}
		where, args = appendEnvFilter(where, args, "env", f.Env)
		where, args = appendInt64SliceFilter(where, args, "channel_app_id", "ch", f.ChannelAppIDs)
		where, args = f.appendServerFilter(where, args, "original_server_id")

		cte := fmt.Sprintf(`user_day AS (
    SELECT
        env AS u_env,
        stat_date AS u_date,
        open_id AS u_open_id,
        sum(online_duration_sec) AS day_sec,
        sum(login_count) AS day_logins
    FROM %s.v_daily_activity
    WHERE %s
    GROUP BY env, stat_date, open_id
)`, s.ch.Database(), strings.Join(where, " AND "))
		return cte, args
	}

	var (
		summary   OnlineDurationSummary
		bucketMap = map[string]struct{ count, sec, logins uint64 }{}
		dailyMap  = map[string]OnlineDurationDailyRow{}
		wg        sync.WaitGroup
		errMu     sync.Mutex
		firstErr  error
	)
	recordErr := func(err error) {
		if err == nil {
			return
		}
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		errMu.Unlock()
	}

	// 1. 汇总与中位数 / P90
	wg.Add(1)
	go func() {
		defer wg.Done()
		cte, args := buildUserDayCTE()
		sqlText := fmt.Sprintf(`WITH %s
SELECT
    toUInt64(count()) AS total_days,
    toUInt64(countIf(day_sec > 0)) AS rec_days,
    toUInt64(countIf(day_sec = 0)) AS unrec_days,
    toUInt64(sum(day_sec)) AS sum_sec,
    toUInt64(sum(day_logins)) AS sum_logins,
    toFloat64(quantileExactIf(0.5)(day_sec, day_sec > 0)) AS med_sec,
    toFloat64(quantileExactIf(0.9)(day_sec, day_sec > 0)) AS p90_sec
FROM user_day`, cte)
		var (
			totalDays, recDays, unrecDays, sumSec, sumLogins uint64
			medSec, p90Sec                                   float64
		)
		if err := s.ch.Conn().QueryRow(qCtx, sqlText, args...).Scan(
			&totalDays, &recDays, &unrecDays, &sumSec, &sumLogins, &medSec, &p90Sec,
		); err != nil {
			recordErr(fmt.Errorf("查询在线时长汇总失败: %w", err))
			return
		}
		summary.TotalActiveUserDays = totalDays
		summary.RecordedUserDays = recDays
		summary.UnrecordedUserDays = unrecDays
		summary.TotalOnlineSec = sumSec
		summary.AvgOnlineMinutes = safeMinutes(sumSec, totalDays)
		summary.RecordedAvgMinutes = safeMinutes(sumSec, recDays)
		if recDays > 0 {
			summary.MedianOnlineMinutes = round2(medSec / 60.0)
			summary.P90OnlineMinutes = round2(p90Sec / 60.0)
		}
		if totalDays > 0 {
			summary.AvgDailyLogins = round2(float64(sumLogins) / float64(totalDays))
		}
	}()

	// 2. 7 档在线时长分桶（仅统计有离线记录的活跃人次）
	wg.Add(1)
	go func() {
		defer wg.Done()
		cte, args := buildUserDayCTE()
		sqlText := fmt.Sprintf(`WITH %s
SELECT
    multiIf(
        day_sec <= 300, '0_5m',
        day_sec <= 900, '5_15m',
        day_sec <= 1800, '15_30m',
        day_sec <= 3600, '30_60m',
        day_sec <= 7200, '1_2h',
        day_sec <= 14400, '2_4h',
        '4h_plus'
    ) AS b_key,
    toUInt64(count()) AS b_count,
    toUInt64(sum(day_sec)) AS b_sec,
    toUInt64(sum(day_logins)) AS b_logins
FROM user_day
WHERE day_sec > 0
GROUP BY b_key`, cte)
		rows, err := s.ch.Conn().Query(qCtx, sqlText, args...)
		if err != nil {
			recordErr(fmt.Errorf("查询在线时长分桶失败: %w", err))
			return
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			var cnt, sec, logins uint64
			if err := rows.Scan(&k, &cnt, &sec, &logins); err != nil {
				recordErr(fmt.Errorf("扫描在线时长分桶失败: %w", err))
				return
			}
			bucketMap[k] = struct{ count, sec, logins uint64 }{count: cnt, sec: sec, logins: logins}
		}
		if err := rows.Err(); err != nil {
			recordErr(fmt.Errorf("读取在线时长分桶失败: %w", err))
		}
	}()

	// 3. 每日时长趋势
	wg.Add(1)
	go func() {
		defer wg.Done()
		cte, args := buildUserDayCTE()
		sqlText := fmt.Sprintf(`WITH %s
SELECT
    toString(u_date) AS d_str,
    toUInt64(count()) AS active_cnt,
    toUInt64(countIf(day_sec > 0)) AS rec_cnt,
    toUInt64(sum(day_sec)) AS sum_sec,
    toUInt64(sum(day_logins)) AS sum_logins
FROM user_day
GROUP BY u_date`, cte)
		rows, err := s.ch.Conn().Query(qCtx, sqlText, args...)
		if err != nil {
			recordErr(fmt.Errorf("查询每日在线时长趋势失败: %w", err))
			return
		}
		defer rows.Close()
		for rows.Next() {
			var d string
			var activeCnt, recCnt, sumSec, sumLogins uint64
			if err := rows.Scan(&d, &activeCnt, &recCnt, &sumSec, &sumLogins); err != nil {
				recordErr(fmt.Errorf("扫描每日在线时长趋势失败: %w", err))
				return
			}
			var avgLogins float64
			if activeCnt > 0 {
				avgLogins = round2(float64(sumLogins) / float64(activeCnt))
			}
			dailyMap[d] = OnlineDurationDailyRow{
				StatDate:           d,
				ActiveUsers:        activeCnt,
				RecordedUsers:      recCnt,
				AvgOnlineMinutes:   safeMinutes(sumSec, activeCnt),
				RecordedAvgMinutes: safeMinutes(sumSec, recCnt),
				AvgLogins:          avgLogins,
			}
		}
		if err := rows.Err(); err != nil {
			recordErr(fmt.Errorf("读取每日在线时长趋势失败: %w", err))
		}
	}()

	wg.Wait()
	if firstErr != nil {
		return OnlineDurationResult{}, firstErr
	}

	buckets := make([]OnlineDurationBucket, 0, len(onlineDurationBuckets))
	for _, meta := range onlineDurationBuckets {
		b := bucketMap[meta.Key]
		var avgLogins float64
		if b.count > 0 {
			avgLogins = round2(float64(b.logins) / float64(b.count))
		}
		buckets = append(buckets, OnlineDurationBucket{
			Key:            meta.Key,
			Label:          meta.Label,
			UserDays:       b.count,
			Share:          safePct(b.count, summary.RecordedUserDays),
			TotalOnlineSec: b.sec,
			AvgMinutes:     safeMinutes(b.sec, b.count),
			AvgLogins:      avgLogins,
		})
	}

	dates := listDates(startDate, endDate)
	daily := make([]OnlineDurationDailyRow, 0, len(dates))
	for _, d := range dates {
		if row, ok := dailyMap[d]; ok {
			daily = append(daily, row)
		} else {
			daily = append(daily, OnlineDurationDailyRow{StatDate: d})
		}
	}

	return OnlineDurationResult{
		StartDate: startDate,
		EndDate:   endDate,
		Summary:   summary,
		Buckets:   buckets,
		Daily:     daily,
	}, nil
}

// ============================================================
// 2. 等级分布与流失
// ============================================================

type LevelDistributionSummary struct {
	TotalRoles       uint64  `json:"total_roles"`
	ActiveRoles      uint64  `json:"active_roles"`
	ChurnedRoles     uint64  `json:"churned_roles"`
	OverallChurnRate float64 `json:"overall_churn_rate"`
	AvgLevel         float64 `json:"avg_level"`
	MaxLevel         int32   `json:"max_level"`
	PeakChurnBucket  string  `json:"peak_churn_bucket"`
}

type LevelBucketRow struct {
	BucketKey    string  `json:"bucket_key"`
	BucketLabel  string  `json:"bucket_label"`
	MinLevel     int32   `json:"min_level"`
	MaxLevel     int32   `json:"max_level"`
	RoleCount    uint64  `json:"role_count"`
	RoleShare    float64 `json:"role_share"`
	ActiveRoles  uint64  `json:"active_roles"`
	ChurnedRoles uint64  `json:"churned_roles"`
	ChurnRate    float64 `json:"churn_rate"`
	ChurnShare   float64 `json:"churn_share"`
	PayingRoles  uint64  `json:"paying_roles"`
	PayingShare  float64 `json:"paying_share"`
}

type LevelDistributionResult struct {
	StartDate    string                   `json:"start_date"`
	EndDate      string                   `json:"end_date"`
	Scope        string                   `json:"scope"`
	ChurnDays    int                      `json:"churn_days"`
	BucketSize   int32                    `json:"bucket_size"`
	Summary      LevelDistributionSummary `json:"summary"`
	TotalBuckets int                      `json:"total_buckets"`
	Page         int                      `json:"page"`
	PageSize     int                      `json:"page_size"`
	ChartRows    []LevelBucketRow         `json:"chart_rows"`
	Rows         []LevelBucketRow         `json:"rows"`
}

func formatLevelBucket(bucketIdx int64, bucketSize int32) (key, label string, minLv, maxLv int32) {
	if bucketIdx < 0 {
		return "lv_0", "Lv.0 (未上报)", 0, 0
	}
	step := int64(bucketSize)
	start := int32(bucketIdx*step + 1)
	end := int32((bucketIdx + 1) * step)
	if bucketSize == 1 {
		return fmt.Sprintf("lv_%d", start), fmt.Sprintf("Lv.%d", start), start, start
	}
	return fmt.Sprintf("lv_%d_%d", start, end), fmt.Sprintf("Lv.%d-%d", start, end), start, end
}

type rawLevelBucket struct {
	bucketIdx   int64
	roleCount   uint64
	churned     uint64
	paying      uint64
	levelSum    int64
	bucketMaxLv int32
}

func buildLevelBucketRows(raws []rawLevelBucket, bucketSize int32) (LevelDistributionSummary, []LevelBucketRow) {
	sort.Slice(raws, func(i, j int) bool { return raws[i].bucketIdx < raws[j].bucketIdx })

	var (
		totalRoles   uint64
		totalChurned uint64
		levelSum     int64
		maxLevel     int32
	)
	for _, r := range raws {
		totalRoles += r.roleCount
		totalChurned += r.churned
		levelSum += r.levelSum
		if r.bucketMaxLv > maxLevel {
			maxLevel = r.bucketMaxLv
		}
	}

	rows := make([]LevelBucketRow, 0, len(raws))
	var peakChurn uint64
	var peakLabel string
	for _, r := range raws {
		key, label, minLv, maxLv := formatLevelBucket(r.bucketIdx, bucketSize)
		var active uint64
		if r.roleCount >= r.churned {
			active = r.roleCount - r.churned
		}
		if r.churned > peakChurn {
			peakChurn = r.churned
			peakLabel = label
		}
		rows = append(rows, LevelBucketRow{
			BucketKey:    key,
			BucketLabel:  label,
			MinLevel:     minLv,
			MaxLevel:     maxLv,
			RoleCount:    r.roleCount,
			RoleShare:    safePct(r.roleCount, totalRoles),
			ActiveRoles:  active,
			ChurnedRoles: r.churned,
			ChurnRate:    safePct(r.churned, r.roleCount),
			ChurnShare:   safePct(r.churned, totalChurned),
			PayingRoles:  r.paying,
			PayingShare:  safePct(r.paying, r.roleCount),
		})
	}

	var activeTotal uint64
	if totalRoles >= totalChurned {
		activeTotal = totalRoles - totalChurned
	}
	var avgLv float64
	if totalRoles > 0 {
		avgLv = round2(float64(levelSum) / float64(totalRoles))
	}
	summary := LevelDistributionSummary{
		TotalRoles:       totalRoles,
		ActiveRoles:      activeTotal,
		ChurnedRoles:     totalChurned,
		OverallChurnRate: safePct(totalChurned, totalRoles),
		AvgLevel:         avgLv,
		MaxLevel:         maxLevel,
		PeakChurnBucket:  peakLabel,
	}
	return summary, rows
}

type cachedLevelBuckets struct {
	summary LevelDistributionSummary
	rows    []LevelBucketRow
}

func (s *Service) queryAllLevelBuckets(ctx context.Context, f Filter, startDate, endDate, scope string, churnDays int, bucketSize int32) (LevelDistributionSummary, []LevelBucketRow, error) {
	key := s.buildCacheKey("level_buckets", f, startDate, endDate, scope, strconv.Itoa(churnDays), strconv.Itoa(int(bucketSize)))
	res, err := cachedDo(ctx, s, key, s.rangeCacheTTL(endDate), func(cCtx context.Context) (cachedLevelBuckets, error) {
		sum, rows, err := s.queryAllLevelBucketsUncached(cCtx, f, startDate, endDate, scope, churnDays, bucketSize)
		return cachedLevelBuckets{summary: sum, rows: rows}, err
	})
	return res.summary, res.rows, err
}

func (s *Service) queryAllLevelBucketsUncached(ctx context.Context, f Filter, startDate, endDate, scope string, churnDays int, bucketSize int32) (LevelDistributionSummary, []LevelBucketRow, error) {
	qCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	cte, args := buildRoleProfileCTE(s.ch.Database(), f, startDate, endDate, scope)
	cutoff := s.nowShanghai().Add(-time.Duration(churnDays) * 24 * time.Hour).Format("2006-01-02 15:04:05")
	args = append(args,
		clickhouse.Named("churn_cutoff", cutoff),
		clickhouse.Named("bucket_size", int64(bucketSize)),
	)

	sqlText := fmt.Sprintf(`WITH %s
SELECT
    if(r_level <= 0, toInt64(-1), intDiv(toInt64(r_level) - 1, toInt64(@bucket_size))) AS bucket_idx,
    toUInt64(count()) AS role_cnt,
    toUInt64(countIf(r_last_active_at < toDateTime(@churn_cutoff, 'Asia/Shanghai'))) AS churned_cnt,
    toUInt64(countIf(r_recharge_cent > 0)) AS paying_cnt,
    toInt64(sum(toInt64(r_level))) AS lv_sum,
    toInt32(max(r_level)) AS max_lv
FROM roles
GROUP BY bucket_idx
ORDER BY bucket_idx ASC`, cte)

	rows, err := s.ch.Conn().Query(qCtx, sqlText, args...)
	if err != nil {
		return LevelDistributionSummary{}, nil, fmt.Errorf("查询等级分布失败: %w", err)
	}
	defer rows.Close()

	var raws []rawLevelBucket
	for rows.Next() {
		var r rawLevelBucket
		if err := rows.Scan(&r.bucketIdx, &r.roleCount, &r.churned, &r.paying, &r.levelSum, &r.bucketMaxLv); err != nil {
			return LevelDistributionSummary{}, nil, fmt.Errorf("扫描等级分布失败: %w", err)
		}
		raws = append(raws, r)
	}
	if err := rows.Err(); err != nil {
		return LevelDistributionSummary{}, nil, fmt.Errorf("读取等级分布失败: %w", err)
	}

	summary, allRows := buildLevelBucketRows(raws, bucketSize)
	return summary, allRows, nil
}

func (s *Service) GetLevelDistribution(ctx context.Context, f Filter, startDate, endDate, scope string, churnDays int, bucketSize int32, page, pageSize int) (LevelDistributionResult, error) {
	summary, allRows, err := s.queryAllLevelBuckets(ctx, f, startDate, endDate, scope, churnDays, bucketSize)
	if err != nil {
		return LevelDistributionResult{}, err
	}

	chartRows := make([]LevelBucketRow, len(allRows))
	copy(chartRows, allRows)
	if len(chartRows) > maxLevelChartBuckets {
		sort.Slice(chartRows, func(i, j int) bool {
			if chartRows[i].RoleCount != chartRows[j].RoleCount {
				return chartRows[i].RoleCount > chartRows[j].RoleCount
			}
			return chartRows[i].MinLevel < chartRows[j].MinLevel
		})
		chartRows = chartRows[:maxLevelChartBuckets]
		sort.Slice(chartRows, func(i, j int) bool { return chartRows[i].MinLevel < chartRows[j].MinLevel })
	}

	paged := paginateSlice(allRows, page, pageSize)
	return LevelDistributionResult{
		StartDate:    startDate,
		EndDate:      endDate,
		Scope:        scope,
		ChurnDays:    churnDays,
		BucketSize:   bucketSize,
		Summary:      summary,
		TotalBuckets: len(allRows),
		Page:         page,
		PageSize:     pageSize,
		ChartRows:    chartRows,
		Rows:         paged,
	}, nil
}

// ============================================================
// 3. 关卡推进漏斗与卡点
// ============================================================

type StageFunnelSummary struct {
	TotalRoles       uint64  `json:"total_roles"`
	ProgressedRoles  uint64  `json:"progressed_roles"`
	NoStageRoles     uint64  `json:"no_stage_roles"`
	ProgressRate     float64 `json:"progress_rate"`
	MaxStageLabel    string  `json:"max_stage_label"`
	PeakDropoffStage string  `json:"peak_dropoff_stage"`
}

type StageFunnelRow struct {
	StageID      string  `json:"stage_id"`
	StageLabel   string  `json:"stage_label"`
	StageNum     int64   `json:"stage_num"`
	IsNumeric    bool    `json:"is_numeric"`
	StoppedRoles uint64  `json:"stopped_roles"`
	ReachedRoles uint64  `json:"reached_roles"`
	ReachRate    float64 `json:"reach_rate"`
	StepPassRate float64 `json:"step_pass_rate"`
	DropoffRate  float64 `json:"dropoff_rate"`
	ChurnedRoles uint64  `json:"churned_roles"`
	ChurnRate    float64 `json:"churn_rate"`
}

type StageFunnelResult struct {
	StartDate   string             `json:"start_date"`
	EndDate     string             `json:"end_date"`
	Scope       string             `json:"scope"`
	ChurnDays   int                `json:"churn_days"`
	Search      string             `json:"search"`
	Summary     StageFunnelSummary `json:"summary"`
	TotalStages int                `json:"total_stages"`
	Page        int                `json:"page"`
	PageSize    int                `json:"page_size"`
	FunnelChart []StageFunnelRow   `json:"funnel_chart"`
	Rows        []StageFunnelRow   `json:"rows"`
}

type rawStageGroup struct {
	stageNum int64
	stageID  string
	stopped  uint64
	churned  uint64
}

func buildStageFunnel(groups []rawStageGroup) (StageFunnelSummary, []StageFunnelRow, []StageFunnelRow) {
	var (
		noStageRoles uint64
		totalRoles   uint64
		numeric      []rawStageGroup
		nonNumeric   []rawStageGroup
	)
	for _, g := range groups {
		totalRoles += g.stopped
		if g.stageNum <= 0 && strings.TrimSpace(g.stageID) == "" {
			noStageRoles += g.stopped
			continue
		}
		if g.stageNum > 0 {
			numeric = append(numeric, g)
		} else {
			nonNumeric = append(nonNumeric, g)
		}
	}

	sort.Slice(numeric, func(i, j int) bool {
		if numeric[i].stageNum != numeric[j].stageNum {
			return numeric[i].stageNum < numeric[j].stageNum
		}
		return numeric[i].stageID < numeric[j].stageID
	})
	sort.Slice(nonNumeric, func(i, j int) bool { return nonNumeric[i].stageID < nonNumeric[j].stageID })

	// 后缀累加：numeric[i] 到达人数 = >= numeric[i] 的停留人数之和
	reached := make([]uint64, len(numeric))
	var acc uint64
	for i := len(numeric) - 1; i >= 0; i-- {
		acc += numeric[i].stopped
		reached[i] = acc
	}

	numericRows := make([]StageFunnelRow, 0, len(numeric))
	for i, g := range numeric {
		stageID := g.stageID
		if stageID == "" {
			stageID = strconv.FormatInt(g.stageNum, 10)
		}
		label := "关卡 #" + stageID
		stepDen := totalRoles
		if i > 0 {
			stepDen = reached[i-1]
		}
		numericRows = append(numericRows, StageFunnelRow{
			StageID:      stageID,
			StageLabel:   label,
			StageNum:     g.stageNum,
			IsNumeric:    true,
			StoppedRoles: g.stopped,
			ReachedRoles: reached[i],
			ReachRate:    safePct(reached[i], totalRoles),
			StepPassRate: safePct(reached[i], stepDen),
			DropoffRate:  safePct(g.stopped, reached[i]),
			ChurnedRoles: g.churned,
			ChurnRate:    safePct(g.churned, g.stopped),
		})
	}

	allRows := make([]StageFunnelRow, 0, len(numericRows)+len(nonNumeric))
	allRows = append(allRows, numericRows...)
	for _, g := range nonNumeric {
		label := "关卡 #" + g.stageID
		allRows = append(allRows, StageFunnelRow{
			StageID:      g.stageID,
			StageLabel:   label,
			StageNum:     0,
			IsNumeric:    false,
			StoppedRoles: g.stopped,
			ReachedRoles: g.stopped,
			ReachRate:    safePct(g.stopped, totalRoles),
			StepPassRate: 0,
			DropoffRate:  0,
			ChurnedRoles: g.churned,
			ChurnRate:    safePct(g.churned, g.stopped),
		})
	}

	var maxStageLabel string
	if len(numericRows) > 0 {
		maxStageLabel = numericRows[len(numericRows)-1].StageLabel
	} else if len(allRows) > 0 {
		maxStageLabel = allRows[len(allRows)-1].StageLabel
	}

	var peakChurned, peakStopped uint64
	var peakDropoffStage string
	for _, r := range allRows {
		if r.ChurnedRoles > peakChurned || (r.ChurnedRoles == peakChurned && r.StoppedRoles > peakStopped) {
			if r.ChurnedRoles > 0 || r.StoppedRoles > 0 {
				peakChurned = r.ChurnedRoles
				peakStopped = r.StoppedRoles
				peakDropoffStage = r.StageLabel
			}
		}
	}

	// 图表采样：超过 maxStageChartItems 关时保留首关、末关及 Top 停留卡点关，再按关卡号升序
	chartRows := make([]StageFunnelRow, 0, min(len(numericRows), maxStageChartItems))
	if len(numericRows) <= maxStageChartItems {
		chartRows = append(chartRows, numericRows...)
	} else {
		selected := map[int]struct{}{
			0:                    {},
			len(numericRows) - 1: {},
		}
		type idxItem struct {
			idx     int
			stopped uint64
		}
		candidates := make([]idxItem, 0, len(numericRows))
		for i, r := range numericRows {
			if i == 0 || i == len(numericRows)-1 {
				continue
			}
			candidates = append(candidates, idxItem{idx: i, stopped: r.StoppedRoles})
		}
		sort.Slice(candidates, func(i, j int) bool {
			if candidates[i].stopped != candidates[j].stopped {
				return candidates[i].stopped > candidates[j].stopped
			}
			return candidates[i].idx < candidates[j].idx
		})
		for _, c := range candidates {
			if len(selected) >= maxStageChartItems {
				break
			}
			selected[c.idx] = struct{}{}
		}
		indices := make([]int, 0, len(selected))
		for i := range selected {
			indices = append(indices, i)
		}
		sort.Ints(indices)
		for _, i := range indices {
			chartRows = append(chartRows, numericRows[i])
		}
	}

	var progressed uint64
	if totalRoles >= noStageRoles {
		progressed = totalRoles - noStageRoles
	}
	summary := StageFunnelSummary{
		TotalRoles:       totalRoles,
		ProgressedRoles:  progressed,
		NoStageRoles:     noStageRoles,
		ProgressRate:     safePct(progressed, totalRoles),
		MaxStageLabel:    maxStageLabel,
		PeakDropoffStage: peakDropoffStage,
	}
	return summary, chartRows, allRows
}

type cachedStageRows struct {
	summary   StageFunnelSummary
	chartRows []StageFunnelRow
	allRows   []StageFunnelRow
}

func (s *Service) queryAllStageRows(ctx context.Context, f Filter, startDate, endDate, scope string, churnDays int, search string) (StageFunnelSummary, []StageFunnelRow, []StageFunnelRow, error) {
	key := s.buildCacheKey("stage_rows", f, startDate, endDate, scope, strconv.Itoa(churnDays), strings.ToLower(strings.TrimSpace(search)))
	res, err := cachedDo(ctx, s, key, s.rangeCacheTTL(endDate), func(cCtx context.Context) (cachedStageRows, error) {
		sum, chartRows, allRows, err := s.queryAllStageRowsUncached(cCtx, f, startDate, endDate, scope, churnDays, search)
		return cachedStageRows{summary: sum, chartRows: chartRows, allRows: allRows}, err
	})
	return res.summary, res.chartRows, res.allRows, err
}

func (s *Service) queryAllStageRowsUncached(ctx context.Context, f Filter, startDate, endDate, scope string, churnDays int, search string) (StageFunnelSummary, []StageFunnelRow, []StageFunnelRow, error) {
	qCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	cte, args := buildRoleProfileCTE(s.ch.Database(), f, startDate, endDate, scope)
	cutoff := s.nowShanghai().Add(-time.Duration(churnDays) * 24 * time.Hour).Format("2006-01-02 15:04:05")
	args = append(args, clickhouse.Named("churn_cutoff", cutoff))

	sqlText := fmt.Sprintf(`WITH %s
SELECT
    r_stage_num AS s_num,
    if(r_stage_num > 0, toString(r_stage_num), r_last_stage_id) AS s_id,
    toUInt64(count()) AS stopped_cnt,
    toUInt64(countIf(r_last_active_at < toDateTime(@churn_cutoff, 'Asia/Shanghai'))) AS churned_cnt
FROM roles
GROUP BY s_num, s_id`, cte)

	rows, err := s.ch.Conn().Query(qCtx, sqlText, args...)
	if err != nil {
		return StageFunnelSummary{}, nil, nil, fmt.Errorf("查询关卡推进漏斗失败: %w", err)
	}
	defer rows.Close()

	var groups []rawStageGroup
	for rows.Next() {
		var g rawStageGroup
		if err := rows.Scan(&g.stageNum, &g.stageID, &g.stopped, &g.churned); err != nil {
			return StageFunnelSummary{}, nil, nil, fmt.Errorf("扫描关卡推进漏斗失败: %w", err)
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return StageFunnelSummary{}, nil, nil, fmt.Errorf("读取关卡推进漏斗失败: %w", err)
	}

	summary, chartRows, allRows := buildStageFunnel(groups)

	trimmed := strings.ToLower(strings.TrimSpace(search))
	if trimmed != "" {
		filtered := make([]StageFunnelRow, 0)
		for _, r := range allRows {
			if strings.Contains(strings.ToLower(r.StageID), trimmed) ||
				strings.Contains(strings.ToLower(r.StageLabel), trimmed) {
				filtered = append(filtered, r)
			}
		}
		allRows = filtered
	}

	return summary, chartRows, allRows, nil
}

func (s *Service) GetStageFunnel(ctx context.Context, f Filter, startDate, endDate, scope string, churnDays int, search string, page, pageSize int) (StageFunnelResult, error) {
	summary, chartRows, filteredRows, err := s.queryAllStageRows(ctx, f, startDate, endDate, scope, churnDays, search)
	if err != nil {
		return StageFunnelResult{}, err
	}
	paged := paginateSlice(filteredRows, page, pageSize)
	return StageFunnelResult{
		StartDate:   startDate,
		EndDate:     endDate,
		Scope:       scope,
		ChurnDays:   churnDays,
		Search:      strings.TrimSpace(search),
		Summary:     summary,
		TotalStages: len(filteredRows),
		Page:        page,
		PageSize:    pageSize,
		FunnelChart: chartRows,
		Rows:        paged,
	}, nil
}

// ============================================================
// 4. 职业分布与付费表现
// ============================================================

type ProfessionRow struct {
	ProfessionID   string  `json:"profession_id"`
	ProfessionName string  `json:"profession_name"`
	RoleCount      uint64  `json:"role_count"`
	RoleShare      float64 `json:"role_share"`
	ActiveRoles    uint64  `json:"active_roles"`
	ChurnedRoles   uint64  `json:"churned_roles"`
	ChurnRate      float64 `json:"churn_rate"`
	AvgLevel       float64 `json:"avg_level"`
	PayingRoles    uint64  `json:"paying_roles"`
	PayRate        float64 `json:"pay_rate"`
	RevenueCent    uint64  `json:"revenue_cent"`
	RevenueShare   float64 `json:"revenue_share"`
	PaidOrders     uint64  `json:"paid_orders"`
	ARPU           float64 `json:"arpu"`
	ARPPU          float64 `json:"arppu"`
}

type ProfessionStatsResult struct {
	StartDate string          `json:"start_date"`
	EndDate   string          `json:"end_date"`
	Scope     string          `json:"scope"`
	ChurnDays int             `json:"churn_days"`
	Summary   ProfessionRow   `json:"summary"`
	Rows      []ProfessionRow `json:"rows"`
}

func displayProfessionName(profID, profName string) string {
	id := strings.TrimSpace(profID)
	if id == "" {
		return "未上报职业"
	}
	if name := strings.TrimSpace(profName); name != "" {
		return name
	}
	return "职业 #" + id
}

func (s *Service) GetProfessionStats(ctx context.Context, f Filter, startDate, endDate, scope string, churnDays int) (ProfessionStatsResult, error) {
	key := s.buildCacheKey("profession_stats", f, startDate, endDate, scope, strconv.Itoa(churnDays))
	return cachedDo(ctx, s, key, s.rangeCacheTTL(endDate), func(cCtx context.Context) (ProfessionStatsResult, error) {
		return s.getProfessionStatsUncached(cCtx, f, startDate, endDate, scope, churnDays)
	})
}

func (s *Service) getProfessionStatsUncached(ctx context.Context, f Filter, startDate, endDate, scope string, churnDays int) (ProfessionStatsResult, error) {
	qCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	type rawProf struct {
		profID  string
		roles   uint64
		churned uint64
		lvSum   int64
		payers  uint64
		revCent uint64
		orders  uint64
	}

	var (
		raws     []rawProf
		nameMap  = map[string]string{}
		wg       sync.WaitGroup
		errMu    sync.Mutex
		firstErr error
	)
	recordErr := func(err error) {
		if err == nil {
			return
		}
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		errMu.Unlock()
	}

	// 1. 职业分布 + 真实订单营收
	wg.Add(1)
	go func() {
		defer wg.Done()
		roleCTE, args := buildRoleProfileCTE(s.ch.Database(), f, startDate, endDate, scope)
		cutoff := s.nowShanghai().Add(-time.Duration(churnDays) * 24 * time.Hour).Format("2006-01-02 15:04:05")
		args = append(args, clickhouse.Named("churn_cutoff", cutoff))

		ordWhere := []string{
			"game_id = @game_id",
			f.ScopeClause("original_server_id"),
			"payment_status = 1",
			"paid_at IS NOT NULL",
			"role_id != ''",
			"role_id IN (SELECT r_role_id FROM roles)",
		}
		if scope == BehaviorScopeCreated {
			ordWhere = append(ordWhere, "created_at >= toDateTime(@start_date, 'Asia/Shanghai') - INTERVAL 1 DAY")
		}
		ordWhere, _ = appendEnvFilter(ordWhere, nil, "env", f.Env)

		sqlText := fmt.Sprintf(`WITH %s,
role_orders AS (
    SELECT
        env AS o_env,
        role_id AS o_role_id,
        toUInt64(sum(if(paid_amount_cent > 0, paid_amount_cent, amount_cent))) AS ord_rev_cent,
        toUInt64(count()) AS ord_cnt
    FROM %s.dwd_game_order FINAL
    WHERE %s
    GROUP BY env, role_id
)
SELECT
    r.r_prof_id AS p_id,
    toUInt64(count()) AS role_cnt,
    toUInt64(countIf(r.r_last_active_at < toDateTime(@churn_cutoff, 'Asia/Shanghai'))) AS churned_cnt,
    toInt64(sum(toInt64(r.r_level))) AS lv_sum,
    toUInt64(countIf(o.ord_rev_cent > 0)) AS payer_cnt,
    toUInt64(sum(o.ord_rev_cent)) AS rev_cent,
    toUInt64(sum(o.ord_cnt)) AS order_cnt
FROM roles AS r
LEFT JOIN role_orders AS o ON r.r_env = o.o_env AND r.r_role_id = o.o_role_id
GROUP BY p_id`, roleCTE, s.ch.Database(), strings.Join(ordWhere, " AND "))

		rows, err := s.ch.Conn().Query(qCtx, sqlText, args...)
		if err != nil {
			recordErr(fmt.Errorf("查询职业分布失败: %w", err))
			return
		}
		defer rows.Close()
		for rows.Next() {
			var p rawProf
			if err := rows.Scan(&p.profID, &p.roles, &p.churned, &p.lvSum, &p.payers, &p.revCent, &p.orders); err != nil {
				recordErr(fmt.Errorf("扫描职业分布失败: %w", err))
				return
			}
			raws = append(raws, p)
		}
		if err := rows.Err(); err != nil {
			recordErr(fmt.Errorf("读取职业分布失败: %w", err))
		}
	}()

	// 2. 职业名称映射（argMaxIf 天然幂等无需 FINAL；限定创角/登录事件及时间窗口并做 10 分钟缓存）
	wg.Add(1)
	go func() {
		defer wg.Done()
		nameSince := s.nowShanghai().AddDate(0, 0, -30).Format("2006-01-02")
		if startDate != "" && startDate < nameSince {
			nameSince = startDate
		}
		m, err := cachedDo(qCtx, s, s.buildCacheKey("profession_names", f, nameSince), professionNameCacheTTL, func(cCtx context.Context) (map[string]string, error) {
			args := []any{
				clickhouse.Named("game_id", f.GameID),
				clickhouse.Named("name_since", nameSince),
			}
			where := []string{
				"game_id = @game_id",
				f.ScopeClause("original_server_id"),
				"event_type IN ('role_create', 'role_login')",
				"toDate(event_time) >= toDate(@name_since)",
				"profession_id != ''",
			}
			where, args = appendEnvFilter(where, args, "env", f.Env)

			sqlText := fmt.Sprintf(`SELECT
    profession_id AS p_id,
    argMaxIf(profession_name, event_time, profession_name != '') AS p_name
FROM %s.dwd_role_event
WHERE %s
GROUP BY p_id
LIMIT 500`, s.ch.Database(), strings.Join(where, " AND "))
			rows, err := s.ch.Conn().Query(cCtx, sqlText, args...)
			if err != nil {
				return nil, fmt.Errorf("查询职业名称映射失败: %w", err)
			}
			defer rows.Close()
			out := map[string]string{}
			for rows.Next() {
				var id, name string
				if err := rows.Scan(&id, &name); err != nil {
					return nil, fmt.Errorf("扫描职业名称映射失败: %w", err)
				}
				if strings.TrimSpace(name) != "" {
					out[strings.TrimSpace(id)] = strings.TrimSpace(name)
				}
			}
			if err := rows.Err(); err != nil {
				return nil, fmt.Errorf("读取职业名称映射失败: %w", err)
			}
			return out, nil
		})
		if err != nil {
			recordErr(err)
			return
		}
		nameMap = m
	}()

	wg.Wait()
	if firstErr != nil {
		return ProfessionStatsResult{}, firstErr
	}

	var (
		totRoles   uint64
		totChurned uint64
		totLvSum   int64
		totPayers  uint64
		totRev     uint64
		totOrders  uint64
	)
	for _, r := range raws {
		totRoles += r.roles
		totChurned += r.churned
		totLvSum += r.lvSum
		totPayers += r.payers
		totRev += r.revCent
		totOrders += r.orders
	}

	rows := make([]ProfessionRow, 0, len(raws))
	for _, r := range raws {
		id := strings.TrimSpace(r.profID)
		var active uint64
		if r.roles >= r.churned {
			active = r.roles - r.churned
		}
		var avgLv float64
		if r.roles > 0 {
			avgLv = round2(float64(r.lvSum) / float64(r.roles))
		}
		rows = append(rows, ProfessionRow{
			ProfessionID:   id,
			ProfessionName: displayProfessionName(id, nameMap[id]),
			RoleCount:      r.roles,
			RoleShare:      safePct(r.roles, totRoles),
			ActiveRoles:    active,
			ChurnedRoles:   r.churned,
			ChurnRate:      safePct(r.churned, r.roles),
			AvgLevel:       avgLv,
			PayingRoles:    r.payers,
			PayRate:        safePct(r.payers, r.roles),
			RevenueCent:    r.revCent,
			RevenueShare:   safePct(r.revCent, totRev),
			PaidOrders:     r.orders,
			ARPU:           safeYuanRatio(r.revCent, r.roles),
			ARPPU:          safeYuanRatio(r.revCent, r.payers),
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].RoleCount != rows[j].RoleCount {
			return rows[i].RoleCount > rows[j].RoleCount
		}
		return rows[i].ProfessionID < rows[j].ProfessionID
	})

	var totActive uint64
	if totRoles >= totChurned {
		totActive = totRoles - totChurned
	}
	var totAvgLv float64
	if totRoles > 0 {
		totAvgLv = round2(float64(totLvSum) / float64(totRoles))
	}
	summary := ProfessionRow{
		ProfessionID:   "__all__",
		ProfessionName: "全部职业汇总",
		RoleCount:      totRoles,
		RoleShare:      100,
		ActiveRoles:    totActive,
		ChurnedRoles:   totChurned,
		ChurnRate:      safePct(totChurned, totRoles),
		AvgLevel:       totAvgLv,
		PayingRoles:    totPayers,
		PayRate:        safePct(totPayers, totRoles),
		RevenueCent:    totRev,
		RevenueShare:   100,
		PaidOrders:     totOrders,
		ARPU:           safeYuanRatio(totRev, totRoles),
		ARPPU:          safeYuanRatio(totRev, totPayers),
	}
	if totRoles == 0 {
		summary.RoleShare = 0
	}
	if totRev == 0 {
		summary.RevenueShare = 0
	}

	return ProfessionStatsResult{
		StartDate: startDate,
		EndDate:   endDate,
		Scope:     scope,
		ChurnDays: churnDays,
		Summary:   summary,
		Rows:      rows,
	}, nil
}

func paginateSlice[T any](items []T, page, pageSize int) []T {
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = defaultPageSize
	}
	start := (page - 1) * pageSize
	if start >= len(items) {
		return []T{}
	}
	end := start + pageSize
	if end > len(items) {
		end = len(items)
	}
	out := make([]T, end-start)
	copy(out, items[start:end])
	return out
}
