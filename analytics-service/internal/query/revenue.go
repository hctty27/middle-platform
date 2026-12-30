package query

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/ch"
)

const (
	TierModeOrder = "order"
	TierModeUser  = "user"
)

var validMonthRe = regexp.MustCompile(`^\d{4}-\d{2}$`)

type tierDef struct {
	key   string
	label string
}

var (
	orderTierDefs = []tierDef{
		{key: "tier_1", label: "≤ ¥6"},
		{key: "tier_2", label: "¥6 - ¥30"},
		{key: "tier_3", label: "¥30 - ¥98"},
		{key: "tier_4", label: "¥98 - ¥328"},
		{key: "tier_5", label: "¥328 - ¥648"},
		{key: "tier_6", label: "> ¥648"},
	}
	userTierDefs = []tierDef{
		{key: "tier_1", label: "≤ ¥6"},
		{key: "tier_2", label: "¥6 - ¥30"},
		{key: "tier_3", label: "¥30 - ¥98"},
		{key: "tier_4", label: "¥98 - ¥328"},
		{key: "tier_5", label: "¥328 - ¥648"},
		{key: "tier_6", label: "¥648 - ¥2,000"},
		{key: "tier_7", label: "> ¥2,000"},
	}
)

// ParseTierMode 解析并校验付费档位聚合口径。
func ParseTierMode(raw string) (string, error) {
	switch strings.TrimSpace(raw) {
	case "", TierModeOrder:
		return TierModeOrder, nil
	case TierModeUser:
		return TierModeUser, nil
	default:
		return "", badReq("mode 仅支持 order 或 user")
	}
}

// ParseMonthRange 解析月度报表范围（支持 months=1..24 或显式 start_month/end_month YYYY-MM）。
func ParseMonthRange(startRaw, endRaw, monthsRaw string, now time.Time) (startMonth, endMonth, startDate, endDate string, monthList []string, err error) {
	nowSH := now.In(ch.ShanghaiLoc)
	curMonth := time.Date(nowSH.Year(), nowSH.Month(), 1, 0, 0, 0, 0, ch.ShanghaiLoc)

	months := 6
	if s := strings.TrimSpace(monthsRaw); s != "" {
		n, convErr := strconv.Atoi(s)
		if convErr != nil || n < 1 || n > 24 {
			return "", "", "", "", nil, badReq("months 必须为 1 到 24 之间的整数")
		}
		months = n
	}

	var endTime time.Time
	if s := strings.TrimSpace(endRaw); s != "" {
		if !validMonthRe.MatchString(s) {
			return "", "", "", "", nil, badReq("end_month 格式必须为 YYYY-MM")
		}
		t, pErr := time.ParseInLocation("2006-01", s, ch.ShanghaiLoc)
		if pErr != nil || t.Format("2006-01") != s {
			return "", "", "", "", nil, badReq("end_month 格式必须为 YYYY-MM")
		}
		endTime = t
	} else {
		endTime = curMonth
	}

	var startTime time.Time
	if s := strings.TrimSpace(startRaw); s != "" {
		if !validMonthRe.MatchString(s) {
			return "", "", "", "", nil, badReq("start_month 格式必须为 YYYY-MM")
		}
		t, pErr := time.ParseInLocation("2006-01", s, ch.ShanghaiLoc)
		if pErr != nil || t.Format("2006-01") != s {
			return "", "", "", "", nil, badReq("start_month 格式必须为 YYYY-MM")
		}
		startTime = t
	} else {
		startTime = endTime.AddDate(0, -(months - 1), 0)
	}

	if startTime.After(endTime) {
		return "", "", "", "", nil, badReq("start_month 不能晚于 end_month")
	}

	list := make([]string, 0, 12)
	for cur := startTime; !cur.After(endTime); cur = cur.AddDate(0, 1, 0) {
		list = append(list, cur.Format("2006-01"))
		if len(list) > 24 {
			return "", "", "", "", nil, badReq("月度查询跨度不能超过 24 个月")
		}
	}

	startMonth = list[0]
	endMonth = list[len(list)-1]
	startDate = startTime.Format("2006-01-02")
	// 月末最后一天 = 下月 1 日 - 1 天
	endDate = endTime.AddDate(0, 1, -1).Format("2006-01-02")
	return startMonth, endMonth, startDate, endDate, list, nil
}

// ParseMonthRangeForPrincipal 在 ParseMonthRange 基础上按主体可查期限裁剪起始日期与月份；整个区间超界时拒绝。
func ParseMonthRangeForPrincipal(p auth.Principal, startRaw, endRaw, monthsRaw string, now time.Time) (startMonth, endMonth, startDate, endDate string, monthList []string, err error) {
	startMonth, endMonth, startDate, endDate, monthList, err = ParseMonthRange(startRaw, endRaw, monthsRaw, now)
	if err != nil {
		return "", "", "", "", nil, err
	}
	minDate, maxDays, limited := p.MinQueryDate(now)
	if !limited {
		return startMonth, endMonth, startDate, endDate, monthList, nil
	}
	if endDate < minDate {
		return "", "", "", "", nil, lookbackDeniedErr(maxDays, minDate)
	}
	if startDate < minDate {
		startDate = minDate
		minMonth := minDate[:7]
		clipped := make([]string, 0, len(monthList))
		for _, m := range monthList {
			if m >= minMonth {
				clipped = append(clipped, m)
			}
		}
		if len(clipped) == 0 {
			return "", "", "", "", nil, lookbackDeniedErr(maxDays, minDate)
		}
		monthList = clipped
		startMonth = monthList[0]
	}
	return startMonth, endMonth, startDate, endDate, monthList, nil
}

