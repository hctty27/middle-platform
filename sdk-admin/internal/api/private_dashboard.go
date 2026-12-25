package api

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"

	"hitall.com/middle-platform/shared/logging"
)

const dashboardPath = "/internal/dashboard"

// StartDashboard serves only the existing fixed views, never arbitrary PromQL.
// The remote admin still authenticates the browser through its signed route.
func StartDashboard() (*http.Server, error) {
	listen, remote := os.Getenv("MP_DASHBOARD_LISTEN"), os.Getenv("MP_DASHBOARD_REMOTE")
	if listen == "" && remote == "" {
		return nil, nil
	}
	token := strings.TrimSpace(os.Getenv("MP_DASHBOARD_TOKEN"))
	if len(token) < 32 || token == strings.TrimSpace(os.Getenv("MP_METRICS_TOKEN")) {
		return nil, errors.New("MP_DASHBOARD_TOKEN 需独立生成且至少 32 字节")
	}
	if remote != "" {
		if listen != "" {
			return nil, errors.New("不能同时开启远端看板和本机看板监听")
		}
		_, err := dashboardClient(remote)
		return nil, err
	}
	if os.Getenv("MP_PROMETHEUS_URL") != "http://127.0.0.1:9090" {
		return nil, errors.New("共享看板需要本机 Prometheus http://127.0.0.1:9090")
	}
	return logging.StartPrivateHTTPS(listen, os.Getenv("MP_DASHBOARD_ALLOW_IP"),
		dashboardPath, token, http.HandlerFunc(localDashboard))
}

func dashboardClient(remote string) (*http.Client, error) {
	addr, err := netip.ParseAddrPort(remote)
	if err != nil || !addr.Addr().Is4() || !(addr.Addr().IsPrivate() || addr.Addr().IsLoopback()) || addr.Port() == 0 {
		return nil, errors.New("MP_DASHBOARD_REMOTE 需要内网 IPv4:端口")
	}
	pem, err := os.ReadFile(os.Getenv("MP_DASHBOARD_CA"))
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return nil, errors.New("无效看板 CA")
	}
	return &http.Client{
		Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{
			RootCAs: roots, MinVersion: tls.VersionTLS12,
		}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

func readRemoteDashboard(w http.ResponseWriter, r *http.Request) {
	view := r.URL.Query().Get("view")
	switch view {
	case "", "now", "trend", "alerts":
	default:
		writeJSON(w, 400, response{Code: 400, Message: "未知监控视图"})
		return
	}
	fail := func() { writeJSON(w, 502, response{Code: 502, Message: "内网监控看板暂不可用"}) }
	remote := os.Getenv("MP_DASHBOARD_REMOTE")
	client, err := dashboardClient(remote)
	if err != nil {
		fail()
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	endpoint := "https://" + remote + dashboardPath + "?view=" + url.QueryEscape(view)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		fail()
		return
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(os.Getenv("MP_DASHBOARD_TOKEN")))
	res, err := client.Do(req)
	if err != nil {
		fail()
		return
	}
	defer res.Body.Close()
	const max = 8 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil || res.StatusCode != 200 || len(raw) > max || !json.Valid(raw) {
		fail()
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(raw)
}
