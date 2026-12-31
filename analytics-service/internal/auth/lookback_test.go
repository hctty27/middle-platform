package auth

import (
	"encoding/json"
	"testing"
	"time"
)

func TestLookbackHelpersAndPrincipal(t *testing.T) {
	now := time.Date(2026, 12, 29, 11, 30, 0, 0, shanghaiLoc)

	// 默认 45 天（含今日）：2026-12-29 往前 44 天 = 2026-11-15
	minDate, days, limited := MinQueryDateForDays(IntPtr(DefaultMaxLookbackDays), now)
	if !limited || days != 45 || minDate != "2026-11-15" {
		t.Fatalf("got (%q, %d, %v), want (2026-11-15, 45, true)", minDate, days, limited)
	}
	// 1 天仅含今日
	if d, n, ok := MinQueryDateForDays(IntPtr(1), now); !ok || n != 1 || d != "2026-12-29" {
		t.Fatalf("1 day: got (%q, %d, %v)", d, n, ok)
	}
	// nil 表示不限
	if d, n, ok := MinQueryDateForDays(nil, now); ok || n != 0 || d != "" {
		t.Fatalf("nil: got (%q, %d, %v)", d, n, ok)
	}

	// SuperAdmin 始终不限，即使结构体误填了值
	admin := Principal{User: &User{Role: SuperAdmin, MaxLookbackDays: IntPtr(30)}}
	if admin.MaxLookbackDays() != nil {
		t.Fatal("super_admin must be unlimited")
	}
	// HMAC（User == nil）始终不限
	if (Principal{}).MaxLookbackDays() != nil {
		t.Fatal("hmac principal must be unlimited")
	}
	// 普通用户按配置生效
	viewer := Principal{User: &User{Role: Viewer, MaxLookbackDays: IntPtr(45)}}
	if d, n, ok := viewer.MinQueryDate(now); !ok || n != 45 || d != "2026-11-15" {
		t.Fatalf("viewer min date: got (%q, %d, %v)", d, n, ok)
	}

	// StricterLookback
	if got := StricterLookback(nil, IntPtr(45)); got == nil || *got != 45 {
		t.Fatalf("StricterLookback(nil, 45) = %v", got)
	}
	if got := StricterLookback(IntPtr(90), IntPtr(30)); got == nil || *got != 30 {
		t.Fatalf("StricterLookback(90, 30) = %v", got)
	}
	if got := StricterLookback(nil, nil); got != nil {
		t.Fatalf("StricterLookback(nil, nil) = %v", got)
	}

	// ValidLookbackDays
	if !ValidLookbackDays(nil) || !ValidLookbackDays(IntPtr(1)) || !ValidLookbackDays(IntPtr(45)) || !ValidLookbackDays(IntPtr(MaxAllowedLookbackDays)) {
		t.Fatal("valid lookback rejected")
	}
	if ValidLookbackDays(IntPtr(0)) || ValidLookbackDays(IntPtr(-1)) || ValidLookbackDays(IntPtr(MaxAllowedLookbackDays+1)) {
		t.Fatal("invalid lookback accepted")
	}
}

func TestGrantUnmarshalMaxLookbackDaysPresence(t *testing.T) {
	var omitted Grant
	if err := json.Unmarshal([]byte(`{"role":"viewer","all_games":true}`), &omitted); err != nil {
		t.Fatal(err)
	}
	if omitted.MaxLookbackDaysSet || omitted.MaxLookbackDays != nil {
		t.Fatalf("expected omitted, got set=%v val=%v", omitted.MaxLookbackDaysSet, omitted.MaxLookbackDays)
	}

	var explicitNull Grant
	if err := json.Unmarshal([]byte(`{"role":"viewer","all_games":true,"max_lookback_days":null}`), &explicitNull); err != nil {
		t.Fatal(err)
	}
	if !explicitNull.MaxLookbackDaysSet || explicitNull.MaxLookbackDays != nil {
		t.Fatalf("expected explicit null, got set=%v val=%v", explicitNull.MaxLookbackDaysSet, explicitNull.MaxLookbackDays)
	}

	var explicit45 Grant
	if err := json.Unmarshal([]byte(`{"role":"viewer","all_games":true,"max_lookback_days":45}`), &explicit45); err != nil {
		t.Fatal(err)
	}
	if !explicit45.MaxLookbackDaysSet || explicit45.MaxLookbackDays == nil || *explicit45.MaxLookbackDays != 45 {
		t.Fatalf("expected explicit 45, got set=%v val=%v", explicit45.MaxLookbackDaysSet, explicit45.MaxLookbackDays)
	}
}

