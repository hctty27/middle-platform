package api

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"

	"hitall.com/middle-platform/analytics-service/internal/auth"
)

func writeAuthErr(w http.ResponseWriter, err error) {
	code, msg := http.StatusInternalServerError, "用户管理暂不可用"
	switch {
	case errors.Is(err, sql.ErrNoRows):
		code, msg = 404, "用户不存在"
	case errors.Is(err, auth.ErrDenied):
		code, msg = 403, auth.ErrDenied.Error()
	case errors.Is(err, auth.ErrLastAdmin), errors.Is(err, auth.ErrPending), errors.Is(err, auth.ErrKeyChanged):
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
	mux.HandleFunc("PUT "+base+"users/{id}/permissions", change("permissions"))
	mux.HandleFunc("PUT "+base+"users/{id}/status", change("status"))
	mux.HandleFunc("POST "+base+"users/{id}/revoke", change("revoke"))
	mux.HandleFunc("PUT "+base+"users/{id}/mcp-key", change("mcp_key"))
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
}

func (s StatusProvider) validGrant(g *auth.Grant) bool {
	if g.Role == auth.SuperAdmin {
		g.AllGames = true
		g.MaxLookbackDays = nil
	} else if g.Role != auth.Operator && g.Role != auth.Viewer {
		return false
	} else if !auth.ValidLookbackDays(g.MaxLookbackDays) {
		return false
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