type ChannelRevenueRow struct {
	ChannelAppID      int64   `json:"channel_app_id"`
	ChannelAppCode    string  `json:"channel_app_code"`
	ChannelAppName    string  `json:"channel_app_name"`
	DAU               uint64  `json:"dau"`
	NewReg            uint64  `json:"new_reg"`
	RollingReg        uint64  `json:"rolling_reg"`
	RevenueCent       uint64  `json:"revenue_cent"`
	RevenueShare      float64 `json:"revenue_share"`
	PaidOrders        uint64  `json:"paid_orders"`
	PayingUsers       uint64  `json:"paying_users"`
	NewPayingUsers    uint64  `json:"new_paying_users"`
	NewRegPayingUsers uint64  `json:"new_reg_paying_users"`
	NewRegPayRate     float64 `json:"new_reg_pay_rate"`
	PayRate           float64 `json:"pay_rate"`
	ARPU              float64 `json:"arpu"`
	ARPPU             float64 `json:"arppu"`
}

type ChannelRevenueResult struct {
	StartDate string              `json:"start_date"`
	EndDate   string              `json:"end_date"`
	Summary   ChannelRevenueRow   `json:"summary"`
	Rows      []ChannelRevenueRow `json:"rows"`
}

type PayTierRow struct {
	TierKey      string  `json:"tier_key"`
	Label        string  `json:"label"`
	Orders       uint64  `json:"orders"`
	PayingUsers  uint64  `json:"paying_users"`
	RevenueCent  uint64  `json:"revenue_cent"`
	OrderShare   float64 `json:"order_share"`
	UserShare    float64 `json:"user_share"`
	RevenueShare float64 `json:"revenue_share"`
	AvgOrderYuan float64 `json:"avg_order_yuan"`
}

type PayTierSummary struct {
	TotalOrders      uint64  `json:"total_orders"`
	TotalPayingUsers uint64  `json:"total_paying_users"`
	TotalRevenueCent uint64  `json:"total_revenue_cent"`
	AvgOrderYuan     float64 `json:"avg_order_yuan"`
}

type PayTiersResult struct {
	StartDate string         `json:"start_date"`
	EndDate   string         `json:"end_date"`
	Mode      string         `json:"mode"`
	Summary   PayTierSummary `json:"summary"`
	Rows      []PayTierRow   `json:"rows"`
}

type MonthlyTotalRow struct {
	Month       string  `json:"month"`
	DAU         uint64  `json:"dau"`
	NewReg      uint64  `json:"new_reg"`
	RevenueCent uint64  `json:"revenue_cent"`
	PaidOrders  uint64  `json:"paid_orders"`
	PayingUsers uint64  `json:"paying_users"`
	PayRate     float64 `json:"pay_rate"`
	ARPU        float64 `json:"arpu"`
	ARPPU       float64 `json:"arppu"`
}

type MonthlyChannelRow struct {
	Month          string  `json:"month"`
	ChannelAppID   int64   `json:"channel_app_id"`
	ChannelAppCode string  `json:"channel_app_code"`
	ChannelAppName string  `json:"channel_app_name"`
	DAU            uint64  `json:"dau"`
	NewReg         uint64  `json:"new_reg"`
	RevenueCent    uint64  `json:"revenue_cent"`
	RevenueShare   float64 `json:"revenue_share"`
	PaidOrders     uint64  `json:"paid_orders"`
	PayingUsers    uint64  `json:"paying_users"`
	PayRate        float64 `json:"pay_rate"`
	ARPU           float64 `json:"arpu"`
	ARPPU          float64 `json:"arppu"`
}

type MonthlyRevenueResult struct {
	StartMonth         string              `json:"start_month"`
	EndMonth           string              `json:"end_month"`
	EffectiveStartDate string              `json:"effective_start_date,omitempty"`
	WindowNote         string              `json:"window_note,omitempty"`
	MonthlyTotals      []MonthlyTotalRow   `json:"monthly_totals"`
	Rows               []MonthlyChannelRow `json:"rows"`
}

func (s *Service) channelDisplay(id int64) (code, name string) {
	if id == 0 {
		return "", "未归属渠道"
	}
	if a, ok := s.meta.ChannelApp(id); ok {
		if strings.TrimSpace(a.Name) != "" {
			return a.Code, a.Name
		}
		return a.Code, fmt.Sprintf("渠道 #%d", id)
	}
	return "", fmt.Sprintf("渠道 #%d", id)
}

func finalizeChannelRevenueRow(r *ChannelRevenueRow, totalRevenueCent uint64) {
	r.RevenueShare = safePct(r.RevenueCent, totalRevenueCent)
	r.NewRegPayRate = safePct(r.NewRegPayingUsers, r.NewReg)
	r.PayRate = safePct(r.PayingUsers, r.DAU)
	r.ARPU = safeYuanRatio(r.RevenueCent, r.DAU)
	r.ARPPU = safeYuanRatio(r.RevenueCent, r.PayingUsers)
}

// GetChannelRevenue 返回区间内按渠道包拆分的活跃/新增/营收对比表及精确去重汇总行。
func (s *Service) GetChannelRevenue(ctx context.Context, f Filter, startDate, endDate string) (ChannelRevenueResult, error) {
	key := s.buildCacheKey("channel_revenue", f, startDate, endDate)
	return cachedDo(ctx, s, key, s.rangeCacheTTL(endDate), func(cCtx context.Context) (ChannelRevenueResult, error) {
		return s.getChannelRevenueUncached(cCtx, f, startDate, endDate)
	})
}

