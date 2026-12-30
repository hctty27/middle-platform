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
	ltvHorizons       = []int{
		1, 2, 3, 4, 5, 6, 7, 8, 9, 10,
		11, 12, 13, 14, 15, 16, 17, 18, 19, 20,
		21, 22, 23, 24, 25, 26, 27, 28, 29, 30,
		45, 60, 90, 120, 150, 180, 240, 300, 360, 420, 480, 540, 600,
	}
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
	Multiple    *float64 `json:"multiple"`
	Matured     bool     `json:"matured"`
}

type LTVCohortRow struct {
	CohortDate    string    `json:"cohort_date"`
	CohortSize    uint64    `json:"cohort_size"`
	PayingUsers   uint64    `json:"paying_users"`
	PayRate       float64   `json:"pay_rate"`
	D0RevenueCent uint64    `json:"d0_revenue_cent"`
	Cells         []LTVCell `json:"cells"`
	Total         LTVCell   `json:"total"`
}

type LTVCohortResult struct {
	StartDate  string         `json:"start_date"`
	EndDate    string         `json:"end_date"`
	CohortType string         `json:"cohort_type"`
	EntityType string         `json:"entity_type"`
	Horizons   []int          `json:"horizons"`
	Summary    LTVCohortRow   `json:"summary"`
	Rows       []LTVCohortRow `json:"rows"`
}

type LTVPayBucketRow struct {
	BucketKey     string    `json:"bucket_key"`
	BucketLabel   string    `json:"bucket_label"`
	CohortSize    uint64    `json:"cohort_size"`
	SharePct      float64   `json:"share_pct"`
	PayingUsers   uint64    `json:"paying_users"`
	PayRate       float64   `json:"pay_rate"`
	D0RevenueCent uint64    `json:"d0_revenue_cent"`
	Cells         []LTVCell `json:"cells"`
	Total         LTVCell   `json:"total"`
}

type LTVPayBucketResult struct {
	StartDate  string            `json:"start_date"`
	EndDate    string            `json:"end_date"`
	CohortType string            `json:"cohort_type"`
	EntityType string            `json:"entity_type"`
	Horizons   []int             `json:"horizons"`
	Summary    LTVPayBucketRow   `json:"summary"`
	Rows       []LTVPayBucketRow `json:"rows"`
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
			f.ScopeClause("a.original_server_id"),
			"a.stat_date >= toDate(@start_date)",
			"a.stat_date <= toDate(@end_date)",
			"fs.first_srv != ''",
			f.changedServer("a.original_server_id", "a.env", "a.channel_app_id"),
		}
		aWhere, args = appendEnvFilter(aWhere, args, "a.env", f.Env)
		aWhere, args = appendInt64SliceFilter(aWhere, args, "a.channel_app_id", "ch", f.ChannelAppIDs)
		aWhere, args = f.appendServerFilter(aWhere, args, "a.original_server_id")

		cte := fmt.Sprintf(`first_seen AS (
    SELECT env, open_id, argMinMerge(first_channel_app_id) AS first_ch, argMinMerge(first_server_id) AS first_srv
    FROM %s.dim_user_first_seen
    WHERE %s
    GROUP BY env, open_id
    HAVING %s
),
cohort AS (
    SELECT DISTINCT a.env AS env, a.open_id AS open_id, a.stat_date AS cohort_date
    FROM %s.dwd_user_daily_activity AS a
    LEFT JOIN first_seen AS fs ON a.env = fs.env AND a.open_id = fs.open_id
    WHERE %s
    GROUP BY a.env, a.open_id, a.stat_date, a.original_server_id, fs.first_srv
    HAVING max(a.has_create) = 1
)`, db, strings.Join(fsWhere, " AND "), f.ScopeClause("first_srv"), db, strings.Join(aWhere, " AND "))
		return cte, args

	case CohortAllCreate:
		aWhere := []string{
			"game_id = @game_id",
			f.ScopeClause("original_server_id"),
			"stat_date >= toDate(@start_date)",
			"stat_date <= toDate(@end_date)",
		}
		aWhere, args = appendEnvFilter(aWhere, args, "env", f.Env)
		aWhere, args = appendInt64SliceFilter(aWhere, args, "channel_app_id", "ch", f.ChannelAppIDs)
		aWhere, args = f.appendServerFilter(aWhere, args, "original_server_id")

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
			f.ScopeClause("argMinMerge(first_server_id)"),
			"cohort_date >= toDate(@start_date)",
			"cohort_date <= toDate(@end_date)",
		}
		having, args = appendInt64SliceFilter(having, args, "argMinMerge(first_channel_app_id)", "ch", f.ChannelAppIDs)
		having, args = f.appendServerFilter(having, args, "argMinMerge(first_server_id)")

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

