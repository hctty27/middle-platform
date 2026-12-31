package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"hitall.com/middle-platform/analytics-service/internal/settings"
	"hitall.com/middle-platform/shared/signature"
)

const (
	publicPath  = "/api/analytics/auth/sso/"
	apiPath     = "/api/analytics/v1/"
	sessionName = "analytics_session"
	stateName   = "analytics_state"
)

type sessionStore interface {
	Login(context.Context, Profile, []byte, []byte, []byte) error
	Session(context.Context, []byte) (User, error)
	Logout(context.Context, []byte, User) error
	Ban(context.Context, Event) error
}

type SSO struct {
	cfg    settings.SSO
	store  sessionStore
	client *http.Client
	nonces signature.NonceStore
}

func NewSSO(cfg settings.SSO, store sessionStore) *SSO {
	return &SSO{cfg: cfg, store: store, client: &http.Client{
		Timeout:       cfg.RequestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nonces: signature.NewNonceGuard(10000)}
}

func (a *SSO) Mode() string { return "sso" }

func cookie(w http.ResponseWriter, name, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, MaxAge: age, Path: "/api/analytics/", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
}

func readCookie(r *http.Request, name string) string {
	c, err := r.Cookie(name)
	if err != nil || len(c.Value) != 64 {
		return ""
	}
	return c.Value
}

func (a *SSO) login(w http.ResponseWriter, r *http.Request) {
	target := a.cfg.LoginURL
	if target == "" {
		target = a.cfg.BaseURL
	}
	if strings.Contains(target, "{STATE}") {
		state := randomToken(32)
		cookie(w, stateName, state, 300)
		target = strings.ReplaceAll(target, "{STATE}", state)
	}
	http.Redirect(w, r, target, http.StatusFound)
}

func (a *SSO) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ticket := q.Get("tk")
	state := q.Get("state")
	invalidState := q.Has("state") && (!strings.Contains(a.cfg.LoginURL, "{STATE}") || len(q["state"]) != 1 || state == "" || state != readCookie(r, stateName))
	if r.Method != http.MethodGet || len(q["tk"]) != 1 || strings.TrimSpace(ticket) == "" || len(ticket) > 2048 || invalidState {
		http.Redirect(w, r, "/analytics/?sso=failed", http.StatusSeeOther)
		return
	}
	cookie(w, stateName, "", -1)
	profile, err := a.exchange(r.Context(), ticket)
	if err != nil {
		http.Redirect(w, r, "/analytics/?sso=failed", http.StatusSeeOther)
		return
	}
	a.finish(w, r, profile, digest(ticket))
}

func (a *SSO) finish(w http.ResponseWriter, r *http.Request, p Profile, ticketHash []byte) {
	var oldHash []byte
	if old := readCookie(r, sessionName); old != "" {
		oldHash = digest(old)
	}
	token := randomToken(32)
	err := a.store.Login(r.Context(), p, digest(token), ticketHash, oldHash)
	if err != nil {
		target := "/analytics/?sso=failed"
		if errors.Is(err, ErrExpired) {
			target = "/analytics/?sso=expired"
		} else if errors.Is(err, ErrDenied) {
			target = "/analytics/?sso=denied"
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	cookie(w, sessionName, token, int(a.cfg.Expire.Seconds()))
	http.Redirect(w, r, "/analytics/", http.StatusSeeOther)
}

func sameOrigin(r *http.Request) bool {
	return r.Host != "" && r.Header.Get("Origin") == "https://"+r.Host
}

func authError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": status, "message": msg})
}

func (a *SSO) Logout(w http.ResponseWriter, r *http.Request) {
	p, _ := FromContext(r.Context())
	if err := a.store.Logout(r.Context(), digest(readCookie(r, sessionName)), *p.User); err != nil {
		authError(w, 503, "退出失败，请重试")
		return
	}
	cookie(w, sessionName, "", -1)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write([]byte(`{"code":0,"message":"ok"}`))
}

func (a *SSO) Middleware(next http.Handler, protectedPrefixes []string) http.Handler {
	public := http.NewServeMux()
	public.HandleFunc("GET "+publicPath+"login", a.login)
	public.HandleFunc("GET "+publicPath+"callback", a.callback)
	public.HandleFunc("POST "+publicPath+"webhook", a.webhook)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if strings.HasPrefix(path, publicPath) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			public.ServeHTTP(w, r)
			return
		}
		for _, prefix := range protectedPrefixes {
			if path == prefix || strings.HasPrefix(path, prefix+"/") {
				a.authorize(w, r, next)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (a *SSO) authorize(w http.ResponseWriter, r *http.Request, next http.Handler) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "GET" && r.Method != "HEAD" && (!sameOrigin(r) || r.Header.Get("X-Analytics-Request") != "1") {
		authError(w, 403, "请求来源无效")
		return
	}
	token := readCookie(r, sessionName)
	if token == "" {
		authError(w, 401, "请先登录")
		return
	}
	u, err := a.store.Session(r.Context(), digest(token))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		authError(w, 401, "登录已失效，请重新登录")
		return
	case errors.Is(err, ErrExpired):
		authError(w, 403, ErrExpired.Error())
		return
	case errors.Is(err, ErrDenied):
		authError(w, 403, ErrDenied.Error())
		return
	case err != nil:
		authError(w, 503, "会话服务暂不可用")
		return
	}
	path := strings.TrimPrefix(r.URL.Path, apiPath)
	if path != "auth/me" && r.Header.Get("X-Analytics-User") != strconv.FormatInt(u.SSOUserID, 10) {
		authError(w, 401, "登录账号已变化，请刷新页面")
		return
	}
	if path != "auth/me" && path != "auth/logout" && !canAccessRoute(u, r.Method, path) {
		authError(w, 403, "没有此功能的访问权限")
		return
	}
	next.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), u.principal())))
}

func canAccessRoute(u User, method, path string) bool {
	if (method == "GET" || method == "HEAD") && path == "meta/filters" {
		return u.Can("dashboard.read") || u.Can("monitor.read") || u.Can("chat.read") || u.Can("users.manage")
	}
	return u.Can(requiredPermission(method, path))
}

func requiredPermission(method, path string) string {
	if path == "meta/schema-guide" || (method == "GET" && path == "mcp/me/audit") || (method == "POST" && (path == "mcp/me" || path == "mcp/me/reset")) {
		return "dashboard.read"
	}
	group, _, _ := strings.Cut(path, "/")
	read := method == "GET" || method == "HEAD"
	switch group {
	case "users", "auth", "ingest":
		return "users.manage"
	case "mcp":
		if path == "mcp/audit" && read {
			return "mcp.manage"
		}
	case "monitor":
		if path == "monitor/recipients/check-mobiles" {
			return "users.manage"
		}
		if path == "monitor/recipients" && read {
			return "monitor.manage"
		}
		if read {
			return "monitor.read"
		}
		return "monitor.manage"
	case "export":
		if path == "export/csv" {
			return "report.export"
		}
		return "raw.export"
	case "chat":
		if read {
			return "chat.read"
		}
	case "meta", "realtime", "overview", "retention", "revenue", "ltv", "behavior":
		if read {
			return "dashboard.read"
		}
	}
	return ""
}