func (s *Service) getChannelRevenueUncached(ctx context.Context, f Filter, startDate, endDate string) (ChannelRevenueResult, error) {
	qCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	var (
		sumAct   map[string]activityAgg
		sumOrd   map[string]orderAgg
		actByCh  = map[int64]activityAgg{}
		regByCh  = map[int64]uint64{}
		ordByCh  = map[int64]orderAgg{}
		firstErr error
		errOnce  sync.Once
		wg       sync.WaitGroup
	)

	// 仅查询渠道报表所需的全盘去重活跃与订单汇总，避免触发无用的在线/新增角色/短时留存查询。
	wg.Add(5)
	go func() {
		defer wg.Done()
		m, err := s.queryActivityByDate(qCtx, f, startDate, endDate, EntityOpenID, false)
		if err != nil {
			errOnce.Do(func() { firstErr = err; cancel() })
			return
		}
		sumAct = m
	}()
	go func() {
		defer wg.Done()
		m, err := s.queryOrdersByDate(qCtx, f, startDate, endDate, EntityOpenID, false)
		if err != nil {
			errOnce.Do(func() { firstErr = err; cancel() })
			return
		}
		sumOrd = m
	}()
	go func() {
		defer wg.Done()
		m, err := s.queryChannelActivity(qCtx, f, startDate, endDate)
		if err != nil {
			errOnce.Do(func() { firstErr = err; cancel() })
			return
		}
		actByCh = m
	}()
	go func() {
		defer wg.Done()
		m, err := s.queryChannelNewReg(qCtx, f, startDate, endDate)
		if err != nil {
			errOnce.Do(func() { firstErr = err; cancel() })
			return
		}
		regByCh = m
	}()
	go func() {
		defer wg.Done()
		m, err := s.queryChannelOrders(qCtx, f, startDate, endDate)
		if err != nil {
			errOnce.Do(func() { firstErr = err; cancel() })
			return
		}
		ordByCh = m
	}()
	wg.Wait()

	if firstErr != nil {
		return ChannelRevenueResult{}, firstErr
	}

	var totalNewReg uint64
	for _, cnt := range regByCh {
		totalNewReg += cnt
	}
	actTot := sumAct["__total__"]
	summary := OverviewRow{
		DAU:        actTot.dau,
		NewReg:     totalNewReg,
		RollingReg: actTot.rollingReg,
	}
	finalizeOverviewRow(&summary, sumOrd["__total__"])

	chSet := map[int64]struct{}{}
	for id := range actByCh {
		chSet[id] = struct{}{}
	}
	for id := range regByCh {
		chSet[id] = struct{}{}
	}
	for id := range ordByCh {
		chSet[id] = struct{}{}
	}

	rows := make([]ChannelRevenueRow, 0, len(chSet))
	for id := range chSet {
		code, name := s.channelDisplay(id)
		act := actByCh[id]
		ord := ordByCh[id]
		r := ChannelRevenueRow{
			ChannelAppID:      id,
			ChannelAppCode:    code,
			ChannelAppName:    name,
			DAU:               act.dau,
			NewReg:            regByCh[id],
			RollingReg:        act.rollingReg,
			RevenueCent:       ord.revenueCent,
			PaidOrders:        ord.paidOrders,
			PayingUsers:       ord.payingUsers,
			NewPayingUsers:    ord.newPayingUsers,
			NewRegPayingUsers: ord.newRegPayingUsers,
		}
		finalizeChannelRevenueRow(&r, summary.RevenueCent)
		rows = append(rows, r)
	}

	sort.Slice(rows, func(i, j int) bool {
		if rows[i].RevenueCent != rows[j].RevenueCent {
			return rows[i].RevenueCent > rows[j].RevenueCent
		}
		if rows[i].DAU != rows[j].DAU {
			return rows[i].DAU > rows[j].DAU
		}
		return rows[i].ChannelAppID < rows[j].ChannelAppID
	})

	sumRow := ChannelRevenueRow{
		ChannelAppID:      -1,
		ChannelAppName:    "汇总（精确去重）",
		DAU:               summary.DAU,
		NewReg:            summary.NewReg,
		RollingReg:        summary.RollingReg,
		RevenueCent:       summary.RevenueCent,
		RevenueShare:      100,
		PaidOrders:        summary.PaidOrders,
		PayingUsers:       summary.PayingUsers,
		NewPayingUsers:    summary.NewPayingUsers,
		NewRegPayingUsers: summary.NewRegPayingUsers,
		NewRegPayRate:     summary.NewRegPayRate,
		PayRate:           summary.PayRate,
		ARPU:              summary.ARPU,
		ARPPU:             summary.ARPPU,
	}
	if summary.RevenueCent == 0 {
		sumRow.RevenueShare = 0
	}

	return ChannelRevenueResult{
		StartDate: startDate,
		EndDate:   endDate,
		Summary:   sumRow,
		Rows:      rows,
	}, nil
}

