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
	CohortNewReg     = "new_reg"
	CohortRollingReg = "rolling_reg"
	CohortAllCreate  = "all_create"
)

var (
	retentionHorizons = []int{1, 2, 3, 4, 5, 6, 7, 14, 30}
	ltvHorizons       = []int{1, 2, 3, 4, 5, 6, 7, 14, 30}
)

// ParseCohortType 解析并校验留存/LTV 分群口径。
func ParseCohortType(raw string) (string, error) {
	switch strings.TrimSpace(raw) {
	case "", CohortNewReg:
		return CohortNewReg, nil
	case CohortRollingReg:
		return CohortRollingReg, nil
	case CohortAllCreate:
		return CohortAllCreate, nil
	default:
		return "", badReq("cohort_type 仅支持 new_reg、rolling_reg 或 all_create")
	}
}

type RetentionCell struct {
	Day      int      `json:"day"`
	Retained uint64   `json:"retained"`
	Base     uint64   `json:"base"`
	Rate     *float64 `json:"rate"`
	Matured  bool     `json:"matured"`
}

type RetentionCohortRow struct {
	CohortDate string          `json:"cohort_date"`
	CohortSize uint64          `json:"cohort_size"`
	Cells      []RetentionCell `json:"cells"`
}

type RetentionCohortResult struct {
	StartDate     string               `json:"start_date"`
	EndDate       string               `json:"end_date"`
	CohortType    string               `json:"cohort_type"`
	EntityType    string               `json:"entity_type"`
	RetentionType string               `json:"retention_type"`
	Horizons      []int                `json:"horizons"`
	Summary       RetentionCohortRow   `json:"summary"`
	Rows          []RetentionCohortRow `json:"rows"`
}

type LTVCell struct {
	Day         int      `json:"day"`
	RevenueCent uint64   `json:"revenue_cent"`
	Base        uint64   `json:"base"`
	LTVYuan     *float64 `json:"ltv_yuan"`
	Matured     bool     `json:"matured"`
}

type LTVCohortRow struct {
	CohortDate  string    `json:"cohort_date"`
	CohortSize  uint64    `json:"cohort_size"`
	PayingUsers uint64    `json:"paying_users"`
	PayRate     float64   `json:"pay_rate"`
	Cells       []LTVCell `json:"cells"`
	Total       LTVCell   `json:"total"`
}

type LTVCohortResult struct {
	StartDate  string         `json:"start_date"`
	EndDate    string         `json:"end_date"`
	CohortType string         `json:"cohort_type"`
	Horizons   []int          `json:"horizons"`
	Summary    LTVCohortRow   `json:"summary"`
	Rows       []LTVCohortRow `json:"rows"`
}

