package query

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"hitall.com/middle-platform/analytics-service/internal/ch"
)

const (
	EntityOpenID = "open_id"
	EntityRoleID = "role_id"

	RetentionActive           = "active"
	RetentionPayingActive     = "paying_active"
	RetentionPayingRepurchase = "paying_repurchase"
)

// ParseEntityType 解析留存分析主体口径（open_id=按账号，role_id=按角色/uid）。
func ParseEntityType(raw string) (string, error) {
	switch strings.TrimSpace(raw) {
	case "", EntityOpenID:
		return EntityOpenID, nil
	case EntityRoleID:
		return EntityRoleID, nil
	default:
		return "", badReq("entity_type 仅支持 open_id 或 role_id")
	}
}

// ParseRetentionType 解析留存类型（active / paying_active / paying_repurchase）。
func ParseRetentionType(raw string) (string, error) {
	switch strings.TrimSpace(raw) {
	case "", RetentionActive:
		return RetentionActive, nil
	case RetentionPayingActive:
		return RetentionPayingActive, nil
	case RetentionPayingRepurchase:
		return RetentionPayingRepurchase, nil
	default:
		return "", badReq("retention_type 仅支持 active、paying_active 或 paying_repurchase")
	}
}

// PayBucketDef 定义 D0 累计充值（分）分层边界（无断层全覆盖）。
type PayBucketDef struct {
	Key     string
	Label   string
	MinCent uint64
	MaxCent uint64 // 0 表示无上限
}

// RetentionPayBuckets 为 8 档无断层付费分层定义（单位：分）。
var RetentionPayBuckets = []PayBucketDef{
	{Key: "unpaid", Label: "0元(未付费)", MinCent: 0, MaxCent: 0},
	{Key: "0_6", Label: "0.01-6元", MinCent: 1, MaxCent: 600},
	{Key: "7_49", Label: "7-49元", MinCent: 601, MaxCent: 4999},
	{Key: "50_100", Label: "50-100元", MinCent: 5000, MaxCent: 10000},
	{Key: "101_200", Label: "101-200元", MinCent: 10001, MaxCent: 20000},
	{Key: "201_500", Label: "201-500元", MinCent: 20001, MaxCent: 50000},
	{Key: "501_1000", Label: "501-1000元", MinCent: 50001, MaxCent: 100000},
	{Key: "1000_plus", Label: "1000元+", MinCent: 100001, MaxCent: 0},
}

// ClassifyPayBucket 将 D0 累计充值金额（分）归入对应档位 key。
func ClassifyPayBucket(cent uint64) string {
	switch {
	case cent == 0:
		return "unpaid"
	case cent <= 600:
		return "0_6"
	case cent <= 4999:
		return "7_49"
	case cent <= 10000:
		return "50_100"
	case cent <= 20000:
		return "101_200"
	case cent <= 50000:
		return "201_500"
	case cent <= 100000:
		return "501_1000"
	default:
		return "1000_plus"
	}
}

func payBucketSQLCase(expr string) string {
	return fmt.Sprintf(`multiIf(
    %s = 0, 'unpaid',
    %s <= 600, '0_6',
    %s <= 4999, '7_49',
    %s <= 10000, '50_100',
    %s <= 20000, '101_200',
    %s <= 50000, '201_500',
    %s <= 100000, '501_1000',
    '1000_plus'
)`, expr, expr, expr, expr, expr, expr, expr)
}

type RetentionPayBucketRow struct {
	BucketKey   string          `json:"bucket_key"`
	BucketLabel string          `json:"bucket_label"`
	CohortSize  uint64          `json:"cohort_size"`
	SharePct    float64         `json:"share_pct"`
	Cells       []RetentionCell `json:"cells"`
}

type RetentionPayBucketResult struct {
	StartDate     string                  `json:"start_date"`
	EndDate       string                  `json:"end_date"`
	CohortType    string                  `json:"cohort_type"`
	EntityType    string                  `json:"entity_type"`
	RetentionType string                  `json:"retention_type"`
	Horizons      []int                   `json:"horizons"`
	Summary       RetentionPayBucketRow   `json:"summary"`
	Rows          []RetentionPayBucketRow `json:"rows"`
}