func safeMultiple(cumCent, d0Cent uint64) *float64 {
	if d0Cent == 0 {
		return nil
	}
	v := round2(float64(cumCent) / float64(d0Cent))
	return &v
}

func buildLTVResult(startDate, endDate, cohortType string, today time.Time, raw map[string]ltvRawRow) LTVCohortResult {
	dates := listDates(startDate, endDate)
	todayDay := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, ch.ShanghaiLoc)

	rows := make([]LTVCohortRow, 0, len(dates))
	sumRev := make([]uint64, len(ltvHorizons))
	sumBase := make([]uint64, len(ltvHorizons))
	sumD0Rev := make([]uint64, len(ltvHorizons))
	anyMatured := make([]bool, len(ltvHorizons))

	var (
		totalCohort   uint64
		totalPayers   uint64
		totalD0All    uint64
		totalRevSum   uint64
		totalBaseSum  uint64
		totalD0RevSum uint64
		totalAnyMat   bool
	)

	for _, ds := range dates {
		dt, _ := time.ParseInLocation("2006-01-02", ds, ch.ShanghaiLoc)
		rr := raw[ds]
		d0Rev := uint64(0)
		if rr.revByDay != nil {
			d0Rev = rr.revByDay[1]
		}
		totalCohort += rr.cohortSize
		totalPayers += rr.payingUsers
		totalD0All += d0Rev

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
				Multiple:    safeMultiple(rev, d0Rev),
				Matured:     true,
			}
			sumRev[i] += rev
			sumBase[i] += rr.cohortSize
			sumD0Rev[i] += d0Rev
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
				Multiple:    safeMultiple(rr.totalRev, d0Rev),
				Matured:     true,
			}
			totalRevSum += rr.totalRev
			totalBaseSum += rr.cohortSize
			totalD0RevSum += d0Rev
			totalAnyMat = true
		}

		rows = append(rows, LTVCohortRow{
			CohortDate:    ds,
			CohortSize:    rr.cohortSize,
			PayingUsers:   rr.payingUsers,
			PayRate:       safePct(rr.payingUsers, rr.cohortSize),
			D0RevenueCent: d0Rev,
			Cells:         cells,
			Total:         totalCell,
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
			Multiple:    safeMultiple(sumRev[i], sumD0Rev[i]),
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
			Multiple:    safeMultiple(totalRevSum, totalD0RevSum),
			Matured:     true,
		}
	}

	return LTVCohortResult{
		StartDate:  startDate,
		EndDate:    endDate,
		CohortType: cohortType,
		EntityType: EntityOpenID,
		Horizons:   append([]int(nil), ltvHorizons...),
		Summary: LTVCohortRow{
			CohortDate:    "汇总",
			CohortSize:    totalCohort,
			PayingUsers:   totalPayers,
			PayRate:       safePct(totalPayers, totalCohort),
			D0RevenueCent: totalD0All,
			Cells:         summaryCells,
			Total:         summaryTotal,
		},
		Rows: rows,
	}
}

type ltvBucketRawRow struct {
	cohortDate  string
	bucketKey   string
	cohortSize  uint64
	payingUsers uint64
	revByDay    map[int]uint64
	totalRev    uint64
}

