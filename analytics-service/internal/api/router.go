// Package api 暴露运营分析服务 HTTP 路由（/api/analytics/v1/**）。
package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/ingest"
	"hitall.com/middle-platform/analytics-service/internal/mcpserver"
	"hitall.com/middle-platform/analytics-service/internal/meta"
	"hitall.com/middle-platform/analytics-service/internal/monitor"
	"hitall.com/middle-platform/analytics-service/internal/query"
)

type StatusProvider struct {
	Users        *auth.Store
	ConfigDB     *sql.DB
	CH           *ch.Client
	AuthMode     string
	NATSCons     *ingest.NATSConsumer
	OrderSync    *ingest.OrderSyncer
	MetaCache    *meta.Cache
	Query        *query.Service
	MCP          *mcpserver.Service
	MCPStore     *mcpserver.Store
	Monitor      *monitor.Engine
	MonitorStore *monitor.Store
	MonitorEval  *monitor.Evaluator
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

func subjectOf(r *http.Request) string { return strings.TrimSpace(principalFrom(r).Subject) }

func (s StatusProvider) requireQuery(w http.ResponseWriter) bool {
	if s.Query == nil {
		writeJSON(w, http.StatusServiceUnavailable, apiResponse{Code: http.StatusServiceUnavailable, Message: "分析查询服务未初始化"})
		return false
	}
	return true
}

// queryHandler 统一封装查询前置校验（服务就绪、公共筛选解析与数据范围授权）及标准响应写出。
func (s StatusProvider) queryHandler(fn func(r *http.Request, p auth.Principal, f query.Filter, now time.Time) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.requireQuery(w) {
			return
		}
		f, err := query.ParseFilter(r.URL.Query(), true)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		p := principalFrom(r)
		if err := f.Authorize(p, s.MetaCache); err != nil {
			writeErr(w, r, err)
			return
		}
		data, err := fn(r, p, f, time.Now().In(ch.ShanghaiLoc))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		writeOK(w, data)
	}
}

func Router(authenticator auth.Authenticator, status StatusProvider) http.Handler {
	status.AuthMode = authenticator.Mode()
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

	// 筛选维度元数据（游戏/渠道包/区服/环境）
	mux.HandleFunc("GET /api/analytics/v1/meta/filters", func(w http.ResponseWriter, r *http.Request) {
		if !status.requireQuery(w) {
			return
		}
		f, err := query.ParseFilter(r.URL.Query(), false)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		data, err := status.Query.GetFilterOptionsWithSearch(r.Context(), principalFrom(r), f, r.URL.Query().Get("server_q"))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		writeOK(w, data)
	})

	registerQueryRoutes(mux, status)
	registerExportRoutes(mux, status, status.requireQuery)
	registerChatRoutes(mux, status)
	if sso, ok := authenticator.(*auth.SSO); ok {
		registerAuthRoutes(mux, sso, status)
	}
	registerMCPMonitorRoutes(mux, status)

	return authenticator.Middleware(mux, []string{"/api/analytics/v1"})
}
