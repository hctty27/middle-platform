package logging

import (
	"crypto/subtle"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"runtime/metrics"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Fixed route groups prevent IDs, query strings and arbitrary request paths from
// becoming labels. Timings share the response writer used by access logging.
var routeGroups = []string{
	"/api/core/config","/api/core/orders","/api/core/pay/notify",
	"/api/service/events/server","/api/service/events","/api/service/user/check",
	"/api/service/subscribe","/api/service/role/query","/api/service/server/query",
	"/api/service/role/control","/api/service/ad/reward","/api/config/admin",
	"/api/config/sync","/api/access","/api/sdk/admin","/api/analytics/v1/ai",
	"/api/analytics/v1","/internal/config/callback",
}

var latencyLimits = [...]float64{.001,.005,.01,.025,.05,.1,.25,.5,1,2.5,5,10,30}

type routeMetrics struct {
	total, failures, micros atomic.Uint64
	buckets [len(latencyLimits)]atomic.Uint64
}

type httpMetrics struct {
	started time.Time
	routes sync.Map
	db *sql.DB
	extra func() map[string]float64
}

func (m *httpMetrics) observe(path string, status int, elapsed time.Duration) {
	if strings.HasPrefix(path,"/health/") { return }
	name := "other"
	for _, prefix := range routeGroups {
		if path == prefix || strings.HasPrefix(path,prefix+"/") { name = prefix; break }
	}
	value,ok := m.routes.Load(name)
	if !ok { value,_ = m.routes.LoadOrStore(name,new(routeMetrics)) }
	row := value.(*routeMetrics)
	row.total.Add(1)
	if status >= 500 { row.failures.Add(1) }
	row.micros.Add(uint64(elapsed.Microseconds()))
	for i, threshold := range latencyLimits {
		if elapsed.Seconds() <= threshold { row.buckets[i].Add(1); break }
	}
}

// HTTPMetrics keeps the endpoint disabled unless a scrape token is configured.
func HTTPMetrics(c Config, db *sql.DB, extra func() map[string]float64, next http.Handler) http.Handler {
	token := strings.TrimSpace(os.Getenv("MP_METRICS_TOKEN"))
	if len(token) < 32 { return HTTP(c,next) }
	m := &httpMetrics{started:time.Now(),db:db,extra:extra}
	h := httpLogged(c,next,m)
	return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.URL.Path != "/metrics" { h.ServeHTTP(w,r); return }
		if r.Method != http.MethodGet || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")),[]byte("Bearer "+token)) != 1 {
			http.NotFound(w,r)
			return
		}
		w.Header().Set("Content-Type","text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("Cache-Control","no-store")
		m.write(w)
	})
}

func (m *httpMetrics) write(w http.ResponseWriter) {
	var buf strings.Builder
	fmt.Fprintf(&buf,"mp_uptime_seconds %.3f\nmp_goroutines %d\n",time.Since(m.started).Seconds(),runtime.NumGoroutine())
	if cpu,ok := cpuSeconds(); ok { fmt.Fprintf(&buf,"mp_cpu_seconds_total %f\n",cpu) }
	samples := []metrics.Sample{{Name:"/memory/classes/heap/objects:bytes"},{Name:"/gc/cycles/total:gc-cycles"}}
	metrics.Read(samples)
	fmt.Fprintf(&buf,"mp_heap_bytes %d\nmp_gc_total %d\n",samples[0].Value.Uint64(),samples[1].Value.Uint64())
	if m.db != nil {
		d := m.db.Stats()
		fmt.Fprintf(&buf,"mp_db_in_use %d\nmp_db_open %d\nmp_db_max %d\nmp_db_wait_total %d\n",d.InUse,d.OpenConnections,d.MaxOpenConnections,d.WaitCount)
	}
	fmt.Fprintln(&buf,"# TYPE mp_http_duration_seconds histogram")
	m.routes.Range(func(k,v any) bool {
		t := v.(*routeMetrics)
		var cumulative uint64
		for i, limit := range latencyLimits {
			cumulative += t.buckets[i].Load()
			fmt.Fprintf(&buf,"mp_http_duration_seconds_bucket{route=%q,le=%q} %d\n",k,strconv.FormatFloat(limit,'g',-1,64),cumulative)
		}
		total := t.total.Load()
		fmt.Fprintf(&buf,"mp_http_duration_seconds_bucket{route=%q,le=\"+Inf\"} %d\n",k,total)
		fmt.Fprintf(&buf,"mp_http_duration_seconds_count{route=%q} %d\n",k,total)
		fmt.Fprintf(&buf,"mp_http_duration_seconds_sum{route=%q} %f\n",k,float64(t.micros.Load())/1e6)
		fmt.Fprintf(&buf,"mp_http_5xx_total{route=%q} %d\n",k,t.failures.Load())
		return true
	})
	if m.extra != nil {
		for key,value := range m.extra() { fmt.Fprintf(&buf,"mp_%s %g\n",key,value) }
	}
	_,_ = w.Write([]byte(buf.String()))
}
