package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/ingest"
	"hitall.com/middle-platform/analytics-service/internal/query"
	"hitall.com/middle-platform/analytics-service/internal/settings"
	"hitall.com/middle-platform/shared/signature"
)

type fixedGameAuth struct {
	allowed []int64
}

func (f fixedGameAuth) Mode() string { return "test" }
func (f fixedGameAuth) Middleware(next http.Handler, _ []string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := auth.WithPrincipal(r.Context(), auth.Principal{
			Subject:        "test-user",
			AllowedGameIDs: f.allowed,
		})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func signReq(t *testing.T, secret, rawURL, nonce string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, rawURL, nil)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	parsedQuery, _ := url.ParseQuery(req.URL.RawQuery)
	req.Header.Set("X-Timestamp", ts)
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Signature", signature.SignHMACRequest(secret, req.Method, req.URL.EscapedPath(), parsedQuery.Encode(), ts, nonce, nil))
	return req
}

func TestIngestStatusEndpoint(t *testing.T) {
	secret := "0123456789abcdef0123456789abcdef"
	h := Router(auth.NewHMAC(secret), StatusProvider{
		AuthMode:  "hmac",
		NATSCons:  ingest.NewNATSConsumer(settings.NATS{Enabled: false, SubjectPrefix: "sdk.ops.analytics"}, nil),
		OrderSync: ingest.NewOrderSyncer(nil, nil, nil, settings.OrderSync{Enabled: true}),
	})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/analytics/v1/ingest/status", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unsigned status = %d, want 401", rec.Code)
	}

	req := signReq(t, secret, "/api/analytics/v1/ingest/status", "fedcba9876543210")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("signed status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var resp apiResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid json response: %v", err)
	}
	if resp.Code != 0 {
		t.Fatalf("resp.Code = %d, want 0", resp.Code)
	}
}

