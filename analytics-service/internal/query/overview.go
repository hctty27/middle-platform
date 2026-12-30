package query

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
)

type OverviewRow struct {
	StatDate            string  `json:"stat_date"`
	DAU                 uint64  `json:"dau"`
	NewReg              uint64  `json:"new_reg"`
	OldActive           uint64  `json:"old_active"`
	RollingReg          uint64  `json:"rolling_reg"`
	RollingDAU          uint64  `json:"rolling_dau"`
	NewRoles            uint64  `json:"new_roles"`
	EffectiveCreate     uint64  `json:"effective_create"`
	EffectiveCreateRate float64 `json:"effective_create_rate"`
	RevenueCent         uint64  `json:"revenue_cent"`
	PaidOrders          uint64  `json:"paid_orders"`
	PayingUsers         uint64  `json:"paying_users"`
	NewPayingUsers      uint64  `json:"new_paying_users"`
	NewRegPayingUsers   uint64  `json:"new_reg_paying_users"`
	NewRegRevenueCent   uint64  `json:"new_reg_revenue_cent"`
	OldRevenueCent      uint64  `json:"old_revenue_cent"`
	NewRegPayRate       float64 `json:"new_reg_pay_rate"`
	NewRegARPU          float64 `json:"new_reg_arpu"`
	NewRegARPPU         float64 `json:"new_reg_arppu"`
	Ret10mUsers         uint64  `json:"ret_10m_users"`
	Ret30mUsers         uint64  `json:"ret_30m_users"`
	Ret10mRate          float64 `json:"ret_10m_rate"`
	Ret30mRate          float64 `json:"ret_30m_rate"`
	PayRate             float64 `json:"pay_rate"`
	ARPU                float64 `json:"arpu"`
	ARPPU               float64 `json:"arppu"`
	PCU                 uint64  `json:"pcu"`
	ACU                 uint64  `json:"acu"`
	TotalOnlineSec      uint64  `json:"total_online_sec"`
	AvgOnlineMinutes    float64 `json:"avg_online_minutes"`
}

type OverviewDeltas struct {
	DAU                 *float64 `json:"dau"`
	NewReg              *float64 `json:"new_reg"`
	OldActive           *float64 `json:"old_active"`
	RollingReg          *float64 `json:"rolling_reg"`
	NewRoles            *float64 `json:"new_roles"`
	EffectiveCreate     *float64 `json:"effective_create"`
	EffectiveCreateRate *float64 `json:"effective_create_rate"`
	RevenueCent         *float64 `json:"revenue_cent"`
	PaidOrders          *float64 `json:"paid_orders"`
	PayingUsers         *float64 `json:"paying_users"`
	NewPayingUsers      *float64 `json:"new_paying_users"`
	NewRegPayingUsers   *float64 `json:"new_reg_paying_users"`
	NewRegRevenueCent   *float64 `json:"new_reg_revenue_cent"`
	OldRevenueCent      *float64 `json:"old_revenue_cent"`
	NewRegPayRate       *float64 `json:"new_reg_pay_rate"`
	NewRegARPU          *float64 `json:"new_reg_arpu"`
	NewRegARPPU         *float64 `json:"new_reg_arppu"`
	Ret10mRate          *float64 `json:"ret_10m_rate"`
	Ret30mRate          *float64 `json:"ret_30m_rate"`
	PayRate             *float64 `json:"pay_rate"`
	ARPU                *float64 `json:"arpu"`
	ARPPU               *float64 `json:"arppu"`
	PCU                 *float64 `json:"pcu"`
	ACU                 *float64 `json:"acu"`
	AvgOnlineMinutes    *float64 `json:"avg_online_minutes"`
}

type OverviewSummaryResult struct {
	StartDate             string         `json:"start_date"`
	EndDate               string         `json:"end_date"`
	PrevStartDate         string         `json:"prev_start_date"`
	PrevEndDate           string         `json:"prev_end_date"`
	EntityType            string         `json:"entity_type"`
	Current               OverviewRow    `json:"current"`
	Previous              OverviewRow    `json:"previous"`
	Deltas                OverviewDeltas `json:"deltas"`
	ChannelFilterNote     string         `json:"channel_filter_note,omitempty"`
	CompareRestrictedNote string         `json:"compare_restricted_note,omitempty"`
}

type OverviewDailyResult struct {
	StartDate         string        `json:"start_date"`
	EndDate           string        `json:"end_date"`
	EntityType        string        `json:"entity_type"`
	Summary           OverviewRow   `json:"summary"`
	Rows              []OverviewRow `json:"rows"`
	ChannelFilterNote string        `json:"channel_filter_note,omitempty"`
}

type activityAgg struct {
	dau             uint64
	oldActive       uint64
	effectiveCreate uint64
	rollingReg      uint64
	rollingDAU      uint64
	totalOnlineSec  uint64
}

type orderAgg struct {
	revenueCent       uint64
	paidOrders        uint64
	payingUsers       uint64
	newPayingUsers    uint64
	newRegPayingUsers uint64
	newRegRevenueCent uint64
	d0PayingUsers     uint64
	d0RevenueCent     uint64
}

type onlineDailyAgg struct {
	pcu uint64
	acu uint64
}

type shortRetAgg struct {
	ret10m uint64
	ret30m uint64
}

func finalizeOverviewRow(r *OverviewRow, ord orderAgg) {
	r.RevenueCent = ord.revenueCent
	r.PaidOrders = ord.paidOrders
	r.PayingUsers = ord.payingUsers
	r.NewPayingUsers = ord.newPayingUsers
	// 统一新用户首日（D0）充值口径：无论单日还是多日汇总，均只计各主体注册/创角当日的支付，
	// 保证汇总行新户充值 = 每日新户充值之和，且与新户付费率 / ARPU / ARPPU 严格对账。
	d0Payers := ord.d0PayingUsers
	d0Rev := ord.d0RevenueCent
	r.NewRegPayingUsers = d0Payers
	r.NewRegRevenueCent = d0Rev
	if r.RevenueCent >= d0Rev {
		r.OldRevenueCent = r.RevenueCent - d0Rev
	}
	r.EffectiveCreateRate = safePct(r.EffectiveCreate, r.NewReg)
	r.NewRegPayRate = safePct(d0Payers, r.NewReg)
	r.NewRegARPU = safeYuanRatio(d0Rev, r.NewReg)
	r.NewRegARPPU = safeYuanRatio(d0Rev, d0Payers)
	r.Ret10mRate = safePct(r.Ret10mUsers, r.NewReg)
	r.Ret30mRate = safePct(r.Ret30mUsers, r.NewReg)
	r.PayRate = safePct(r.PayingUsers, r.DAU)
	r.ARPU = safeYuanRatio(r.RevenueCent, r.DAU)
	r.ARPPU = safeYuanRatio(r.RevenueCent, r.PayingUsers)
	r.AvgOnlineMinutes = safeMinutes(r.TotalOnlineSec, r.DAU)
}

