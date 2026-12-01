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
		"server_id": "s1", "server_name": "Server", "timestamp": float64(1793700000),
		"event_time": "1793700000123", "ext_info": `{"app_key":"key-a"}`,
	}
	if !validOpenEvent("load-open-a", ext) || validOpenEvent("load-open-b", ext) || validOpenEvent("load-app", ext) {
		t.Fatal("invalid open event app/key routing")
	}
	ext["role_id"] = "forbidden"
	if validOpenEvent("load-open-a", ext) {
		t.Fatal("role field accepted")
	}
}
