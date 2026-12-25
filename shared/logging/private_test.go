package logging

import (
	"crypto/x509"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestPrivateScrape(t *testing.T) {
	fixture := httptest.NewTLSServer(http.NotFoundHandler())
	defer fixture.Close()
	pair := fixture.TLS.Certificates[0]
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	for env, block := range map[string]*pem.Block{
		"MP_TLS_CERT": {Type: "CERTIFICATE", Bytes: pair.Certificate[0]},
		"MP_TLS_KEY":  {Type: "PRIVATE KEY", Bytes: key},
	} {
		file := filepath.Join(t.TempDir(), env)
		if err := os.WriteFile(file, pem.EncodeToMemory(block), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(env, file)
	}
	token := strings.Repeat("b", 64)
	t.Setenv("MP_METRICS_TOKEN", token)
	t.Setenv("MP_METRICS_ALLOW_IP", "127.0.0.1")
	t.Setenv("MP_METRICS_IP", "127.0.0.1")
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	app := &http.Server{Addr: "127.0.0.1:" + strconv.Itoa(port-10000),
		Handler: HTTPMetrics(Config{}, nil, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(201)
		}))}
	srv, err := StartPrivateMetrics(app)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	for path, code := range map[string]int{"/metrics": 404, "/api/service/events": 201} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		app.Handler.ServeHTTP(w, req)
		if w.Code != code {
			t.Fatal(path, w.Code)
		}
	}
	for _, tc := range []struct {
		method, path, key string
		status int
	}{
		{"GET", "/metrics", token, 200}, {"POST", "/metrics", token, 404},
		{"GET", "/metrics", "wrong", 404}, {"GET", "/api/service/events", token, 404},
	} {
		req, _ := http.NewRequest(tc.method, "https://"+srv.Addr+tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+tc.key)
		res, err := fixture.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != tc.status || (tc.status == 200 && !strings.Contains(string(body), "mp_http_duration_seconds_count")) {
			t.Fatal(tc.path, res.StatusCode, string(body))
		}
	}
}

func TestPrivatePeer(t *testing.T) {
	req := httptest.NewRequest("GET", "/metrics", nil)
	req.Header.Set("X-Forwarded-For", "10.0.0.1")
	req.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	privateRoute(netip.MustParseAddr("10.0.0.1"), "/metrics", "secret", nil).ServeHTTP(w, req)
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
	for _, addr := range []string{"0.0.0.0", "8.8.8.8", "::"} {
		if privateIPv4(netip.MustParseAddr(addr)) {
			t.Fatal(addr)
		}
	}
}