func normalizeOverviewEntityType(entityType string) string {
	if entityType == EntityRoleID {
		return EntityRoleID
	}
	return EntityOpenID
}

// GetOverviewSummary 返回当前周期精确去重汇总及上一等长周期环比（默认按账号 open_id）。
func (s *Service) GetOverviewSummary(ctx context.Context, f Filter, startDate, endDate string) (OverviewSummaryResult, error) {
	return s.GetOverviewSummaryWithOptions(ctx, f, startDate, endDate, EntityOpenID)
}

// GetOverviewSummaryWithOptions 返回支持账号/角色主体切换的周期精确去重汇总及上一等长周期环比。
func (s *Service) GetOverviewSummaryWithOptions(ctx context.Context, f Filter, startDate, endDate, entityType string) (OverviewSummaryResult, error) {
	entityType = normalizeOverviewEntityType(entityType)
	key := s.buildCacheKey("overview_summary", f, startDate, endDate, entityType)
	return cachedDo(ctx, s, key, s.rangeCacheTTL(endDate), func(cCtx context.Context) (OverviewSummaryResult, error) {
		return s.getOverviewSummaryUncached(cCtx, f, startDate, endDate, entityType)
	})
}

func (s *Service) getOverviewSummaryUncached(ctx context.Context, f Filter, startDate, endDate, entityType string) (OverviewSummaryResult, error) {
	prevStart, prevEnd := prevDateRange(startDate, endDate)
	skipPrev := false
	compareNote := ""
	if minDate, days, limited := f.MinQueryDate(s.nowShanghai()); limited {
		if startDate < minDate {
			return OverviewSummaryResult{}, lookbackDeniedErr(days, minDate)
		}
		if prevStart < minDate {
			skipPrev = true
			compareNote = fmt.Sprintf("环比周期（%s ~ %s）超出账号可查期限（近 %d 天，%s 起），已隐藏环比", prevStart, prevEnd, days, minDate)
		}
	}

	qCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	var (
		curr     OverviewRow
		prev     OverviewRow
		firstErr error
		errOnce  sync.Once
		wg       sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		row, err := s.queryPeriodSummary(qCtx, f, startDate, endDate, entityType)
		if err != nil {
			errOnce.Do(func() { firstErr = err; cancel() })
			return
		}
		curr = row
	}()
	if !skipPrev {
		wg.Add(1)
		go func() {
			defer wg.Done()
			row, err := s.queryPeriodSummary(qCtx, f, prevStart, prevEnd, entityType)
			if err != nil {
				errOnce.Do(func() { firstErr = err; cancel() })
				return
			}
			prev = row
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return OverviewSummaryResult{}, firstErr
	}

	if skipPrev {
		return OverviewSummaryResult{
			StartDate:             startDate,
			EndDate:               endDate,
			EntityType:            entityType,
			Current:               curr,
			ChannelFilterNote:     channelNote(f),
			CompareRestrictedNote: compareNote,
		}, nil
	}

	return OverviewSummaryResult{
		StartDate:     startDate,
		EndDate:       endDate,
		PrevStartDate: prevStart,
		PrevEndDate:   prevEnd,
		EntityType:    entityType,
		Current:       curr,
		Previous:      prev,
		Deltas: OverviewDeltas{
			DAU:                 calcDeltaPct(float64(curr.DAU), float64(prev.DAU)),
			NewReg:              calcDeltaPct(float64(curr.NewReg), float64(prev.NewReg)),
			OldActive:           calcDeltaPct(float64(curr.OldActive), float64(prev.OldActive)),
			RollingReg:          calcDeltaPct(float64(curr.RollingReg), float64(prev.RollingReg)),
			NewRoles:            calcDeltaPct(float64(curr.NewRoles), float64(prev.NewRoles)),
			EffectiveCreate:     calcDeltaPct(float64(curr.EffectiveCreate), float64(prev.EffectiveCreate)),
			EffectiveCreateRate: calcDeltaPct(curr.EffectiveCreateRate, prev.EffectiveCreateRate),
			RevenueCent:         calcDeltaPct(float64(curr.RevenueCent), float64(prev.RevenueCent)),
			PaidOrders:          calcDeltaPct(float64(curr.PaidOrders), float64(prev.PaidOrders)),
			PayingUsers:         calcDeltaPct(float64(curr.PayingUsers), float64(prev.PayingUsers)),
			NewPayingUsers:      calcDeltaPct(float64(curr.NewPayingUsers), float64(prev.NewPayingUsers)),
			NewRegPayingUsers:   calcDeltaPct(float64(curr.NewRegPayingUsers), float64(prev.NewRegPayingUsers)),
			NewRegRevenueCent:   calcDeltaPct(float64(curr.NewRegRevenueCent), float64(prev.NewRegRevenueCent)),
			OldRevenueCent:      calcDeltaPct(float64(curr.OldRevenueCent), float64(prev.OldRevenueCent)),
			NewRegPayRate:       calcDeltaPct(curr.NewRegPayRate, prev.NewRegPayRate),
			NewRegARPU:          calcDeltaPct(curr.NewRegARPU, prev.NewRegARPU),
			NewRegARPPU:         calcDeltaPct(curr.NewRegARPPU, prev.NewRegARPPU),
			Ret10mRate:          calcDeltaPct(curr.Ret10mRate, prev.Ret10mRate),
			Ret30mRate:          calcDeltaPct(curr.Ret30mRate, prev.Ret30mRate),
			PayRate:             calcDeltaPct(curr.PayRate, prev.PayRate),
			ARPU:                calcDeltaPct(curr.ARPU, prev.ARPU),
			ARPPU:               calcDeltaPct(curr.ARPPU, prev.ARPPU),
			PCU:                 calcDeltaPct(float64(curr.PCU), float64(prev.PCU)),
			ACU:                 calcDeltaPct(float64(curr.ACU), float64(prev.ACU)),
			AvgOnlineMinutes:    calcDeltaPct(curr.AvgOnlineMinutes, prev.AvgOnlineMinutes),
		},
		ChannelFilterNote: channelNote(f),
	}, nil
}

// GetOverviewDaily 返回补齐日期后的核心日报表与精确去重合计行（默认按账号 open_id）。
func (s *Service) GetOverviewDaily(ctx context.Context, f Filter, startDate, endDate string) (OverviewDailyResult, error) {
	return s.GetOverviewDailyWithOptions(ctx, f, startDate, endDate, EntityOpenID)
}

// GetOverviewDailyWithOptions 返回支持账号/角色主体切换的核心日报表与精确去重合计行。
func (s *Service) GetOverviewDailyWithOptions(ctx context.Context, f Filter, startDate, endDate, entityType string) (OverviewDailyResult, error) {
	return s.GetOverviewDailyWithSummary(ctx, f, startDate, endDate, entityType, true)
}

// GetOverviewDailyWithSummary 支持前端已并行请求 /overview/summary 时跳过重复的汇总重算。
func (s *Service) GetOverviewDailyWithSummary(ctx context.Context, f Filter, startDate, endDate, entityType string, includeSummary bool) (OverviewDailyResult, error) {
	entityType = normalizeOverviewEntityType(entityType)
	key := s.buildCacheKey("overview_daily", f, startDate, endDate, entityType, strconv.FormatBool(includeSummary))
	return cachedDo(ctx, s, key, s.rangeCacheTTL(endDate), func(cCtx context.Context) (OverviewDailyResult, error) {
		return s.getOverviewDailyUncached(cCtx, f, startDate, endDate, entityType, includeSummary)
	})
}

func (s *Service) getOverviewDailyUncached(ctx context.Context, f Filter, startDate, endDate, entityType string, includeSummary bool) (OverviewDailyResult, error) {
	qCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	var (
		summary  OverviewRow
		actMap   map[string]activityAgg
		regMap   map[string]uint64
		roleMap  map[string]uint64
		ordMap   map[string]orderAgg
		onMap    map[string]onlineDailyAgg
		retMap   map[string]shortRetAgg
		firstErr error
		errOnce  sync.Once
		wg       sync.WaitGroup
	)
	run := func(fn func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fn(); err != nil {
				errOnce.Do(func() { firstErr = err; cancel() })
			}
		}()
	}

	if includeSummary {
		run(func() error {
			r, err := s.queryPeriodSummary(qCtx, f, startDate, endDate, entityType)
			if err != nil {
				return err
			}
			summary = r
			return nil
		})
	}
	run(func() error {
		m, err := s.queryActivityByDate(qCtx, f, startDate, endDate, entityType, true)
		if err != nil {
			return err
		}
		actMap = m
		return nil
	})
	if entityType == EntityOpenID {
		run(func() error {
			m, err := s.queryNewRegByDate(qCtx, f, startDate, endDate, true)
			if err != nil {
				return err
			}
			regMap = m
			return nil
		})
	}
	run(func() error {
		m, err := s.queryNewRolesByDate(qCtx, f, startDate, endDate, true)
		if err != nil {
			return err
		}
		roleMap = m
		return nil
	})
	run(func() error {
		m, err := s.queryOrdersByDate(qCtx, f, startDate, endDate, entityType, true)
		if err != nil {
			return err
		}
		ordMap = m
		return nil
	})
	run(func() error {
		m, err := s.queryOnlineByDate(qCtx, f, startDate, endDate, true)
		if err != nil {
			return err
		}
		onMap = m
		return nil
	})
	run(func() error {
		m, err := s.queryNewRegShortRetention(qCtx, f, startDate, endDate, entityType, true)
		if err != nil {
			return err
		}
		retMap = m
		return nil
	})

	wg.Wait()
	if firstErr != nil {
		return OverviewDailyResult{}, firstErr
	}
	if entityType == EntityRoleID {
		regMap = roleMap
	}

	dates := listDates(startDate, endDate)
	rows := make([]OverviewRow, 0, len(dates))
	for _, d := range dates {
		act := actMap[d]
		ord := ordMap[d]
		on := onMap[d]
		sr := retMap[d]
		row := OverviewRow{
			StatDate:        d,
			DAU:             act.dau,
			NewReg:          regMap[d],
			OldActive:       act.oldActive,
			RollingReg:      act.rollingReg,
			RollingDAU:      act.rollingDAU,
			NewRoles:        roleMap[d],
			EffectiveCreate: act.effectiveCreate,
			Ret10mUsers:     sr.ret10m,
			Ret30mUsers:     sr.ret30m,
			PCU:             on.pcu,
			ACU:             on.acu,
			TotalOnlineSec:  act.totalOnlineSec,
		}
		finalizeOverviewRow(&row, ord)
		rows = append(rows, row)
	}

	return OverviewDailyResult{
		StartDate:         startDate,
		EndDate:           endDate,
		EntityType:        entityType,
		Summary:           summary,
		Rows:              rows,
		ChannelFilterNote: channelNote(f),
	}, nil
}