// buildCohortCTE 构建按 (env, open_id, cohort_date) 归属的分群 CTE（不含前导 WITH）。
func buildCohortCTE(db string, f Filter, startDate, endDate, cohortType string) (string, []any) {
	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_date", startDate),
		clickhouse.Named("end_date", endDate),
	}

	switch cohortType {
	case CohortRollingReg:
		fsWhere := []string{"game_id = @game_id"}
		fsWhere, args = appendEnvFilter(fsWhere, args, "env", f.Env)

		aWhere := []string{
			"a.game_id = @game_id",
			"a.stat_date >= toDate(@start_date)",
			"a.stat_date <= toDate(@end_date)",
			"fs.first_srv != ''",
			"a.original_server_id != fs.first_srv",
		}
		aWhere, args = appendEnvFilter(aWhere, args, "a.env", f.Env)
		aWhere, args = appendInt64SliceFilter(aWhere, args, "a.channel_app_id", "ch", f.ChannelAppIDs)
		aWhere, args = appendStringSliceFilter(aWhere, args, "a.original_server_id", "srv", f.ServerIDs)

		cte := fmt.Sprintf(`first_seen AS (
    SELECT env, open_id, argMinMerge(first_server_id) AS first_srv
    FROM %s.dim_user_first_seen
    WHERE %s
    GROUP BY env, open_id
),
cohort AS (
    SELECT DISTINCT a.env AS env, a.open_id AS open_id, a.stat_date AS cohort_date
    FROM %s.dwd_user_daily_activity AS a
    LEFT JOIN first_seen AS fs ON a.env = fs.env AND a.open_id = fs.open_id
    WHERE %s
    GROUP BY a.env, a.open_id, a.stat_date, a.original_server_id, fs.first_srv
    HAVING max(a.has_create) = 1
)`, db, strings.Join(fsWhere, " AND "), db, strings.Join(aWhere, " AND "))
		return cte, args

	case CohortAllCreate:
		aWhere := []string{
			"game_id = @game_id",
			"stat_date >= toDate(@start_date)",
			"stat_date <= toDate(@end_date)",
		}
		aWhere, args = appendEnvFilter(aWhere, args, "env", f.Env)
		aWhere, args = appendInt64SliceFilter(aWhere, args, "channel_app_id", "ch", f.ChannelAppIDs)
		aWhere, args = appendStringSliceFilter(aWhere, args, "original_server_id", "srv", f.ServerIDs)

		cte := fmt.Sprintf(`cohort AS (
    SELECT env, open_id, stat_date AS cohort_date
    FROM %s.dwd_user_daily_activity
    WHERE %s
    GROUP BY env, open_id, stat_date
    HAVING max(has_create) = 1
)`, db, strings.Join(aWhere, " AND "))
		return cte, args

	default: // CohortNewReg
		fsWhere := []string{"game_id = @game_id"}
		fsWhere, args = appendEnvFilter(fsWhere, args, "env", f.Env)

		having := []string{
			"cohort_date >= toDate(@start_date)",
			"cohort_date <= toDate(@end_date)",
		}
		having, args = appendInt64SliceFilter(having, args, "argMinMerge(first_channel_app_id)", "ch", f.ChannelAppIDs)
		having, args = appendStringSliceFilter(having, args, "argMinMerge(first_server_id)", "srv", f.ServerIDs)

		cte := fmt.Sprintf(`cohort AS (
    SELECT env, open_id, toDate(min(first_reg_time)) AS cohort_date
    FROM %s.dim_user_first_seen
    WHERE %s
    GROUP BY env, open_id
    HAVING %s
)`, db, strings.Join(fsWhere, " AND "), strings.Join(having, " AND "))
		return cte, args
	}
}

func retentionHorizonExprs() string {
	parts := make([]string, len(retentionHorizons))
	for i, d := range retentionHorizons {
		parts[i] = fmt.Sprintf(
			"uniqExactIf(tuple(c.env, c.open_id), a.act_date >= toDate('2000-01-01') AND dateDiff('day', c.cohort_date, a.act_date) = %d) AS d%d_ret",
			d, d,
		)
	}
	return strings.Join(parts, ",\n    ")
}

func ltvHorizonExprs() string {
	parts := make([]string, len(ltvHorizons))
	for i, d := range ltvHorizons {
		parts[i] = fmt.Sprintf(
			"sumIf(o.rev_cent, o.pay_date >= toDate('2000-01-01') AND dateDiff('day', c.cohort_date, o.pay_date) BETWEEN 0 AND %d) AS ltv%d_cent",
			d-1, d,
		)
	}
	return strings.Join(parts, ",\n    ")
}

type retentionRawRow struct {
	cohortSize uint64
	retained   map[int]uint64
}

type ltvRawRow struct {
	cohortSize  uint64
	payingUsers uint64
	revByDay    map[int]uint64
	totalRev    uint64
}

