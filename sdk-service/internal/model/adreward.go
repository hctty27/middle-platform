package model

import "encoding/json"

// 可选字符串必须区分未传与显式空串。平台的 log_id 同时存在整型和字符串两种报文。
type AdRewardRequest struct {
	OpenID   string  `json:"open_id"`
	AdUnitID string  `json:"ad_unit_id"`
	LogID    any     `json:"log_id,omitempty"`
	ServerID *string `json:"server_id,omitempty"`
	Ext      *string `json:"ext,omitempty"`
}

func (r AdRewardRequest) SignatureValues() []string {
	values := []string{r.OpenID, r.AdUnitID}
	switch id := r.LogID.(type) {
	case string:
		values = append(values, id)
	case json.Number:
		values = append(values, id.String())
	}
	for _, v := range []*string{r.ServerID, r.Ext} {
		if v != nil {
			values = append(values, *v)
		}
	}
	return values
}