func TestMetaMetricsAndValidationEndpoints(t *testing.T) {
	secret := "0123456789abcdef0123456789abcdef"
	h := Router(auth.NewHMAC(secret), StatusProvider{
		AuthMode: "hmac",
		Query:    query.NewService(nil, nil),
	})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/analytics/v1/meta/metrics", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unsigned metrics status = %d, want 401", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, signReq(t, secret, "/api/analytics/v1/meta/metrics", "0000000000000001"))
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var body struct {
		Code int `json:"code"`
		Data struct {
			Metrics  []query.MetricDefinition `json:"metrics"`
			Timezone string                   `json:"timezone"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode metrics failed: %v", err)
	}
	if len(body.Data.Metrics) != 53 || body.Data.Timezone != "Asia/Shanghai" {
		t.Fatalf("unexpected metrics payload: count=%d tz=%s", len(body.Data.Metrics), body.Data.Timezone)
	}

	badURLs := []string{
		"/api/analytics/v1/realtime/overview",
		"/api/analytics/v1/realtime/trend?game_id=1&date=2026-13-01",
		"/api/analytics/v1/overview/daily?game_id=1&start_date=2026-12-22&end_date=2026-12-01",
		"/api/analytics/v1/overview/summary?game_id=bad",
		"/api/analytics/v1/overview/daily?game_id=1&entity_type=device_id",
		"/api/analytics/v1/ltv/cohort?game_id=1&entity_type=bad",
		"/api/analytics/v1/ltv/pay-buckets?game_id=1&cohort_type=invalid",
	}
	for i, u := range badURLs {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, signReq(t, secret, u, fmt.Sprintf("00000000000000a%d", i)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400 (body=%s)", u, rec.Code, rec.Body.String())
		}
	}

	hRBAC := Router(fixedGameAuth{allowed: []int64{10}}, StatusProvider{
		AuthMode: "test",
		Query:    query.NewService(nil, nil),
	})
	rec = httptest.NewRecorder()
	hRBAC.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/analytics/v1/overview/daily?game_id=99", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("RBAC status = %d, want 403 (body=%s)", rec.Code, rec.Body.String())
	}
}

func TestPhase3RoutesValidationAndAuth(t *testing.T) {
	secret := "0123456789abcdef0123456789abcdef"
	h := Router(auth.NewHMAC(secret), StatusProvider{
		AuthMode: "hmac",
		Query:    query.NewService(nil, nil),
	})

	routes := []string{
		"/api/analytics/v1/retention/cohort?game_id=1",
		"/api/analytics/v1/ltv/cohort?game_id=1",
		"/api/analytics/v1/revenue/channels?game_id=1",
		"/api/analytics/v1/revenue/tiers?game_id=1",
		"/api/analytics/v1/revenue/monthly?game_id=1",
	}
	for _, u := range routes {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, u, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unsigned %s status = %d, want 401", u, rec.Code)
		}
	}

	badURLs := []string{
		"/api/analytics/v1/retention/cohort?game_id=1&cohort_type=invalid",
		"/api/analytics/v1/ltv/cohort?game_id=1&cohort_type=bad",
		"/api/analytics/v1/revenue/channels",
		"/api/analytics/v1/revenue/tiers?game_id=1&mode=vip",
		"/api/analytics/v1/revenue/monthly?game_id=1&months=99",
		"/api/analytics/v1/revenue/monthly?game_id=1&start_month=2026-12&end_month=2026-01",
	}
	for i, u := range badURLs {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, signReq(t, secret, u, fmt.Sprintf("00000000000000b%d", i)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400 (body=%s)", u, rec.Code, rec.Body.String())
		}
	}

	hNil := Router(auth.NewHMAC(secret), StatusProvider{AuthMode: "hmac"})
	for i, u := range routes {
		rec := httptest.NewRecorder()
		hNil.ServeHTTP(rec, signReq(t, secret, u, fmt.Sprintf("00000000000000c%d", i)))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil query %s status = %d, want 503", u, rec.Code)
		}
	}
}

func TestPhase4RoutesValidationAndAuth(t *testing.T) {
	secret := "0123456789abcdef0123456789abcdef"
	h := Router(auth.NewHMAC(secret), StatusProvider{
		AuthMode: "hmac",
		Query:    query.NewService(nil, nil),
	})

	routes := []string{
		"/api/analytics/v1/behavior/online-duration?game_id=1",
		"/api/analytics/v1/behavior/levels?game_id=1",
		"/api/analytics/v1/behavior/stages?game_id=1",
		"/api/analytics/v1/behavior/professions?game_id=1",
		"/api/analytics/v1/export/csv?report=overview_daily&game_id=1",
	}
	for _, u := range routes {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, u, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unsigned %s status = %d, want 401", u, rec.Code)
		}
	}

	badURLs := []string{
		"/api/analytics/v1/behavior/online-duration",
		"/api/analytics/v1/behavior/levels?game_id=1&scope=invalid",
		"/api/analytics/v1/behavior/levels?game_id=1&churn_days=0",
		"/api/analytics/v1/behavior/levels?game_id=1&bucket_size=7",
		"/api/analytics/v1/behavior/levels?game_id=1&page=0",
		"/api/analytics/v1/behavior/stages?game_id=1&page_size=500",
		"/api/analytics/v1/behavior/professions?game_id=1&churn_days=999",
		"/api/analytics/v1/export/csv?game_id=1",
		"/api/analytics/v1/export/csv?report=unknown&game_id=1",
		"/api/analytics/v1/export/csv?report=behavior_levels&game_id=1&bucket_size=3",
		"/api/analytics/v1/export/csv?report=retention_cohort&game_id=1&cohort_type=nope",
		"/api/analytics/v1/export/csv?report=monthly_revenue&game_id=1&months=99",
	}
	for i, u := range badURLs {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, signReq(t, secret, u, fmt.Sprintf("00000000000000d%x", i)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400 (body=%s)", u, rec.Code, rec.Body.String())
		}
	}

	hNil := Router(auth.NewHMAC(secret), StatusProvider{AuthMode: "hmac"})
	for i, u := range routes {
		rec := httptest.NewRecorder()
		hNil.ServeHTTP(rec, signReq(t, secret, u, fmt.Sprintf("00000000000000e%x", i)))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil query %s status = %d, want 503", u, rec.Code)
		}
	}
}
