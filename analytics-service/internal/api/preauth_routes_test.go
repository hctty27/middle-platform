package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hitall.com/middle-platform/analytics-service/internal/auth"
)

func TestWriteAuthErrPreauthStatuses(t *testing.T) {
	recExp := httptest.NewRecorder()
	writeAuthErr(recExp, auth.ErrExpired)
	if recExp.Code != http.StatusForbidden {
		t.Fatalf("ErrExpired -> status %d, want 403", recExp.Code)
	}
	for _, err := range []error{
		auth.ErrUserExists,
		auth.UserExistsError{User: auth.User{SSOUserID: 260, Name: "玩心-王东成", Status: "active", SSOStatus: "normal"}},
		auth.ErrPreauthLogged,
	} {
		rec := httptest.NewRecorder()
		writeAuthErr(rec, err)
		if rec.Code != http.StatusConflict {
			t.Fatalf("err %v -> status %d, want 409", err, rec.Code)
		}
		var resp apiResponse
		if json.Unmarshal(rec.Body.Bytes(), &resp) != nil || resp.Code != http.StatusConflict || resp.Message != err.Error() {
			t.Fatalf("unexpected response body: %s", rec.Body.String())
		}
	}
}

func TestPreauthRouteInputValidation(t *testing.T) {
	mux := http.NewServeMux()
	registerAuthRoutes(mux, &auth.SSO{}, StatusProvider{})
	adminUser := &auth.User{
		ID:        1,
		SSOUserID: 101,
		Role:      auth.SuperAdmin,
		Status:    "active",
		SSOStatus: "normal",
	}
	withAdmin := func(req *http.Request) *http.Request {
		ctx := auth.WithPrincipal(context.Background(), auth.Principal{
			Subject: "sso:101",
			Roles:   []string{auth.SuperAdmin},
			User:    adminUser,
		})
		return req.WithContext(ctx)
	}

	cases := []struct {
		name    string
		method  string
		path    string
		body    string
		wantMsg string
	}{
		{
			name:    "invalid json",
			method:  http.MethodPost,
			path:    "/api/analytics/v1/users/preauthorize",
			body:    `{bad`,
			wantMsg: "请求参数无效",
		},
		{
			name:    "missing sso_user_id",
			method:  http.MethodPost,
			path:    "/api/analytics/v1/users/preauthorize",
			body:    `{"role":"viewer","all_games":true}`,
			wantMsg: "有效的 SSO ID",
		},
		{
			name:    "string sso_user_id rejected",
			method:  http.MethodPost,
			path:    "/api/analytics/v1/users/preauthorize",
			body:    `{"sso_user_id":"260","role":"viewer","all_games":true}`,
			wantMsg: "有效的 SSO ID",
		},
		{
			name:    "display_name too long",
			method:  http.MethodPost,
			path:    "/api/analytics/v1/users/preauthorize",
			body:    `{"sso_user_id":260,"display_name":"` + strings.Repeat("王", 192) + `","role":"viewer","all_games":true}`,
			wantMsg: "191",
		},
		{
			name:    "super_admin disallowed",
			method:  http.MethodPost,
			path:    "/api/analytics/v1/users/preauthorize",
			body:    `{"sso_user_id":260,"display_name":"玩心-王东成","role":"super_admin","all_games":true}`,
			wantMsg: "超级管理员",
		},
		{
			name:    "empty games rejected",
			method:  http.MethodPost,
			path:    "/api/analytics/v1/users/preauthorize",
			body:    `{"sso_user_id":260,"role":"viewer","all_games":false,"allowed_game_ids":[]}`,
			wantMsg: "权限或游戏范围无效",
		},
		{
			name:    "invalid id on revoke preauth",
			method:  http.MethodDelete,
			path:    "/api/analytics/v1/users/0/preauth",
			wantMsg: "无效的用户 ID",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := withAdmin(httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
			}
			var resp apiResponse
			if json.Unmarshal(rec.Body.Bytes(), &resp) != nil || !strings.Contains(resp.Message, tc.wantMsg) {
				t.Fatalf("message = %q, want substring %q", resp.Message, tc.wantMsg)
			}
		})
	}
}