func buildRetentionResult(startDate, endDate, cohortType string, today time.Time, raw map[string]retentionRawRow) RetentionCohortResult {
	dates := listDates(startDate, endDate)
	todayDay := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, ch.ShanghaiLoc)

	rows := make([]RetentionCohortRow, 0, len(dates))
	sumRet := make([]uint64, len(retentionHorizons))
	sumBase := make([]uint64, len(retentionHorizons))
	anyMatured := make([]bool, len(retentionHorizons))
	var totalCohort uint64

	for _, ds := range dates {
		dt, _ := time.ParseInLocation("2006-01-02", ds, ch.ShanghaiLoc)
		rr := raw[ds]
		totalCohort += rr.cohortSize

		cells := make([]RetentionCell, len(retentionHorizons))
		for i, d := range retentionHorizons {
			matured := !dt.AddDate(0, 0, d).After(todayDay)
			if !matured {
				cells[i] = RetentionCell{Day: d, Matured: false}
				continue
			}
			ret := uint64(0)
			if rr.retained != nil {
				ret = rr.retained[d]
			}
			rate := safePct(ret, rr.cohortSize)
			cells[i] = RetentionCell{
				Day:      d,
				Retained: ret,
				Base:     rr.cohortSize,
				Rate:     &rate,
				Matured:  true,
			}
			sumRet[i] += ret
			sumBase[i] += rr.cohortSize
			anyMatured[i] = true
		}

		rows = append(rows, RetentionCohortRow{
			CohortDate: ds,
			CohortSize: rr.cohortSize,
			Cells:      cells,
		})
	}

	summaryCells := make([]RetentionCell, len(retentionHorizons))
	for i, d := range retentionHorizons {
		if !anyMatured[i] {
			summaryCells[i] = RetentionCell{Day: d, Matured: false}
			continue
		}
		rate := safePct(sumRet[i], sumBase[i])
		summaryCells[i] = RetentionCell{
			Day:      d,
			Retained: sumRet[i],
			Base:     sumBase[i],
			Rate:     &rate,
			Matured:  true,
		}
	}

	return RetentionCohortResult{
		StartDate:  startDate,
		EndDate:    endDate,
		CohortType: cohortType,
		Horizons:   append([]int(nil), retentionHorizons...),
		Summary: RetentionCohortRow{
			CohortDate: "汇总",
			CohortSize: totalCohort,
			Cells:      summaryCells,
		},
		Rows: rows,
	}
}

