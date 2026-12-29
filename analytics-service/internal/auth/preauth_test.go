package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestUserExistsErrorMessages(t *testing.T) {
	cases := []struct {
		name string
		user User
		want string
	}{
		{
			name: "banned",
			user: User{SSOUserID: 260, SSOStatus: "banned"},
			want: "已被 SSO 封禁",
		},
		{
			name: "resigned",
			user: User{SSOUserID: 260, SSOStatus: "resigned"},
			want: "已在 SSO 离职",
		},
		{
			name: "pending with name",
			user: User{SSOUserID: 260, Name: "玩心-王东成", Status: "pending", SSOStatus: "normal"},
			want: "玩心-王东成，状态：待授权",
		},
		{
			name: "active without name falls back to username",
			user: User{SSOUserID: 260, Username: "wangdc", Status: "active", SSOStatus: "normal"},
			want: "wangdc，状态：已启用",
		},
		{
			name: "disabled without name",
			user: User{SSOUserID: 260, Status: "disabled", SSOStatus: "normal"},
			want: "状态：已禁用",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := UserExistsError{User: tc.user}
			if !errors.Is(err, ErrUserExists) {
				t.Fatalf("expected ErrUserExists match")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %q, want substring %q", err.Error(), tc.want)
			}
		})
	}
}

func TestPreauthorizeValidationBeforeDB(t *testing.T) {
	s := &Store{}
	admin := User{ID: 1, SSOUserID: 101, Role: SuperAdmin, Status: "active", SSOStatus: "normal"}
	cases := []struct {
		name string
		req  Preauth
	}{
		{
			name: "zero sso id",
			req:  Preauth{SSOUserID: 0, Grant: Grant{Role: Viewer, AllGames: true}},
		},
		{
			name: "negative sso id",
			req:  Preauth{SSOUserID: -5, Grant: Grant{Role: Viewer, AllGames: true}},
		},
		{
			name: "display name too long",
			req:  Preauth{SSOUserID: 260, DisplayName: strings.Repeat("王", 192), Grant: Grant{Role: Viewer, AllGames: true}},
		},
		{
			name: "super admin forbidden",
			req:  Preauth{SSOUserID: 260, Grant: Grant{Role: SuperAdmin, AllGames: true}},
		},
		{
			name: "empty role",
			req:  Preauth{SSOUserID: 260, Grant: Grant{Role: "", AllGames: true}},
		},
		{
			name: "empty games when not all games",
			req:  Preauth{SSOUserID: 260, Grant: Grant{Role: Viewer, AllGames: false}},
		},
		{
			name: "invalid lookback days",
			req:  Preauth{SSOUserID: 260, Grant: Grant{Role: Viewer, AllGames: true, MaxLookbackDays: IntPtr(0), MaxLookbackDaysSet: true}},
		},
		{
			name: "scope game missing from allowed games",
			req: Preauth{
				SSOUserID: 260,
				Grant: Grant{
					Role:           Viewer,
					AllowedGameIDs: []int64{1},
					DataScopes:     []DataScope{{GameID: 2, RegionIDs: []int64{11}}},
				},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := s.Preauthorize(context.Background(), admin, tc.req); !errors.Is(err, ErrDenied) {
				t.Fatalf("expected ErrDenied, got %v", err)
			}
		})
	}
}

func TestPreauthRequiredPermission(t *testing.T) {
	if got := requiredPermission("POST", "users/preauthorize"); got != "users.manage" {
		t.Fatalf("POST users/preauthorize permission = %q, want users.manage", got)
	}
	if got := requiredPermission("DELETE", "users/42/preauth"); got != "users.manage" {
		t.Fatalf("DELETE users/42/preauth permission = %q, want users.manage", got)
	}
}
