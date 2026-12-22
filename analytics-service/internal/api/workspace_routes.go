package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/ai"
	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/query"
	"hitall.com/middle-platform/analytics-service/internal/sqlguard"
	"hitall.com/middle-platform/analytics-service/internal/workspace"
)

func writeWorkspaceErr(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, workspace.ErrWorkspaceNotInitialized):
		writeJSON(w, http.StatusServiceUnavailable, apiResponse{Code: http.StatusServiceUnavailable, Message: err.Error()})
	case errors.Is(err, workspace.ErrNotFound):
		writeJSON(w, http.StatusNotFound, apiResponse{Code: http.StatusNotFound, Message: "记录不存在"})
	case errors.Is(err, sqlguard.ErrSQLRejected):
		writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: err.Error()})
	default:
		writeErr(w, r, err)
	}
}

func subjectOf(r *http.Request) string {
	p := principalFrom(r)
	if strings.TrimSpace(p.Subject) != "" {
		return strings.TrimSpace(p.Subject)
	}
	return "default-operator"
}

func registerR3Routes(mux *http.ServeMux, status StatusProvider, requireQuery func(http.ResponseWriter) bool) {
	// 1. 明细底表流式 CSV 导出（基于 4 张只读语义视图）
	mux.HandleFunc("GET /api/analytics/v1/export/raw", func(w http.ResponseWriter, r *http.Request) {
		if !requireQuery(w) {
			return
		}
		q := r.URL.Query()
		table, err := query.ParseRawTable(q.Get("table"))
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
		sd, ed, err := query.ParseDateRange(q.Get("start_date"), q.Get("end_date"), 14, now)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		rc := http.NewResponseController(w)
		_ = rc.SetWriteDeadline(time.Time{})
		filename := fmt.Sprintf("raw_%s_g%d_%s_%s_%s.csv", table, f.GameID, sd, ed, now.Format("20060102_150405"))
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
		w.Header().Set("Access-Control-Expose-Headers", "Content-Disposition")
		w.WriteHeader(http.StatusOK)
		if _, _, err := status.Query.StreamRawTableCSV(r.Context(), w, f, table, sd, ed, query.DefaultRawExportMaxRows); err != nil {
			slog.Error("流式导出明细底表失败", "table", table, "game_id", f.GameID, "error", err)
		}
	})

	// 2. 一键导出 AI-Ready 分析包（.zip：4 张明细 CSV + 含对账基准值的 DATA_GUIDE.md）
	mux.HandleFunc("GET /api/analytics/v1/export/ai-bundle", func(w http.ResponseWriter, r *http.Request) {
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
		now := time.Now().In(ch.ShanghaiLoc)
		sd, ed, err := query.ParseDateRange(q.Get("start_date"), q.Get("end_date"), 14, now)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		rc := http.NewResponseController(w)
		_ = rc.SetWriteDeadline(time.Time{})
		filename := fmt.Sprintf("ai_bundle_g%d_%s_%s_%s.zip", f.GameID, sd, ed, now.Format("20060102_150405"))
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
		w.Header().Set("Access-Control-Expose-Headers", "Content-Disposition")
		w.WriteHeader(http.StatusOK)
		if err := status.Query.WriteAIBundleZip(r.Context(), w, f, sd, ed); err != nil {
			slog.Error("导出 AI 分析包失败", "game_id", f.GameID, "error", err)
		}
	})

	// 3. 钉选看板卡片 CRUD + 重跑
	mux.HandleFunc("GET /api/analytics/v1/workspace/pinned", func(w http.ResponseWriter, r *http.Request) {
		gameID, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("game_id")), 10, 64)
		if err != nil || gameID <= 0 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "game_id 必须为正整数"})
			return
		}
		if err := query.CheckGameAccess(principalFrom(r), gameID); err != nil {
			writeErr(w, r, err)
			return
		}
		cards, err := status.Workspace.ListPinned(r.Context(), subjectOf(r), gameID)
		if err != nil {
			writeWorkspaceErr(w, r, err)
			return
		}
		writeOK(w, map[string]any{"items": cards})
	})

	mux.HandleFunc("POST /api/analytics/v1/workspace/pinned", func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 256*1024+1))
		if err != nil || len(raw) > 256*1024 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "请求体过大或不可读"})
			return
		}
		var in struct {
			GameID      int64                        `json:"game_id"`
			Title       string                       `json:"title"`
			Description string                       `json:"description"`
			SourceType  string                       `json:"source_type"`
			ToolName    string                       `json:"tool_name"`
			Payload     workspace.PinnedQueryPayload `json:"payload"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "JSON 参数格式不合法"})
			return
		}
		if in.GameID <= 0 || strings.TrimSpace(in.Title) == "" || strings.TrimSpace(in.ToolName) == "" {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "game_id、title、tool_name 为必填"})
			return
		}
		if in.SourceType != "standard_api" && in.SourceType != "semantic_sql" {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "source_type 仅支持 standard_api 或 semantic_sql"})
			return
		}
		if err := query.CheckGameAccess(principalFrom(r), in.GameID); err != nil {
			writeErr(w, r, err)
			return
		}
		if in.SourceType == "semantic_sql" {
			if _, _, err := sqlguard.ValidateAndRewrite(in.Payload.SQL, sqlguard.Scope{
				GameID:         in.GameID,
				AllowedGameIDs: principalFrom(r).AllowedGameIDs,
			}, 500); err != nil {
				writeWorkspaceErr(w, r, err)
				return
			}
		}
		card, err := status.Workspace.CreatePinned(r.Context(), workspace.PinnedCard{
			OwnerSubject: subjectOf(r),
			GameID:       in.GameID,
			Title:        in.Title,
			Description:  in.Description,
			SourceType:   in.SourceType,
			ToolName:     in.ToolName,
			Payload:      in.Payload,
		})
		if err != nil {
			writeWorkspaceErr(w, r, err)
			return
		}
		writeOK(w, card)
	})

	mux.HandleFunc("DELETE /api/analytics/v1/workspace/pinned/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
		if err != nil || id == 0 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "卡片 ID 不合法"})
			return
		}
		if err := status.Workspace.DeletePinned(r.Context(), subjectOf(r), id); err != nil {
			writeWorkspaceErr(w, r, err)
			return
		}
		writeOK(w, map[string]any{"deleted": true})
	})

	mux.HandleFunc("POST /api/analytics/v1/workspace/pinned/{id}/run", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
		if err != nil || id == 0 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "卡片 ID 不合法"})
			return
		}
		card, err := status.Workspace.GetPinned(r.Context(), subjectOf(r), id)
		if err != nil {
			writeWorkspaceErr(w, r, err)
			return
		}
		var ctxIn ai.ChatContext
		if r.Body != nil {
			_ = json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&ctxIn)
		}
		if ctxIn.GameID <= 0 {
			ctxIn.GameID = card.GameID
		}
		if err := query.CheckGameAccess(principalFrom(r), ctxIn.GameID); err != nil {
			writeErr(w, r, err)
			return
		}
		if ctxIn.StartDate == "" || ctxIn.EndDate == "" {
			sd, ed, err := query.ParseDateRange(ctxIn.StartDate, ctxIn.EndDate, 14, time.Now().In(ch.ShanghaiLoc))
			if err != nil {
				writeErr(w, r, err)
				return
			}
			ctxIn.StartDate, ctxIn.EndDate = sd, ed
		}
		if status.AI == nil {
			writeJSON(w, http.StatusServiceUnavailable, apiResponse{Code: http.StatusServiceUnavailable, Message: "分析执行服务未初始化"})
			return
		}
		var chartMeta *ai.PinnedChartMeta
		if card.Payload.Chart != nil {
			chartMeta = &ai.PinnedChartMeta{
				ChartType: card.Payload.Chart.ChartType,
				Title:     card.Payload.Chart.Title,
				XField:    card.Payload.Chart.XField,
				YFields:   card.Payload.Chart.YFields,
				YLabels:   card.Payload.Chart.YLabels,
			}
		}
		art, chart, runErr := status.AI.RunPinnedTool(
			r.Context(), principalFrom(r), ctxIn,
			card.SourceType, card.ToolName, card.Payload.SQL, card.Payload.Params, chartMeta,
		)
		if runErr != nil {
			writeWorkspaceErr(w, r, runErr)
			return
		}
		writeOK(w, map[string]any{
			"card":     card,
			"artifact": art,
			"chart":    chart,
		})
	})

	// 4. AI 对话历史 CRUD
	mux.HandleFunc("GET /api/analytics/v1/workspace/sessions", func(w http.ResponseWriter, r *http.Request) {
		gameID, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("game_id")), 10, 64)
		if err != nil || gameID <= 0 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "game_id 必须为正整数"})
			return
		}
		if err := query.CheckGameAccess(principalFrom(r), gameID); err != nil {
			writeErr(w, r, err)
			return
		}
		items, err := status.Workspace.ListSessions(r.Context(), subjectOf(r), gameID)
		if err != nil {
			writeWorkspaceErr(w, r, err)
			return
		}
		writeOK(w, map[string]any{"items": items})
	})

	mux.HandleFunc("GET /api/analytics/v1/workspace/sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.PathValue("id"))
		if id == "" || len(id) > 64 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "会话 ID 不合法"})
			return
		}
		sess, err := status.Workspace.GetSession(r.Context(), subjectOf(r), id)
		if err != nil {
			writeWorkspaceErr(w, r, err)
			return
		}
		writeOK(w, sess)
	})

	mux.HandleFunc("PUT /api/analytics/v1/workspace/sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.PathValue("id"))
		if id == "" || len(id) > 64 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "会话 ID 不合法"})
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, 2*1024*1024+1))
		if err != nil || len(raw) > 2*1024*1024 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "会话数据过大或不可读"})
			return
		}
		var in struct {
			GameID   int64           `json:"game_id"`
			Title    string          `json:"title"`
			Context  json.RawMessage `json:"context"`
			Messages json.RawMessage `json:"messages"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "JSON 参数格式不合法"})
			return
		}
		if in.GameID <= 0 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "game_id 必须为正整数"})
			return
		}
		if err := query.CheckGameAccess(principalFrom(r), in.GameID); err != nil {
			writeErr(w, r, err)
			return
		}
		if err := status.Workspace.SaveSession(r.Context(), workspace.AISession{
			ID:           id,
			OwnerSubject: subjectOf(r),
			GameID:       in.GameID,
			Title:        in.Title,
			ContextJSON:  in.Context,
			MessagesJSON: in.Messages,
		}); err != nil {
			writeWorkspaceErr(w, r, err)
			return
		}
		writeOK(w, map[string]any{"saved": true, "id": id})
	})

	mux.HandleFunc("DELETE /api/analytics/v1/workspace/sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.PathValue("id"))
		if id == "" || len(id) > 64 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "会话 ID 不合法"})
			return
		}
		if err := status.Workspace.DeleteSession(r.Context(), subjectOf(r), id); err != nil {
			writeWorkspaceErr(w, r, err)
			return
		}
		writeOK(w, map[string]any{"deleted": true})
	})
}