func (s *Service) queryPeriodSummary(ctx context.Context, f Filter, startDate, endDate, entityType string) (OverviewRow, error) {
	key := s.buildCacheKey("period_summary", f, startDate, endDate, entityType)
	return cachedDo(ctx, s, key, s.rangeCacheTTL(endDate), func(cCtx context.Context) (OverviewRow, error) {
		return s.queryPeriodSummaryUncached(cCtx, f, startDate, endDate, entityType)
	})
}

func (s *Service) queryPeriodSummaryUncached(ctx context.Context, f Filter, startDate, endDate, entityType string) (OverviewRow, error) {
	var (
		actMap   map[string]activityAgg
		regMap   map[string]uint64
		roleMap  map[string]uint64
		ordMap   map[string]orderAgg
		onMap    map[string]onlineDailyAgg
		retMap   map[string]shortRetAgg
		firstErr error
		errOnce  sync.Once
		wg       sync.WaitGroup
	)
	run := func(fn func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fn(); err != nil {
				errOnce.Do(func() { firstErr = err })
			}
		}()
	}

	run(func() error {
		m, err := s.queryActivityByDate(ctx, f, startDate, endDate, entityType, false)
		if err != nil {
			return err
		}
		actMap = m
		return nil
	})
	if entityType == EntityOpenID {
		run(func() error {
			m, err := s.queryNewRegByDate(ctx, f, startDate, endDate, false)
			if err != nil {
				return err
			}
			regMap = m
			return nil
		})
	}
	run(func() error {
		m, err := s.queryNewRolesByDate(ctx, f, startDate, endDate, false)
		if err != nil {
			return err
		}
		roleMap = m
		return nil
	})
	run(func() error {
		m, err := s.queryOrdersByDate(ctx, f, startDate, endDate, entityType, false)
		if err != nil {
			return err
		}
		ordMap = m
		return nil
	})
	run(func() error {
		m, err := s.queryOnlineByDate(ctx, f, startDate, endDate, false)
		if err != nil {
			return err
		}
		onMap = m
		return nil
	})
	run(func() error {
		m, err := s.queryNewRegShortRetention(ctx, f, startDate, endDate, entityType, false)
		if err != nil {
			return err
		}
		retMap = m
		return nil
	})

	wg.Wait()
	if firstErr != nil {
		return OverviewRow{}, firstErr
	}
	if entityType == EntityRoleID {
		regMap = roleMap
	}

	act := actMap["__total__"]
	ord := ordMap["__total__"]
	on := onMap["__total__"]
	sr := retMap["__total__"]
	row := OverviewRow{
		StatDate:        "汇总",
		DAU:             act.dau,
		NewReg:          regMap["__total__"],
		OldActive:       act.oldActive,
		RollingReg:      act.rollingReg,
		RollingDAU:      act.rollingDAU,
		NewRoles:        roleMap["__total__"],
		EffectiveCreate: act.effectiveCreate,
		Ret10mUsers:     sr.ret10m,
		Ret30mUsers:     sr.ret30m,
		PCU:             on.pcu,
		ACU:             on.acu,
		TotalOnlineSec:  act.totalOnlineSec,
	}
	finalizeOverviewRow(&row, ord)
	return row, nil
}

