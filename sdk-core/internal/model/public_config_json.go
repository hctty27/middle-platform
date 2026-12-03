package model

import "encoding/json"

// MarshalJSON keeps the public contract stable: features is always an object.
func (value ConfigResponse) MarshalJSON() ([]byte, error) {
	features, err := NormalizeFeatures(value.Features)
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		SnKey    string          `json:"snKey"`
		ZoneKey  string          `json:"zoneKey"`
		TsKey    *string         `json:"tsKey,omitempty"`
		Features json.RawMessage `json:"features"`
	}{
		SnKey: value.SnKey, ZoneKey: value.ZoneKey, TsKey: value.TsKey, Features: features,
	})
}

// EncodePublicConfig preserves the wire envelope, optional tsKey and trailing newline.
func EncodePublicConfig(value ConfigResponse) (string, error) {
	body, err := json.Marshal(struct {
		Code int `json:"code"`
		Message string `json:"message"`
		Data ConfigResponse `json:"data"`
	}{Code: 0, Message: "success", Data: value})
	if err != nil {
		return "", err
	}
	return string(body) + "\n", nil
}