// buildEntityCohortCTE 构建统一输出 (env, entity_id, cohort_date) 的分群 CTE。
// 角色新增注册只取账号首创角色；滚服和全部创角按 (env, role_id) 归属。
func buildEntityCohortCTE(db string, f Filter, startDate, endDate, cohortType, entityType string) (string, []any) {
	if entityType != EntityRoleID {
		base, args := buildCohortCTE(db, f, startDate, endDate, cohortType)
		// 将输出列 open_id 统一别名为 entity_id，保持后续 JOIN 逻辑统一
		wrapped := base + `,
entity_cohort AS (
    SELECT env, open_id AS entity_id, cohort_date
    FROM cohort
)`
		return wrapped, args
	}

	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_date", startDate),
		clickhouse.Named("end_date", endDate),
	}
	where := []string{"game_id = @game_id"}
	where, args = appendEnvFilter(where, args, "env", f.Env)

	having := []string{
		"cohort_date >= toDate(@start_date)",
		"cohort_date <= toDate(@end_date)",
	}
	having, args = appendInt64SliceFilter(having, args, "first_ch", "ch", f.ChannelAppIDs)
	having, args = f.appendServerFilter(having, args, "first_srv")

	if cohortType != CohortRollingReg && cohortType != CohortAllCreate {
		// 先在账号全历史上合并首次创角状态，再按首创日期、渠道和区服筛选。
		having = append(having, f.ScopeClause("first_srv"))
		cte := fmt.Sprintf(`entity_cohort AS (
    SELECT
        env,
        argMinMerge(first_role_id) AS entity_id,
        toDate(min(first_reg_time)) AS cohort_date,
        argMinMerge(first_channel_app_id) AS first_ch,
        argMinMerge(first_server_id) AS first_srv
    FROM %s.dim_user_first_seen
    WHERE %s
    GROUP BY env, open_id
    HAVING entity_id != '' AND %s
)`, db, strings.Join(where, " AND "), strings.Join(having, " AND "))
		return cte, args
	}

	evWhere := append(where, f.ScopeClause("original_server_id"), "event_type = 'role_create'", "role_id != ''")
	if cohortType == CohortRollingReg {
		cte := fmt.Sprintf(`first_seen AS (
    SELECT env, open_id, argMinMerge(first_channel_app_id) AS first_ch, argMinMerge(first_server_id) AS first_srv
    FROM %s.dim_user_first_seen
    WHERE %s
    GROUP BY env, open_id
    HAVING %s
),
role_created AS (
    SELECT
        env,
        role_id AS entity_id,
        argMin(open_id, event_time) AS owner_id,
        toDate(min(event_time)) AS cohort_date,
        argMin(channel_app_id, event_time) AS first_ch,
        argMin(original_server_id, event_time) AS first_srv
    FROM %s.dwd_role_event
    WHERE %s
    GROUP BY env, role_id
    HAVING %s
),
entity_cohort AS (
    SELECT rc.env AS env, rc.entity_id AS entity_id, rc.cohort_date AS cohort_date
    FROM role_created AS rc
    LEFT JOIN first_seen AS fs ON rc.env = fs.env AND rc.owner_id = fs.open_id
    WHERE fs.first_srv != '' AND %s
)`, db, strings.Join(where, " AND "), f.ScopeClause("first_srv"),
			db, strings.Join(evWhere, " AND "), strings.Join(having, " AND "), f.changedServer("rc.first_srv", "rc.env", "rc.first_ch"))
		return cte, args
	}

	cte := fmt.Sprintf(`entity_cohort AS (
    SELECT
        env,
        role_id AS entity_id,
        toDate(min(event_time)) AS cohort_date,
        argMin(channel_app_id, event_time) AS first_ch,
        argMin(original_server_id, event_time) AS first_srv
    FROM %s.dwd_role_event
    WHERE %s
    GROUP BY env, role_id
    HAVING %s
)`, db, strings.Join(evWhere, " AND "), strings.Join(having, " AND "))
	return cte, args
}