func (s *Service) queryActivityByDate(ctx context.Context, f Filter, startDate, endDate, entityType string, byDate bool) (map[string]activityAgg, error) {
	if entityType == EntityRoleID {
		return s.queryRoleActivityByDate(ctx, f, startDate, endDate, byDate)
	}
	actClauses := []string{
		"game_id = @game_id",
		f.ScopeClause("original_server_id"),
		"stat_date >= toDate(@start_date)",
		"stat_date <= toDate(@end_date)",
	}
	fsClauses := []string{"game_id = @game_id"}
	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_date", startDate),
		clickhouse.Named("end_date", endDate),
	}
	actClauses, args = appendEnvFilter(actClauses, args, "env", f.Env)
	fsClauses, _ = appendEnvFilter(fsClauses, nil, "env", f.Env)
	actClauses, args = appendInt64SliceFilter(actClauses, args, "channel_app_id", "ch", f.ChannelAppIDs)
	actClauses, args = f.appendServerFilter(actClauses, args, "original_server_id")

	bucketExpr := "'__total__'"
	groupBy := ""
	oldCond := "(fs.first_reg_time < toDateTime64('2000-01-01 00:00:00', 3, 'Asia/Shanghai') OR toDate(fs.first_reg_time) < toDate(@start_date))"
	if byDate {
		bucketExpr = "toString(a.stat_date)"
		groupBy = "GROUP BY d"
		oldCond = "(fs.first_reg_time < toDateTime64('2000-01-01 00:00:00', 3, 'Asia/Shanghai') OR toDate(fs.first_reg_time) < a.stat_date)"
	}

	// 活跃/创角/滚服指标均为 max/uniq 天然幂等，直接读预聚合物化表 dwd_user_daily_activity，
	// 并用当期活跃 open_id 裁剪 dim_user_first_seen 右表；在线时长仅在 role_offline 事件上产生，
	// 显式按 event_type = 'role_offline' 命中 dwd_role_event 排序键前缀，兼顾重放去重与扫描效率。
	sqlText := fmt.Sprintf(`
		WITH act AS (
			SELECT
				env,
				stat_date,
				original_server_id,
				channel_app_id,
				open_id,
				max(has_create) AS has_create_m,
				max(has_effective_create) AS has_eff
			FROM %s.dwd_user_daily_activity
			WHERE %s
			GROUP BY env, stat_date, original_server_id, channel_app_id, open_id
		)
		SELECT
			%s AS d,
			toUInt64(uniqExact(a.open_id)) AS dau,
			toUInt64(uniqExactIf(a.open_id, %s)) AS old_active,
			toUInt64(uniqExactIf(a.open_id, a.has_eff > 0)) AS effective_create,
			toUInt64(uniqExactIf(a.open_id, a.has_create_m > 0 AND fs.first_srv != '' AND %[5]s)) AS rolling_reg,
			toUInt64(uniqExactIf(a.open_id, fs.first_srv != '' AND %[5]s)) AS rolling_dau
		FROM act AS a
		LEFT JOIN (
			SELECT
				env,
				open_id,
				min(first_reg_time) AS first_reg_time,
				argMinMerge(first_channel_app_id) AS first_ch,
				argMinMerge(first_server_id) AS first_srv
			FROM %s.dim_user_first_seen
			WHERE %s AND open_id IN (SELECT DISTINCT open_id FROM act)
			GROUP BY env, open_id
			HAVING %s
		) fs ON a.env = fs.env AND a.open_id = fs.open_id
		%s`, s.ch.Database(), strings.Join(actClauses, " AND "), bucketExpr, oldCond, f.changedServer("a.original_server_id", "a.env", "a.channel_app_id"),
		s.ch.Database(), strings.Join(fsClauses, " AND "), f.ScopeClause("first_srv"), groupBy)

	var (
		out      = map[string]activityAgg{}
		durMap   = map[string]uint64{}
		firstErr error
		errOnce  sync.Once
		wg       sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		rows, err := s.ch.Conn().Query(ctx, sqlText, args...)
		if err != nil {
			errOnce.Do(func() { firstErr = fmt.Errorf("查询大盘活跃汇总失败: %w", err) })
			return
		}
		defer rows.Close()
		for rows.Next() {
			var d string
			var agg activityAgg
			if err := rows.Scan(&d, &agg.dau, &agg.oldActive, &agg.effectiveCreate, &agg.rollingReg, &agg.rollingDAU); err != nil {
				errOnce.Do(func() { firstErr = err })
				return
			}
			out[d] = agg
		}
		if err := rows.Err(); err != nil {
			errOnce.Do(func() { firstErr = err })
		}
	}()
	go func() {
		defer wg.Done()
		m, err := s.queryOnlineDurationSecByDate(ctx, f, startDate, endDate, byDate)
		if err != nil {
			errOnce.Do(func() { firstErr = err })
			return
		}
		durMap = m
	}()
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	for d, sec := range durMap {
		agg := out[d]
		agg.totalOnlineSec = sec
		out[d] = agg
	}
	return out, nil
}

