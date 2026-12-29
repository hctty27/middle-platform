package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/settings"
	"hitall.com/middle-platform/shared/signature"
)

const (
	publicPath  = "/api/analytics/auth/sso/"
	apiPath     = "/api/analytics/v1/"
	sessionName = "analytics_session"
	stateName   = "analytics_state"
	confirmName = "analytics_confirm"
)

type sessionStore interface {
	Login(context.Context, Profile, []byte, []byte, []byte) error
	Session(context.Context, []byte) (User, error)
	Logout(context.Context, []byte, User) error
	Ban(context.Context, Event) error
}

type SSO struct {
	cfg     settings.SSO
	store   sessionStore
	client  *http.Client
	nonces  signature.NonceStore
	mu      sync.Mutex
	pending map[string]confirmation
}

type confirmation struct {
	Profile    Profile
	TicketHash []byte
	Challenge  string
	Expires    time.Time
}

func NewSSO(cfg settings.SSO, store sessionStore) *SSO {
	return &SSO{cfg: cfg, store: store, client: &http.Client{
		Timeout:       cfg.RequestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nonces: signature.NewNonceGuard(10000), pending: make(map[string]confirmation)}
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
	if state != "" {
		a.finish(w, r, profile, digest(ticket))
		return
	}
	// 门户直达没有 state，先在本机短暂保留已验证身份。确认前不切换浏览器的登录账号。
	key := randomToken(32)
	a.mu.Lock()
	for k, v := range a.pending {
		if time.Now().After(v.Expires) {
			delete(a.pending, k)
		}
	}
	if len(a.pending) >= 1024 {
		a.mu.Unlock()
		http.Error(w, "请稍后再试", http.StatusServiceUnavailable)
		return
	}
	a.pending[key] = confirmation{profile, digest(ticket), randomToken(32), time.Now().Add(2 * time.Minute)}
	a.mu.Unlock()
	cookie(w, confirmName, key, 120)
	http.Redirect(w, r, publicPath+"confirm", http.StatusSeeOther)
}

var confirmPage = template.Must(template.New("confirm").Parse(`<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>确认登录 · 运营分析</title>
<style>
body{margin:0;display:grid;place-items:center;min-height:100vh;background:#f2f5fa;color:#152943;font:14px/1.65 system-ui}
main{width:min(440px,90vw);background:white;border:1px solid #dfe6f1;border-left:3px solid #245cf5;border-radius:10px}
h1{margin:0;padding:14px 18px;border-bottom:1px solid #dfe6f1;font-size:16px}p,form{margin:16px 18px;overflow-wrap:anywhere}
button{background:#245cf5;color:white;border:0;border-radius:6px;padding:6px 16px;font:inherit;cursor:pointer}a{margin-left:16px;color:#155bbb}
</style><main><h1>登录运营分析工作台</h1><p>请确认这是你的公司账号：<br><strong>{{.Profile.Name}}</strong>（{{.Profile.Username}}）</p>
<form method="post"><input type="hidden" name="challenge" value="{{.Challenge}}"><button type="submit">确认登录</button><a href="/api/analytics/auth/sso/login">换个账号</a></form></main></html>`))

func (a *SSO) confirm(w http.ResponseWriter, r *http.Request) {
	key := readCookie(r, confirmName)
	post := r.Method == http.MethodPost
	if post {
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		if !sameOrigin(r) || r.ParseForm() != nil {
			http.Error(w, "请求来源无效", http.StatusForbidden)
			return
		}
	}
	a.mu.Lock()
	c, ok := a.pending[key]
	if ok && post && c.Challenge == r.PostForm.Get("challenge") {
		delete(a.pending, key)
	} else if post {
		ok = false
	}
	a.mu.Unlock()
	if !ok || time.Now().After(c.Expires) {
		http.Redirect(w, r, "/analytics/?sso=failed", http.StatusSeeOther)
		return
	}
	if post {
		cookie(w, confirmName, "", -1)
		a.finish(w, r, c.Profile, c.TicketHash)
		return
	}
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	// 确认表单需保留同源 Origin，回调 URL 本身仍不发送 Referer。
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = confirmPage.Execute(w, c)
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
		if errors.Is(err, ErrDenied) {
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
	public.HandleFunc("GET "+publicPath+"confirm", a.confirm)
	public.HandleFunc("POST "+publicPath+"confirm", a.confirm)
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
	if path != "auth/me" && path != "auth/logout" && !u.Can(requiredPermission(r.Method, path)) {
		authError(w, 403, "没有此功能的访问权限")
		return
	}
	next.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), u.principal())))
}

func requiredPermission(method, path string) string {
	if path == "meta/schema-guide" || (method == "POST" && (path == "mcp/me" || path == "mcp/me/reset")) {
		return "dashboard.read"
	}
	group, _, _ := strings.Cut(path, "/")
	read := method == "GET" || method == "HEAD"
	switch group {
	case "users", "auth", "ingest":
		return "users.manage"
	case "mcp":
		if read || method == "DELETE" {
			return "mcp.manage"
		}
	case "monitor":
		if path == "monitor/channels" && read {
			return "monitor.manage"
		}
		if strings.HasPrefix(path, "monitor/channels") {
			return "channels.manage"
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
	case "ai":
		if path == "ai/status" {
			return "dashboard.read"
		}
		return "ai.use"
	case "workspace":
		if strings.HasPrefix(path, "workspace/sessions") {
			return "ai.use"
		}
		return "dashboard.read"
	case "meta", "realtime", "overview", "retention", "revenue", "ltv", "behavior":
		if read {
			return "dashboard.read"
		}
	}
	return ""
}