func (s *Service) buildEntityFollowCTE(f Filter, startDate, actEndStr, entityType, retentionType string, args []any) (string, []any) {
	entityCol := "open_id"
	if entityType == EntityRoleID {
		entityCol = "role_id"
	}

	if retentionType == RetentionPayingRepurchase {
		ordWhere := append([]string{
			"game_id = @game_id",
			f.ScopeClause("original_server_id"),
			"payment_status = 1",
			"paid_at IS NOT NULL",
			entityCol + " != ''",
			"toDate(assumeNotNull(paid_at)) > toDate(@start_date)",
			"toDate(assumeNotNull(paid_at)) <= toDate(@act_end_date)",
		}, orderCreatedAtClauses("created_at", "start_date", "act_end_date")...)
		args = append(args, clickhouse.Named("act_end_date", actEndStr))
		ordWhere, args = appendEnvFilter(ordWhere, args, "env", f.Env)
		cte := fmt.Sprintf(`follow_events AS (
    SELECT DISTINCT env, %s AS entity_id, toDate(assumeNotNull(paid_at)) AS act_date
    FROM %s.dwd_game_order FINAL
    WHERE %s
)`, entityCol, s.ch.Database(), strings.Join(ordWhere, " AND "))
		return cte, args
	}

	// active 或 paying_active：后续回访看活跃
	args = append(args, clickhouse.Named("act_end_date", actEndStr))
	if entityType == EntityRoleID {
		evWhere := []string{
			"game_id = @game_id",
			f.ScopeClause("original_server_id"),
			"role_id != ''",
			"toDate(event_time) > toDate(@start_date)",
			"toDate(event_time) <= toDate(@act_end_date)",
		}
		evWhere, args = appendEnvFilter(evWhere, args, "env", f.Env)
		cte := fmt.Sprintf(`follow_events AS (
    SELECT DISTINCT env, role_id AS entity_id, toDate(event_time) AS act_date
    FROM %s.dwd_role_event
    WHERE %s
)`, s.ch.Database(), strings.Join(evWhere, " AND "))
		return cte, args
	}

	actWhere := []string{
		"game_id = @game_id",
		f.ScopeClause("original_server_id"),
		"stat_date > toDate(@start_date)",
		"stat_date <= toDate(@act_end_date)",
	}
	actWhere, args = appendEnvFilter(actWhere, args, "env", f.Env)
	cte := fmt.Sprintf(`follow_events AS (
    SELECT DISTINCT env, open_id AS entity_id, stat_date AS act_date
    FROM %s.dwd_user_daily_activity
    WHERE %s
)`, s.ch.Database(), strings.Join(actWhere, " AND "))
	return cte, args
}

func entityRetentionHorizonExprs() string {
	parts := make([]string, len(retentionHorizons))
	for i, d := range retentionHorizons {
		parts[i] = fmt.Sprintf(
			"uniqExactIf(tuple(c.env, c.entity_id), a.act_date >= toDate('2000-01-01') AND dateDiff('day', c.cohort_date, a.act_date) = %d) AS d%d_ret",
			d, d,
		)
	}
	return strings.Join(parts, ",\n    ")
}

// GetRetentionCohortWithOptions 返回支持主体口径（账号/角色）与留存类型（活跃/付费活跃/付费复购）的分群留存矩阵。
func (s *Service) GetRetentionCohortWithOptions(ctx context.Context, f Filter, startDate, endDate, cohortType, entityType, retentionType string) (RetentionCohortResult, error) {
	key := s.buildCacheKey("retention_cohort", f, startDate, endDate, cohortType, entityType, retentionType)
	return cachedDo(ctx, s, key, s.rangeCacheTTL(endDate), func(cCtx context.Context) (RetentionCohortResult, error) {
		return s.getRetentionCohortUncached(cCtx, f, startDate, endDate, cohortType, entityType, retentionType)
	})
}

