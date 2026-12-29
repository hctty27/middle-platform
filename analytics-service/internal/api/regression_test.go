package api

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/query"
)

func TestExportDoesNotCommitPartialFiles(t *testing.T) {
	for _, fail := range []bool{true, false} {
		rec := httptest.NewRecorder()
		serveExport(rec, httptest.NewRequest("GET", "/", nil), "test.csv", "text/csv", func(w io.Writer) error {
			_, err := io.WriteString(w, "row1")
			if fail {
				return errors.New("second row failed")
			}
			return err
		})
		if fail {
			if rec.Code != 500 || rec.Header().Get("Content-Disposition") != "" || strings.Contains(rec.Body.String(), "row1") {
				t.Fatalf("partial file: %v", rec)
			}
		} else if rec.Code != 200 || rec.Body.String() != "row1" || rec.Header().Get("Content-Length") != "4" {
			t.Fatalf("unexpected download: %v", rec)
		}
	}
	mux := http.NewServeMux()
	registerExportRoutes(mux, StatusProvider{Query: query.NewService(nil, nil)}, func(http.ResponseWriter) bool { return true })
	for _, path := range []string{"ai-bundle", "raw"} {
		r := httptest.NewRequest("GET", "/api/analytics/v1/export/"+path+"?game_id=1&table=v_orders&start_date=2026-01-01&end_date=2026-04-01", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		if rec.Code != 400 || rec.Header().Get("Content-Disposition") != "" || !strings.Contains(rec.Body.String(), "90") {
			t.Fatalf("%s: %v", path, rec)
		}
	}
}

func TestExportRoutesRequireInitializedQuery(t *testing.T) {
	secret := "0123456789abcdef0123456789abcdef"
	h := Router(auth.NewHMAC(secret), StatusProvider{AuthMode: "hmac"})

	for i, path := range []string{
		"/api/analytics/v1/export/raw?table=v_orders&game_id=1",
		"/api/analytics/v1/export/ai-bundle?game_id=1",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, signReq(t, secret, path, "0000000000000aa"+string(rune('5'+i))))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s nil query = %d, want 503", path, rec.Code)
		}
	}
}
