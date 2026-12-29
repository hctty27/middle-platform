package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/auth"
)

type ctxKey struct{}

// KeyPrincipal 描述经 MCP Bearer Token 认证后的调用方上下文。
type KeyPrincipal struct {
	DataScopes       []auth.DataScope
	MaxLookbackDays  *int
	SSOUserID        int64
	AllGames         bool
	KeyID            uint64
	KeyName          string
	Role             string
	AllowedGameIDs   []int64
	AllowSemanticSQL bool
	RateLimitPerMin  int
	ClientIP         string
}

func (p KeyPrincipal) CanAccessGame(gameID int64) bool {
	if gameID <= 0 {
		return false
	}
	if p.AllGames {
		return true
	}
	for _, id := range p.AllowedGameIDs {
		if id == gameID {
			return true
		}
	}
	return false
}

func (p KeyPrincipal) IsMonitorAdmin() bool {
	return p.Role == RoleMonitorAdmin
}

func WithPrincipal(ctx context.Context, p KeyPrincipal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

func PrincipalFromContext(ctx context.Context) (KeyPrincipal, bool) {
	p, ok := ctx.Value(ctxKey{}).(KeyPrincipal)
	return p, ok
}

// KeyResolver 抽象 Key 查询与审计写入（方便单元测试用内存实现）。
type KeyResolver interface {
	LookupByHash(ctx context.Context, hash string) (APIKey, error)
	TouchUsage(ctx context.Context, id uint64, ip string)
	InsertAudit(ctx context.Context, log AuditLog) error
}

func extractBearer(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return ""
}

func clientIPOf(r *http.Request) string {
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		if idx := strings.IndexByte(xff, ','); idx >= 0 {
			return strings.TrimSpace(xff[:idx])
		}
		return xff
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		return xri
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

func writeMCPError(w http.ResponseWriter, status int, msg string) {
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Bearer realm="analytics-mcp"`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error":   http.StatusText(status),
		"message": msg,
	})
}

func authMiddleware(resolver KeyResolver, limiter *RateLimiter, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawKey := extractBearer(r)
		if rawKey == "" {
			writeMCPError(w, http.StatusUnauthorized, "缺少 Authorization: Bearer <MCP_API_KEY>")
			return
		}
		hash := HashKey(rawKey)
		key, err := resolver.LookupByHash(r.Context(), hash)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				writeMCPError(w, http.StatusUnauthorized, "MCP API Key 无效")
				return
			}
			if errors.Is(err, ErrMCPNotInitialized) {
				writeMCPError(w, http.StatusServiceUnavailable, err.Error())
				return
			}
			writeMCPError(w, http.StatusInternalServerError, "校验 MCP API Key 失败")
			return
		}
		if strings.HasPrefix(rawKey, "oap_") != (key.SSOUserID > 0) {
			writeMCPError(w, http.StatusUnauthorized, "MCP API Key 无效")
			return
		}
		if !key.Enabled {
			writeMCPError(w, http.StatusForbidden, "该 MCP API Key 已被禁用")
			return
		}
		ip := clientIPOf(r)
		if limiter != nil && !limiter.Allow(key.ID, key.RateLimitPerMin) {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				_ = resolver.InsertAudit(ctx, AuditLog{
					SSOUserID: key.SSOUserID,
					KeyID:     key.ID,
					KeyName:   key.Name,
					ToolName:  "http_request",
					Status:    "rate_limited",
					ErrorMsg:  "超过每分钟请求限流",
					ClientIP:  ip,
				})
			}()
			writeMCPError(w, http.StatusTooManyRequests, "请求频率超过该 MCP API Key 的每分钟限流")
			return
		}
		go func(id uint64, cip string) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			resolver.TouchUsage(ctx, id, cip)
		}(key.ID, ip)

		principal := KeyPrincipal{
			SSOUserID:        key.SSOUserID,
			DataScopes:       key.DataScopes,
			MaxLookbackDays:  auth.CloneIntPtr(key.MaxLookbackDays),
			AllGames:         key.AllGames || (key.SSOUserID == 0 && len(key.AllowedGameIDs) == 0),
			KeyID:            key.ID,
			KeyName:          key.Name,
			Role:             validateRole(key.Role),
			AllowedGameIDs:   key.AllowedGameIDs,
			AllowSemanticSQL: key.AllowSemanticSQL,
			RateLimitPerMin:  key.RateLimitPerMin,
			ClientIP:         ip,
		}
		next.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), principal)))
	})
}

func (p KeyPrincipal) principal() auth.Principal {
	a := auth.Principal{Subject: p.KeyName, AllowedGameIDs: p.AllowedGameIDs}
	if p.SSOUserID > 0 {
		a.User = &auth.User{Status: "active", SSOStatus: "normal", AllGames: p.AllGames, AllowedGameIDs: p.AllowedGameIDs, DataScopes: p.DataScopes, MaxLookbackDays: auth.CloneIntPtr(p.MaxLookbackDays)}
	}
	return a
}

func (p KeyPrincipal) allowsNode(game, region, group int64) bool {
	return p.CanAccessGame(game) && auth.ScopeFor(p.DataScopes, game).Allows(region, group)
}
