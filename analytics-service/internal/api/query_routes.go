package api

import (
	"net/http"
	"strings"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/query"
)

func registerQueryRoutes(mux *http.ServeMux, status StatusProvider) {
	// 实时监控概览
	mux.HandleFunc("GET /api/analytics/v1/realtime/overview", status.queryHandler(func(r *http.Request, p auth.Principal, f query.Filter, now time.Time) (any, error) {
		dateStr, err := query.ParseDateForPrincipal(p, r.URL.Query().Get("date"), now)
		if err != nil {
			return nil, err
		}
		return status.Query.GetRealtimeOverview(r.Context(), f, dateStr, strings.TrimSpace(r.URL.Query().Get("compare")))
	}))

	// 实时监控趋势（288 点 5m CCU + 24h 分时注册/充值）
	mux.HandleFunc("GET /api/analytics/v1/realtime/trend", status.queryHandler(func(r *http.Request, p auth.Principal, f query.Filter, now time.Time) (any, error) {
		dateStr, err := query.ParseDateForPrincipal(p, r.URL.Query().Get("date"), now)
		if err != nil {
			return nil, err
		}
		return status.Query.GetRealtimeTrend(r.Context(), f, dateStr, strings.TrimSpace(r.URL.Query().Get("compare")))
	}))

	// 核心大盘周期汇总 + 上一等长周期环比
	mux.HandleFunc("GET /api/analytics/v1/overview/summary", status.queryHandler(func(r *http.Request, p auth.Principal, f query.Filter, now time.Time) (any, error) {
		q := r.URL.Query()
		startDate, endDate, err := query.ParseDateRangeForPrincipal(p, q.Get("start_date"), q.Get("end_date"), 14, now)
		if err != nil {
			return nil, err
		}
		entityType, err := query.ParseEntityType(q.Get("entity_type"))
		if err != nil {
			return nil, err
		}
		return status.Query.GetOverviewSummaryWithOptions(r.Context(), f, startDate, endDate, entityType)
	}))

	// 核心大盘每日明细 + 精确去重合计行（支持 include_summary=0 跳过重复汇总计算）
	mux.HandleFunc("GET /api/analytics/v1/overview/daily", status.queryHandler(func(r *http.Request, p auth.Principal, f query.Filter, now time.Time) (any, error) {
		q := r.URL.Query()
		startDate, endDate, err := query.ParseDateRangeForPrincipal(p, q.Get("start_date"), q.Get("end_date"), 14, now)
		if err != nil {
			return nil, err
		}
		entityType, err := query.ParseEntityType(q.Get("entity_type"))
		if err != nil {
			return nil, err
		}
		incRaw := strings.TrimSpace(strings.ToLower(q.Get("include_summary")))
		includeSummary := incRaw != "0" && incRaw != "false"
		return status.Query.GetOverviewDailyWithSummary(r.Context(), f, startDate, endDate, entityType, includeSummary)
	}))

	// 留存分群矩阵（精确分子/分母 + 加权汇总）
	mux.HandleFunc("GET /api/analytics/v1/retention/cohort", status.queryHandler(func(r *http.Request, p auth.Principal, f query.Filter, now time.Time) (any, error) {
		q := r.URL.Query()
		startDate, endDate, err := query.ParseDateRangeForPrincipal(p, q.Get("start_date"), q.Get("end_date"), 14, now)
		if err != nil {
			return nil, err
		}
		cohortType, err := query.ParseCohortType(q.Get("cohort_type"))
		if err != nil {
			return nil, err
		}
		entityType, err := query.ParseEntityType(q.Get("entity_type"))
		if err != nil {
			return nil, err
		}
		retentionType, err := query.ParseRetentionType(q.Get("retention_type"))
		if err != nil {
			return nil, err
		}
		return status.Query.GetRetentionCohortWithOptions(r.Context(), f, startDate, endDate, cohortType, entityType, retentionType)
	}))

	// 付费区间分层留存矩阵（8 档 D0 充值分层）
	mux.HandleFunc("GET /api/analytics/v1/retention/pay-buckets", status.queryHandler(func(r *http.Request, p auth.Principal, f query.Filter, now time.Time) (any, error) {
		q := r.URL.Query()
		startDate, endDate, err := query.ParseDateRangeForPrincipal(p, q.Get("start_date"), q.Get("end_date"), 14, now)
		if err != nil {
			return nil, err
		}
		cohortType, err := query.ParseCohortType(q.Get("cohort_type"))
		if err != nil {
			return nil, err
		}
		entityType, err := query.ParseEntityType(q.Get("entity_type"))
		if err != nil {
			return nil, err
		}
		retentionType, err := query.ParseRetentionType(q.Get("retention_type"))
		if err != nil {
			return nil, err
		}
		return status.Query.GetRetentionByPayBucket(r.Context(), f, startDate, endDate, cohortType, entityType, retentionType)
	}))

	// 商品/礼包营收分析（SKU 汇总 / 按日）
	mux.HandleFunc("GET /api/analytics/v1/revenue/products", status.queryHandler(func(r *http.Request, p auth.Principal, f query.Filter, now time.Time) (any, error) {
		q := r.URL.Query()
		startDate, endDate, err := query.ParseDateRangeForPrincipal(p, q.Get("start_date"), q.Get("end_date"), 14, now)
		if err != nil {
			return nil, err
		}
		gran, err := query.ParseProductGranularity(q.Get("granularity"))
		if err != nil {
			return nil, err
		}
		sortBy, sortOrder, err := query.ParseProductSort(q.Get("sort_by"), q.Get("sort_order"))
		if err != nil {
			return nil, err
		}
		page, pageSize, err := query.ParsePagination(q.Get("page"), q.Get("page_size"), 20, 200)
		if err != nil {
			return nil, err
		}
		return status.Query.GetProductRevenue(r.Context(), f, startDate, endDate, gran, q.Get("keyword"), sortBy, sortOrder, page, pageSize)
	}))

	// 累计 LTV 分群矩阵（含 LTV1..LTV600 与相对首日付费倍数）
	mux.HandleFunc("GET /api/analytics/v1/ltv/cohort", status.queryHandler(func(r *http.Request, p auth.Principal, f query.Filter, now time.Time) (any, error) {
		q := r.URL.Query()
		startDate, endDate, err := query.ParseDateRangeForPrincipal(p, q.Get("start_date"), q.Get("end_date"), 14, now)
		if err != nil {
			return nil, err
		}
		cohortType, err := query.ParseCohortType(q.Get("cohort_type"))
		if err != nil {
			return nil, err
		}
		entityType, err := query.ParseEntityType(q.Get("entity_type"))
		if err != nil {
			return nil, err
		}
		return status.Query.GetLTVCohortWithOptions(r.Context(), f, startDate, endDate, cohortType, entityType)
	}))

	// 累计 LTV 付费区间分层（按 D0 首日累计实付金额 8 档分层，含 LTV 值与倍数）
	mux.HandleFunc("GET /api/analytics/v1/ltv/pay-buckets", status.queryHandler(func(r *http.Request, p auth.Principal, f query.Filter, now time.Time) (any, error) {
		q := r.URL.Query()
		startDate, endDate, err := query.ParseDateRangeForPrincipal(p, q.Get("start_date"), q.Get("end_date"), 14, now)
		if err != nil {
			return nil, err
		}
		cohortType, err := query.ParseCohortType(q.Get("cohort_type"))
		if err != nil {
			return nil, err
		}
		entityType, err := query.ParseEntityType(q.Get("entity_type"))
		if err != nil {
			return nil, err
		}
		return status.Query.GetLTVByPayBucket(r.Context(), f, startDate, endDate, cohortType, entityType)
	}))

	// 渠道营收对比
	mux.HandleFunc("GET /api/analytics/v1/revenue/channels", status.queryHandler(func(r *http.Request, p auth.Principal, f query.Filter, now time.Time) (any, error) {
		q := r.URL.Query()
		startDate, endDate, err := query.ParseDateRangeForPrincipal(p, q.Get("start_date"), q.Get("end_date"), 14, now)
		if err != nil {
			return nil, err
		}
		return status.Query.GetChannelRevenue(r.Context(), f, startDate, endDate)
	}))

	// 付费档位分布（order / user）
	mux.HandleFunc("GET /api/analytics/v1/revenue/tiers", status.queryHandler(func(r *http.Request, p auth.Principal, f query.Filter, now time.Time) (any, error) {
		q := r.URL.Query()
		startDate, endDate, err := query.ParseDateRangeForPrincipal(p, q.Get("start_date"), q.Get("end_date"), 14, now)
		if err != nil {
			return nil, err
		}
		mode, err := query.ParseTierMode(q.Get("mode"))
		if err != nil {
			return nil, err
		}
		return status.Query.GetPayTiers(r.Context(), f, startDate, endDate, mode)
	}))

	// 月度渠道营收报表
	mux.HandleFunc("GET /api/analytics/v1/revenue/monthly", status.queryHandler(func(r *http.Request, p auth.Principal, f query.Filter, now time.Time) (any, error) {
		q := r.URL.Query()
		startMonth, endMonth, startDate, endDate, monthList, err := query.ParseMonthRangeForPrincipal(
			p, q.Get("start_month"), q.Get("end_month"), q.Get("months"), now,
		)
		if err != nil {
			return nil, err
		}
		return status.Query.GetMonthlyRevenue(r.Context(), f, startMonth, endMonth, startDate, endDate, monthList)
	}))

	// 行为与流失：在线时长分桶分布与趋势
	mux.HandleFunc("GET /api/analytics/v1/behavior/online-duration", status.queryHandler(func(r *http.Request, p auth.Principal, f query.Filter, now time.Time) (any, error) {
		q := r.URL.Query()
		startDate, endDate, err := query.ParseDateRangeForPrincipal(p, q.Get("start_date"), q.Get("end_date"), 14, now)
		if err != nil {
			return nil, err
		}
		return status.Query.GetOnlineDuration(r.Context(), f, startDate, endDate)
	}))

	// 行为与流失：等级分布与流失（分页）
	mux.HandleFunc("GET /api/analytics/v1/behavior/levels", status.queryHandler(func(r *http.Request, p auth.Principal, f query.Filter, now time.Time) (any, error) {
		q := r.URL.Query()
		startDate, endDate, err := query.ParseDateRangeForPrincipal(p, q.Get("start_date"), q.Get("end_date"), 30, now)
		if err != nil {
			return nil, err
		}
		scope, err := query.ParseBehaviorScope(q.Get("scope"))
		if err != nil {
			return nil, err
		}
		churnDays, err := query.ParseChurnDays(q.Get("churn_days"))
		if err != nil {
			return nil, err
		}
		bucketSize, err := query.ParseLevelBucketSize(q.Get("bucket_size"))
		if err != nil {
			return nil, err
		}
		page, pageSize, err := query.ParsePagination(q.Get("page"), q.Get("page_size"), 20, 200)
		if err != nil {
			return nil, err
		}
		return status.Query.GetLevelDistribution(r.Context(), f, startDate, endDate, scope, churnDays, bucketSize, page, pageSize)
	}))

	// 行为与流失：关卡推进漏斗与卡点（搜索 + 分页）
	mux.HandleFunc("GET /api/analytics/v1/behavior/stages", status.queryHandler(func(r *http.Request, p auth.Principal, f query.Filter, now time.Time) (any, error) {
		q := r.URL.Query()
		startDate, endDate, err := query.ParseDateRangeForPrincipal(p, q.Get("start_date"), q.Get("end_date"), 30, now)
		if err != nil {
			return nil, err
		}
		scope, err := query.ParseBehaviorScope(q.Get("scope"))
		if err != nil {
			return nil, err
		}
		churnDays, err := query.ParseChurnDays(q.Get("churn_days"))
		if err != nil {
			return nil, err
		}
		page, pageSize, err := query.ParsePagination(q.Get("page"), q.Get("page_size"), 20, 200)
		if err != nil {
			return nil, err
		}
		return status.Query.GetStageFunnel(r.Context(), f, startDate, endDate, scope, churnDays, q.Get("search"), page, pageSize)
	}))

	// 行为与流失：职业分布与付费特征
	mux.HandleFunc("GET /api/analytics/v1/behavior/professions", status.queryHandler(func(r *http.Request, p auth.Principal, f query.Filter, now time.Time) (any, error) {
		q := r.URL.Query()
		startDate, endDate, err := query.ParseDateRangeForPrincipal(p, q.Get("start_date"), q.Get("end_date"), 30, now)
		if err != nil {
			return nil, err
		}
		scope, err := query.ParseBehaviorScope(q.Get("scope"))
		if err != nil {
			return nil, err
		}
		churnDays, err := query.ParseChurnDays(q.Get("churn_days"))
		if err != nil {
			return nil, err
		}
		return status.Query.GetProfessionStats(r.Context(), f, startDate, endDate, scope, churnDays)
	}))
}
