package model

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEncodePublicConfigDefaultsFeaturesToObject(t *testing.T) {
	got, err := EncodePublicConfig(ConfigResponse{SnKey: "app", ZoneKey: "zone"})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"code":0,"message":"success","data":{"snKey":"app","zoneKey":"zone","features":{}}}` + "\n"
	if got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestConfigResponsePreservesArbitraryFeatureJSON(t *testing.T) {
	features := json.RawMessage(`{"checkText":1,"ratio":1.5,"enabled":true,"nested":{"nothing":null},"items":["a",2,false]}`)
	got, err := EncodePublicConfig(ConfigResponse{SnKey: "app", ZoneKey: "zone", Features: features})
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Data struct {
			Features map[string]any `json:"features"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(got), &envelope); err != nil {
		t.Fatal(err)
	}
	value := envelope.Data.Features
	if value["checkText"] != float64(1) || value["ratio"] != 1.5 || value["enabled"] != true {
		t.Fatalf("feature values changed: %#v", value)
	}
	nested := value["nested"].(map[string]any)
	if nested["nothing"] != nil {
		t.Fatalf("nested null changed: %#v", nested)
	}
	items := value["items"].([]any)
	if len(items) != 3 || items[0] != "a" || items[1] != float64(2) || items[2] != false {
		t.Fatalf("array values changed: %#v", items)
	}
}

func TestNormalizeFeaturesRejectsInvalidRootAndOversizedValue(t *testing.T) {
	for _, raw := range []json.RawMessage{
		json.RawMessage("null"),
		json.RawMessage("[]"),
		json.RawMessage(`"text"`),
		json.RawMessage("1"),
	} {
		if _, err := NormalizeFeatures(raw); err == nil {
			t.Errorf("invalid features root accepted: %s", raw)
		}
	}
	oversized := json.RawMessage(`{"payload":"` + strings.Repeat("x", MaxFeaturesBytes) + `"}`)
	if _, err := NormalizeFeatures(oversized); err == nil {
		t.Fatal("oversized features accepted")
	}
	if got, err := NormalizeFeatures(json.RawMessage("{}")); err != nil || string(got) != "{}" {
		t.Fatalf("empty object: %s %v", got, err)
	}
}