func (s *Service) queryChannelActivity(ctx context.Context, f Filter, startDate, endDate string) (map[int64]activityAgg, error) {
	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_date", startDate),
		clickhouse.Named("end_date", endDate),
	}
	fsWhere := []string{"game_id = @game_id"}
	fsWhere, args = appendEnvFilter(fsWhere, args, "env", f.Env)

	aWhere := []string{
		"a.game_id = @game_id",
		f.ScopeClause("a.original_server_id"),
		"a.stat_date >= toDate(@start_date)",
		"a.stat_date <= toDate(@end_date)",
	}
	aWhere, args = appendEnvFilter(aWhere, args, "a.env", f.Env)
	aWhere, args = appendInt64SliceFilter(aWhere, args, "a.channel_app_id", "ch", f.ChannelAppIDs)
	aWhere, args = f.appendServerFilter(aWhere, args, "a.original_server_id")

	sqlText := fmt.Sprintf(`WITH
act AS (
    SELECT a.env, a.channel_app_id, a.original_server_id, a.open_id, a.has_create
    FROM %s.dwd_user_daily_activity AS a
    WHERE %s
),
first_seen AS (
    SELECT env, open_id, argMinMerge(first_channel_app_id) AS first_ch, argMinMerge(first_server_id) AS first_srv
    FROM %s.dim_user_first_seen
    WHERE %s AND open_id IN (SELECT DISTINCT open_id FROM act)
    GROUP BY env, open_id
    HAVING %s
)
SELECT
    a.channel_app_id AS ch_id,
    uniqExact(tuple(a.env, a.open_id)) AS dau,
    uniqExactIf(tuple(a.env, a.open_id), a.has_create = 1 AND fs.first_srv != '' AND %s) AS rolling_reg
FROM act AS a
LEFT JOIN first_seen AS fs ON a.env = fs.env AND a.open_id = fs.open_id
GROUP BY ch_id`, s.ch.Database(), strings.Join(aWhere, " AND "),
		s.ch.Database(), strings.Join(fsWhere, " AND "), f.ScopeClause("first_srv"),
		f.changedServer("a.original_server_id", "a.env", "a.channel_app_id"))

	rows, err := s.ch.Conn().Query(ctx, sqlText, args...)
	if err != nil {
		return nil, fmt.Errorf("查询渠道活跃失败: %w", err)
	}
	defer rows.Close()

	out := map[int64]activityAgg{}
	for rows.Next() {
		var (
			chID       int64
			dau        uint64
			rollingReg uint64
		)
		if err := rows.Scan(&chID, &dau, &rollingReg); err != nil {
			return nil, fmt.Errorf("扫描渠道活跃失败: %w", err)
		}
		out[chID] = activityAgg{dau: dau, rollingReg: rollingReg}
	}
	return out, rows.Err()
}

func (s *Service) queryChannelNewReg(ctx context.Context, f Filter, startDate, endDate string) (map[int64]uint64, error) {
	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_date", startDate),
		clickhouse.Named("end_date", endDate),
	}
	where := []string{"game_id = @game_id"}
	where, args = appendEnvFilter(where, args, "env", f.Env)

	having := []string{
		f.ScopeClause("first_srv"),
		"reg_date >= toDate(@start_date)",
		"reg_date <= toDate(@end_date)",
	}
	having, args = appendInt64SliceFilter(having, args, "first_ch", "ch", f.ChannelAppIDs)
	having, args = f.appendServerFilter(having, args, "first_srv")

	sqlText := fmt.Sprintf(`SELECT
    first_ch AS ch_id,
    count() AS new_reg
FROM (
    SELECT
        env,
        open_id,
        toDate(min(first_reg_time)) AS reg_date,
        argMinMerge(first_channel_app_id) AS first_ch,
        argMinMerge(first_server_id) AS first_srv
    FROM %s.dim_user_first_seen
    WHERE %s
    GROUP BY env, open_id
    HAVING %s
)
GROUP BY ch_id`, s.ch.Database(), strings.Join(where, " AND "), strings.Join(having, " AND "))

	rows, err := s.ch.Conn().Query(ctx, sqlText, args...)
	if err != nil {
		return nil, fmt.Errorf("查询渠道新增注册失败: %w", err)
	}
	defer rows.Close()

	out := map[int64]uint64{}
	for rows.Next() {
		var (
			chID   int64
			newReg uint64
		)
		if err := rows.Scan(&chID, &newReg); err != nil {
			return nil, fmt.Errorf("扫描渠道新增注册失败: %w", err)
		}
		out[chID] = newReg
	}
	return out, rows.Err()
}

func (s *Service) queryChannelOrders(ctx context.Context, f Filter, startDate, endDate string) (map[int64]orderAgg, error) {
	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_date", startDate),
		clickhouse.Named("end_date", endDate),
	}
	dimWhere := []string{"game_id = @game_id"}
	dimWhere, args = appendEnvFilter(dimWhere, args, "env", f.Env)

	oWhere := append([]string{
		"o.game_id = @game_id",
		f.ScopeClause("o.original_server_id"),
		"o.payment_status = 1",
		"o.paid_at IS NOT NULL",
		"toDate(assumeNotNull(o.paid_at)) >= toDate(@start_date)",
		"toDate(assumeNotNull(o.paid_at)) <= toDate(@end_date)",
	}, orderCreatedAtClauses("o.created_at", "start_date", "end_date")...)
	oWhere, args = appendEnvFilter(oWhere, args, "o.env", f.Env)
	oWhere, args = appendInt64SliceFilter(oWhere, args, "o.channel_app_id", "ch", f.ChannelAppIDs)
	oWhere, args = f.appendServerFilter(oWhere, args, "o.original_server_id")

	dimClause := strings.Join(dimWhere, " AND ")
	sqlText := fmt.Sprintf(`WITH
ord AS (
    SELECT o.channel_app_id, o.env, o.open_id, o.paid_at, o.amount_cent, o.paid_amount_cent
    FROM %s.dwd_game_order AS o FINAL
    WHERE %s
),
first_pay AS (
    SELECT env, open_id, toDate(min(first_pay_time)) AS first_pay_date
    FROM %s.dim_user_first_pay
    WHERE %s AND open_id IN (SELECT DISTINCT open_id FROM ord WHERE open_id != '')
    GROUP BY env, open_id
    HAVING %s
),
first_seen AS (
    SELECT env, open_id, toDate(min(first_reg_time)) AS first_reg_date
    FROM %s.dim_user_first_seen
    WHERE %s AND open_id IN (SELECT DISTINCT open_id FROM ord WHERE open_id != '')
    GROUP BY env, open_id
    HAVING %s
)
SELECT
    o.channel_app_id AS ch_id,
    sum(if(o.paid_amount_cent > 0, o.paid_amount_cent, o.amount_cent)) AS rev_cent,
    count() AS paid_orders,
    uniqExactIf(tuple(o.env, o.open_id), o.open_id != '') AS paying_users,
    uniqExactIf(tuple(o.env, o.open_id), o.open_id != '' AND fp.first_pay_date >= toDate('2000-01-01') AND fp.first_pay_date = toDate(assumeNotNull(o.paid_at))) AS new_paying_users,
    uniqExactIf(tuple(o.env, o.open_id), o.open_id != '' AND fs.first_reg_date >= toDate('2000-01-01') AND fs.first_reg_date = toDate(assumeNotNull(o.paid_at))) AS new_reg_paying_users
FROM ord AS o
LEFT JOIN first_pay AS fp ON o.env = fp.env AND o.open_id = fp.open_id
LEFT JOIN first_seen AS fs ON o.env = fs.env AND o.open_id = fs.open_id
GROUP BY ch_id`, s.ch.Database(), strings.Join(oWhere, " AND "),
		s.ch.Database(), dimClause, f.ScopeClause("argMinMerge(first_pay_server_id)"),
		s.ch.Database(), dimClause, f.ScopeClause("argMinMerge(first_server_id)"))

	rows, err := s.ch.Conn().Query(ctx, sqlText, args...)
	if err != nil {
		return nil, fmt.Errorf("查询渠道充值失败: %w", err)
	}
	defer rows.Close()

	out := map[int64]orderAgg{}
	for rows.Next() {
		var (
			chID int64
			agg  orderAgg
		)
		if err := rows.Scan(&chID, &agg.revenueCent, &agg.paidOrders, &agg.payingUsers, &agg.newPayingUsers, &agg.newRegPayingUsers); err != nil {
			return nil, fmt.Errorf("扫描渠道充值失败: %w", err)
		}
		out[chID] = agg
	}
	return out, rows.Err()
}

