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

	return authenticator.Middleware(mux, []string{"/api/analytics/v1"})
}
