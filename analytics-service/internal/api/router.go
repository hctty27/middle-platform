// Package api 暴露运营分析服务 HTTP 路由（/api/analytics/v1/**）。
package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/ingest"
	"hitall.com/middle-platform/analytics-service/internal/meta"
	"hitall.com/middle-platform/analytics-service/internal/query"
)

type StatusProvider struct {
	AuthMode  string
	NATSCons  *ingest.NATSConsumer
	OrderSync *ingest.OrderSyncer
	MetaCache *meta.Cache
	Query     *query.Service
}

type apiResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, payload apiResponse) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeOK(w http.ResponseWriter, data any) {
	writeJSON(w, http.StatusOK, apiResponse{Code: 0, Message: "ok", Data: data})
}

func writeErr(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, query.ErrBadRequest):
		writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: err.Error()})
	case errors.Is(err, query.ErrForbidden):
		writeJSON(w, http.StatusForbidden, apiResponse{Code: http.StatusForbidden, Message: err.Error()})
	default:
		slog.Error("运营分析查询失败", "path", r.URL.Path, "error", err)
		writeJSON(w, http.StatusInternalServerError, apiResponse{Code: http.StatusInternalServerError, Message: "分析查询失败，请稍后重试"})
	}
}

func principalFrom(r *http.Request) auth.Principal {
	p, _ := auth.FromContext(r.Context())
	return p
}