func buildPayTiersResult(startDate, endDate, mode string, raw map[string]PayTierRow, exactTotalPayers uint64) PayTiersResult {
	defs := orderTierDefs
	if mode == TierModeUser {
		defs = userTierDefs
	}

	var (
		totalOrders  uint64
		totalRevCent uint64
		sumUserCount uint64
	)
	for _, d := range defs {
		r := raw[d.key]
		totalOrders += r.Orders
		totalRevCent += r.RevenueCent
		sumUserCount += r.PayingUsers
	}

	totalPayers := exactTotalPayers
	if mode == TierModeUser {
		totalPayers = sumUserCount
	}

	rows := make([]PayTierRow, 0, len(defs))
	for _, d := range defs {
		r := raw[d.key]
		row := PayTierRow{
			TierKey:      d.key,
			Label:        d.label,
			Orders:       r.Orders,
			PayingUsers:  r.PayingUsers,
			RevenueCent:  r.RevenueCent,
			OrderShare:   safePct(r.Orders, totalOrders),
			UserShare:    safePct(r.PayingUsers, totalPayers),
			RevenueShare: safePct(r.RevenueCent, totalRevCent),
			AvgOrderYuan: safeYuanRatio(r.RevenueCent, r.Orders),
		}
		rows = append(rows, row)
	}

	return PayTiersResult{
		StartDate: startDate,
		EndDate:   endDate,
		Mode:      mode,
		Summary: PayTierSummary{
			TotalOrders:      totalOrders,
			TotalPayingUsers: totalPayers,
			TotalRevenueCent: totalRevCent,
			AvgOrderYuan:     safeYuanRatio(totalRevCent, totalOrders),
		},
		Rows: rows,
	}
}

// GetPayTiers 返回区间内付费档位分布（支持单笔订单 order 或用户累计充值 user）。
func (s *Service) GetPayTiers(ctx context.Context, f Filter, startDate, endDate, mode string) (PayTiersResult, error) {
	key := s.buildCacheKey("pay_tiers", f, startDate, endDate, mode)
	return cachedDo(ctx, s, key, s.rangeCacheTTL(endDate), func(cCtx context.Context) (PayTiersResult, error) {
		return s.getPayTiersUncached(cCtx, f, startDate, endDate, mode)
	})
}