func (s *Service) getRetentionCohortUncached(ctx context.Context, f Filter, startDate, endDate, cohortType, entityType, retentionType string) (RetentionCohortResult, error) {
	today := s.nowShanghai()
	todayDay := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, ch.ShanghaiLoc)
	endDT, _ := time.ParseInLocation("2006-01-02", endDate, ch.ShanghaiLoc)
	actEndDT := endDT.AddDate(0, 0, 30)
	if actEndDT.After(todayDay) {
		actEndDT = todayDay
	}
	actEndStr := actEndDT.Format("2006-01-02")

	entityCol := "open_id"
	if entityType == EntityRoleID {
		entityCol = "role_id"
	}

	cohortCTE, args := buildEntityCohortCTE(s.ch.Database(), f, startDate, endDate, cohortType, entityType)
	followCTE, args := s.buildEntityFollowCTE(f, startDate, actEndStr, entityType, retentionType, args)

	var sqlText string
	if isPayingRetention(retentionType) {
		d0OrdWhere := append([]string{
			"game_id = @game_id",
			f.ScopeClause("original_server_id"),
			"payment_status = 1",
			"paid_at IS NOT NULL",
			entityCol + " != ''",
			"toDate(assumeNotNull(paid_at)) >= toDate(@start_date)",
			"toDate(assumeNotNull(paid_at)) <= toDate(@end_date)",
		}, orderCreatedAtClauses("created_at", "start_date", "end_date")...)
		d0OrdWhere, args = appendEnvFilter(d0OrdWhere, args, "env", f.Env)
		// 付费留存：分母为 cohort_date 当天有成功支付的主体（与账号/角色口径一致）
		sqlText = fmt.Sprintf(`WITH
%s,
d0_payers AS (
    SELECT DISTINCT env, %s AS entity_id, toDate(assumeNotNull(paid_at)) AS pay_date
    FROM %s.dwd_game_order FINAL
    WHERE %s
),
base_cohort AS (
    SELECT c.env AS env, c.entity_id AS entity_id, c.cohort_date AS cohort_date
    FROM entity_cohort AS c
    INNER JOIN d0_payers AS p ON c.env = p.env AND c.entity_id = p.entity_id AND c.cohort_date = p.pay_date
),
%s
SELECT
    toString(c.cohort_date) AS cohort_date_str,
    uniqExact(tuple(c.env, c.entity_id)) AS cohort_size,
    %s
FROM base_cohort AS c
LEFT JOIN follow_events AS a ON c.env = a.env AND c.entity_id = a.entity_id
GROUP BY c.cohort_date
ORDER BY c.cohort_date ASC`, cohortCTE, entityCol, s.ch.Database(), strings.Join(d0OrdWhere, " AND "), followCTE, entityRetentionHorizonExprs())
	} else {
		sqlText = fmt.Sprintf(`WITH
%s,
%s
SELECT
    toString(c.cohort_date) AS cohort_date_str,
    uniqExact(tuple(c.env, c.entity_id)) AS cohort_size,
    %s
FROM entity_cohort AS c
LEFT JOIN follow_events AS a ON c.env = a.env AND c.entity_id = a.entity_id
GROUP BY c.cohort_date
ORDER BY c.cohort_date ASC`, cohortCTE, followCTE, entityRetentionHorizonExprs())
	}

	qCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	rows, err := s.ch.Conn().Query(qCtx, sqlText, args...)
	if err != nil {
		return RetentionCohortResult{}, fmt.Errorf("查询留存分群失败: %w", err)
	}
	defer rows.Close()

	raw := map[string]retentionRawRow{}
	for rows.Next() {
		var (
			dateStr    string
			cohortSize uint64
			dVals      [9]uint64
		)
		if err := rows.Scan(
			&dateStr, &cohortSize,
			&dVals[0], &dVals[1], &dVals[2], &dVals[3], &dVals[4],
			&dVals[5], &dVals[6], &dVals[7], &dVals[8],
		); err != nil {
			return RetentionCohortResult{}, fmt.Errorf("扫描留存分群失败: %w", err)
		}
		m := make(map[int]uint64, len(retentionHorizons))
		for i, d := range retentionHorizons {
			m[d] = dVals[i]
		}
		raw[dateStr] = retentionRawRow{cohortSize: cohortSize, retained: m}
	}
	if err := rows.Err(); err != nil {
		return RetentionCohortResult{}, fmt.Errorf("读取留存分群失败: %w", err)
	}

	res := buildRetentionResult(startDate, endDate, cohortType, today, raw)
	res.EntityType = entityType
	res.RetentionType = retentionType
	return res, nil
}

