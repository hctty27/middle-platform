package api

import "testing"

func TestAdminRegionSupportsEnv(t *testing.T) {
	for _, tc := range []struct {
		regionEnv string
		targetEnv string
		want      bool
	}{
		{"prod", "prod", true},
		{"prod", "test", false},
		{"test", "test", true},
		{"test", "review", false},
		{"review", "review", true},
		{"review", "test", false},
		{"test_review", "test", true},
		{"test_review", "review", true},
		{"test_review", "prod", false},
		{"test_review", "test_review", false},
	} {
		if got := adminRegionSupportsEnv(tc.regionEnv, tc.targetEnv); got != tc.want {
			t.Errorf("adminRegionSupportsEnv(%q, %q) = %v, want %v", tc.regionEnv, tc.targetEnv, got, tc.want)
		}
	}
}
