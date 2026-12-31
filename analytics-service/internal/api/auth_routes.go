package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/mcpserver"
)

func writeAuthErr(w http.ResponseWriter, err error) {
	code, msg := http.StatusInternalServerError, "用户管理暂不可用"
	switch {
	case errors.Is(err, sql.ErrNoRows):
		code, msg = 404, "用户不存在"
	case errors.Is(err, auth.ErrExpired):
		code, msg = 403, auth.ErrExpired.Error()
	case errors.Is(err, auth.ErrDenied):
		code, msg = 403, auth.ErrDenied.Error()
	case errors.Is(err, auth.ErrLastAdmin), errors.Is(err, auth.ErrPending), errors.Is(err, auth.ErrKeyChanged), errors.Is(err, auth.ErrUserExists), errors.Is(err, auth.ErrPreauthLogged):
		code, msg = 409, err.Error()
	default:
		slog.Error("运营分析用户管理失败", "error", err)
	}
	writeJSON(w, code, apiResponse{Code: code, Message: msg})
}

func userID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeJSON(w, 400, apiResponse{Code: 400, Message: "无效的用户 ID"})
		return 0, false
	}
	return id, true
}

func registerAuthRoutes(mux *http.ServeMux, sso *auth.SSO, s StatusProvider) {
	const base = "/api/analytics/v1/"
	mux.HandleFunc("GET "+base+"auth/me", func(w http.ResponseWriter, r *http.Request) { writeOK(w, principalFrom(r).User) })
	mux.HandleFunc("POST "+base+"auth/logout", sso.Logout)
	mux.HandleFunc("GET "+base+"users", func(w http.ResponseWriter, r *http.Request) {
		users, err := s.Users.Users(r.Context(), 0)
		if err != nil {
			writeAuthErr(w, err)
			return
		}
		writeOK(w, map[string]any{"users": users})
	})
	mux.HandleFunc("GET "+base+"users/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := userID(w, r)
		if !ok {
			return
		}
		users, err := s.Users.Users(r.Context(), id)
		if err != nil {
			writeAuthErr(w, err)
			return
		}
		if len(users) == 0 {
			writeAuthErr(w, sql.ErrNoRows)
			return
		}
		writeOK(w, users[0])
	})
	mux.HandleFunc("GET "+base+"auth/audits", func(w http.ResponseWriter, r *http.Request) {
		logs, err := s.Users.Audits(r.Context())
		if err != nil {
			writeAuthErr(w, err)
			return
		}
		writeOK(w, map[string]any{"logs": logs})
	})
	change := func(action string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			id, ok := userID(w, r)
			if !ok {
				return
			}
			c := auth.Change{Action: action}
			switch action {
			case "permissions":
				if readJSONBody(r, 32*1024, &c.Grant) != nil || !s.validGrant(&c.Grant) {
					writeJSON(w, 400, apiResponse{Code: 400, Message: "权限或游戏范围无效"})
					return
				}
			case "mcp_key":
				var body struct {
					Enabled *bool `json:"enabled"`
				}
				if readJSONBody(r, 1024, &body) != nil || body.Enabled == nil {
					writeJSON(w, 400, apiResponse{Code: 400, Message: "请指定 MCP 启用状态"})
					return
				}
				c.Enabled = *body.Enabled
			case "status":
				var body struct {
					Status string `json:"status"`
				}
				if readJSONBody(r, 1024, &body) != nil || (body.Status != "active" && body.Status != "disabled") {
					writeJSON(w, 400, apiResponse{Code: 400, Message: "状态只能为 active 或 disabled"})
					return
				}
				c.Status = body.Status
			}
			if err := s.Users.Change(r.Context(), *principalFrom(r).User, id, c); err != nil {
				writeAuthErr(w, err)
				return
			}
			writeOK(w, map[string]bool{"updated": true})
		}
	}
	mux.HandleFunc("POST "+base+"users/preauthorize", func(w http.ResponseWriter, r *http.Request) {
		var bodyMap map[string]json.RawMessage
		if readJSONBody(r, 32*1024, &bodyMap) != nil || bodyMap == nil {
			writeJSON(w, 400, apiResponse{Code: 400, Message: "请求参数无效"})
			return
		}
		var ssoUserID int64
		if rawID, ok := bodyMap["sso_user_id"]; ok {
			if json.Unmarshal(rawID, &ssoUserID) != nil {
				writeJSON(w, 400, apiResponse{Code: 400, Message: "请输入有效的 SSO ID（正整数）"})
				return
			}
			delete(bodyMap, "sso_user_id")
		}
		var displayName string
		if rawName, ok := bodyMap["display_name"]; ok && string(rawName) != "null" {
			if json.Unmarshal(rawName, &displayName) != nil {
				writeJSON(w, 400, apiResponse{Code: 400, Message: "备注姓名格式无效"})
				return
			}
			delete(bodyMap, "display_name")
		} else {
			delete(bodyMap, "display_name")
		}
		displayName = strings.TrimSpace(displayName)
		if ssoUserID < 1 {
			writeJSON(w, 400, apiResponse{Code: 400, Message: "请输入有效的 SSO ID（正整数）"})
			return
		}
		if utf8.RuneCountInString(displayName) > 191 {
			writeJSON(w, 400, apiResponse{Code: 400, Message: "备注姓名不能超过 191 个字符"})
			return
		}
		grantRaw, err := json.Marshal(bodyMap)
		if err != nil {
			writeJSON(w, 400, apiResponse{Code: 400, Message: "请求参数无效"})
			return
		}
		var grant auth.Grant
		if json.Unmarshal(grantRaw, &grant) != nil {
			writeJSON(w, 400, apiResponse{Code: 400, Message: "权限或游戏范围无效"})
			return
		}
		if grant.Role == auth.SuperAdmin {
			writeJSON(w, 400, apiResponse{Code: 400, Message: "预授权暂不支持直接授予超级管理员，请等待用户首次登录后再调整"})
			return
		}
		if !s.validGrant(&grant) {
			writeJSON(w, 400, apiResponse{Code: 400, Message: "权限或游戏范围无效"})
			return
		}
		user, err := s.Users.Preauthorize(r.Context(), *principalFrom(r).User, auth.Preauth{
			SSOUserID:   ssoUserID,
			DisplayName: displayName,
			Grant:       grant,
		})
		if err != nil {
			writeAuthErr(w, err)
			return
		}
		writeOK(w, user)
	})
	mux.HandleFunc("PUT "+base+"users/{id}/permissions", change("permissions"))
	mux.HandleFunc("PUT "+base+"users/{id}/status", change("status"))
	mux.HandleFunc("POST "+base+"users/{id}/revoke", change("revoke"))
	mux.HandleFunc("PUT "+base+"users/{id}/mcp-key", change("mcp_key"))
	mux.HandleFunc("DELETE "+base+"users/{id}/preauth", func(w http.ResponseWriter, r *http.Request) {
		id, ok := userID(w, r)
		if !ok {
			return
		}
		if err := s.Users.RevokePreauth(r.Context(), *principalFrom(r).User, id); err != nil {
			writeAuthErr(w, err)
			return
		}
		writeOK(w, map[string]bool{"deleted": true})
	})
	personalKey := func(reset bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if s.MCP == nil || !s.MCP.Enabled() {
				writeJSON(w, 503, apiResponse{Code: 503, Message: "MCP 服务未启用"})
				return
			}
			var body struct {
				Prefix string `json:"key_prefix"`
			}
			if reset && (readJSONBody(r, 1024, &body) != nil || body.Prefix == "") {
				writeJSON(w, 400, apiResponse{Code: 400, Message: "请提供当前 Key 前缀"})
				return
			}
			result, err := s.Users.PersonalKey(r.Context(), *principalFrom(r).User, body.Prefix)
			if err != nil {
				writeAuthErr(w, err)
				return
			}
			writeOK(w, result)
		}
	}
	mux.HandleFunc("POST "+base+"mcp/me", personalKey(false))
	mux.HandleFunc("POST "+base+"mcp/me/reset", personalKey(true))
	mux.HandleFunc("GET "+base+"mcp/me/audit", func(w http.ResponseWriter, r *http.Request) {
		if s.MCPStore == nil {
			writeMCPMonitorErr(w, r, mcpserver.ErrMCPNotInitialized)
			return
		}
		u := principalFrom(r).User
		if u == nil || u.SSOUserID <= 0 {
			writeAuthErr(w, auth.ErrDenied)
			return
		}
		limit := 20
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 {
				if n > 50 {
					n = 50
				}
				limit = n
			}
		}
		logs, err := s.MCPStore.ListAuditBySSOUser(r.Context(), u.SSOUserID, limit)
		if err != nil {
			writeMCPMonitorErr(w, r, err)
			return
		}
		writeOK(w, map[string]any{"logs": logs})
	})
}

