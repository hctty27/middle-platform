package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hitall.com/middle-platform/sdk-service/internal/model"
)

type fakeDB struct{}

func (fakeDB) PingContext(context.Context) error { return nil }

type fakeChecker struct {
	exists bool
	calls  int
	env    string
	path   string
}

func (f *fakeChecker) Check(r *http.Request, env, _ string, _ model.UserCheckRequest) (model.UserCheckResult, error) {
	f.calls++
	f.env, f.path = env, r.URL.EscapedPath()
	return model.UserCheckResult{Exists: f.exists}, nil
}

func TestUserCheckRouter(t *testing.T) {
	cases := []struct {
		name, body string
		exists     bool
		status     int
		text       string
		calls      int
	}{
		{"存在", `{"open_id":"x"}`, true, 200, `"data":true`, 1},
		{"不存在", `{"open_id":"x"}`, false, 200, `"code":1,`, 1},
		{"非法字段", `{"open_id":"x","extra":1}`, true, 400, `"code":400`, 0},
		{"重复字段", `{"open_id":"x","open_id":"y"}`, true, 400, `"code":400`, 0},
		{"空值", `{"open_id":""}`, true, 400, `"code":400`, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checker := &fakeChecker{exists: tc.exists}
			req := httptest.NewRequest(http.MethodPost, "/api/service/user/check/prod",
				strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("x-app-id", "110006")
			rec := httptest.NewRecorder()
			Router(checker, fakeDB{}).ServeHTTP(rec, req)
			if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.text) ||
				checker.calls != tc.calls {
				t.Fatalf("响应不符合预期: %d, %s, calls=%d", rec.Code, rec.Body.String(), checker.calls)
			}
		})
	}
}

func TestReviewUserCheckUsesTestWithoutRewritingPath(t *testing.T) {
	checker := &fakeChecker{exists: true}
	const path = "/api/service/user/check/review"
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"open_id":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-app-id", "110006")
	rec := httptest.NewRecorder()
	Router(checker, fakeDB{}).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || checker.env != "test" || checker.path != path {
		t.Fatalf("status=%d env=%q path=%q", rec.Code, checker.env, checker.path)
	}
}

func TestUserCheckRouterAppIDValidation(t *testing.T) {
	for _, appID := range []string{"app.1:2", "app_1-2"} {
		checker := &fakeChecker{exists: true}
		req := httptest.NewRequest(http.MethodPost, "/api/service/user/check/prod", strings.NewReader(`{"open_id":"x"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-app-id", appID)
		rec := httptest.NewRecorder()
		Router(checker, fakeDB{}).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || checker.calls != 1 {
			t.Fatalf("appID=%q 应通过校验: status=%d calls=%d body=%s", appID, rec.Code, checker.calls, rec.Body.String())
		}
	}
	for _, appID := range []string{"_app", "-app", ".app", "bad/app", ""} {
		checker := &fakeChecker{exists: true}
		req := httptest.NewRequest(http.MethodPost, "/api/service/user/check/prod", strings.NewReader(`{"open_id":"x"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-app-id", appID)
		rec := httptest.NewRecorder()
		Router(checker, fakeDB{}).ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || checker.calls != 0 {
			t.Fatalf("appID=%q 应返回 400: status=%d calls=%d body=%s", appID, rec.Code, checker.calls, rec.Body.String())
		}
	}
}
