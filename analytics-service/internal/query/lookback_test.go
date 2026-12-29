package query

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/ch"
)

func TestParseDateAndRangeForPrincipal(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, ch.ShanghaiLoc)
	p45 := auth.Principal{User: &auth.User{Role: auth.Viewer, Status: "active", SSOStatus: "normal", MaxLookbackDays: auth.IntPtr(45)}}
	p7 := auth.Principal{User: &auth.User{Role: auth.Viewer, Status: "active", SSOStatus: "normal", MaxLookbackDays: auth.IntPtr(7)}}
	admin := auth.Principal{User: &auth.User{Role: auth.SuperAdmin, Status: "active", SSOStatus: "normal"}}

	// 45 天内允许，早于 2026-11-15 返回 ErrForbidden
	if d, err := ParseDateForPrincipal(p45, "2026-11-15", now); err != nil || d != "2026-11-15" {
		t.Fatalf("boundary date rejected: %q %v", d, err)
	}
	if _, err := ParseDateForPrincipal(p45, "2026-11-14", now); !errors.Is(err, ErrForbidden) || !strings.Contains(err.Error(), "45 天") {
		t.Fatalf("expected forbidden for 2026-11-14, got %v", err)
	}
	if d, err := ParseDateForPrincipal(admin, "2024-01-01", now); err != nil || d != "2024-01-01" {
		t.Fatalf("admin should be unlimited: %q %v", d, err)
	}

	// 省略 start_date 时自动钳位到账号期限，避免默认 14/30 天报错
	sd, ed, err := ParseDateRangeForPrincipal(p7, "", "", 14, now)
	if err != nil || sd != "2026-12-23" || ed != "2026-12-29" {
		t.Fatalf("p7 default range: got (%s, %s, %v)", sd, ed, err)
	}
	if _, _, err := ParseDateRangeForPrincipal(p7, "2026-12-22", "2026-12-29", 14, now); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden for explicit start before window, got %v", err)
	}
}

func TestParseMonthRangeForPrincipalClipping(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, ch.ShanghaiLoc)
	p45 := auth.Principal{User: &auth.User{Role: auth.Viewer, Status: "active", SSOStatus: "normal", MaxLookbackDays: auth.IntPtr(45)}}

	// 近 6 月自动裁剪到 2026-11-15 起，月份仅保留 2026-11、2026-12
	sm, em, sd, ed, list, err := ParseMonthRangeForPrincipal(p45, "", "", "6", now)
	if err != nil {
		t.Fatal(err)
	}
	if sm != "2026-11" || em != "2026-12" || sd != "2026-11-15" || ed != "2026-12-31" || !slices.Equal(list, []string{"2026-11", "2026-12"}) {
		t.Fatalf("unexpected clipped month range: sm=%s em=%s sd=%s ed=%s list=%v", sm, em, sd, ed, list)
	}

	// 整个区间早于最早可查日时拒绝
	if _, _, _, _, _, err := ParseMonthRangeForPrincipal(p45, "2026-08", "2026-10", "", now); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden for completely out-of-window months, got %v", err)
	}
}

func TestResolveRealtimeCompareDate(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, ch.ShanghaiLoc)
	f := Filter{MaxLookbackDays: auth.IntPtr(45)}

	// 边界日 2026-11-15 选昨日预设：优雅降级为不对比并给出说明
	cmp, note, err := resolveRealtimeCompareDate(f, "2026-11-15", "yesterday", now)
	if err != nil || cmp != "" || !strings.Contains(note, "已自动关闭对比") {
		t.Fatalf("expected graceful degrade, got cmp=%q note=%q err=%v", cmp, note, err)
	}
	// 显式传入越界自定义对比日：拒绝
	if _, _, err := resolveRealtimeCompareDate(f, "2026-11-15", "2026-11-14", now); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden for explicit compare date, got %v", err)
	}
	// 合法对比日正常通过
	cmp, note, err = resolveRealtimeCompareDate(f, "2026-11-16", "yesterday", now)
	if err != nil || cmp != "2026-11-15" || note != "" {
		t.Fatalf("expected valid compare date, got cmp=%q note=%q err=%v", cmp, note, err)
	}
}
