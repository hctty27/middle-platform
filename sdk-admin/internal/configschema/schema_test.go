package configschema

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFeaturesSchemaAllowsArbitraryJSON(t *testing.T) {
	response, ok := Schema("channel_app")
	if !ok {
		t.Fatal("channel_app schema missing")
	}
	root := response["schema"].(map[string]any)
	properties := root["properties"].(map[string]any)
	features := properties["features"].(map[string]any)
	if features["type"] != "object" || features["additionalProperties"] != true ||
		features["x-editor"] != "json" || features["x-maxBytes"] != MaxFeaturesBytes {
		t.Fatalf("unexpected features schema: %#v", features)
	}
}

func TestValidateFeaturesAcceptsAllJSONValueTypes(t *testing.T) {
	raw := `{"features":{"checkText":1,"ratio":1.5,"mode":"strict","enabled":true,"nothing":null,"nested":{"enabled":false},"list":[1,"two",true,null]}}`
	if err := Validate("channel_app", raw); err != nil {
		t.Fatalf("valid dynamic features rejected: %v", err)
	}
}

func TestValidateFeaturesRequiresObjectAndEnforcesSize(t *testing.T) {
	for _, raw := range []string{
		`{"features":null}`,
		`{"features":[]}`,
		`{"features":"text"}`,
		`{"features":1}`,
	} {
		if err := Validate("channel_app", raw); err == nil {
			t.Errorf("invalid features root accepted: %s", raw)
		}
	}
	oversized := `{"features":{"value":"` + strings.Repeat("x", MaxFeaturesBytes) + `"}}`
	if err := Validate("channel_app", oversized); err == nil {
		t.Fatal("oversized features accepted")
	}
	if err := Validate("channel_app", `{"features":{}}`); err != nil {
		t.Fatalf("empty features object rejected: %v", err)
	}
	// Whitespace in the editor's pretty-printed JSON does not count toward the payload limit.
	pretty := "{\n  \"features\": {\n    \"value\": \"" +
		strings.Repeat("x", MaxFeaturesBytes-32) + "\"\n  }\n}\n"
	if len(pretty) <= MaxFeaturesBytes {
		t.Fatal("test fixture should exceed the raw-size limit")
	}
	if err := Validate("channel_app", pretty); err != nil {
		t.Fatalf("compact features payload within limit rejected: %v", err)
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
