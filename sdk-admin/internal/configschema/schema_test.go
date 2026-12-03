package configschema

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFeaturesSchemaAllowsArbitraryJSONPerEnvironment(t *testing.T) {
	response, ok := Schema("channel_app")
	if !ok {
		t.Fatal("channel_app schema missing")
	}
	root := response["schema"].(map[string]any)
	properties := root["properties"].(map[string]any)
	features := properties["features"].(map[string]any)
	if features["type"] != "object" || features["x-editor"] != "env-json" {
		t.Fatalf("unexpected features schema: %#v", features)
	}
	required := features["required"].([]string)
	if len(required) != 2 || required[0] != "test" || required[1] != "prod" {
		t.Fatalf("unexpected required environments: %#v", required)
	}
	envs := features["properties"].(map[string]any)
	for _, env := range []string{"test", "prod"} {
		rule := envs[env].(map[string]any)
		if rule["type"] != "object" || rule["additionalProperties"] != true ||
			rule["x-editor"] != "json" || rule["x-maxBytes"] != MaxFeaturesBytes {
			t.Fatalf("unexpected %s features schema: %#v", env, rule)
		}
	}
}

func TestValidateFeaturesAcceptsArbitraryJSONPerEnvironment(t *testing.T) {
	raw := `{"features":{"test":{"checkText":1,"ratio":1.5,"mode":"strict","enabled":true,"nothing":null,"nested":{"enabled":false},"list":[1,"two",true,null]},"prod":{"checkText":0,"maxLength":100},"staging":{"futureFlag":"ok"}}}`
	if err := Validate("channel_app", raw); err != nil {
		t.Fatalf("valid environment features rejected: %v", err)
	}
}

func TestValidateFeaturesRequiresEnvironmentObjectsAndEnforcesSize(t *testing.T) {
	for _, raw := range []string{
		`{"features":null}`,
		`{"features":[]}`,
		`{"features":"text"}`,
		`{"features":1}`,
		`{"features":{"test":{}}}`,
		`{"features":{"prod":{}}}`,
		`{"features":{"test":{},"prod":null}}`,
		`{"features":{"test":[],"prod":{}}}`,
		`{"features":{"test":"text","prod":{}}}`,
	} {
		if err := Validate("channel_app", raw); err == nil {
			t.Errorf("invalid features config accepted: %s", raw)
		}
	}

	oversized := `{"features":{"test":{"value":"` + strings.Repeat("x", MaxFeaturesBytes) + `"},"prod":{}}}`
	if err := Validate("channel_app", oversized); err == nil {
		t.Fatal("oversized test features accepted")
	}
	if err := Validate("channel_app", `{"features":{"test":{},"prod":{}}}`); err != nil {
		t.Fatalf("empty environment objects rejected: %v", err)
	}

	// Whitespace in pretty-printed JSON does not count toward the per-environment payload limit.
	pretty := "{\n  \"features\": {\n    \"test\": {\n      \"value\": \"" +
		strings.Repeat("x", MaxFeaturesBytes-32) + "\"\n    },\n    \"prod\": {}\n  }\n}\n"
	if len(pretty) <= MaxFeaturesBytes {
		t.Fatal("test fixture should exceed the raw-size limit")
	}
	if err := Validate("channel_app", pretty); err != nil {
		t.Fatalf("compact test features payload within limit rejected: %v", err)
	}
}

func TestFeaturesSchemaIsJSONSerializable(t *testing.T) {
	response, ok := Schema("channel_app")
	if !ok {
		t.Fatal("channel_app schema missing")
	}
	if _, err := json.Marshal(response); err != nil {
		t.Fatalf("schema is not JSON serializable: %v", err)
	}
}
