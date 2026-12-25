package logging

import (
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

// StartPrivateMetrics moves the scrape endpoint off the application listener.
// The original handler still owns the single shared set of request counters.
func StartPrivateMetrics(app *http.Server) (*http.Server, error) {
	ip := os.Getenv("MP_METRICS_IP")
	if ip == "" {
		return nil, nil
	}
	_, p, err := net.SplitHostPort(app.Addr)
	port, parseErr := strconv.Atoi(p)
	if err != nil || parseErr != nil || port < 1 || port > 55535 {
		return nil, errors.New("独立监控需要有效的业务端口 (1-55535)")
	}
	original := app.Handler
	addr := net.JoinHostPort(ip, strconv.Itoa(port+10000))
	server, err := StartPrivateHTTPS(addr, os.Getenv("MP_METRICS_ALLOW_IP"),
		"/metrics", strings.TrimSpace(os.Getenv("MP_METRICS_TOKEN")), original)
	if err != nil {
		return nil, err
	}
	app.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/metrics" {
			http.NotFound(w, r)
			return
		}
		original.ServeHTTP(w, r)
	})
	return server, nil
}

func privateIPv4(ip netip.Addr) bool {
	return ip.Is4() && (ip.IsPrivate() || ip.IsLoopback())
}

// StartPrivateHTTPS allows a single route and a single TCP peer. Never trust
// forwarded headers. Validate credentials, certificate and bind before serving.
func StartPrivateHTTPS(addr, peer, path, token string, next http.Handler) (*http.Server, error) {
	local, err := netip.ParseAddrPort(addr)
	allowed, peerErr := netip.ParseAddr(peer)
	if err != nil || !privateIPv4(local.Addr()) || local.Port() == 0 ||
		peerErr != nil || !privateIPv4(allowed) || len(token) < 32 {
		return nil, errors.New("监控监听需要明确的内网 IPv4、允许来源和至少 32 字节的令牌")
	}
	pair, err := tls.LoadX509KeyPair(os.Getenv("MP_TLS_CERT"), os.Getenv("MP_TLS_KEY"))
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || leaf.VerifyHostname(local.Addr().String()) != nil ||
		time.Now().Before(leaf.NotBefore) || time.Now().After(leaf.NotAfter) {
		return nil, errors.New("监控证书未生效、过期或缺少监听 IP 的 SAN")
	}
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		return nil, err
	}
	srv := &http.Server{
		Addr: addr, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: 8 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192,
		Handler: privateRoute(allowed, path, token, next),
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pair}},
	}
	go func() {
		if err := srv.ServeTLS(ln, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("内网监控监听异常", "address", addr, "error", err)
		}
	}()
	return srv, nil
}

func privateRoute(peer netip.Addr, path, token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remote, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || remote.Addr() != peer || r.Method != http.MethodGet || r.URL.Path != path ||
			subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