func (s *Service) queryOnlineDurationSecByDate(ctx context.Context, f Filter, startDate, endDate string, byDate bool) (map[string]uint64, error) {
	clauses := []string{
		"game_id = @game_id",
		f.ScopeClause("original_server_id"),
		"event_type = 'role_offline'",
		"open_id != ''",
		"toDate(event_time) >= toDate(@start_date)",
		"toDate(event_time) <= toDate(@end_date)",
	}
	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_date", startDate),
		clickhouse.Named("end_date", endDate),
	}
	clauses, args = appendEnvFilter(clauses, args, "env", f.Env)
	clauses, args = appendInt64SliceFilter(clauses, args, "channel_app_id", "ch", f.ChannelAppIDs)
	clauses, args = f.appendServerFilter(clauses, args, "original_server_id")

	bucketExpr := "'__total__'"
	groupBy := ""
	if byDate {
		bucketExpr = "toString(toDate(event_time))"
		groupBy = "GROUP BY d"
	}
	sqlText := fmt.Sprintf(`
		SELECT %s AS d, toUInt64(sum(toUInt64(online_duration_sec))) AS total_online_sec
		FROM %s.dwd_role_event FINAL
		WHERE %s
		%s`, bucketExpr, s.ch.Database(), strings.Join(clauses, " AND "), groupBy)

	out := map[string]uint64{}
	rows, err := s.ch.Conn().Query(ctx, sqlText, args...)
	if err != nil {
		return nil, fmt.Errorf("查询大盘在线时长失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		var sec uint64
		if err := rows.Scan(&d, &sec); err != nil {
			return nil, err
		}
		out[d] = sec
	}
	return out, rows.Err()
}

func (s *Service) queryRoleActivityByDate(ctx context.Context, f Filter, startDate, endDate string, byDate bool) (map[string]activityAgg, error) {
	evClauses := []string{
		"game_id = @game_id",
		f.ScopeClause("original_server_id"),
		"role_id != ''",
		"toDate(event_time) >= toDate(@start_date)",
		"toDate(event_time) <= toDate(@end_date)",
	}
	fsClauses := []string{"game_id = @game_id"}
	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_date", startDate),
		clickhouse.Named("end_date", endDate),
	}
	evClauses, args = appendEnvFilter(evClauses, args, "env", f.Env)
	fsClauses, _ = appendEnvFilter(fsClauses, nil, "env", f.Env)
	evClauses, args = appendInt64SliceFilter(evClauses, args, "channel_app_id", "ch", f.ChannelAppIDs)
	evClauses, args = f.appendServerFilter(evClauses, args, "original_server_id")

	bucketExpr := "'__total__'"
	groupBy := ""
	oldCond := "(rp.role_created_at < toDateTime64('2000-01-01 00:00:00', 3, 'Asia/Shanghai') OR toDate(rp.role_created_at) < toDate(@start_date))"
	if byDate {
		bucketExpr = "toString(a.stat_date)"
		groupBy = "GROUP BY d"
		oldCond = "(rp.role_created_at < toDateTime64('2000-01-01 00:00:00', 3, 'Asia/Shanghai') OR toDate(rp.role_created_at) < a.stat_date)"
	}

	sqlText := fmt.Sprintf(`
		WITH act AS (
			SELECT
				env,
				toDate(event_time) AS stat_date,
				original_server_id,
				channel_app_id,
				open_id,
				role_id,
				max(toUInt8(event_type = 'role_create')) AS has_create_m,
				max(toUInt8(event_type = 'role_create_effective')) AS has_eff,
				sum(toUInt64(online_duration_sec)) AS dur_sec
			FROM %s.dwd_role_event FINAL
			WHERE %s
			GROUP BY env, stat_date, original_server_id, channel_app_id, open_id, role_id
		)
		SELECT
			%s AS d,
			toUInt64(uniqExact(a.role_id)) AS dau,
			toUInt64(uniqExactIf(a.role_id, %s)) AS old_active,
			toUInt64(uniqExactIf(a.role_id, a.has_eff > 0)) AS effective_create,
			toUInt64(uniqExactIf(a.role_id, a.has_create_m > 0 AND fs.first_srv != '' AND %[5]s)) AS rolling_reg,
			toUInt64(uniqExactIf(a.role_id, fs.first_srv != '' AND %[5]s)) AS rolling_dau,
			toUInt64(sum(a.dur_sec)) AS total_online_sec
		FROM act AS a
		LEFT JOIN (
			SELECT
				env,
				open_id,
				argMinMerge(first_channel_app_id) AS first_ch,
				argMinMerge(first_server_id) AS first_srv
			FROM %s.dim_user_first_seen
			WHERE %s AND open_id IN (SELECT DISTINCT open_id FROM act WHERE open_id != '')
			GROUP BY env, open_id
			HAVING %s
		) fs ON a.env = fs.env AND a.open_id = fs.open_id
		LEFT JOIN (
			SELECT
				env,
				role_id,
				min(created_at) AS role_created_at
			FROM %s.dim_role_profile
			WHERE %s AND role_id IN (SELECT DISTINCT role_id FROM act)
			GROUP BY env, role_id
			HAVING %s
		) rp ON a.env = rp.env AND a.role_id = rp.role_id
		%s`, s.ch.Database(), strings.Join(evClauses, " AND "), bucketExpr, oldCond, f.changedServer("a.original_server_id", "a.env", "a.channel_app_id"),
		s.ch.Database(), strings.Join(fsClauses, " AND "), f.ScopeClause("first_srv"),
		s.ch.Database(), strings.Join(fsClauses, " AND "), f.ScopeClause("argMaxMerge(original_server_id)"), groupBy)

	out := map[string]activityAgg{}
	rows, err := s.ch.Conn().Query(ctx, sqlText, args...)
	if err != nil {
		return nil, fmt.Errorf("查询大盘角色活跃汇总失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		var agg activityAgg
		if err := rows.Scan(&d, &agg.dau, &agg.oldActive, &agg.effectiveCreate, &agg.rollingReg, &agg.rollingDAU, &agg.totalOnlineSec); err != nil {
			return nil, err
		}
		out[d] = agg
	}
	return out, rows.Err()
}

