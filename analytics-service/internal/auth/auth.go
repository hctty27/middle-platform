// Package auth 提供双模式鉴权骨架：当前使用中台 HMAC，预留公司 SSO JWT + RBAC。
package auth

import (
	"context"
	"net/http"

	"hitall.com/middle-platform/shared/signature"
)

type ctxKey struct{}

// Principal 描述已认证调用者身份，供后续 SSO + RBAC 统一消费。
type Principal struct {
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

// SSOJWTAuthenticator 为阶段 5 接入公司 SSO JWT 预留占位实现。
type SSOJWTAuthenticator struct{}

func NewSSOJWT() *SSOJWTAuthenticator { return &SSOJWTAuthenticator{} }

func (a *SSOJWTAuthenticator) Mode() string { return "sso_jwt" }

func (a *SSOJWTAuthenticator) Middleware(next http.Handler, protectedPrefixes []string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, p := range protectedPrefixes {
			if p != "" && (r.URL.Path == p || len(r.URL.Path) > len(p) && r.URL.Path[:len(p)+1] == p+"/") {
				http.Error(w, "SSO JWT 鉴权尚未接入（预留阶段 5）", http.StatusNotImplemented)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
