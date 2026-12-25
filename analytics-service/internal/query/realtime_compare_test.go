package query

import "testing"

func TestRealtimeCompareDate(t *testing.T) {
	for mode, want := range map[string]string{"": "2025-12-31", "yesterday": "2025-12-31", "7d_ago": "2025-12-25", "none": "", "2025-12-20": "2025-12-20"} {
		got, err := realtimeCompareDate("2026-01-01", mode)
		if err != nil || got != want {
			t.Errorf("%q: %q, %v", mode, got, err)
		}
	}
	if _, err := realtimeCompareDate("2026-01-01", "bad"); err == nil {
		t.Fatal("expected an invalid comparison error")
	}
}
