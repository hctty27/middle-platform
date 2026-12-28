// Package auth 处理运营分析的 HMAC 或 SSO 会话认证及授权。
package auth

import (
	"context"
	"net/http"

	"hitall.com/middle-platform/shared/signature"
)

type ctxKey struct{}

type Principal struct {
	User           *User
	Subject        string
	DisplayName    string
	Roles          []string
	AllowedGameIDs []int64
}

func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

func FromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(ctxKey{}).(Principal)
	return p, ok
}

// Authenticator 抽象 HTTP 鉴权中间件。
type Authenticator interface {
	Mode() string
	Middleware(next http.Handler, protectedPrefixes []string) http.Handler
}

// HMACAuthenticator 复用中台现有 HITALK-HMAC-SHA256 签名校验。
type HMACAuthenticator struct {
	secret string
}

func NewHMAC(secret string) *HMACAuthenticator {
	return &HMACAuthenticator{secret: secret}
}

func (a *HMACAuthenticator) Mode() string { return "hmac" }

func (a *HMACAuthenticator) Middleware(next http.Handler, protectedPrefixes []string) http.Handler {
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := WithPrincipal(r.Context(), Principal{
			Subject:     "middle-platform-admin",
			DisplayName: "Admin (HMAC)",
			Roles:       []string{"admin"},
		})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
	return signature.RequestHMACMiddleware(wrapped, protectedPrefixes, a.secret)
}
