package api

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/ai"
	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/query"
	"hitall.com/middle-platform/analytics-service/internal/sqlguard"
	"hitall.com/middle-platform/analytics-service/internal/workspace"
	"hitall.com/middle-platform/shared/signature"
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

func subjectOf(r *http.Request) string { return strings.TrimSpace(principalFrom(r).Subject) }

// 历史会话包含查询结果快照。缩小授权或缩短可查期限后，不能再用旧会话 ID 读到更广或更早的数据。
func workspaceOwner(r *http.Request, game int64) string {
	p := principalFrom(r)
	owner := subjectOf(r)
	scope := auth.ScopeFor(p.Scopes(), game)
	days := p.MaxLookbackDays()
	if !scope.Restricted() && days == nil {
		return owner
	}
	if !scope.Restricted() {
		return fmt.Sprintf("%s:days:%d", owner, *days)
	}
	raw, _ := json.Marshal(scope)
	if days == nil {
		return fmt.Sprintf("%s:scope:%x", owner, sha256.Sum256(raw))
	}
	return fmt.Sprintf("%s:scope:%x:days:%d", owner, sha256.Sum256(raw), *days)
}

func (s StatusProvider) workspaceMode(r *http.Request) string {
	if subjectOf(r) == "" || s.Workspace == nil {
		return "disabled"
	}
	if s.AuthMode == "hmac" {
		if !s.AllowSharedHMAC {
			return "disabled"
		}
		return "shared"
	}
	return "personal"
}

func workspaceGame(w http.ResponseWriter, r *http.Request) (int64, bool) {
	gameID, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("game_id")), 10, 64)
	if err != nil || gameID <= 0 {
		writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "game_id 必须为正整数"})
		return 0, false
	}
	if err := query.CheckGameAccess(principalFrom(r), gameID); err != nil {
		writeErr(w, r, err)
		return 0, false
	}
	return gameID, true
}

// CSV 和 ZIP 可能在写出多行后才收到查询错误，附件头必须等生成结束再发送。
func serveExport(w http.ResponseWriter, r *http.Request, filename, mime string, generate func(io.Writer) error) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	file, err := os.CreateTemp("", "analytics-export-*")
	if err != nil {
		writeErr(w, r, err)
		return
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := generate(file); err != nil {
		writeErr(w, r, err)
		return
	}
	size, err := file.Seek(0, io.SeekEnd)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		writeErr(w, r, err)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Access-Control-Expose-Headers", "Content-Disposition")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	if _, err := io.CopyN(w, file, size); err != nil {
		slog.Warn("导出传输中断", "error", err)
		panic(http.ErrAbortHandler)
	}
}

