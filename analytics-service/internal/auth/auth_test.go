package auth

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"hitall.com/middle-platform/shared/signature"
)

func TestHMACAuthenticator(t *testing.T) {
	secret := "0123456789abcdef0123456789abcdef"
	a := NewHMAC(secret)
	h := a.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := FromContext(r.Context()); !ok {
			t.Error("expected principal in context")
		}
		w.WriteHeader(http.StatusOK)
	}), []string{"/api/analytics/v1"})

	// Unprotected path bypasses HMAC
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health/live", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("health live status = %d, want 200", rec.Code)
	}

	// Missing signature rejected
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/analytics/v1/ingest/status", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unsigned status = %d, want 401", rec.Code)
	}

	// Valid signature accepted
	req := httptest.NewRequest(http.MethodGet, "/api/analytics/v1/ingest/status", nil)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := "0123456789abcdef"
	req.Header.Set("X-Timestamp", ts)
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Signature", signature.SignHMACRequest(secret, req.Method, req.URL.EscapedPath(), "", ts, nonce, nil))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("signed status = %d, want 200", rec.Code)
	}
}