func (s *Service) getPayTiersUncached(ctx context.Context, f Filter, startDate, endDate, mode string) (PayTiersResult, error) {
	qCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_date", startDate),
		clickhouse.Named("end_date", endDate),
	}
	where := append([]string{
		"game_id = @game_id",
		f.ScopeClause("original_server_id"),
		"payment_status = 1",
		"paid_at IS NOT NULL",
		"toDate(assumeNotNull(paid_at)) >= toDate(@start_date)",
		"toDate(assumeNotNull(paid_at)) <= toDate(@end_date)",
	}, orderCreatedAtClauses("created_at", "start_date", "end_date")...)
	if mode == TierModeUser {
		where = append(where, "open_id != ''")
	}
	where, args = appendEnvFilter(where, args, "env", f.Env)
	where, args = appendInt64SliceFilter(where, args, "channel_app_id", "ch", f.ChannelAppIDs)
	where, args = f.appendServerFilter(where, args, "original_server_id")

	var sqlText string
	if mode == TierModeUser {
		sqlText = fmt.Sprintf(`SELECT
    multiIf(
        user_rev_cent <= 600, 'tier_1',
        user_rev_cent <= 3000, 'tier_2',
        user_rev_cent <= 9800, 'tier_3',
        user_rev_cent <= 32800, 'tier_4',
        user_rev_cent <= 64800, 'tier_5',
        user_rev_cent <= 200000, 'tier_6',
        'tier_7'
    ) AS tier_key,
    sum(user_orders) AS orders,
    count() AS payers,
    sum(user_rev_cent) AS rev_cent
FROM (
    SELECT
        env,
        open_id,
        count() AS user_orders,
        sum(if(paid_amount_cent > 0, paid_amount_cent, amount_cent)) AS user_rev_cent
    FROM %s.dwd_game_order FINAL
    WHERE %s
    GROUP BY env, open_id
)
GROUP BY tier_key`, s.ch.Database(), strings.Join(where, " AND "))
	} else {
		sqlText = fmt.Sprintf(`SELECT
    multiIf(
        eff_cent <= 600, 'tier_1',
        eff_cent <= 3000, 'tier_2',
        eff_cent <= 9800, 'tier_3',
        eff_cent <= 32800, 'tier_4',
        eff_cent <= 64800, 'tier_5',
        'tier_6'
    ) AS tier_key,
    count() AS orders,
    uniqExactIf(tuple(env, open_id), open_id != '') AS payers,
    sum(eff_cent) AS rev_cent
FROM (
    SELECT
        env,
        open_id,
        if(paid_amount_cent > 0, paid_amount_cent, amount_cent) AS eff_cent
    FROM %s.dwd_game_order FINAL
    WHERE %s
)
GROUP BY tier_key`, s.ch.Database(), strings.Join(where, " AND "))
	}

	var (
		raw              = map[string]PayTierRow{}
		exactTotalPayers uint64
		firstErr         error
		errOnce          sync.Once
		wg               sync.WaitGroup
	)

	wg.Add(1)
	go func() {
		defer wg.Done()
		rows, err := s.ch.Conn().Query(qCtx, sqlText, args...)
		if err != nil {
			errOnce.Do(func() { firstErr = fmt.Errorf("查询付费档位失败: %w", err); cancel() })
			return
		}
		defer rows.Close()
		for rows.Next() {
			var (
				key     string
				orders  uint64
				payers  uint64
				revCent uint64
			)
			if err := rows.Scan(&key, &orders, &payers, &revCent); err != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("扫描付费档位失败: %w", err); cancel() })
				return
			}
			raw[key] = PayTierRow{
				TierKey:     key,
				Orders:      orders,
				PayingUsers: payers,
				RevenueCent: revCent,
			}
		}
		if err := rows.Err(); err != nil {
			errOnce.Do(func() { firstErr = fmt.Errorf("读取付费档位失败: %w", err); cancel() })
		}
	}()

	if mode == TierModeOrder {
		wg.Add(1)
		go func() {
			defer wg.Done()
			totalSQL := fmt.Sprintf(`SELECT uniqExactIf(tuple(env, open_id), open_id != '')
FROM %s.dwd_game_order FINAL
WHERE %s`, s.ch.Database(), strings.Join(where, " AND "))
			var cnt uint64
			if err := s.ch.Conn().QueryRow(qCtx, totalSQL, args...).Scan(&cnt); err != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("查询付费档位去重人数失败: %w", err); cancel() })
				return
			}
			exactTotalPayers = cnt
		}()
	}

	wg.Wait()
	if firstErr != nil {
		return PayTiersResult{}, firstErr
	}

	return buildPayTiersResult(startDate, endDate, mode, raw, exactTotalPayers), nil
}

type monthChKey struct {
	month string
	chID  int64
}

type monthChOrd struct {
	revCent uint64
	orders  uint64
	payers  uint64
}

// GetMonthlyRevenue 返回按月汇总（跨渠道精确去重）与按月×渠道明细营收台账。
func (s *Service) GetMonthlyRevenue(ctx context.Context, f Filter, startMonth, endMonth, startDate, endDate string, monthList []string) (MonthlyRevenueResult, error) {
	key := s.buildCacheKey("monthly_revenue", f, startMonth, endMonth, startDate, endDate)
	return cachedDo(ctx, s, key, s.rangeCacheTTL(endDate), func(cCtx context.Context) (MonthlyRevenueResult, error) {
		return s.getMonthlyRevenueUncached(cCtx, f, startMonth, endMonth, startDate, endDate, monthList)
	})
}

