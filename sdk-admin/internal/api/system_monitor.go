package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// The client selects a fixed dashboard only. Never accept a URL, PromQL or an
// arbitrary time range from a browser, or proxy upstream error bodies/headers.
const dashboardNow = `{__name__=~"mp_dashboard_.*"} or {job="middle-platform",__name__=~"up|mp_(uptime_seconds|goroutines|heap_bytes|gc_total|db_.*|wal_.*|events_.*|memory_queue_depth|ingest_.*|nats_.*|order_.*)"} or up{job="mp-infra"} or ALERTS{alertname=~"MP.*",alertstate="firing"}`
const dashboardTrend = `{__name__=~"mp_dashboard_(traffic|ingest|published|accepted|backlog)"}`
const dashboardAlerts = `ALERTS{alertname=~"MP.*",alertstate="firing"}`

func systemMonitor(w http.ResponseWriter, r *http.Request) {
	if os.Getenv("MP_DASHBOARD_REMOTE") != "" {
		readRemoteDashboard(w, r)
		return
	}
	localDashboard(w, r)
}

func localDashboard(w http.ResponseWriter, r *http.Request) {
	base,err := url.Parse(strings.TrimRight(os.Getenv("MP_PROMETHEUS_URL"),"/"))
	if err != nil || base.Host == "" || (base.Scheme != "http" && base.Scheme != "https") ||
		base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		writeJSON(w,503,response{Code:503,Message:"系统监控未配置，请设置 MP_PROMETHEUS_URL"})
		return
	}
	q := url.Values{"timeout":{"3s"},"limit":{"1500"}}
	now := time.Now().Unix()
	switch r.URL.Query().Get("view") {
	case "", "now":
		base.Path += "/api/v1/query"
		q.Set("query",dashboardNow)
	case "trend","alerts":
		base.Path += "/api/v1/query_range"
		q.Set("query",dashboardTrend)
		q.Set("start",strconv.FormatInt(now-3600,10))
		q.Set("step","60")
		if r.URL.Query().Get("view") == "alerts" {
			q.Set("query",dashboardAlerts)
			q.Set("start",strconv.FormatInt(now-86400,10))
			q.Set("step","60")
		}
		q.Set("end",strconv.FormatInt(now,10))
	default:
		writeJSON(w,400,response{Code:400,Message:"未知监控视图"})
		return
	}
	base.RawQuery = q.Encode()
	ctx,cancel := context.WithTimeout(r.Context(),4*time.Second)
	defer cancel()
	fail := func(){ writeJSON(w,502,response{Code:502,Message:"监控数据暂不可用，请检查 Prometheus 和规则配置"}) }
	req,err := http.NewRequestWithContext(ctx,http.MethodGet,base.String(),nil)
	if err != nil { fail(); return }
	if token := os.Getenv("MP_PROMETHEUS_TOKEN"); token != "" { req.Header.Set("Authorization","Bearer "+token) }
	client := http.Client{CheckRedirect:func(*http.Request,[]*http.Request)error{return http.ErrUseLastResponse}}
	res,err := client.Do(req)
	if err != nil { fail(); return }
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK { fail(); return }
	const max = 4<<20
	raw,err := io.ReadAll(io.LimitReader(res.Body,max+1))
	var result struct {
		Status string `json:"status"`
		Data struct { Result []struct {
			Metric map[string]string `json:"metric"`
			Value []any `json:"value,omitempty"`
			Values [][]any `json:"values,omitempty"`
		} `json:"result"` } `json:"data"`
	}
	if err != nil || len(raw)>max || json.Unmarshal(raw,&result)!=nil || result.Status!="success" || result.Data.Result==nil {
		fail()
		return
	}
	for _, row := range result.Data.Result {
		for key := range row.Metric {
			switch key {
			case "__name__","instance","service","route","alertname","severity","job":
			default: delete(row.Metric,key)
			}
		}
	}
	w.Header().Set("Cache-Control","no-store")
	writeJSON(w,200,response{Data:result.Data.Result})
}
