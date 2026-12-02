package main

import "testing"

func TestPlatformFixtureKey(t *testing.T) {
	for _, tc := range []struct {
		app string
		key string
		ok  bool
	}{
		{"load-app", "runner-load-platform-only", true},
		{"load-open-a", "runner-open-secret-a", true},
		{"load-open-b", "runner-open-secret-b", true},
		{"load-open-prod", "runner-open-secret-prod", true},
		{"load-open-skip", "", false},
		{"load-app-0", "runner-load-platform-only-0", true},
		{"load-app-255", "runner-load-platform-only-255", true},
		{"load-app-256", "", false},
		{"load-app-01", "", false},
		{"load-app--1", "", false},
		{"other", "", false},
	} {
		key, ok := platformKey(tc.app)
		if key != tc.key || ok != tc.ok {
			t.Fatalf("invalid fixture lookup for %q", tc.app)
		}
	}
}

func TestValidOpenEvent(t *testing.T) {
	ext := map[string]any{
		"server_id": "s1", "server_name": "Server", "server_open_type": float64(1), "timestamp": float64(1793700000),
		"event_time": "1793700000123",
	}
	if !validOpenEvent("load-open-a", ext) || !validOpenEvent("load-open-b", ext) ||
		validOpenEvent("load-open-prod", ext) || validOpenEvent("load-app", ext) {
		t.Fatal("invalid open event routing")
	}
	ext["server_open_type"] = float64(2)
	if !validOpenEvent("load-open-prod", ext) || validOpenEvent("load-open-a", ext) {
		t.Fatal("manual default type was not enforced for the prod fixture")
	}
	ext["server_open_type"] = float64(3)
	if validOpenEvent("load-open-prod", ext) {
		t.Fatal("invalid open type accepted")
	}
	ext["server_open_type"] = float64(1)
	ext["ext_info"] = `{"app_key":"not-needed"}`
	if validOpenEvent("load-open-a", ext) {
		t.Fatal("unexpected ext_info accepted")
	}
	delete(ext, "ext_info")
	ext["role_id"] = "forbidden"
	if validOpenEvent("load-open-a", ext) {
		t.Fatal("role field accepted")
	}
}
