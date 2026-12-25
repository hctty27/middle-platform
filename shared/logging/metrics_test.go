package logging

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPrivateMetricsAndRouteCardinality(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	t.Setenv("MP_METRICS_TOKEN",token)
	handler := HTTPMetrics(Config{},nil,nil,http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){w.WriteHeader(503)}))
	call := func(path,key string)*httptest.ResponseRecorder{
		req := httptest.NewRequest("GET",path,nil)
		req.Header.Set("Authorization","Bearer "+key)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w,req)
		return w
	}
	if call("/metrics","").Code != 404 { t.Fatal("unauthorized scrape") }
	call("/api/core/config/prod/privateId?key=secret","")
	body := call("/metrics",token).Body.String()
	if strings.Contains(body,"privateId") || strings.Contains(body,"secret") ||
		!strings.Contains(body,`mp_http_5xx_total{route="/api/core/config"} 1`) { t.Fatal(body) }
}