func buildLTVPayBucketResult(startDate, endDate, cohortType, entityType string, today time.Time, raw []ltvBucketRawRow) LTVPayBucketResult {
	todayDay := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, ch.ShanghaiLoc)
	n := len(ltvHorizons)

	type bucketAgg struct {
		cohortSize   uint64
		payingUsers  uint64
		d0RevAll     uint64
		sumRev       []uint64
		sumBase      []uint64
		sumD0Rev     []uint64
		anyMat       []bool
		totalRevSum  uint64
		totalBaseSum uint64
		totalD0Sum   uint64
		totalAnyMat  bool
	}
	newAgg := func() *bucketAgg {
		return &bucketAgg{
			sumRev:   make([]uint64, n),
			sumBase:  make([]uint64, n),
			sumD0Rev: make([]uint64, n),
			anyMat:   make([]bool, n),
		}
	}

	aggs := make(map[string]*bucketAgg, len(RetentionPayBuckets))
	for _, def := range RetentionPayBuckets {
		aggs[def.Key] = newAgg()
	}
	totalAgg := newAgg()

	accumulate := func(ba *bucketAgg, dt time.Time, r ltvBucketRawRow, d0Rev uint64) {
		ba.cohortSize += r.cohortSize
		ba.payingUsers += r.payingUsers
		ba.d0RevAll += d0Rev
		for i, d := range ltvHorizons {
			if !dt.AddDate(0, 0, d-1).After(todayDay) {
				ba.sumRev[i] += r.revByDay[d]
				ba.sumBase[i] += r.cohortSize
				ba.sumD0Rev[i] += d0Rev
				ba.anyMat[i] = true
			}
		}
		if !dt.After(todayDay) {
			ba.totalRevSum += r.totalRev
			ba.totalBaseSum += r.cohortSize
			ba.totalD0Sum += d0Rev
			ba.totalAnyMat = true
		}
	}

	for _, r := range raw {
		dt, err := time.ParseInLocation("2006-01-02", r.cohortDate, ch.ShanghaiLoc)
		if err != nil {
			continue
		}
		d0Rev := uint64(0)
		if r.revByDay != nil {
			d0Rev = r.revByDay[1]
		}
		ba := aggs[r.bucketKey]
		if ba == nil {
			ba = newAgg()
			aggs[r.bucketKey] = ba
		}
		accumulate(ba, dt, r, d0Rev)
		accumulate(totalAgg, dt, r, d0Rev)
	}

	buildRow := func(key, label string, ba *bucketAgg, sharePct float64) LTVPayBucketRow {
		cells := make([]LTVCell, n)
		for i, d := range ltvHorizons {
			if !ba.anyMat[i] {
				cells[i] = LTVCell{Day: d, Matured: false}
				continue
			}
			val := safeYuanRatio(ba.sumRev[i], ba.sumBase[i])
			cells[i] = LTVCell{
				Day:         d,
				RevenueCent: ba.sumRev[i],
				Base:        ba.sumBase[i],
				LTVYuan:     &val,
				Multiple:    safeMultiple(ba.sumRev[i], ba.sumD0Rev[i]),
				Matured:     true,
			}
		}
		var tot LTVCell
		if ba.totalAnyMat {
			val := safeYuanRatio(ba.totalRevSum, ba.totalBaseSum)
			tot = LTVCell{
				Day:         0,
				RevenueCent: ba.totalRevSum,
				Base:        ba.totalBaseSum,
				LTVYuan:     &val,
				Multiple:    safeMultiple(ba.totalRevSum, ba.totalD0Sum),
				Matured:     true,
			}
		}
		return LTVPayBucketRow{
			BucketKey:     key,
			BucketLabel:   label,
			CohortSize:    ba.cohortSize,
			SharePct:      sharePct,
			PayingUsers:   ba.payingUsers,
			PayRate:       safePct(ba.payingUsers, ba.cohortSize),
			D0RevenueCent: ba.d0RevAll,
			Cells:         cells,
			Total:         tot,
		}
	}

	outRows := make([]LTVPayBucketRow, 0, len(RetentionPayBuckets))
	for _, def := range RetentionPayBuckets {
		ba := aggs[def.Key]
		outRows = append(outRows, buildRow(def.Key, def.Label, ba, safePct(ba.cohortSize, totalAgg.cohortSize)))
	}

	return LTVPayBucketResult{
		StartDate:  startDate,
		EndDate:    endDate,
		CohortType: cohortType,
		EntityType: entityType,
		Horizons:   append([]int(nil), ltvHorizons...),
		Summary:    buildRow("all", "合计(加权)", totalAgg, 100.0),
		Rows:       outRows,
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
		f.ScopeClause("original_server_id"),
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

// GetLTVCohort 返回分群累计 LTV 矩阵（默认按账号 open_id，支持 LTV1..LTV600 及倍数）。
func (s *Service) GetLTVCohort(ctx context.Context, f Filter, startDate, endDate, cohortType string) (LTVCohortResult, error) {
	return s.GetLTVCohortWithOptions(ctx, f, startDate, endDate, cohortType, EntityOpenID)
}

// GetLTVCohortWithOptions 返回支持账号/角色主体口径的分群累计 LTV 矩阵（含 LTV 值与相对首日付费倍数）。
func (s *Service) GetLTVCohortWithOptions(ctx context.Context, f Filter, startDate, endDate, cohortType, entityType string) (LTVCohortResult, error) {
	entityType = normalizeOverviewEntityType(entityType)
	key := s.buildCacheKey("ltv_cohort", f, startDate, endDate, cohortType, entityType)
	return cachedDo(ctx, s, key, s.rangeCacheTTL(endDate), func(cCtx context.Context) (LTVCohortResult, error) {
		return s.getLTVCohortUncached(cCtx, f, startDate, endDate, cohortType, entityType)
	})
}

func (s *Service) getLTVCohortUncached(ctx context.Context, f Filter, startDate, endDate, cohortType, entityType string) (LTVCohortResult, error) {
	today := s.nowShanghai()
	entityCol := "open_id"
	if entityType == EntityRoleID {
		entityCol = "role_id"
	}

	cohortCTE, args := buildEntityCohortCTE(s.ch.Database(), f, startDate, endDate, cohortType, entityType)

	ordWhere := append([]string{
		"game_id = @game_id",
		f.ScopeClause("original_server_id"),
		"payment_status = 1",
		"paid_at IS NOT NULL",
		entityCol + " != ''",
		"toDate(assumeNotNull(paid_at)) >= toDate(@start_date)",
	}, orderCreatedAtClauses("created_at", "start_date", "")...)
	ordWhere, args = appendEnvFilter(ordWhere, args, "env", f.Env)

	sqlText := fmt.Sprintf(`WITH
%s,
daily_orders AS (
    SELECT
        env,
        %s AS entity_id,
        toDate(assumeNotNull(paid_at)) AS pay_date,
        sum(if(paid_amount_cent > 0, paid_amount_cent, amount_cent)) AS rev_cent
    FROM %s.dwd_game_order FINAL
    WHERE %s
    GROUP BY env, entity_id, pay_date
)
SELECT
    toString(c.cohort_date) AS cohort_date_str,
    uniqExact(tuple(c.env, c.entity_id)) AS cohort_size,
    uniqExactIf(tuple(c.env, c.entity_id), o.pay_date >= toDate('2000-01-01') AND o.pay_date >= c.cohort_date) AS cohort_payers,
    %s,
    sumIf(o.rev_cent, o.pay_date >= toDate('2000-01-01') AND dateDiff('day', c.cohort_date, o.pay_date) >= 0) AS ltv_total_cent
FROM entity_cohort AS c
LEFT JOIN daily_orders AS o ON c.env = o.env AND c.entity_id = o.entity_id
GROUP BY c.cohort_date
ORDER BY c.cohort_date ASC`, cohortCTE, entityCol, s.ch.Database(), strings.Join(ordWhere, " AND "), ltvHorizonExprs())

	qCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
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
			ltvTotalCent uint64
		)
		ltvVals := make([]uint64, len(ltvHorizons))
		dest := make([]any, 0, len(ltvHorizons)+4)
		dest = append(dest, &dateStr, &cohortSize, &payingUsers)
		for i := range ltvVals {
			dest = append(dest, &ltvVals[i])
		}
		dest = append(dest, &ltvTotalCent)

		if err := rows.Scan(dest...); err != nil {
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

	res := buildLTVResult(startDate, endDate, cohortType, today, raw)
	res.EntityType = entityType
	return res, nil
}

// GetLTVByPayBucket 按 D0 首日累计实付金额 8 档分层统计累计 LTV 与相对首日付费倍数（与留存分层同口径）。
func (s *Service) GetLTVByPayBucket(ctx context.Context, f Filter, startDate, endDate, cohortType, entityType string) (LTVPayBucketResult, error) {
	entityType = normalizeOverviewEntityType(entityType)
	key := s.buildCacheKey("ltv_pay_buckets", f, startDate, endDate, cohortType, entityType)
	return cachedDo(ctx, s, key, s.rangeCacheTTL(endDate), func(cCtx context.Context) (LTVPayBucketResult, error) {
		return s.getLTVByPayBucketUncached(cCtx, f, startDate, endDate, cohortType, entityType)
	})
}

func (s *Service) getLTVByPayBucketUncached(ctx context.Context, f Filter, startDate, endDate, cohortType, entityType string) (LTVPayBucketResult, error) {
	today := s.nowShanghai()
	entityCol := "open_id"
	if entityType == EntityRoleID {
		entityCol = "role_id"
	}

	cohortCTE, args := buildEntityCohortCTE(s.ch.Database(), f, startDate, endDate, cohortType, entityType)

	ordWhere := append([]string{
		"game_id = @game_id",
		f.ScopeClause("original_server_id"),
		"payment_status = 1",
		"paid_at IS NOT NULL",
		entityCol + " != ''",
		"toDate(assumeNotNull(paid_at)) >= toDate(@start_date)",
	}, orderCreatedAtClauses("created_at", "start_date", "")...)
	ordWhere, args = appendEnvFilter(ordWhere, args, "env", f.Env)

	sqlText := fmt.Sprintf(`WITH
%s,
daily_orders AS (
    SELECT
        env,
        %s AS entity_id,
        toDate(assumeNotNull(paid_at)) AS pay_date,
        toUInt64(sum(if(paid_amount_cent > 0, paid_amount_cent, amount_cent))) AS rev_cent
    FROM %s.dwd_game_order FINAL
    WHERE %s
    GROUP BY env, entity_id, pay_date
),
bucketed AS (
    SELECT
        c.env AS env,
        c.entity_id AS entity_id,
        c.cohort_date AS cohort_date,
        %s AS bucket_key
    FROM entity_cohort AS c
    LEFT JOIN daily_orders AS p ON c.env = p.env AND c.entity_id = p.entity_id AND c.cohort_date = p.pay_date
)
SELECT
    toString(c.cohort_date) AS cohort_date_str,
    c.bucket_key AS bucket_key,
    uniqExact(tuple(c.env, c.entity_id)) AS cohort_size,
    uniqExactIf(tuple(c.env, c.entity_id), o.pay_date >= toDate('2000-01-01') AND o.pay_date >= c.cohort_date) AS cohort_payers,
    %s,
    sumIf(o.rev_cent, o.pay_date >= toDate('2000-01-01') AND dateDiff('day', c.cohort_date, o.pay_date) >= 0) AS ltv_total_cent
FROM bucketed AS c
LEFT JOIN daily_orders AS o ON c.env = o.env AND c.entity_id = o.entity_id
GROUP BY c.cohort_date, c.bucket_key`,
		cohortCTE,
		entityCol, s.ch.Database(), strings.Join(ordWhere, " AND "),
		payBucketSQLCase("coalesce(p.rev_cent, 0)"),
		ltvHorizonExprs(),
	)

	qCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	rows, err := s.ch.Conn().Query(qCtx, sqlText, args...)
	if err != nil {
		return LTVPayBucketResult{}, fmt.Errorf("查询付费区间 LTV 失败: %w", err)
	}
	defer rows.Close()

	raw := make([]ltvBucketRawRow, 0, 64)
	for rows.Next() {
		var (
			dateStr      string
			bucketKey    string
			cohortSize   uint64
			payingUsers  uint64
			ltvTotalCent uint64
		)
		ltvVals := make([]uint64, len(ltvHorizons))
		dest := make([]any, 0, len(ltvHorizons)+5)
		dest = append(dest, &dateStr, &bucketKey, &cohortSize, &payingUsers)
		for i := range ltvVals {
			dest = append(dest, &ltvVals[i])
		}
		dest = append(dest, &ltvTotalCent)

		if err := rows.Scan(dest...); err != nil {
			return LTVPayBucketResult{}, fmt.Errorf("扫描付费区间 LTV 失败: %w", err)
		}
		m := make(map[int]uint64, len(ltvHorizons))
		for i, d := range ltvHorizons {
			m[d] = ltvVals[i]
		}
		raw = append(raw, ltvBucketRawRow{
			cohortDate:  dateStr,
			bucketKey:   bucketKey,
			cohortSize:  cohortSize,
			payingUsers: payingUsers,
			revByDay:    m,
			totalRev:    ltvTotalCent,
		})
	}
	if err := rows.Err(); err != nil {
		return LTVPayBucketResult{}, fmt.Errorf("读取付费区间 LTV 失败: %w", err)
	}

	return buildLTVPayBucketResult(startDate, endDate, cohortType, entityType, today, raw), nil
}