func (s *Service) queryNewRegByDate(ctx context.Context, f Filter, startDate, endDate string, byDate bool) (map[string]uint64, error) {
	innerClauses := []string{"game_id = @game_id"}
	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_date", startDate),
		clickhouse.Named("end_date", endDate),
	}
	innerClauses, args = appendEnvFilter(innerClauses, args, "env", f.Env)

	having := []string{
		f.ScopeClause("first_srv"),
		"toDate(reg_time) >= toDate(@start_date)",
		"toDate(reg_time) <= toDate(@end_date)",
	}
	having, args = appendInt64SliceFilter(having, args, "first_ch", "ch", f.ChannelAppIDs)
	having, args = f.appendServerFilter(having, args, "first_srv")

	bucketExpr := "'__total__'"
	groupBy := ""
	if byDate {
		bucketExpr = "toString(toDate(reg_time))"
		groupBy = "GROUP BY d"
	}

	sqlText := fmt.Sprintf(`
		SELECT %s AS d, toUInt64(count()) AS cnt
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
		%s`, bucketExpr, s.ch.Database(), strings.Join(innerClauses, " AND "), strings.Join(having, " AND "), groupBy)

	out := map[string]uint64{}
	rows, err := s.ch.Conn().Query(ctx, sqlText, args...)
	if err != nil {
		return nil, fmt.Errorf("查询大盘新增注册失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		var cnt uint64
		if err := rows.Scan(&d, &cnt); err != nil {
			return nil, err
		}
		out[d] = cnt
	}
	return out, rows.Err()
}

func (s *Service) queryNewRolesByDate(ctx context.Context, f Filter, startDate, endDate string, byDate bool) (map[string]uint64, error) {
	clauses := []string{
		"game_id = @game_id",
		f.ScopeClause("original_server_id"),
		"event_type = 'role_create'",
		"toDate(event_time) >= toDate(@start_date)",
		"toDate(event_time) <= toDate(@end_date)",
	}
	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_date", startDate),
		clickhouse.Named("end_date", endDate),
	}
	clauses, args = appendEnvFilter(clauses, args, "env", f.Env)
	clauses, args = appendInt64SliceFilter(clauses, args, "channel_app_id", "ch", f.ChannelAppIDs)
	clauses, args = f.appendServerFilter(clauses, args, "original_server_id")

	bucketExpr := "'__total__'"
	groupBy := ""
	if byDate {
		bucketExpr = "toString(toDate(event_time))"
		groupBy = "GROUP BY d"
	}

	sqlText := fmt.Sprintf(`
		SELECT %s AS d, toUInt64(uniqExactIf(role_id, role_id != '')) AS cnt
		FROM %s.dwd_role_event FINAL
		WHERE %s
		%s`, bucketExpr, s.ch.Database(), strings.Join(clauses, " AND "), groupBy)

	out := map[string]uint64{}
	rows, err := s.ch.Conn().Query(ctx, sqlText, args...)
	if err != nil {
		return nil, fmt.Errorf("查询大盘新增角色失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		var cnt uint64
		if err := rows.Scan(&d, &cnt); err != nil {
			return nil, err
		}
		out[d] = cnt
	}
	return out, rows.Err()
}

func buildOverviewOrdersSQL(database string, f Filter, startDate, endDate string, byDate bool) (string, []any) {
	return buildOverviewOrdersSQLWithEntity(database, f, startDate, endDate, EntityOpenID, byDate)
}