func TestExpiresAtHelpersAndApplyRole(t *testing.T) {
	// ValidExpiresAt
	if !ValidExpiresAt(nil) || !ValidExpiresAt(StringPtr("2026-12-31")) || !ValidExpiresAt(StringPtr("2028-02-29")) {
		t.Fatal("valid expires_at rejected")
	}
	for _, bad := range []string{"", "2026-13-01", "2026-02-29", "2026/12/31", "2026-12-31 23:59:59", "26-12-31"} {
		if ValidExpiresAt(StringPtr(bad)) {
			t.Fatalf("invalid expires_at accepted: %q", bad)
		}
	}

	// IsDateExpired: inclusive of the date in Asia/Shanghai
	expiry := StringPtr("2026-12-31")
	lastSec := time.Date(2026, 12, 31, 23, 59, 59, 0, shanghaiLoc)
	if IsDateExpired(expiry, lastSec) {
		t.Fatal("must be valid through 23:59:59 Asia/Shanghai")
	}
	// In UTC it's still 2026-12-31 16:00:00, but in Asia/Shanghai it is 2027-01-01 00:00:00.
	nextDayUTC := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	if !IsDateExpired(expiry, nextDayUTC) {
		t.Fatal("must expire at 00:00:00 next day Asia/Shanghai")
	}
	if IsDateExpired(nil, nextDayUTC) {
		t.Fatal("nil expires_at must never expire")
	}

	// applyRoleAt clears permissions when expired and ignores expiry for super_admin
	viewer := User{Role: Viewer, Status: "active", SSOStatus: "normal", ExpiresAt: expiry}
	viewer.applyRoleAt(lastSec)
	if viewer.Expired || !viewer.Can("dashboard.read") {
		t.Fatalf("viewer should be active before expiry: %+v", viewer)
	}
	viewer.applyRoleAt(nextDayUTC)
	if !viewer.Expired || len(viewer.Permissions) != 0 || len(viewer.Features) != 0 {
		t.Fatalf("viewer should be blocked after expiry: %+v", viewer)
	}
	admin := User{Role: SuperAdmin, Status: "active", SSOStatus: "normal", ExpiresAt: expiry}
	admin.applyRoleAt(nextDayUTC)
	if admin.Expired || admin.ExpiresAt != nil || !admin.Can("users.manage") {
		t.Fatalf("super_admin must never expire: %+v", admin)
	}
}

func TestGrantUnmarshalExpiresAtPresence(t *testing.T) {
	var omitted Grant
	if err := json.Unmarshal([]byte(`{"role":"viewer","all_games":true}`), &omitted); err != nil {
		t.Fatal(err)
	}
	if omitted.ExpiresAtSet || omitted.ExpiresAt != nil {
		t.Fatalf("expected omitted, got set=%v val=%v", omitted.ExpiresAtSet, omitted.ExpiresAt)
	}

	var explicitNull Grant
	if err := json.Unmarshal([]byte(`{"role":"viewer","all_games":true,"expires_at":null}`), &explicitNull); err != nil {
		t.Fatal(err)
	}
	if !explicitNull.ExpiresAtSet || explicitNull.ExpiresAt != nil {
		t.Fatalf("expected explicit null, got set=%v val=%v", explicitNull.ExpiresAtSet, explicitNull.ExpiresAt)
	}

	var explicitDate Grant
	if err := json.Unmarshal([]byte(`{"role":"viewer","all_games":true,"expires_at":"2027-01-31"}`), &explicitDate); err != nil {
		t.Fatal(err)
	}
	if !explicitDate.ExpiresAtSet || explicitDate.ExpiresAt == nil || *explicitDate.ExpiresAt != "2027-01-31" {
		t.Fatalf("expected explicit date, got set=%v val=%v", explicitDate.ExpiresAtSet, explicitDate.ExpiresAt)
	}
}