func buildLTVResult(startDate, endDate, cohortType string, today time.Time, raw map[string]ltvRawRow) LTVCohortResult {
	dates := listDates(startDate, endDate)
	todayDay := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, ch.ShanghaiLoc)

	rows := make([]LTVCohortRow, 0, len(dates))
	sumRev := make([]uint64, len(ltvHorizons))
	sumBase := make([]uint64, len(ltvHorizons))
	anyMatured := make([]bool, len(ltvHorizons))

	var (
		totalCohort   uint64
		totalPayers   uint64
		totalRevSum   uint64
		totalBaseSum  uint64
		totalAnyMat   bool
	)

	for _, ds := range dates {
		dt, _ := time.ParseInLocation("2006-01-02", ds, ch.ShanghaiLoc)
		rr := raw[ds]
		totalCohort += rr.cohortSize
		totalPayers += rr.payingUsers

		cells := make([]LTVCell, len(ltvHorizons))
		for i, d := range ltvHorizons {
			// LTV N 包含 D0..D(N-1) 共 N 个自然日
			matured := !dt.AddDate(0, 0, d-1).After(todayDay)
			if !matured {
				cells[i] = LTVCell{Day: d, Matured: false}
				continue
			}
			rev := uint64(0)
			if rr.revByDay != nil {
				rev = rr.revByDay[d]
			}
			val := safeYuanRatio(rev, rr.cohortSize)
			cells[i] = LTVCell{
				Day:         d,
				RevenueCent: rev,
				Base:        rr.cohortSize,
				LTVYuan:     &val,
				Matured:     true,
			}
			sumRev[i] += rev
			sumBase[i] += rr.cohortSize
			anyMatured[i] = true
		}

		totalMat := !dt.After(todayDay)
		var totalCell LTVCell
		if totalMat {
			val := safeYuanRatio(rr.totalRev, rr.cohortSize)
			totalCell = LTVCell{
				Day:         0,
				RevenueCent: rr.totalRev,
				Base:        rr.cohortSize,
				LTVYuan:     &val,
				Matured:     true,
			}
			totalRevSum += rr.totalRev
			totalBaseSum += rr.cohortSize
			totalAnyMat = true
		}

		rows = append(rows, LTVCohortRow{
			CohortDate:  ds,
			CohortSize:  rr.cohortSize,
			PayingUsers: rr.payingUsers,
			PayRate:     safePct(rr.payingUsers, rr.cohortSize),
			Cells:       cells,
			Total:       totalCell,
		})
	}

	summaryCells := make([]LTVCell, len(ltvHorizons))
	for i, d := range ltvHorizons {
		if !anyMatured[i] {
			summaryCells[i] = LTVCell{Day: d, Matured: false}
			continue
		}
		val := safeYuanRatio(sumRev[i], sumBase[i])
		summaryCells[i] = LTVCell{
			Day:         d,
			RevenueCent: sumRev[i],
			Base:        sumBase[i],
			LTVYuan:     &val,
			Matured:     true,
		}
	}

	var summaryTotal LTVCell
	if totalAnyMat {
		val := safeYuanRatio(totalRevSum, totalBaseSum)
		summaryTotal = LTVCell{
			Day:         0,
			RevenueCent: totalRevSum,
			Base:        totalBaseSum,
			LTVYuan:     &val,
			Matured:     true,
		}
	}

	return LTVCohortResult{
		StartDate:  startDate,
		EndDate:    endDate,
		CohortType: cohortType,
		Horizons:   append([]int(nil), ltvHorizons...),
		Summary: LTVCohortRow{
			CohortDate:  "汇总",
			CohortSize:  totalCohort,
			PayingUsers: totalPayers,
			PayRate:     safePct(totalPayers, totalCohort),
			Cells:       summaryCells,
			Total:       summaryTotal,
		},
		Rows: rows,
	}
}

// GetRetentionCohort 返回分群留存矩阵（默认按账号 open_id 活跃留存）。
func (s *Service) GetRetentionCohort(ctx context.Context, f Filter, startDate, endDate, cohortType string) (RetentionCohortResult, error) {
	return s.GetRetentionCohortWithOptions(ctx, f, startDate, endDate, cohortType, EntityOpenID, RetentionActive)
}

func (s *Service) getLegacyRetentionCohort(ctx context.Context, f Filter, startDate, endDate, cohortType string) (RetentionCohortResult, error) {
	today := s.nowShanghai()
	todayDay := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, ch.ShanghaiLoc)
	endDT, _ := time.ParseInLocation("2006-01-02", endDate, ch.ShanghaiLoc)
	actEndDT := endDT.AddDate(0, 0, 30)
	if actEndDT.After(todayDay) {
		actEndDT = todayDay
	}
	actEndStr := actEndDT.Format("2006-01-02")

	cohortCTE, args := buildCohortCTE(s.ch.Database(), f, startDate, endDate, cohortType)
	actWhere := []string{
		"game_id = @game_id",
		"stat_date > toDate(@start_date)",
		"stat_date <= toDate(@act_end_date)",
	}
	args = append(args, clickhouse.Named("act_end_date", actEndStr))
	actWhere, args = appendEnvFilter(actWhere, args, "env", f.Env)

	sqlText := fmt.Sprintf(`WITH
%s,
activity AS (
    SELECT DISTINCT env, open_id, stat_date AS act_date
    FROM %s.dwd_user_daily_activity
    WHERE %s
)
SELECT
    toString(c.cohort_date) AS cohort_date_str,
    uniqExact(tuple(c.env, c.open_id)) AS cohort_size,
    %s
FROM cohort AS c
LEFT JOIN activity AS a ON c.env = a.env AND c.open_id = a.open_id
GROUP BY c.cohort_date
ORDER BY c.cohort_date ASC`, cohortCTE, s.ch.Database(), strings.Join(actWhere, " AND "), retentionHorizonExprs())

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

	return buildRetentionResult(startDate, endDate, cohortType, today, raw), nil
}

