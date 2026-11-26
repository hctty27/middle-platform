package api

import (
	"testing"

	"hitall.com/middle-platform/sdk-admin/internal/configschema"
)

func TestChannelChatAdapter(t *testing.T) {
	status := 1
	for _, tc := range []struct {
		config string
		valid  bool
	}{
		{`{}`, true},
		{`{"appSecret":"secret","chatAdapter":"fangzhou","custom":42}`, true},
		{`{"chatAdapter":"wanxin"}`, true},
		{`{"chatAdapter":""}`, true},
		{`{"chatAdapter":null}`, false},
		{`{"chatAdapter":[]}`, false},
		{`{"chatAdapter":{}}`, false},
		{`{"chatAdapter":1}`, false},
		{`{"chatAdapter":"other"}`, false},
		{`{"chatAdapter":"ark"}`, false},
	} {
		req := channelWrite{Name: "app", Status: &status, Config: tc.config}
		if got := validChannelWrite(req); got != tc.valid {
			t.Errorf("config %s: got %v", tc.config, got)
		}
	}
	result, ok := configschema.Schema("channel_app")
	if !ok {
		t.Fatal("missing channel schema")
	}
	properties := result["schema"].(map[string]any)["properties"].(map[string]any)
	chat := properties["chatAdapter"].(map[string]any)
	choices, ok := chat["enum"].([]string)
	if chat["type"] != "string" || !ok || len(choices) != 3 || choices[0] != "" || choices[1] != "fangzhou" || choices[2] != "wanxin" {
		t.Fatalf("invalid chat schema: %v", chat)
	}
}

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
