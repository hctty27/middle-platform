package store

import "testing"

func TestValidChannelAppConfig(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		valid bool
	}{
		{`{}`, true}, {`{"a":1,"nested":{"code":1234567890123456789}}`, true},
		{`[]`, false}, {`null`, false}, {`{"a":`, false},
	} {
		if got := validObject(tc.raw); got != tc.valid {
			t.Fatalf("validObject(%q) = %v, want %v", tc.raw, got, tc.valid)
		}
	}
}


func TestRegionSupportsEnv(t *testing.T) {
	for _, tc := range []struct {
		regionEnv string
		targetEnv string
		want      bool
	}{
		{"prod", "prod", true},
		{"prod", "test", false},
		{"test", "test", true},
		{"test", "review", false},
		{"review", "review", false},
		{"review", "test", false},
		{"test_review", "test", false},
		{"test_review", "review", false},
		{"test_review", "prod", false},
		{"test_review", "test_review", false},
	} {
		if got := regionSupportsEnv(tc.regionEnv, tc.targetEnv); got != tc.want {
			t.Errorf("regionSupportsEnv(%q, %q) = %v, want %v", tc.regionEnv, tc.targetEnv, got, tc.want)
		}
	}
}
