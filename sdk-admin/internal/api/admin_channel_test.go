package api

import (
	"testing"

	"hitall.com/middle-platform/sdk-admin/internal/configschema"
)

func TestChannelEventReportChannel(t *testing.T) {
	status := 1
	for _, tc := range []struct {
		config string
		valid  bool
	}{
		{`{}`, true},
		{`{"amountCheck":true}`, true},
		{`{"amountCheck":false}`, true},
		{`{"amountCheck":0}`, false},
		{`{"amountCheck":"false"}`, false},
		{`{"amountCheck":null}`, false},
		{`{"appSecret":"secret","eventReportChannel":"fangzhou","custom":42}`, true},
		{`{"eventReportChannel":"wanxin"}`, true},
		{`{"eventReportChannel":""}`, true},
		{`{"eventReportChannel":null}`, false},
		{`{"eventReportChannel":[]}`, false},
		{`{"eventReportChannel":{}}`, false},
		{`{"eventReportChannel":1}`, false},
		{`{"eventReportChannel":"other"}`, true},
		{`{"eventReportChannel":"ark"}`, true},
		{`{"chatAdapter":"fangzhou"}`, false},
		{`{"chatAdapter":"fangzhou","eventReportChannel":""}`, false},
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
	amountCheck := properties["amountCheck"].(map[string]any)
	if amountCheck["type"] != "boolean" || amountCheck["default"] != true || amountCheck["x-editor"] != "switch" {
		t.Fatalf("invalid amount check schema: %v", amountCheck)
	}
	chat := properties["eventReportChannel"].(map[string]any)
	choices, ok := chat["enum"].([]string)
	if chat["title"] != "上报渠道" || chat["type"] != "string" || !ok || len(choices) != 1 || choices[0] != "" {
		t.Fatalf("invalid report channel schema: %v", chat)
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
		{"review", "review", false},
		{"review", "test", false},
		{"test_review", "test", false},
		{"test_review", "review", false},
		{"test_review", "prod", false},
		{"test_review", "test_review", false},
	} {
		if got := adminRegionSupportsEnv(tc.regionEnv, tc.targetEnv); got != tc.want {
			t.Errorf("adminRegionSupportsEnv(%q, %q) = %v, want %v", tc.regionEnv, tc.targetEnv, got, tc.want)
		}
	}
}
