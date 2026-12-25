package api

import (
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
