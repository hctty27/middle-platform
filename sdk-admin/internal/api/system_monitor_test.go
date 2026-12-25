package api

import (
	"encoding/pem"
	"os"
	"path/filepath"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMonitorFixedQueryAndSanitizedResponse(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.URL.Query().Get("query") != dashboardNow { t.Error("custom query reached Prometheus") }
		_,_ = w.Write([]byte(`{"status":"success","data":{"result":[{"metric":{"__name__":"up","private":"sensitive"},"value":[1,"1"]}]}}`))
	}))
	defer s.Close()
	t.Setenv("MP_PROMETHEUS_URL",s.URL)
	w := httptest.NewRecorder()
	systemMonitor(w,httptest.NewRequest("GET","/?view=now&query=custom",nil))
	if w.Code != 200 || strings.Contains(w.Body.String(),"sensitive") { t.Fatal(w.Body.String()) }
	w = httptest.NewRecorder()
	systemMonitor(w,httptest.NewRequest("GET","/?view=custom",nil))
	if w.Code != 400 { t.Fatal(w.Code) }
	w = httptest.NewRecorder()
	Router(nil,strings.Repeat("a",32)).ServeHTTP(w,httptest.NewRequest("GET","/api/sdk/admin/system/monitor",nil))
	if w.Code == 200 { t.Fatal("unsigned request accepted") }
}

func TestPrivateDashboardRead(t *testing.T) {
	token := strings.Repeat("d", 64)
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != dashboardPath || r.URL.RawQuery != "view=trend" || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("unexpected dashboard request")
		}
		_, _ = w.Write([]byte(`{"code":0,"data":[]}`))
	}))
	defer upstream.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw})
	if err := os.WriteFile(ca, cert, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MP_DASHBOARD_CA", ca)
	t.Setenv("MP_DASHBOARD_REMOTE", strings.TrimPrefix(upstream.URL, "https://"))
	t.Setenv("MP_DASHBOARD_TOKEN", token)
	t.Setenv("MP_METRICS_TOKEN", token)
	if _, err := StartDashboard(); err == nil {
		t.Fatal("shared token accepted")
	}
	t.Setenv("MP_METRICS_TOKEN", strings.Repeat("m", 64))
	if _, err := StartDashboard(); err != nil {
		t.Fatal(err)
	}
	for path, code := range map[string]int{"/?view=trend&query=evil": 200, "/?view=custom": 400} {
		w := httptest.NewRecorder()
		systemMonitor(w, httptest.NewRequest("GET", path, nil))
		if w.Code != code {
			t.Fatal(w.Code)
		}
	}
}