func Router(authenticator auth.Authenticator, status StatusProvider) http.Handler {
	mux := http.NewServeMux()
	healthHandler := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"UP"}` + "\n"))
	}
	mux.HandleFunc("GET /health/live", healthHandler)
	mux.HandleFunc("GET /health/ready", healthHandler)

	mux.HandleFunc("GET /api/analytics/v1/ingest/status", func(w http.ResponseWriter, r *http.Request) {
		payload := map[string]any{
			"auth_mode": status.AuthMode,
		}
		if status.NATSCons != nil {
			payload["nats"] = status.NATSCons.Stats()
		}
		if status.OrderSync != nil {
			payload["order_sync"] = status.OrderSync.Stats()
		}
		if status.MetaCache != nil {
			payload["meta_cache"] = status.MetaCache.Stats()
		}
		writeOK(w, payload)
	})

	// 指标口径字典（静态元数据，无需 ClickHouse 连接）
	mux.HandleFunc("GET /api/analytics/v1/meta/metrics", func(w http.ResponseWriter, _ *http.Request) {
		writeOK(w, map[string]any{
			"metrics":  query.MetricCatalog(),
			"timezone": "Asia/Shanghai",
		})
	})

	requireQuery := func(w http.ResponseWriter) bool {
		if status.Query == nil {
			writeJSON(w, http.StatusServiceUnavailable, apiResponse{Code: http.StatusServiceUnavailable, Message: "分析查询服务未初始化"})
			return false
		}
		return true
	}

	// 筛选维度元数据（游戏/渠道包/区服/环境）
	mux.HandleFunc("GET /api/analytics/v1/meta/filters", func(w http.ResponseWriter, r *http.Request) {
		if !requireQuery(w) {
			return
		}
		var gameID int64
		if raw := strings.TrimSpace(r.URL.Query().Get("game_id")); raw != "" {
			id, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || id <= 0 {
				writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "game_id 必须为正整数"})
				return
			}
			gameID = id
		}
		f, err := query.ParseFilter(r.URL.Query(), false)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		data, err := status.Query.GetFilterOptions(r.Context(), principalFrom(r), gameID, f.Env)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		writeOK(w, data)
	})

	// 实时监控概览
	mux.HandleFunc("GET /api/analytics/v1/realtime/overview", func(w http.ResponseWriter, r *http.Request) {
		if !requireQuery(w) {
			return
		}
		f, err := query.ParseFilter(r.URL.Query(), true)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		if err := query.CheckGameAccess(principalFrom(r), f.GameID); err != nil {
			writeErr(w, r, err)
			return
		}
		dateStr, err := query.ParseDate(r.URL.Query().Get("date"), time.Now().In(ch.ShanghaiLoc))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		data, err := status.Query.GetRealtimeOverview(r.Context(), f, dateStr)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		writeOK(w, data)
	})

	// 实时监控趋势（288 点 5m CCU + 24h 分时注册/充值）
	mux.HandleFunc("GET /api/analytics/v1/realtime/trend", func(w http.ResponseWriter, r *http.Request) {
		if !requireQuery(w) {
			return
		}
		f, err := query.ParseFilter(r.URL.Query(), true)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		if err := query.CheckGameAccess(principalFrom(r), f.GameID); err != nil {
			writeErr(w, r, err)
			return
		}
		dateStr, err := query.ParseDate(r.URL.Query().Get("date"), time.Now().In(ch.ShanghaiLoc))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		compareType := strings.TrimSpace(r.URL.Query().Get("compare"))
		data, err := status.Query.GetRealtimeTrend(r.Context(), f, dateStr, compareType)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		writeOK(w, data)
	})

	// 核心大盘周期汇总 + 上一等长周期环比
	mux.HandleFunc("GET /api/analytics/v1/overview/summary", func(w http.ResponseWriter, r *http.Request) {
		if !requireQuery(w) {
			return
		}
		q := r.URL.Query()
		f, err := query.ParseFilter(q, true)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		if err := query.CheckGameAccess(principalFrom(r), f.GameID); err != nil {
			writeErr(w, r, err)
			return
		}
		startDate, endDate, err := query.ParseDateRange(q.Get("start_date"), q.Get("end_date"), 14, time.Now().In(ch.ShanghaiLoc))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		data, err := status.Query.GetOverviewSummary(r.Context(), f, startDate, endDate)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		writeOK(w, data)
	})

	// 核心大盘每日明细 + 精确去重合计行
	mux.HandleFunc("GET /api/analytics/v1/overview/daily", func(w http.ResponseWriter, r *http.Request) {
		if !requireQuery(w) {
			return
		}
		q := r.URL.Query()
		f, err := query.ParseFilter(q, true)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		if err := query.CheckGameAccess(principalFrom(r), f.GameID); err != nil {
			writeErr(w, r, err)
			return
		}
		startDate, endDate, err := query.ParseDateRange(q.Get("start_date"), q.Get("end_date"), 14, time.Now().In(ch.ShanghaiLoc))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		data, err := status.Query.GetOverviewDaily(r.Context(), f, startDate, endDate)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		writeOK(w, data)
	})

	// 留存分群矩阵（精确分子/分母 + 加权汇总）
	mux.HandleFunc("GET /api/analytics/v1/retention/cohort", func(w http.ResponseWriter, r *http.Request) {
		if !requireQuery(w) {
			return
		}
		q := r.URL.Query()
		f, err := query.ParseFilter(q, true)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		if err := query.CheckGameAccess(principalFrom(r), f.GameID); err != nil {
			writeErr(w, r, err)
			return
		}
		startDate, endDate, err := query.ParseDateRange(q.Get("start_date"), q.Get("end_date"), 14, time.Now().In(ch.ShanghaiLoc))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		cohortType, err := query.ParseCohortType(q.Get("cohort_type"))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		data, err := status.Query.GetRetentionCohort(r.Context(), f, startDate, endDate, cohortType)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		writeOK(w, data)
	})

	// 累计 LTV 分群矩阵
	mux.HandleFunc("GET /api/analytics/v1/ltv/cohort", func(w http.ResponseWriter, r *http.Request) {
		if !requireQuery(w) {
			return
		}
		q := r.URL.Query()
		f, err := query.ParseFilter(q, true)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		if err := query.CheckGameAccess(principalFrom(r), f.GameID); err != nil {
			writeErr(w, r, err)
			return
		}
		startDate, endDate, err := query.ParseDateRange(q.Get("start_date"), q.Get("end_date"), 14, time.Now().In(ch.ShanghaiLoc))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		cohortType, err := query.ParseCohortType(q.Get("cohort_type"))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		data, err := status.Query.GetLTVCohort(r.Context(), f, startDate, endDate, cohortType)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		writeOK(w, data)
	})

	// 渠道营收对比
	mux.HandleFunc("GET /api/analytics/v1/revenue/channels", func(w http.ResponseWriter, r *http.Request) {
		if !requireQuery(w) {
			return
		}
		q := r.URL.Query()
		f, err := query.ParseFilter(q, true)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		if err := query.CheckGameAccess(principalFrom(r), f.GameID); err != nil {
			writeErr(w, r, err)
			return
		}
		startDate, endDate, err := query.ParseDateRange(q.Get("start_date"), q.Get("end_date"), 14, time.Now().In(ch.ShanghaiLoc))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		data, err := status.Query.GetChannelRevenue(r.Context(), f, startDate, endDate)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		writeOK(w, data)
	})

	// 付费档位分布（order / user）
	mux.HandleFunc("GET /api/analytics/v1/revenue/tiers", func(w http.ResponseWriter, r *http.Request) {
		if !requireQuery(w) {
			return
		}
		q := r.URL.Query()
		f, err := query.ParseFilter(q, true)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		if err := query.CheckGameAccess(principalFrom(r), f.GameID); err != nil {
			writeErr(w, r, err)
			return
		}
		startDate, endDate, err := query.ParseDateRange(q.Get("start_date"), q.Get("end_date"), 14, time.Now().In(ch.ShanghaiLoc))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		mode, err := query.ParseTierMode(q.Get("mode"))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		data, err := status.Query.GetPayTiers(r.Context(), f, startDate, endDate, mode)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		writeOK(w, data)
	})

	// 月度渠道营收报表
	mux.HandleFunc("GET /api/analytics/v1/revenue/monthly", func(w http.ResponseWriter, r *http.Request) {
		if !requireQuery(w) {
			return
		}
		q := r.URL.Query()
		f, err := query.ParseFilter(q, true)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		if err := query.CheckGameAccess(principalFrom(r), f.GameID); err != nil {
			writeErr(w, r, err)
			return
		}
		startMonth, endMonth, startDate, endDate, monthList, err := query.ParseMonthRange(
			q.Get("start_month"), q.Get("end_month"), q.Get("months"), time.Now().In(ch.ShanghaiLoc),
		)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		data, err := status.Query.GetMonthlyRevenue(r.Context(), f, startMonth, endMonth, startDate, endDate, monthList)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		writeOK(w, data)
	})

	// 行为与流失：在线时长分桶分布与趋势
	mux.HandleFunc("GET /api/analytics/v1/behavior/online-duration", func(w http.ResponseWriter, r *http.Request) {
		if !requireQuery(w) {
			return
		}
		q := r.URL.Query()
		f, err := query.ParseFilter(q, true)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		if err := query.CheckGameAccess(principalFrom(r), f.GameID); err != nil {
			writeErr(w, r, err)
			return
		}
		startDate, endDate, err := query.ParseDateRange(q.Get("start_date"), q.Get("end_date"), 14, time.Now().In(ch.ShanghaiLoc))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		data, err := status.Query.GetOnlineDuration(r.Context(), f, startDate, endDate)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		writeOK(w, data)
	})

	// 行为与流失：等级分布与流失（分页）
	mux.HandleFunc("GET /api/analytics/v1/behavior/levels", func(w http.ResponseWriter, r *http.Request) {
		if !requireQuery(w) {
			return
		}
		q := r.URL.Query()
		f, err := query.ParseFilter(q, true)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		if err := query.CheckGameAccess(principalFrom(r), f.GameID); err != nil {
			writeErr(w, r, err)
			return
		}
		startDate, endDate, err := query.ParseDateRange(q.Get("start_date"), q.Get("end_date"), 30, time.Now().In(ch.ShanghaiLoc))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		scope, err := query.ParseBehaviorScope(q.Get("scope"))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		churnDays, err := query.ParseChurnDays(q.Get("churn_days"))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		bucketSize, err := query.ParseLevelBucketSize(q.Get("bucket_size"))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		page, pageSize, err := query.ParsePagination(q.Get("page"), q.Get("page_size"), 20, 200)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		data, err := status.Query.GetLevelDistribution(r.Context(), f, startDate, endDate, scope, churnDays, bucketSize, page, pageSize)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		writeOK(w, data)
	})

	// 行为与流失：关卡推进漏斗与卡点（搜索 + 分页）
	mux.HandleFunc("GET /api/analytics/v1/behavior/stages", func(w http.ResponseWriter, r *http.Request) {
		if !requireQuery(w) {
			return
		}
		q := r.URL.Query()
		f, err := query.ParseFilter(q, true)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		if err := query.CheckGameAccess(principalFrom(r), f.GameID); err != nil {
			writeErr(w, r, err)
			return
		}
		startDate, endDate, err := query.ParseDateRange(q.Get("start_date"), q.Get("end_date"), 30, time.Now().In(ch.ShanghaiLoc))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		scope, err := query.ParseBehaviorScope(q.Get("scope"))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		churnDays, err := query.ParseChurnDays(q.Get("churn_days"))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		page, pageSize, err := query.ParsePagination(q.Get("page"), q.Get("page_size"), 20, 200)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		data, err := status.Query.GetStageFunnel(r.Context(), f, startDate, endDate, scope, churnDays, q.Get("search"), page, pageSize)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		writeOK(w, data)
	})

	// 行为与流失：职业分布与付费表现
	mux.HandleFunc("GET /api/analytics/v1/behavior/professions", func(w http.ResponseWriter, r *http.Request) {
		if !requireQuery(w) {
			return
		}
		q := r.URL.Query()
		f, err := query.ParseFilter(q, true)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		if err := query.CheckGameAccess(principalFrom(r), f.GameID); err != nil {
			writeErr(w, r, err)
			return
		}
		startDate, endDate, err := query.ParseDateRange(q.Get("start_date"), q.Get("end_date"), 30, time.Now().In(ch.ShanghaiLoc))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		scope, err := query.ParseBehaviorScope(q.Get("scope"))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		churnDays, err := query.ParseChurnDays(q.Get("churn_days"))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		data, err := status.Query.GetProfessionStats(r.Context(), f, startDate, endDate, scope, churnDays)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		writeOK(w, data)
	})

	// 服务端全量报表 CSV 导出（UTF-8 BOM，复用单一查询口径）
	mux.HandleFunc("GET /api/analytics/v1/export/csv", func(w http.ResponseWriter, r *http.Request) {
		if !requireQuery(w) {
			return
		}
		q := r.URL.Query()
		report, err := query.ParseExportReport(q.Get("report"))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		f, err := query.ParseFilter(q, true)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		if err := query.CheckGameAccess(principalFrom(r), f.GameID); err != nil {
			writeErr(w, r, err)
			return
		}
		now := time.Now().In(ch.ShanghaiLoc)
		ep := query.ExportParams{
			Report: report,
			Search: q.Get("search"),
		}
		switch report {
		case query.ReportMonthlyRevenue:
			sm, em, sd, ed, ml, err := query.ParseMonthRange(q.Get("start_month"), q.Get("end_month"), q.Get("months"), now)
			if err != nil {
				writeErr(w, r, err)
				return
			}
			ep.StartMonth, ep.EndMonth, ep.StartDate, ep.EndDate, ep.MonthList = sm, em, sd, ed, ml
		case query.ReportRetentionCohort, query.ReportLTVCohort:
			sd, ed, err := query.ParseDateRange(q.Get("start_date"), q.Get("end_date"), 14, now)
			if err != nil {
				writeErr(w, r, err)
				return
			}
			ct, err := query.ParseCohortType(q.Get("cohort_type"))
			if err != nil {
				writeErr(w, r, err)
				return
			}
			ep.StartDate, ep.EndDate, ep.CohortType = sd, ed, ct
		case query.ReportBehaviorLevels, query.ReportBehaviorStages, query.ReportBehaviorProfessions:
			sd, ed, err := query.ParseDateRange(q.Get("start_date"), q.Get("end_date"), 30, now)
			if err != nil {
				writeErr(w, r, err)
				return
			}
			scope, err := query.ParseBehaviorScope(q.Get("scope"))
			if err != nil {
				writeErr(w, r, err)
				return
			}
			churnDays, err := query.ParseChurnDays(q.Get("churn_days"))
			if err != nil {
				writeErr(w, r, err)
				return
			}
			bucketSize, err := query.ParseLevelBucketSize(q.Get("bucket_size"))
			if err != nil {
				writeErr(w, r, err)
				return
			}
			ep.StartDate, ep.EndDate, ep.Scope, ep.ChurnDays, ep.BucketSize = sd, ed, scope, churnDays, bucketSize
		default:
			sd, ed, err := query.ParseDateRange(q.Get("start_date"), q.Get("end_date"), 14, now)
			if err != nil {
				writeErr(w, r, err)
				return
			}
			ep.StartDate, ep.EndDate = sd, ed
		}
		spec, err := status.Query.BuildExportCSV(r.Context(), f, ep)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+spec.Filename+`"`)
		w.Header().Set("X-Export-Row-Count", strconv.Itoa(len(spec.Rows)))
		w.Header().Set("Access-Control-Expose-Headers", "Content-Disposition, X-Export-Row-Count")
		w.WriteHeader(http.StatusOK)
		if err := query.WriteCSV(w, spec); err != nil {
			slog.Error("写出导出 CSV 失败", "report", report, "error", err)
		}
	})

	return authenticator.Middleware(mux, []string{"/api/analytics/v1"})
}