func buildOverviewOrdersSQLWithEntity(database string, f Filter, startDate, endDate, entityType string, byDate bool) (string, []any) {
	entityType = normalizeOverviewEntityType(entityType)
	ordClauses := append([]string{
		"o.game_id = @game_id",
		f.ScopeClause("o.original_server_id"),
		"o.payment_status = 1",
		"o.paid_at IS NOT NULL",
		"toDate(assumeNotNull(o.paid_at)) >= toDate(@start_date)",
		"toDate(assumeNotNull(o.paid_at)) <= toDate(@end_date)",
	}, orderCreatedAtClauses("o.created_at", "start_date", "end_date")...)
	dimClauses := []string{"game_id = @game_id"}
	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_date", startDate),
		clickhouse.Named("end_date", endDate),
	}
	ordClauses, args = appendEnvFilter(ordClauses, args, "o.env", f.Env)
	dimClauses, _ = appendEnvFilter(dimClauses, nil, "env", f.Env)
	ordClauses, args = appendInt64SliceFilter(ordClauses, args, "o.channel_app_id", "ch", f.ChannelAppIDs)
	ordClauses, args = f.appendServerFilter(ordClauses, args, "o.original_server_id")

	// 维表的服字段是聚合状态，需按环境和主体合并后再检查归属；角色首充则直接过滤订单事实。
	dimWhere := strings.Join(dimClauses, " AND ")
	var entityCol, fpSubquery, fsSubquery string
	if entityType == EntityRoleID {
		entityCol = "role_id"
		fpSubquery = fmt.Sprintf(`
			SELECT env, role_id AS entity_id, min(assumeNotNull(paid_at)) AS pay_time
			FROM %s.dwd_game_order FINAL
			WHERE %s AND payment_status = 1 AND paid_at IS NOT NULL AND role_id != '' AND %s AND role_id IN (SELECT DISTINCT role_id FROM ord WHERE role_id != '')
			GROUP BY env, role_id`, database, dimWhere, f.ScopeClause("original_server_id"))
		fsSubquery = fmt.Sprintf(`
			SELECT env, role_id AS entity_id, min(created_at) AS reg_time
			FROM %s.dim_role_profile
			WHERE %s AND role_id IN (SELECT DISTINCT role_id FROM ord WHERE role_id != '')
			GROUP BY env, role_id
			HAVING %s`, database, dimWhere, f.ScopeClause("argMaxMerge(original_server_id)"))
	} else {
		entityCol = "open_id"
		fpSubquery = fmt.Sprintf(`
			SELECT env, open_id AS entity_id, min(first_pay_time) AS pay_time
			FROM %s.dim_user_first_pay
			WHERE %s AND open_id IN (SELECT DISTINCT open_id FROM ord WHERE open_id != '')
			GROUP BY env, open_id
			HAVING %s`, database, dimWhere, f.ScopeClause("argMinMerge(first_pay_server_id)"))
		fsSubquery = fmt.Sprintf(`
			SELECT env, open_id AS entity_id, min(first_reg_time) AS reg_time
			FROM %s.dim_user_first_seen
			WHERE %s AND open_id IN (SELECT DISTINCT open_id FROM ord WHERE open_id != '')
			GROUP BY env, open_id
			HAVING %s`, database, dimWhere, f.ScopeClause("argMinMerge(first_server_id)"))
	}

	bucketExpr := "'__total__'"
	groupBy := ""
	validFirstPay := fmt.Sprintf("o.%s != '' AND fp.pay_time >= toDateTime('2000-01-01 00:00:00', 'Asia/Shanghai')", entityCol)
	validReg := fmt.Sprintf("o.%s != '' AND fs.reg_time >= toDateTime64('2000-01-01 00:00:00', 3, 'Asia/Shanghai')", entityCol)
	d0PayCond := validReg + " AND toDate(fs.reg_time) = toDate(assumeNotNull(o.paid_at))"
	newPayCond := validFirstPay + " AND toDate(fp.pay_time) BETWEEN toDate(@start_date) AND toDate(@end_date)"
	if byDate {
		bucketExpr = "toString(toDate(assumeNotNull(o.paid_at)))"
		groupBy = "GROUP BY d"
		newPayCond = validFirstPay + " AND toDate(fp.pay_time) = toDate(assumeNotNull(o.paid_at))"
	}
	// 新用户首日充值与付费人数统一按注册/创角当日（D0）支付口径计算，确保单日与多日汇总严格闭环。
	newRegPayCond := d0PayCond

	sqlText := fmt.Sprintf(`
		WITH ord AS (
			SELECT
				o.env,
				o.open_id,
				o.role_id,
				o.paid_at,
				o.amount_cent,
				o.paid_amount_cent
			FROM %s.dwd_game_order AS o FINAL
			WHERE %s
		)
		SELECT
			%s AS d,
			toUInt64(sum(if(o.paid_amount_cent > 0, o.paid_amount_cent, o.amount_cent))) AS rev,
			toUInt64(count()) AS ord_cnt,
			toUInt64(uniqExactIf(o.%s, o.%s != '')) AS payers,
			toUInt64(uniqExactIf(o.%s, %s)) AS new_payers,
			toUInt64(uniqExactIf(o.%s, %s)) AS new_reg_payers,
			toUInt64(sumIf(if(o.paid_amount_cent > 0, o.paid_amount_cent, o.amount_cent), %s)) AS new_reg_rev,
			toUInt64(uniqExactIf(o.%s, %s)) AS d0_payers,
			toUInt64(sumIf(if(o.paid_amount_cent > 0, o.paid_amount_cent, o.amount_cent), %s)) AS d0_rev
		FROM ord AS o
		LEFT JOIN (%s
		) fp ON o.env = fp.env AND o.%s = fp.entity_id
		LEFT JOIN (%s
		) fs ON o.env = fs.env AND o.%s = fs.entity_id
		%s`,
		database,
		strings.Join(ordClauses, " AND "),
		bucketExpr,
		entityCol, entityCol,
		entityCol, newPayCond,
		entityCol, newRegPayCond,
		newRegPayCond,
		entityCol, d0PayCond,
		d0PayCond,
		fpSubquery, entityCol,
		fsSubquery, entityCol,
		groupBy,
	)
	return sqlText, args
}

