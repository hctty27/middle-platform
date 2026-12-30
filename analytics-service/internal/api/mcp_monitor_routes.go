package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/mcpserver"
	"hitall.com/middle-platform/analytics-service/internal/monitor"
	"hitall.com/middle-platform/analytics-service/internal/query"
)

func writeMCPMonitorErr(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, mcpserver.ErrMCPNotInitialized), errors.Is(err, monitor.ErrMonitorNotInitialized):
		writeJSON(w, http.StatusServiceUnavailable, apiResponse{Code: http.StatusServiceUnavailable, Message: err.Error()})
	case errors.Is(err, mcpserver.ErrNotFound), errors.Is(err, monitor.ErrNotFound):
		writeJSON(w, http.StatusNotFound, apiResponse{Code: http.StatusNotFound, Message: "记录不存在"})
	case errors.Is(err, mcpserver.ErrBadRequest), errors.Is(err, monitor.ErrBadRequest):
		writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: err.Error()})
	default:
		writeErr(w, r, err)
	}
}

func readJSONBody(r *http.Request, maxBytes int64, dst any) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if err != nil || int64(len(raw)) > maxBytes {
		return fmt.Errorf("请求体过大或不可读")
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("JSON 参数格式不合法")
	}
	return nil
}

func monitorListScope(r *http.Request) (monitor.GameScope, error) {
	p := principalFrom(r)
	q := r.URL.Query()
	scope := monitor.GameScope{All: len(p.AllowedGameIDs) == 0, IDs: p.AllowedGameIDs}
	if p.User != nil {
		scope.All = p.User.AllGames
		scope.DataScopes = p.Scopes()
		if !scope.All && len(scope.IDs) == 0 {
			return monitor.GameScope{}, query.ErrForbidden
		}
	}
	if raw := strings.TrimSpace(q.Get("game_id")); raw != "" {
		gameID, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return monitor.GameScope{}, fmt.Errorf("%w: 无效的游戏 ID", query.ErrBadRequest)
		}
		if err := query.CheckGameAccess(p, gameID); err != nil {
			return monitor.GameScope{}, err
		}
		if gameID > 0 {
			scope.All = false
			scope.IDs = []int64{gameID}
		}
	}
	q.Del("game_id") // 兼容旧 HMAC 请求的 game_id=0
	filter, err := query.ParseFilter(q, false)
	if err != nil {
		return monitor.GameScope{}, err
	}
	scope.Env = filter.Env
	scope.RegionIDs = filter.RegionIDs
	scope.ServerGroupIDs = filter.ServerGroupIDs
	if minDate, _, limited := p.MinQueryDate(time.Now().In(ch.ShanghaiLoc)); limited {
		if t, err := time.ParseInLocation("2006-01-02", minDate, ch.ShanghaiLoc); err == nil {
			u := t.UTC()
			scope.MinCreatedAt = &u
		}
	}
	return scope, nil
}

func checkRuleAccess(p auth.Principal, rule monitor.MonitorRule) error {
	if err := query.CheckGameAccess(p, rule.GameID); err != nil {
		return err
	}
	if !auth.ScopeFor(p.Scopes(), rule.GameID).Allows(rule.RegionID, rule.ServerGroupID) {
		return query.ErrForbidden
	}
	return nil
}

func authorizedRuleBinding(r *http.Request, store *monitor.Store, id uint64) (monitor.MonitorRule, error) {
	rule, err := store.RuleBinding(r.Context(), id)
	if err != nil {
		return monitor.MonitorRule{}, err
	}
	return rule, checkRuleAccess(principalFrom(r), rule)
}