func isPayingRetention(retentionType string) bool {
	return retentionType == RetentionPayingActive || retentionType == RetentionPayingRepurchase
}

func buildRetentionBucketCTE(retentionType string) string {
	// 与留存矩阵同口径：只有普通活跃留存保留 D0 无成功订单的主体。
	join := "LEFT JOIN"
	if isPayingRetention(retentionType) {
		join = "INNER JOIN"
	}
	return fmt.Sprintf(`bucketed AS (
    SELECT
        c.env AS env,
        c.entity_id AS entity_id,
        c.cohort_date AS cohort_date,
        %s AS bucket_key
    FROM entity_cohort AS c
    %s d0_pay AS p ON c.env = p.env AND c.entity_id = p.entity_id AND c.cohort_date = p.pay_date
)`, payBucketSQLCase("coalesce(p.d0_cent, 0)"), join)
}

// GetRetentionByPayBucket 按 D0 当日累计充值 8 档分层统计留存率（仅对成熟分群加权）。
func (s *Service) GetRetentionByPayBucket(ctx context.Context, f Filter, startDate, endDate, cohortType, entityType, retentionType string) (RetentionPayBucketResult, error) {
	key := s.buildCacheKey("retention_pay_buckets", f, startDate, endDate, cohortType, entityType, retentionType)
	return cachedDo(ctx, s, key, s.rangeCacheTTL(endDate), func(cCtx context.Context) (RetentionPayBucketResult, error) {
		return s.getRetentionByPayBucketUncached(cCtx, f, startDate, endDate, cohortType, entityType, retentionType)
	})
}