func registerR3Routes(mux *http.ServeMux, status StatusProvider, requireQuery func(http.ResponseWriter) bool) {
	export := func(w http.ResponseWriter, r *http.Request) {
		if !requireQuery(w) {
			return
		}
		q := r.URL.Query()
		f, err := query.ParseFilter(q, true)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		p := principalFrom(r)
		if err := f.Authorize(p, status.MetaCache); err != nil {
			writeErr(w, r, err)
			return
		}
		now := time.Now().In(ch.ShanghaiLoc)
		sd, ed, err := query.ParseDateRangeForPrincipal(p, q.Get("start_date"), q.Get("end_date"), 14, now)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		if err := query.ValidateRawDateSpan(sd, ed); err != nil {
			writeErr(w, r, err)
			return
		}
		suffix := fmt.Sprintf("g%d_%s_%s_%s", f.GameID, sd, ed, now.Format("20060102_150405"))
		if r.URL.Path == "/api/analytics/v1/export/ai-bundle" {
			serveExport(w, r, "ai_bundle_"+suffix+".zip", "application/zip", func(out io.Writer) error {
				return status.Query.WriteAIBundleZip(r.Context(), out, f, sd, ed)
			})
			return
		}
		table, err := query.ParseRawTable(q.Get("table"))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		serveExport(w, r, "raw_"+table+"_"+suffix+".csv", "text/csv; charset=utf-8", func(out io.Writer) error {
			_, _, err := status.Query.StreamRawTableCSV(r.Context(), out, f, table, sd, ed, query.DefaultRawExportMaxRows)
			return err
		})
	}
	mux.HandleFunc("GET /api/analytics/v1/export/raw", export)
	mux.HandleFunc("GET /api/analytics/v1/export/ai-bundle", export)

	ws := http.NewServeMux()
	mux.HandleFunc("/api/analytics/v1/workspace/", func(w http.ResponseWriter, r *http.Request) {
		if status.workspaceMode(r) == "disabled" {
			writeJSON(w, http.StatusServiceUnavailable, apiResponse{Code: http.StatusServiceUnavailable, Message: "工作区未启用，使用共享密钥时须显式允许共享工作区"})
			return
		}
		ws.ServeHTTP(w, r)
	})

	// 3. 钉选看板卡片 CRUD + 重跑
	ws.HandleFunc("GET /api/analytics/v1/workspace/pinned", func(w http.ResponseWriter, r *http.Request) {
		gameID, ok := workspaceGame(w, r)
		if !ok {
			return
		}
		cards, err := status.Workspace.ListPinned(r.Context(), workspaceOwner(r, gameID), gameID)
		if err != nil {
			writeWorkspaceErr(w, r, err)
			return
		}
		writeOK(w, map[string]any{"items": cards})
	})

	ws.HandleFunc("POST /api/analytics/v1/workspace/pinned", func(w http.ResponseWriter, r *http.Request) {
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
		if (in.SourceType == "semantic_sql") != (in.ToolName == "query_semantic_sql") {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "卡片类型与工具不匹配"})
			return
		}
		if in.SourceType == "semantic_sql" {
			minDate, _, _ := principalFrom(r).MinQueryDate(time.Now().In(ch.ShanghaiLoc))
			if _, _, err := sqlguard.ValidateAndRewrite(in.Payload.SQL, sqlguard.Scope{
				GameID:         in.GameID,
				AllowedGameIDs: principalFrom(r).AllowedGameIDs,
				DataScope:      auth.ScopeFor(principalFrom(r).Scopes(), in.GameID),
				MinDate:        minDate,
				Bindings:       status.MetaCache.Bindings(in.GameID),
			}, 500); err != nil {
				writeWorkspaceErr(w, r, err)
				return
			}
		}
		card, err := status.Workspace.CreatePinned(r.Context(), workspace.PinnedCard{
			OwnerSubject: workspaceOwner(r, in.GameID),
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

	ws.HandleFunc("DELETE /api/analytics/v1/workspace/pinned/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
		if err != nil || id == 0 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "卡片 ID 不合法"})
			return
		}
		gameID, ok := workspaceGame(w, r)
		if !ok {
			return
		}
		if err := status.Workspace.DeletePinned(r.Context(), workspaceOwner(r, gameID), gameID, id); err != nil {
			writeWorkspaceErr(w, r, err)
			return
		}
		writeOK(w, map[string]any{"deleted": true})
	})

	ws.HandleFunc("POST /api/analytics/v1/workspace/pinned/{id}/run", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
		if err != nil || id == 0 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "卡片 ID 不合法"})
			return
		}
		var ctxIn ai.ChatContext
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&ctxIn); err != nil || ctxIn.GameID <= 0 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "重跑需要有效的 game_id 和筛选条件"})
			return
		}
		if err := query.CheckGameAccess(principalFrom(r), ctxIn.GameID); err != nil {
			writeErr(w, r, err)
			return
		}
		card, err := status.Workspace.GetPinned(r.Context(), workspaceOwner(r, ctxIn.GameID), ctxIn.GameID, id)
		if err != nil {
			writeWorkspaceErr(w, r, err)
			return
		}
		sd, ed, err := query.ParseDateRangeForPrincipal(principalFrom(r), ctxIn.StartDate, ctxIn.EndDate, 14, time.Now().In(ch.ShanghaiLoc))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		ctxIn.StartDate, ctxIn.EndDate = sd, ed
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
	ws.HandleFunc("GET /api/analytics/v1/workspace/sessions", func(w http.ResponseWriter, r *http.Request) {
		gameID, ok := workspaceGame(w, r)
		if !ok {
			return
		}
		items, err := status.Workspace.ListSessions(r.Context(), workspaceOwner(r, gameID), gameID)
		if err != nil {
			writeWorkspaceErr(w, r, err)
			return
		}
		writeOK(w, map[string]any{"items": items})
	})

	ws.HandleFunc("GET /api/analytics/v1/workspace/sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.PathValue("id"))
		if id == "" || len(id) > 64 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "会话 ID 不合法"})
			return
		}
		gameID, ok := workspaceGame(w, r)
		if !ok {
			return
		}
		sess, err := status.Workspace.GetSession(r.Context(), workspaceOwner(r, gameID), gameID, id)
		if err != nil {
			writeWorkspaceErr(w, r, err)
			return
		}
		writeOK(w, sess)
	})

	ws.HandleFunc("PUT /api/analytics/v1/workspace/sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.PathValue("id"))
		if id == "" || len(id) > 64 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "会话 ID 不合法"})
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, signature.AdminBodyLimit+1))
		if err != nil || len(raw) > signature.AdminBodyLimit {
			writeJSON(w, http.StatusRequestEntityTooLarge, apiResponse{Code: http.StatusRequestEntityTooLarge, Message: "会话数据不可读或超过 1 MiB"})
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
			OwnerSubject: workspaceOwner(r, in.GameID),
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

	ws.HandleFunc("DELETE /api/analytics/v1/workspace/sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.PathValue("id"))
		if id == "" || len(id) > 64 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "会话 ID 不合法"})
			return
		}
		gameID, ok := workspaceGame(w, r)
		if !ok {
			return
		}
		if err := status.Workspace.DeleteSession(r.Context(), workspaceOwner(r, gameID), gameID, id); err != nil {
			writeWorkspaceErr(w, r, err)
			return
		}
		writeOK(w, map[string]any{"deleted": true})
	})
}