func registerMCPMonitorRoutes(mux *http.ServeMux, status StatusProvider) {
	// 公开（仅受 MCP Bearer 鉴权）挂载在 /api/analytics/mcp，绕过 Admin HMAC 前缀
	if status.MCP != nil {
		h := status.MCP.HTTPHandler()
		mux.Handle("/api/analytics/mcp", h)
		mux.Handle("/api/analytics/mcp/", h)
	}

	// 语义视图字段说明与口径指南（供前端「MCP 与数据中心」展示与一键复制）
	mux.HandleFunc("GET /api/analytics/v1/meta/schema-guide", func(w http.ResponseWriter, _ *http.Request) {
		guide := ""
		views := []string{}
		if status.MCP != nil {
			guide = status.MCP.SchemaGuide()
			views = status.MCP.AllowedViews()
		} else {
			views = []string{"v_roles", "v_orders", "v_daily_activity", "v_server_open"}
			guide = mcpserver.BuildSchemaGuideMarkdown(views)
		}
		writeOK(w, map[string]any{
			"markdown":             guide,
			"allowed_views":        views,
			"mcp_enabled":          status.MCP != nil && status.MCP.Enabled(),
			"semantic_sql_enabled": status.MCP.SemanticSQLEnabled(),
		})
	})

	// --- MCP API Key 管理 ---
	mux.HandleFunc("GET /api/analytics/v1/mcp/keys", func(w http.ResponseWriter, r *http.Request) {
		if status.MCPStore == nil {
			writeMCPMonitorErr(w, r, mcpserver.ErrMCPNotInitialized)
			return
		}
		keys, err := status.MCPStore.ListKeys(r.Context())
		if err != nil {
			writeMCPMonitorErr(w, r, err)
			return
		}
		writeOK(w, map[string]any{"keys": keys})
	})

	mux.HandleFunc("POST /api/analytics/v1/mcp/keys", func(w http.ResponseWriter, r *http.Request) {
		if status.MCPStore == nil {
			writeMCPMonitorErr(w, r, mcpserver.ErrMCPNotInitialized)
			return
		}
		var req struct {
			Name             string  `json:"name"`
			Role             string  `json:"role"`
			AllowedGameIDs   []int64 `json:"allowed_game_ids"`
			AllowSemanticSQL *bool   `json:"allow_semantic_sql"`
			RateLimitPerMin  int     `json:"rate_limit_per_min"`
			Enabled          *bool   `json:"enabled"`
		}
		if err := readJSONBody(r, 32*1024, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: err.Error()})
			return
		}
		allowSQL := true
		if req.AllowSemanticSQL != nil {
			allowSQL = *req.AllowSemanticSQL
		}
		enabled := true
		if req.Enabled != nil {
			enabled = *req.Enabled
		}
		created, rawKey, err := status.MCPStore.CreateKey(r.Context(), mcpserver.APIKey{
			Name:             req.Name,
			Role:             req.Role,
			AllowedGameIDs:   req.AllowedGameIDs,
			AllowSemanticSQL: allowSQL,
			RateLimitPerMin:  req.RateLimitPerMin,
			Enabled:          enabled,
			CreatedBy:        subjectOf(r),
		})
		if err != nil {
			writeMCPMonitorErr(w, r, err)
			return
		}
		writeOK(w, map[string]any{"key": created, "raw_key": rawKey})
	})

	mux.HandleFunc("PUT /api/analytics/v1/mcp/keys/{id}", func(w http.ResponseWriter, r *http.Request) {
		if status.MCPStore == nil {
			writeMCPMonitorErr(w, r, mcpserver.ErrMCPNotInitialized)
			return
		}
		id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
		if err != nil || id == 0 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "无效的 Key ID"})
			return
		}
		var req struct {
			Name             string  `json:"name"`
			Role             string  `json:"role"`
			AllowedGameIDs   []int64 `json:"allowed_game_ids"`
			AllowSemanticSQL bool    `json:"allow_semantic_sql"`
			RateLimitPerMin  int     `json:"rate_limit_per_min"`
			Enabled          bool    `json:"enabled"`
		}
		if err := readJSONBody(r, 32*1024, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: err.Error()})
			return
		}
		updated, err := status.MCPStore.UpdateKey(r.Context(), id, mcpserver.APIKey{
			Name:             req.Name,
			Role:             req.Role,
			AllowedGameIDs:   req.AllowedGameIDs,
			AllowSemanticSQL: req.AllowSemanticSQL,
			RateLimitPerMin:  req.RateLimitPerMin,
			Enabled:          req.Enabled,
		})
		if err != nil {
			writeMCPMonitorErr(w, r, err)
			return
		}
		writeOK(w, map[string]any{"key": updated})
	})

	mux.HandleFunc("DELETE /api/analytics/v1/mcp/keys/{id}", func(w http.ResponseWriter, r *http.Request) {
		if status.MCPStore == nil {
			writeMCPMonitorErr(w, r, mcpserver.ErrMCPNotInitialized)
			return
		}
		id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
		if err != nil || id == 0 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "无效的 Key ID"})
			return
		}
		if err := status.MCPStore.DeleteKey(r.Context(), id); err != nil {
			writeMCPMonitorErr(w, r, err)
			return
		}
		writeOK(w, map[string]any{"deleted": true})
	})

	mux.HandleFunc("GET /api/analytics/v1/mcp/audit", func(w http.ResponseWriter, r *http.Request) {
		if status.MCPStore == nil {
			writeMCPMonitorErr(w, r, mcpserver.ErrMCPNotInitialized)
			return
		}
		keyID, _ := strconv.ParseUint(strings.TrimSpace(r.URL.Query().Get("key_id")), 10, 64)
		limit, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
		logs, err := status.MCPStore.ListAudit(r.Context(), keyID, limit)
		if err != nil {
			writeMCPMonitorErr(w, r, err)
			return
		}
		writeOK(w, map[string]any{"logs": logs})
	})

	// --- 通知人（飞书企业自建应用私聊）---
	projectRuleForPrincipal := func(p auth.Principal, rule monitor.MonitorRule) monitor.MonitorRule {
		rule.NotifyExtraMobileCount = len(rule.NotifyExtraMobiles)
		if p.User != nil && p.User.Role != auth.SuperAdmin {
			rule.NotifyExtraMobiles = []string{}
		}
		return rule
	}

	authorizeRuleRecipients := func(r *http.Request, rule *monitor.MonitorRule, existing *monitor.MonitorRule) (int, string) {
		ssoIDs, err := monitor.NormalizeNotifySSOUserIDs(rule.NotifySSOUserIDs)
		if err != nil {
			return http.StatusBadRequest, err.Error()
		}
		rule.NotifySSOUserIDs = ssoIDs
		mobiles, err := monitor.NormalizeNotifyExtraMobiles(rule.NotifyExtraMobiles)
		if err != nil {
			return http.StatusBadRequest, err.Error()
		}
		rule.NotifyExtraMobiles = mobiles

		p := principalFrom(r)
		isNonAdmin := p.User != nil && p.User.Role != auth.SuperAdmin
		if len(rule.NotifySSOUserIDs) > 0 {
			if p.User == nil || status.Users == nil {
				return http.StatusBadRequest, "仅 SSO 模式支持配置系统用户通知人"
			}
			found, err := status.Users.UsersBySSOIDs(r.Context(), rule.NotifySSOUserIDs)
			if err != nil {
				return http.StatusInternalServerError, "校验通知人失败"
			}
			byID := make(map[int64]auth.User, len(found))
			for _, u := range found {
				byID[u.SSOUserID] = u
			}
			keep := make(map[int64]bool)
			if existing != nil {
				for _, id := range existing.NotifySSOUserIDs {
					keep[id] = true
				}
			}
			for _, id := range rule.NotifySSOUserIDs {
				u, ok := byID[id]
				if !ok {
					return http.StatusBadRequest, fmt.Sprintf("接收人 SSO ID %d 不存在", id)
				}
				if isNonAdmin && !keep[id] {
					if allowed, _ := monitor.CanReceiveRule(u, *rule); !allowed {
						return http.StatusForbidden, "仅可选择对该规则范围有权限的在职成员"
					}
				}
			}
		}

		if isNonAdmin {
			if len(rule.NotifyExtraMobiles) > 0 {
				return http.StatusForbidden, "仅超级管理员可配置系统外飞书手机号通知"
			}
			if existing != nil {
				rule.NotifyExtraMobiles = append([]string(nil), existing.NotifyExtraMobiles...)
			}
		}
		rule.NotifyExtraMobileCount = len(rule.NotifyExtraMobiles)
		return 0, ""
	}

	mux.HandleFunc("GET /api/analytics/v1/monitor/templates", func(w http.ResponseWriter, _ *http.Request) {
		writeOK(w, map[string]any{"templates": monitor.Templates()})
	})

	mux.HandleFunc("GET /api/analytics/v1/monitor/recipients", func(w http.ResponseWriter, r *http.Request) {
		if status.Monitor == nil {
			writeMCPMonitorErr(w, r, monitor.ErrMonitorNotInitialized)
			return
		}
		q := r.URL.Query()
		var scopeRule monitor.MonitorRule
		if raw := strings.TrimSpace(q.Get("game_id")); raw != "" {
			gid, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || gid < 0 {
				writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "无效的游戏 ID"})
				return
			}
			scopeRule.GameID = gid
		}
		if raw := strings.TrimSpace(q.Get("region_id")); raw != "" {
			rid, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || rid < 0 {
				writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "无效的大区 ID"})
				return
			}
			scopeRule.RegionID = rid
		}
		if raw := strings.TrimSpace(q.Get("server_group_id")); raw != "" {
			sgid, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || sgid < 0 {
				writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "无效的服组 ID"})
				return
			}
			scopeRule.ServerGroupID = sgid
		}
		if scopeRule.GameID > 0 {
			if err := checkRuleAccess(principalFrom(r), scopeRule); err != nil {
				writeErr(w, r, err)
				return
			}
		}
		refresh := q.Get("refresh") == "1" || strings.EqualFold(q.Get("refresh"), "true")
		recipients, configured, err := status.Monitor.ListRecipients(r.Context(), scopeRule, refresh)
		if err != nil {
			writeMCPMonitorErr(w, r, err)
			return
		}
		writeOK(w, map[string]any{
			"recipients":            recipients,
			"feishu_app_configured": configured,
		})
	})

	mux.HandleFunc("POST /api/analytics/v1/monitor/recipients/check-mobiles", func(w http.ResponseWriter, r *http.Request) {
		if status.Monitor == nil {
			writeMCPMonitorErr(w, r, monitor.ErrMonitorNotInitialized)
			return
		}
		if p := principalFrom(r); p.User != nil && p.User.Role != auth.SuperAdmin {
			writeJSON(w, http.StatusForbidden, apiResponse{Code: http.StatusForbidden, Message: "仅超级管理员可校验系统外飞书手机号"})
			return
		}
		var req struct {
			Mobiles []string `json:"mobiles"`
			Refresh bool     `json:"refresh"`
		}
		if err := readJSONBody(r, 16*1024, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: err.Error()})
			return
		}
		if len(req.Mobiles) > monitor.MaxNotifyExtraMobiles {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: fmt.Sprintf("单次最多校验 %d 个手机号", monitor.MaxNotifyExtraMobiles)})
			return
		}
		results, configured := status.Monitor.CheckExtraMobiles(r.Context(), req.Mobiles, req.Refresh)
		writeOK(w, map[string]any{
			"results":               results,
			"feishu_app_configured": configured,
		})
	})

	mux.HandleFunc("POST /api/analytics/v1/monitor/test-self", func(w http.ResponseWriter, r *http.Request) {
		if status.Monitor == nil {
			writeMCPMonitorErr(w, r, monitor.ErrMonitorNotInitialized)
			return
		}
		p := principalFrom(r)
		if p.User == nil || p.User.SSOUserID <= 0 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "仅 SSO 登录用户支持发送测试私聊卡片给自己"})
			return
		}
		if err := status.Monitor.TestNotifyUser(r.Context(), p.User.SSOUserID); err != nil {
			writeJSON(w, http.StatusBadGateway, apiResponse{Code: http.StatusBadGateway, Message: "飞书测试推送失败: " + err.Error()})
			return
		}
		writeOK(w, map[string]any{"sent": true})
	})

	// --- 监控规则管理 ---
	allowedViews := func() []string {
		if status.MCP != nil {
			return status.MCP.AllowedViews()
		}
		return nil
	}
	minInterval := func() int {
		if status.Monitor != nil {
			return status.Monitor.Config().MinIntervalSeconds
		}
		return 60
	}

	validateRule := func(rule *monitor.MonitorRule) error {
		if err := rule.ValidateNode(status.MetaCache); err != nil {
			return err
		}
		return monitor.ValidateRule(rule, minInterval(), allowedViews())
	}

	mux.HandleFunc("GET /api/analytics/v1/monitor/rules", func(w http.ResponseWriter, r *http.Request) {
		if status.MonitorStore == nil {
			writeMCPMonitorErr(w, r, monitor.ErrMonitorNotInitialized)
			return
		}
		scope, err := monitorListScope(r)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		rules, err := status.MonitorStore.ListRulesInScope(r.Context(), scope, false)
		if err != nil {
			writeMCPMonitorErr(w, r, err)
			return
		}
		p := principalFrom(r)
		rules = slices.DeleteFunc(rules, func(rule monitor.MonitorRule) bool {
			return query.CheckGameAccess(p, rule.GameID) != nil
		})
		for i := range rules {
			rules[i] = projectRuleForPrincipal(p, rules[i])
		}
		writeOK(w, map[string]any{"rules": rules})
	})

	mux.HandleFunc("POST /api/analytics/v1/monitor/rules/preview", func(w http.ResponseWriter, r *http.Request) {
		if status.MonitorEval == nil {
			writeMCPMonitorErr(w, r, monitor.ErrMonitorNotInitialized)
			return
		}
		var rule monitor.MonitorRule
		if err := readJSONBody(r, 64*1024, &rule); err != nil {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: err.Error()})
			return
		}
		if err := checkRuleAccess(principalFrom(r), rule); err != nil {
			writeErr(w, r, err)
			return
		}
		rule.MaxLookbackDays = principalFrom(r).MaxLookbackDays()
		if err := validateRule(&rule); err != nil {
			writeMCPMonitorErr(w, r, err)
			return
		}
		res, err := status.MonitorEval.Preview(r.Context(), rule, time.Now())
		if err != nil {
			writeMCPMonitorErr(w, r, err)
			return
		}
		writeOK(w, res)
	})

	mux.HandleFunc("POST /api/analytics/v1/monitor/rules", func(w http.ResponseWriter, r *http.Request) {
		if status.MonitorStore == nil {
			writeMCPMonitorErr(w, r, monitor.ErrMonitorNotInitialized)
			return
		}
		var rule monitor.MonitorRule
		if err := readJSONBody(r, 64*1024, &rule); err != nil {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: err.Error()})
			return
		}
		if err := checkRuleAccess(principalFrom(r), rule); err != nil {
			writeErr(w, r, err)
			return
		}
		if code, msg := authorizeRuleRecipients(r, &rule, nil); code != 0 {
			writeJSON(w, code, apiResponse{Code: code, Message: msg})
			return
		}
		rule.CreatedBy = "admin:" + subjectOf(r)
		rule.MaxLookbackDays = principalFrom(r).MaxLookbackDays()
		if err := validateRule(&rule); err != nil {
			writeMCPMonitorErr(w, r, err)
			return
		}
		created, err := status.MonitorStore.CreateRule(r.Context(), rule)
		if err != nil {
			writeMCPMonitorErr(w, r, err)
			return
		}
		writeOK(w, map[string]any{"rule": projectRuleForPrincipal(principalFrom(r), created)})
	})

	mux.HandleFunc("PUT /api/analytics/v1/monitor/rules/{id}", func(w http.ResponseWriter, r *http.Request) {
		if status.MonitorStore == nil {
			writeMCPMonitorErr(w, r, monitor.ErrMonitorNotInitialized)
			return
		}
		id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
		if err != nil || id == 0 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "无效的规则 ID"})
			return
		}
		var rule monitor.MonitorRule
		if err := readJSONBody(r, 64*1024, &rule); err != nil {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: err.Error()})
			return
		}
		if err := checkRuleAccess(principalFrom(r), rule); err != nil {
			writeErr(w, r, err)
			return
		}
		binding, err := authorizedRuleBinding(r, status.MonitorStore, id)
		if err != nil {
			writeMCPMonitorErr(w, r, err)
			return
		}
		if binding.GameID != rule.GameID || binding.RegionID != rule.RegionID || binding.ServerGroupID != rule.ServerGroupID {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "不能更改规则所属游戏、大区或服组"})
			return
		}
		var existingPtr *monitor.MonitorRule
		if p := principalFrom(r); p.User != nil && p.User.Role != auth.SuperAdmin {
			existing, gErr := status.MonitorStore.GetBoundRule(r.Context(), binding)
			if gErr != nil {
				writeMCPMonitorErr(w, r, gErr)
				return
			}
			if existing.GameID != binding.GameID || existing.RegionID != binding.RegionID || existing.ServerGroupID != binding.ServerGroupID {
				writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "不能更改规则所属游戏、大区或服组"})
				return
			}
			existingPtr = &existing
		}
		if code, msg := authorizeRuleRecipients(r, &rule, existingPtr); code != 0 {
			writeJSON(w, code, apiResponse{Code: code, Message: msg})
			return
		}
		rule.ID = id
		rule.MaxLookbackDays = principalFrom(r).MaxLookbackDays()
		if err := validateRule(&rule); err != nil {
			writeMCPMonitorErr(w, r, err)
			return
		}
		updated, err := status.MonitorStore.UpdateRule(r.Context(), rule)
		if err != nil {
			writeMCPMonitorErr(w, r, err)
			return
		}
		writeOK(w, map[string]any{"rule": projectRuleForPrincipal(principalFrom(r), updated)})
	})

	mux.HandleFunc("DELETE /api/analytics/v1/monitor/rules/{id}", func(w http.ResponseWriter, r *http.Request) {
		if status.MonitorStore == nil {
			writeMCPMonitorErr(w, r, monitor.ErrMonitorNotInitialized)
			return
		}
		id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
		if err != nil || id == 0 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "无效的规则 ID"})
			return
		}
		binding, err := authorizedRuleBinding(r, status.MonitorStore, id)
		if err != nil {
			writeMCPMonitorErr(w, r, err)
			return
		}
		if err := status.MonitorStore.DeleteRuleInScope(r.Context(), binding); err != nil {
			writeMCPMonitorErr(w, r, err)
			return
		}
		writeOK(w, map[string]any{"deleted": true})
	})

	mux.HandleFunc("POST /api/analytics/v1/monitor/rules/{id}/run", func(w http.ResponseWriter, r *http.Request) {
		if status.Monitor == nil {
			writeMCPMonitorErr(w, r, monitor.ErrMonitorNotInitialized)
			return
		}
		id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
		if err != nil || id == 0 {
			writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "无效的规则 ID"})
			return
		}
		binding, err := authorizedRuleBinding(r, status.MonitorStore, id)
		if err != nil {
			writeMCPMonitorErr(w, r, err)
			return
		}
		binding.MaxLookbackDays = principalFrom(r).MaxLookbackDays()
		force := strings.EqualFold(r.URL.Query().Get("notify"), "true") || r.URL.Query().Get("notify") == "1"
		ev, err := status.Monitor.RunRuleOnce(r.Context(), binding, force)
		if err != nil {
			writeMCPMonitorErr(w, r, err)
			return
		}
		writeOK(w, map[string]any{"event": ev})
	})

	mux.HandleFunc("GET /api/analytics/v1/monitor/events", func(w http.ResponseWriter, r *http.Request) {
		if status.MonitorStore == nil {
			writeMCPMonitorErr(w, r, monitor.ErrMonitorNotInitialized)
			return
		}
		scope, err := monitorListScope(r)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		ruleID, _ := strconv.ParseUint(strings.TrimSpace(r.URL.Query().Get("rule_id")), 10, 64)
		if ruleID > 0 && (!scope.All || len(scope.DataScopes) > 0) {
			// 规则删除后历史仍可读；始终按事件自身的三级范围快照过滤。
			if _, err := authorizedRuleBinding(r, status.MonitorStore, ruleID); err != nil && !errors.Is(err, monitor.ErrNotFound) {
				writeMCPMonitorErr(w, r, err)
				return
			}
		}
		limit, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
		evs, err := status.MonitorStore.ListEventsInScope(r.Context(), scope, ruleID, limit)
		if err != nil {
			writeMCPMonitorErr(w, r, err)
			return
		}
		p := principalFrom(r)
		evs = slices.DeleteFunc(evs, func(ev monitor.MonitorEvent) bool {
			return query.CheckGameAccess(p, ev.GameID) != nil
		})
		writeOK(w, map[string]any{"events": evs})
	})
}