// GetLTVCohort 返回分群累计 LTV 矩阵（D1..D30 为 D0..D(N-1) 累计，含累计 LTV 及付费转化）。
func (s *Service) GetLTVCohort(ctx context.Context, f Filter, startDate, endDate, cohortType string) (LTVCohortResult, error) {
	today := s.nowShanghai()
	cohortCTE, args := buildCohortCTE(s.ch.Database(), f, startDate, endDate, cohortType)

	ordWhere := []string{
		"game_id = @game_id",
		"payment_status = 1",
		"paid_at IS NOT NULL",
		"open_id != ''",
		"toDate(assumeNotNull(paid_at)) >= toDate(@start_date)",
	}
	ordWhere, args = appendEnvFilter(ordWhere, args, "env", f.Env)

	sqlText := fmt.Sprintf(`WITH
%s,
daily_orders AS (
    SELECT
        env,
        open_id,
        toDate(assumeNotNull(paid_at)) AS pay_date,
        sum(if(paid_amount_cent > 0, paid_amount_cent, amount_cent)) AS rev_cent
    FROM %s.dwd_game_order FINAL
    WHERE %s
    GROUP BY env, open_id, pay_date
)
SELECT
    toString(c.cohort_date) AS cohort_date_str,
    uniqExact(tuple(c.env, c.open_id)) AS cohort_size,
    uniqExactIf(tuple(c.env, c.open_id), o.pay_date >= toDate('2000-01-01') AND o.pay_date >= c.cohort_date) AS cohort_payers,
    %s,
    sumIf(o.rev_cent, o.pay_date >= toDate('2000-01-01') AND dateDiff('day', c.cohort_date, o.pay_date) >= 0) AS ltv_total_cent
FROM cohort AS c
LEFT JOIN daily_orders AS o ON c.env = o.env AND c.open_id = o.open_id
GROUP BY c.cohort_date
ORDER BY c.cohort_date ASC`, cohortCTE, s.ch.Database(), strings.Join(ordWhere, " AND "), ltvHorizonExprs())

	qCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	rows, err := s.ch.Conn().Query(qCtx, sqlText, args...)
	if err != nil {
		return LTVCohortResult{}, fmt.Errorf("查询 LTV 分群失败: %w", err)
	}
	defer rows.Close()

	raw := map[string]ltvRawRow{}
	for rows.Next() {
		var (
			dateStr      string
			cohortSize   uint64
			payingUsers  uint64
			ltvVals      [9]uint64
			ltvTotalCent uint64
		)
		if err := rows.Scan(
			&dateStr, &cohortSize, &payingUsers,
			&ltvVals[0], &ltvVals[1], &ltvVals[2], &ltvVals[3], &ltvVals[4],
			&ltvVals[5], &ltvVals[6], &ltvVals[7], &ltvVals[8],
			&ltvTotalCent,
		); err != nil {
			return LTVCohortResult{}, fmt.Errorf("扫描 LTV 分群失败: %w", err)
		}
		m := make(map[int]uint64, len(ltvHorizons))
		for i, d := range ltvHorizons {
			m[d] = ltvVals[i]
		}
		raw[dateStr] = ltvRawRow{
			cohortSize:  cohortSize,
			payingUsers: payingUsers,
			revByDay:    m,
			totalRev:    ltvTotalCent,
		}
	}
	if err := rows.Err(); err != nil {
		return LTVCohortResult{}, fmt.Errorf("读取 LTV 分群失败: %w", err)
	}

	return buildLTVResult(startDate, endDate, cohortType, today, raw), nil
}