func (s StatusProvider) validGrant(g *auth.Grant) bool {
	if g.Role == auth.SuperAdmin {
		g.Features = auth.AllFeatures()
		g.AllGames = true
		g.MaxLookbackDays = nil
		g.ExpiresAt = nil
	} else {
		if g.Features != nil {
			norm, ok := auth.NormalizeFeatures(g.Features)
			if !ok {
				return false
			}
			g.Features = norm
			g.Role = auth.DeriveRoleFromFeatures(norm)
		} else if g.Role != auth.Operator && g.Role != auth.Viewer {
			return false
		}
		if !auth.ValidLookbackDays(g.MaxLookbackDays) || !auth.ValidExpiresAt(g.ExpiresAt) {
			return false
		}
	}
	if g.AllGames {
		g.AllowedGameIDs = []int64{}
		return len(g.DataScopes) == 0
	}
	slices.Sort(g.AllowedGameIDs)
	g.AllowedGameIDs = slices.Compact(g.AllowedGameIDs)
	if len(g.AllowedGameIDs) == 0 || len(g.AllowedGameIDs) > 1000 {
		return false
	}
	seen := map[int64]bool{}
	for i := range g.DataScopes {
		scope := &g.DataScopes[i]
		if seen[scope.GameID] || !scope.Restricted() || !slices.Contains(g.AllowedGameIDs, scope.GameID) {
			return false
		}
		seen[scope.GameID] = true
		slices.Sort(scope.RegionIDs)
		scope.RegionIDs = slices.Compact(scope.RegionIDs)
		slices.Sort(scope.ServerGroupIDs)
		scope.ServerGroupIDs = slices.Compact(scope.ServerGroupIDs)
		for _, region := range scope.RegionIDs {
			if region <= 0 || !s.MetaCache.ValidNode(scope.GameID, region, 0) {
				return false
			}
		}
		for _, id := range scope.ServerGroupIDs {
			group, ok := s.MetaCache.ServerGroup(id)
			if !ok || group.GameID != scope.GameID {
				return false
			}
		}
	}
	for _, id := range g.AllowedGameIDs {
		if _, ok := s.MetaCache.Game(id); !ok || id <= 0 {
			return false
		}
	}
	return true
}