func (s *Service) getMonthlyRevenueUncached(ctx context.Context, f Filter, startMonth, endMonth, startDate, endDate string, monthList []string) (MonthlyRevenueResult, error) {
	effectiveStart := ""
	windowNote := ""
	if minDate, maxDays, limited := f.MinQueryDate(s.nowShanghai()); limited {
		if endDate < minDate {
			return MonthlyRevenueResult{}, lookbackDeniedErr(maxDays, minDate)
		}
		if startDate < minDate {
			startDate = minDate
			minMonth := minDate[:7]
			clipped := make([]string, 0, len(monthList))
			for _, m := range monthList {
				if m >= minMonth {
					clipped = append(clipped, m)
				}
			}
			if len(clipped) == 0 {
				return MonthlyRevenueResult{}, lookbackDeniedErr(maxDays, minDate)
			}
			monthList = clipped
			startMonth = monthList[0]
		}
		if startDate == minDate {
			effectiveStart = startDate
			if startDate > startMonth+"-01" {
				windowNote = fmt.Sprintf("受账号可查期限限制（近 %d 天），仅统计 %s 起的数据（首月 %s 为不完整月）", maxDays, minDate, startMonth)
			} else {
				windowNote = fmt.Sprintf("受账号可查期限限制（近 %d 天），仅统计 %s 起的数据", maxDays, minDate)
			}
		}
	}
	qCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	var (
		totDAU   = map[string]uint64{}
		totReg   = map[string]uint64{}
		totOrd   = map[string]monthChOrd{}
		chDAU    = map[monthChKey]uint64{}
		chReg    = map[monthChKey]uint64{}
		chOrd    = map[monthChKey]monthChOrd{}
		firstErr error
		errOnce  sync.Once
		wg       sync.WaitGroup
	)

	recordErr := func(err error) {
		errOnce.Do(func() { firstErr = err; cancel() })
	}

	wg.Add(4)
	// 1. Monthly activity (total + channel)
	go func() {
		defer wg.Done()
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
		}
		where, args = appendEnvFilter(where, args, "env", f.Env)
		where, args = appendInt64SliceFilter(where, args, "channel_app_id", "ch", f.ChannelAppIDs)
		where, args = f.appendServerFilter(where, args, "original_server_id")
		clause := strings.Join(where, " AND ")

		rows, err := s.ch.Conn().Query(qCtx, fmt.Sprintf(`SELECT
    formatDateTime(toStartOfMonth(stat_date), '%%Y-%%m') AS month_str,
    uniqExact(tuple(env, open_id)) AS dau
FROM %s.dwd_user_daily_activity
WHERE %s
GROUP BY month_str`, s.ch.Database(), clause), args...)
		if err != nil {
			recordErr(fmt.Errorf("查询月度活跃汇总失败: %w", err))
			return
		}
		for rows.Next() {
			var m string
			var cnt uint64
			if err := rows.Scan(&m, &cnt); err != nil {
				rows.Close()
				recordErr(fmt.Errorf("扫描月度活跃汇总失败: %w", err))
				return
			}
			totDAU[m] = cnt
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			recordErr(fmt.Errorf("读取月度活跃汇总失败: %w", err))
			return
		}

		cRows, err := s.ch.Conn().Query(qCtx, fmt.Sprintf(`SELECT
    formatDateTime(toStartOfMonth(stat_date), '%%Y-%%m') AS month_str,
    channel_app_id AS ch_id,
    uniqExact(tuple(env, open_id)) AS dau
FROM %s.dwd_user_daily_activity
WHERE %s
GROUP BY month_str, ch_id`, s.ch.Database(), clause), args...)
		if err != nil {
			recordErr(fmt.Errorf("查询月度渠道活跃失败: %w", err))
			return
		}
		defer cRows.Close()
		for cRows.Next() {
			var m string
			var chID int64
			var cnt uint64
			if err := cRows.Scan(&m, &chID, &cnt); err != nil {
				recordErr(fmt.Errorf("扫描月度渠道活跃失败: %w", err))
				return
			}
			chDAU[monthChKey{month: m, chID: chID}] = cnt
		}
		if err := cRows.Err(); err != nil {
			recordErr(fmt.Errorf("读取月度渠道活跃失败: %w", err))
		}
	}()

	// 2. Monthly channel new_reg (disjoint per user, so summing across channels = exact total)
	go func() {
		defer wg.Done()
		args := []any{
			clickhouse.Named("game_id", f.GameID),
			clickhouse.Named("start_date", startDate),
			clickhouse.Named("end_date", endDate),
		}
		where := []string{"game_id = @game_id"}
		where, args = appendEnvFilter(where, args, "env", f.Env)
		having := []string{
			f.ScopeClause("first_srv"),
			"reg_date >= toDate(@start_date)",
			"reg_date <= toDate(@end_date)",
		}
		having, args = appendInt64SliceFilter(having, args, "first_ch", "ch", f.ChannelAppIDs)
		having, args = f.appendServerFilter(having, args, "first_srv")

		sqlText := fmt.Sprintf(`SELECT
    formatDateTime(toStartOfMonth(reg_date), '%%Y-%%m') AS month_str,
    first_ch AS ch_id,
    count() AS new_reg
FROM (
    SELECT
        env,
        open_id,
        toDate(min(first_reg_time)) AS reg_date,
        argMinMerge(first_channel_app_id) AS first_ch,
        argMinMerge(first_server_id) AS first_srv
    FROM %s.dim_user_first_seen
    WHERE %s
    GROUP BY env, open_id
    HAVING %s
)
GROUP BY month_str, ch_id`, s.ch.Database(), strings.Join(where, " AND "), strings.Join(having, " AND "))

		rows, err := s.ch.Conn().Query(qCtx, sqlText, args...)
		if err != nil {
			recordErr(fmt.Errorf("查询月度渠道新增失败: %w", err))
			return
		}
		defer rows.Close()
		for rows.Next() {
			var m string
			var chID int64
			var cnt uint64
			if err := rows.Scan(&m, &chID, &cnt); err != nil {
				recordErr(fmt.Errorf("扫描月度渠道新增失败: %w", err))
				return
			}
			chReg[monthChKey{month: m, chID: chID}] = cnt
			totReg[m] += cnt
		}
		if err := rows.Err(); err != nil {
			recordErr(fmt.Errorf("读取月度渠道新增失败: %w", err))
		}
	}()

	// 3. Monthly orders total (exact cross-channel paying user dedup)
	go func() {
		defer wg.Done()
		args := []any{
			clickhouse.Named("game_id", f.GameID),
			clickhouse.Named("start_date", startDate),
			clickhouse.Named("end_date", endDate),
		}
		where := append([]string{
			"game_id = @game_id",
			f.ScopeClause("original_server_id"),
			"payment_status = 1",
			"paid_at IS NOT NULL",
			"toDate(assumeNotNull(paid_at)) >= toDate(@start_date)",
			"toDate(assumeNotNull(paid_at)) <= toDate(@end_date)",
		}, orderCreatedAtClauses("created_at", "start_date", "end_date")...)
		where, args = appendEnvFilter(where, args, "env", f.Env)
		where, args = appendInt64SliceFilter(where, args, "channel_app_id", "ch", f.ChannelAppIDs)
		where, args = f.appendServerFilter(where, args, "original_server_id")

		rows, err := s.ch.Conn().Query(qCtx, fmt.Sprintf(`SELECT
    formatDateTime(toStartOfMonth(assumeNotNull(paid_at)), '%%Y-%%m') AS month_str,
    sum(if(paid_amount_cent > 0, paid_amount_cent, amount_cent)) AS rev_cent,
    count() AS paid_orders,
    uniqExactIf(tuple(env, open_id), open_id != '') AS paying_users
FROM %s.dwd_game_order FINAL
WHERE %s
GROUP BY month_str`, s.ch.Database(), strings.Join(where, " AND ")), args...)
		if err != nil {
			recordErr(fmt.Errorf("查询月度充值汇总失败: %w", err))
			return
		}
		defer rows.Close()
		for rows.Next() {
			var m string
			var o monthChOrd
			if err := rows.Scan(&m, &o.revCent, &o.orders, &o.payers); err != nil {
				recordErr(fmt.Errorf("扫描月度充值汇总失败: %w", err))
				return
			}
			totOrd[m] = o
		}
		if err := rows.Err(); err != nil {
			recordErr(fmt.Errorf("读取月度充值汇总失败: %w", err))
		}
	}()

	// 4. Monthly × channel orders
	go func() {
		defer wg.Done()
		args := []any{
			clickhouse.Named("game_id", f.GameID),
			clickhouse.Named("start_date", startDate),
			clickhouse.Named("end_date", endDate),
		}
		where := append([]string{
			"game_id = @game_id",
			f.ScopeClause("original_server_id"),
			"payment_status = 1",
			"paid_at IS NOT NULL",
			"toDate(assumeNotNull(paid_at)) >= toDate(@start_date)",
			"toDate(assumeNotNull(paid_at)) <= toDate(@end_date)",
		}, orderCreatedAtClauses("created_at", "start_date", "end_date")...)
		where, args = appendEnvFilter(where, args, "env", f.Env)
		where, args = appendInt64SliceFilter(where, args, "channel_app_id", "ch", f.ChannelAppIDs)
		where, args = f.appendServerFilter(where, args, "original_server_id")

		rows, err := s.ch.Conn().Query(qCtx, fmt.Sprintf(`SELECT
    formatDateTime(toStartOfMonth(assumeNotNull(paid_at)), '%%Y-%%m') AS month_str,
    channel_app_id AS ch_id,
    sum(if(paid_amount_cent > 0, paid_amount_cent, amount_cent)) AS rev_cent,
    count() AS paid_orders,
    uniqExactIf(tuple(env, open_id), open_id != '') AS paying_users
FROM %s.dwd_game_order FINAL
WHERE %s
GROUP BY month_str, ch_id`, s.ch.Database(), strings.Join(where, " AND ")), args...)
		if err != nil {
			recordErr(fmt.Errorf("查询月度渠道充值失败: %w", err))
			return
		}
		defer rows.Close()
		for rows.Next() {
			var m string
			var chID int64
			var o monthChOrd
			if err := rows.Scan(&m, &chID, &o.revCent, &o.orders, &o.payers); err != nil {
				recordErr(fmt.Errorf("扫描月度渠道充值失败: %w", err))
				return
			}
			chOrd[monthChKey{month: m, chID: chID}] = o
		}
		if err := rows.Err(); err != nil {
			recordErr(fmt.Errorf("读取月度渠道充值失败: %w", err))
		}
	}()

	wg.Wait()
	if firstErr != nil {
		return MonthlyRevenueResult{}, firstErr
	}

	monthlyTotals := make([]MonthlyTotalRow, 0, len(monthList))
	monthRevMap := make(map[string]uint64, len(monthList))
	for _, m := range monthList {
		dau := totDAU[m]
		reg := totReg[m]
		o := totOrd[m]
		monthRevMap[m] = o.revCent
		monthlyTotals = append(monthlyTotals, MonthlyTotalRow{
			Month:       m,
			DAU:         dau,
			NewReg:      reg,
			RevenueCent: o.revCent,
			PaidOrders:  o.orders,
			PayingUsers: o.payers,
			PayRate:     safePct(o.payers, dau),
			ARPU:        safeYuanRatio(o.revCent, dau),
			ARPPU:       safeYuanRatio(o.revCent, o.payers),
		})
	}

	keySet := map[monthChKey]struct{}{}
	for k := range chDAU {
		keySet[k] = struct{}{}
	}
	for k := range chReg {
		keySet[k] = struct{}{}
	}
	for k := range chOrd {
		keySet[k] = struct{}{}
	}

	rows := make([]MonthlyChannelRow, 0, len(keySet))
	for k := range keySet {
		code, name := s.channelDisplay(k.chID)
		dau := chDAU[k]
		reg := chReg[k]
		o := chOrd[k]
		rows = append(rows, MonthlyChannelRow{
			Month:          k.month,
			ChannelAppID:   k.chID,
			ChannelAppCode: code,
			ChannelAppName: name,
			DAU:            dau,
			NewReg:         reg,
			RevenueCent:    o.revCent,
			RevenueShare:   safePct(o.revCent, monthRevMap[k.month]),
			PaidOrders:     o.orders,
			PayingUsers:    o.payers,
			PayRate:        safePct(o.payers, dau),
			ARPU:           safeYuanRatio(o.revCent, dau),
			ARPPU:          safeYuanRatio(o.revCent, o.payers),
		})
	}

	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Month != rows[j].Month {
			return rows[i].Month > rows[j].Month
		}
		if rows[i].RevenueCent != rows[j].RevenueCent {
			return rows[i].RevenueCent > rows[j].RevenueCent
		}
		return rows[i].ChannelAppID < rows[j].ChannelAppID
	})

	return MonthlyRevenueResult{
		StartMonth:         startMonth,
		EndMonth:           endMonth,
		EffectiveStartDate: effectiveStart,
		WindowNote:         windowNote,
		MonthlyTotals:      monthlyTotals,
		Rows:               rows,
	}, nil
}