func (s *Service) queryOrdersByDate(ctx context.Context, f Filter, startDate, endDate, entityType string, byDate bool) (map[string]orderAgg, error) {
	sqlText, args := buildOverviewOrdersSQLWithEntity(s.ch.Database(), f, startDate, endDate, entityType, byDate)
	out := map[string]orderAgg{}
	rows, err := s.ch.Conn().Query(ctx, sqlText, args...)
	if err != nil {
		return nil, fmt.Errorf("查询大盘充值汇总失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		var agg orderAgg
		if err := rows.Scan(&d, &agg.revenueCent, &agg.paidOrders, &agg.payingUsers, &agg.newPayingUsers,
			&agg.newRegPayingUsers, &agg.newRegRevenueCent, &agg.d0PayingUsers, &agg.d0RevenueCent); err != nil {
			return nil, err
		}
		out[d] = agg
	}
	return out, rows.Err()
}

func (s *Service) queryOnlineByDate(ctx context.Context, f Filter, startDate, endDate string, byDate bool) (map[string]onlineDailyAgg, error) {
	clauses := []string{
		"game_id = @game_id",
		f.ScopeClause(""),
		"toDate(stat_time_5m) >= toDate(@start_date)",
		"toDate(stat_time_5m) <= toDate(@end_date)",
	}
	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_date", startDate),
		clickhouse.Named("end_date", endDate),
	}
	clauses, args = appendEnvFilter(clauses, args, "env", f.Env)
	clauses, args = f.appendServerFilter(clauses, args, "server_id")

	bucketExpr := "'__total__'"
	groupBy := ""
	if byDate {
		bucketExpr = "toString(stat_date)"
		groupBy = "GROUP BY d"
	}

	sqlText := fmt.Sprintf(`
		SELECT
			%s AS d,
			if(count() > 0, toUInt64(max(total_online)), toUInt64(0)) AS pcu,
			if(count() > 0, toUInt64(round(avg(total_online))), toUInt64(0)) AS acu
		FROM (
			SELECT
				toDate(stat_time_5m) AS stat_date,
				stat_time_5m,
				sum(toUInt64(online_count)) AS total_online
			FROM %s.dwd_server_online FINAL
			WHERE %s
			GROUP BY stat_date, stat_time_5m
		)
		%s`, bucketExpr, s.ch.Database(), strings.Join(clauses, " AND "), groupBy)

	out := map[string]onlineDailyAgg{}
	rows, err := s.ch.Conn().Query(ctx, sqlText, args...)
	if err != nil {
		return nil, fmt.Errorf("查询大盘在线指标失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		var agg onlineDailyAgg
		if err := rows.Scan(&d, &agg.pcu, &agg.acu); err != nil {
			return nil, err
		}
		out[d] = agg
	}
	return out, rows.Err()
}

// queryNewRegShortRetention 按创角当日（D0）累计在线时长 >= 600s / 1800s 统计 10 分钟 / 30 分钟留存人数。
func (s *Service) queryNewRegShortRetention(ctx context.Context, f Filter, startDate, endDate, entityType string, byDate bool) (map[string]shortRetAgg, error) {
	if entityType == EntityRoleID {
		return s.queryRoleShortRetention(ctx, f, startDate, endDate, byDate)
	}
	innerClauses := []string{"game_id = @game_id"}
	actClauses := []string{
		"game_id = @game_id",
		f.ScopeClause("original_server_id"),
		"event_type = 'role_offline'",
		"open_id != ''",
		"toDate(event_time) >= toDate(@start_date)",
		"toDate(event_time) <= toDate(@end_date)",
	}
	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_date", startDate),
		clickhouse.Named("end_date", endDate),
	}
	innerClauses, args = appendEnvFilter(innerClauses, args, "env", f.Env)
	actClauses, _ = appendEnvFilter(actClauses, nil, "env", f.Env)

	having := []string{
		f.ScopeClause("first_srv"),
		"reg_date >= toDate(@start_date)",
		"reg_date <= toDate(@end_date)",
	}
	having, args = appendInt64SliceFilter(having, args, "first_ch", "ch", f.ChannelAppIDs)
	having, args = f.appendServerFilter(having, args, "first_srv")

	bucketExpr := "'__total__'"
	groupBy := ""
	if byDate {
		bucketExpr = "toString(fs.reg_date)"
		groupBy = "GROUP BY d"
	}

	sqlText := fmt.Sprintf(`
		SELECT
			%s AS d,
			toUInt64(uniqExactIf(tuple(fs.env, fs.open_id), coalesce(a.d0_sec, 0) >= 600)) AS ret_10m,
			toUInt64(uniqExactIf(tuple(fs.env, fs.open_id), coalesce(a.d0_sec, 0) >= 1800)) AS ret_30m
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
		) fs
		LEFT JOIN (
			SELECT
				env,
				open_id,
				toDate(event_time) AS stat_date,
				sum(toUInt64(online_duration_sec)) AS d0_sec
			FROM %s.dwd_role_event FINAL
			WHERE %s
			GROUP BY env, open_id, stat_date
		) a ON fs.env = a.env AND fs.open_id = a.open_id AND fs.reg_date = a.stat_date
		%s`, bucketExpr, s.ch.Database(), strings.Join(innerClauses, " AND "), strings.Join(having, " AND "),
		s.ch.Database(), strings.Join(actClauses, " AND "), groupBy)

	out := map[string]shortRetAgg{}
	rows, err := s.ch.Conn().Query(ctx, sqlText, args...)
	if err != nil {
		return nil, fmt.Errorf("查询大盘短时留存失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		var agg shortRetAgg
		if err := rows.Scan(&d, &agg.ret10m, &agg.ret30m); err != nil {
			return nil, err
		}
		out[d] = agg
	}
	return out, rows.Err()
}

func (s *Service) queryRoleShortRetention(ctx context.Context, f Filter, startDate, endDate string, byDate bool) (map[string]shortRetAgg, error) {
	createClauses := []string{
		"game_id = @game_id",
		f.ScopeClause("original_server_id"),
		"event_type = 'role_create'",
		"role_id != ''",
		"toDate(event_time) >= toDate(@start_date)",
		"toDate(event_time) <= toDate(@end_date)",
	}
	actClauses := []string{
		"game_id = @game_id",
		f.ScopeClause("original_server_id"),
		"event_type = 'role_offline'",
		"role_id != ''",
		"toDate(event_time) >= toDate(@start_date)",
		"toDate(event_time) <= toDate(@end_date)",
	}
	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_date", startDate),
		clickhouse.Named("end_date", endDate),
	}
	createClauses, args = appendEnvFilter(createClauses, args, "env", f.Env)
	actClauses, _ = appendEnvFilter(actClauses, nil, "env", f.Env)
	createClauses, args = appendInt64SliceFilter(createClauses, args, "channel_app_id", "ch", f.ChannelAppIDs)
	createClauses, args = f.appendServerFilter(createClauses, args, "original_server_id")

	bucketExpr := "'__total__'"
	groupBy := ""
	if byDate {
		bucketExpr = "toString(fs.reg_date)"
		groupBy = "GROUP BY d"
	}

	sqlText := fmt.Sprintf(`
		SELECT
			%s AS d,
			toUInt64(uniqExactIf(tuple(fs.env, fs.role_id), coalesce(a.d0_sec, 0) >= 600)) AS ret_10m,
			toUInt64(uniqExactIf(tuple(fs.env, fs.role_id), coalesce(a.d0_sec, 0) >= 1800)) AS ret_30m
		FROM (
			SELECT
				env,
				role_id,
				toDate(min(event_time)) AS reg_date
			FROM %s.dwd_role_event FINAL
			WHERE %s
			GROUP BY env, role_id
		) fs
		LEFT JOIN (
			SELECT
				env,
				role_id,
				toDate(event_time) AS stat_date,
				sum(toUInt64(online_duration_sec)) AS d0_sec
			FROM %s.dwd_role_event FINAL
			WHERE %s
			GROUP BY env, role_id, stat_date
		) a ON fs.env = a.env AND fs.role_id = a.role_id AND fs.reg_date = a.stat_date
		%s`, bucketExpr, s.ch.Database(), strings.Join(createClauses, " AND "),
		s.ch.Database(), strings.Join(actClauses, " AND "), groupBy)

	out := map[string]shortRetAgg{}
	rows, err := s.ch.Conn().Query(ctx, sqlText, args...)
	if err != nil {
		return nil, fmt.Errorf("查询大盘角色短时留存失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		var agg shortRetAgg
		if err := rows.Scan(&d, &agg.ret10m, &agg.ret30m); err != nil {
			return nil, err
		}
		out[d] = agg
	}
	return out, rows.Err()
}
