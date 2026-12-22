package query

import (
	"errors"
	"math"
	"net/url"
	"testing"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/ch"
)

func TestMetricCatalogCompleteness(t *testing.T) {
	catalog := MetricCatalog()
	if len(catalog) != 48 {
		t.Fatalf("len(MetricCatalog()) = %d, want 48", len(catalog))
	}
	seen := map[string]bool{}
	for _, m := range catalog {
		if m.Key == "" || m.Name == "" || m.Formula == "" {
			t.Fatalf("metric missing required fields: %+v", m)
		}
		if seen[m.Key] {
			t.Fatalf("duplicate metric key: %s", m.Key)
		}
		seen[m.Key] = true
	}
}

func TestParseFilter(t *testing.T) {
	f, err := ParseFilter(url.Values{
		"game_id":         {"12"},
		"env":             {"prod"},
		"channel_app_ids": {"101, 102,101"},
		"server_ids":      {"s1,s2, s1"},
	}, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if f.GameID != 12 || f.Env != "prod" {
		t.Fatalf("unexpected filter: %+v", f)
	}
	if len(f.ChannelAppIDs) != 2 || f.ChannelAppIDs[0] != 101 || f.ChannelAppIDs[1] != 102 {
		t.Fatalf("unexpected channel_app_ids: %v", f.ChannelAppIDs)
	}
	if len(f.ServerIDs) != 2 || f.ServerIDs[0] != "s1" || f.ServerIDs[1] != "s2" {
		t.Fatalf("unexpected server_ids: %v", f.ServerIDs)
	}

	if _, err := ParseFilter(url.Values{}, true); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("missing game_id should fail with ErrBadRequest, got %v", err)
	}
	if _, err := ParseFilter(url.Values{"game_id": {"abc"}}, true); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("invalid game_id should fail with ErrBadRequest, got %v", err)
	}
	if _, err := ParseFilter(url.Values{"game_id": {"1"}, "env": {"prod; DROP TABLE"}}, true); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("invalid env should fail with ErrBadRequest, got %v", err)
	}
	if _, err := ParseFilter(url.Values{"game_id": {"1"}, "channel_app_ids": {"0"}}, true); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("non-positive channel_app_id should fail with ErrBadRequest, got %v", err)
	}
}

func TestDateRangeAndListDates(t *testing.T) {
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, ch.ShanghaiLoc)
	start, end, err := ParseDateRange("", "", 14, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if start != "2026-12-09" || end != "2026-12-22" {
		t.Fatalf("default 14d range = %s..%s, want 2026-12-09..2026-12-22", start, end)
	}
	ps, pe := prevDateRange(start, end)
	if ps != "2026-11-25" || pe != "2026-12-08" {
		t.Fatalf("prev range = %s..%s, want 2026-11-25..2026-12-08", ps, pe)
	}
	if got := len(listDates(start, end)); got != 14 {
		t.Fatalf("len(listDates) = %d, want 14", got)
	}
	if _, _, err := ParseDateRange("2026-12-22", "2026-12-21", 14, now); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("inverted range should fail with ErrBadRequest, got %v", err)
	}
	if _, _, err := ParseDateRange("2025-01-01", "2026-12-22", 14, now); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("range > 366d should fail with ErrBadRequest, got %v", err)
	}
	if _, err := ParseDate("2026-02-30", now); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("invalid calendar date should fail with ErrBadRequest, got %v", err)
	}
}

func TestMathAndRBAC(t *testing.T) {
	if got := safePct(1, 3); got != 33.33 {
		t.Fatalf("safePct(1,3) = %v, want 33.33", got)
	}
	if got := safePct(5, 0); got != 0 || math.IsNaN(got) {
		t.Fatalf("safePct(5,0) = %v, want 0", got)
	}
	if got := safeYuanRatio(1900, 4); got != 4.75 {
		t.Fatalf("safeYuanRatio(1900,4) = %v, want 4.75", got)
	}
	if got := safeMinutes(1800, 2); got != 15 {
		t.Fatalf("safeMinutes(1800,2) = %v, want 15", got)
	}
	if d := calcDeltaPct(0, 0); d == nil || *d != 0 {
		t.Fatalf("calcDeltaPct(0,0) = %v, want 0", d)
	}
	if d := calcDeltaPct(10, 0); d != nil {
		t.Fatalf("calcDeltaPct(10,0) = %v, want nil", *d)
	}
	if d := calcDeltaPct(150, 100); d == nil || *d != 50 {
		t.Fatalf("calcDeltaPct(150,100) = %v, want 50", d)
	}

	if err := CheckGameAccess(auth.Principal{AllowedGameIDs: []int64{1, 2}}, 2); err != nil {
		t.Fatalf("expected allowed game, got %v", err)
	}
	if err := CheckGameAccess(auth.Principal{AllowedGameIDs: []int64{1, 2}}, 3); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden, got %v", err)
	}
	if err := CheckGameAccess(auth.Principal{}, 999); err != nil {
		t.Fatalf("empty AllowedGameIDs should allow all games, got %v", err)
	}
}