func (s *Service) getRetentionByPayBucketUncached(ctx context.Context, f Filter, startDate, endDate, cohortType, entityType, retentionType string) (RetentionPayBucketResult, error) {
	today := s.nowShanghai()
	todayDay := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, ch.ShanghaiLoc)
	endDT, _ := time.ParseInLocation("2006-01-02", endDate, ch.ShanghaiLoc)
	actEndDT := endDT.AddDate(0, 0, 30)
	if actEndDT.After(todayDay) {
		actEndDT = todayDay
	}
	actEndStr := actEndDT.Format("2006-01-02")

	entityCol := "open_id"
	if entityType == EntityRoleID {
		entityCol = "role_id"
	}

	cohortCTE, args := buildEntityCohortCTE(s.ch.Database(), f, startDate, endDate, cohortType, entityType)
	followCTE, args := s.buildEntityFollowCTE(f, startDate, actEndStr, entityType, retentionType, args)

	d0OrdWhere := append([]string{
		"game_id = @game_id",
		f.ScopeClause("original_server_id"),
		"payment_status = 1",
		"paid_at IS NOT NULL",
		entityCol + " != ''",
		"toDate(assumeNotNull(paid_at)) >= toDate(@start_date)",
		"toDate(assumeNotNull(paid_at)) <= toDate(@end_date)",
	}, orderCreatedAtClauses("created_at", "start_date", "end_date")...)
	d0OrdWhere, args = appendEnvFilter(d0OrdWhere, args, "env", f.Env)

	sqlText := fmt.Sprintf(`WITH
%s,
d0_pay AS (
    SELECT
        env,
        %s AS entity_id,
        toDate(assumeNotNull(paid_at)) AS pay_date,
        toUInt64(sum(if(paid_amount_cent > 0, paid_amount_cent, amount_cent))) AS d0_cent
    FROM %s.dwd_game_order FINAL
    WHERE %s
    GROUP BY env, entity_id, pay_date
),
%s,
%s
SELECT
    toString(c.cohort_date) AS cohort_date_str,
    c.bucket_key AS bucket_key,
    uniqExact(tuple(c.env, c.entity_id)) AS cohort_size,
    %s
FROM bucketed AS c
LEFT JOIN follow_events AS a ON c.env = a.env AND c.entity_id = a.entity_id
GROUP BY c.cohort_date, c.bucket_key`, cohortCTE, entityCol, s.ch.Database(), strings.Join(d0OrdWhere, " AND "), buildRetentionBucketCTE(retentionType), followCTE, entityRetentionHorizonExprs())

	qCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	rows, err := s.ch.Conn().Query(qCtx, sqlText, args...)
	if err != nil {
		return RetentionPayBucketResult{}, fmt.Errorf("查询付费区间留存失败: %w", err)
	}
	defer rows.Close()

	type bucketAgg struct {
		cohortSize uint64
		sumRet     [9]uint64
		sumBase    [9]uint64
		anyMat     [9]bool
	}
	aggs := make(map[string]*bucketAgg, len(RetentionPayBuckets))
	for _, b := range RetentionPayBuckets {
		aggs[b.Key] = &bucketAgg{}
	}
	totalAgg := &bucketAgg{}

	for rows.Next() {
		var (
			dateStr    string
			bucketKey  string
			cohortSize uint64
			dVals      [9]uint64
		)
		if err := rows.Scan(
			&dateStr, &bucketKey, &cohortSize,
			&dVals[0], &dVals[1], &dVals[2], &dVals[3], &dVals[4],
			&dVals[5], &dVals[6], &dVals[7], &dVals[8],
		); err != nil {
			return RetentionPayBucketResult{}, fmt.Errorf("扫描付费区间留存失败: %w", err)
		}
		dt, _ := time.ParseInLocation("2006-01-02", dateStr, ch.ShanghaiLoc)
		ba := aggs[bucketKey]
		if ba == nil {
			ba = &bucketAgg{}
			aggs[bucketKey] = ba
		}
		ba.cohortSize += cohortSize
		totalAgg.cohortSize += cohortSize
		for i, d := range retentionHorizons {
			if !dt.AddDate(0, 0, d).After(todayDay) {
				ba.sumRet[i] += dVals[i]
				ba.sumBase[i] += cohortSize
				ba.anyMat[i] = true
				totalAgg.sumRet[i] += dVals[i]
				totalAgg.sumBase[i] += cohortSize
				totalAgg.anyMat[i] = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		return RetentionPayBucketResult{}, err
	}

	buildCells := func(ba *bucketAgg) []RetentionCell {
		cells := make([]RetentionCell, len(retentionHorizons))
		for i, d := range retentionHorizons {
			if !ba.anyMat[i] {
				cells[i] = RetentionCell{Day: d, Matured: false}
				continue
			}
			rate := safePct(ba.sumRet[i], ba.sumBase[i])
			cells[i] = RetentionCell{
				Day:      d,
				Retained: ba.sumRet[i],
				Base:     ba.sumBase[i],
				Rate:     &rate,
				Matured:  true,
			}
		}
		return cells
	}

	outRows := make([]RetentionPayBucketRow, 0, len(RetentionPayBuckets))
	for _, def := range RetentionPayBuckets {
		ba := aggs[def.Key]
		outRows = append(outRows, RetentionPayBucketRow{
			BucketKey:   def.Key,
			BucketLabel: def.Label,
			CohortSize:  ba.cohortSize,
			SharePct:    safePct(ba.cohortSize, totalAgg.cohortSize),
			Cells:       buildCells(ba),
		})
	}

	return RetentionPayBucketResult{
		StartDate:     startDate,
		EndDate:       endDate,
		CohortType:    cohortType,
		EntityType:    entityType,
		RetentionType: retentionType,
		Horizons:      append([]int(nil), retentionHorizons...),
		Summary: RetentionPayBucketRow{
			BucketKey:   "all",
			BucketLabel: "合计(加权)",
			CohortSize:  totalAgg.cohortSize,
			SharePct:    100.0,
			Cells:       buildCells(totalAgg),
		},
		Rows: outRows,
	}, nil
}
