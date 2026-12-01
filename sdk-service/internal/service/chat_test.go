package service

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"hitall.com/middle-platform/sdk-service/internal/model"
)

const party = `{"open_id":"u1","role_id":"r1","role_name":"name","role_level":10,"vip_level":0,"original_server_id":"s1","original_server_name":"server"}`
const recipient = `{"open_id":"u2","role_id":"r2","role_name":"other","original_server_id":"s2","original_server_name":"server2"}`

func chatBody(kind, extra string) []byte {
	if extra != "" {
		extra = "," + extra
	}
	return []byte(`{"event":"chat","ext":{"chat_type":"` + kind + `","content":"hello","sent_at_ms":1700000000123,"sender":` + party + extra + `}}`)
}
func TestChatAdapters(t *testing.T) {
	for _, tc := range []struct {
		channel, kind, extra string
		expected             map[string]any
	}{
		{"fangzhou", "family", `"family":{"id":"f1","name":"family"}`, map[string]any{"chatType": "3", "familyID": "f1", "chatTime": float64(1700000000123)}},
		{"fangzhou", "private", `"recipient":` + recipient, map[string]any{"chatType": "4", "recOpenId": "u2", "recAreaId": "s2"}},
		{"wanxin", "private", `"recipient":` + recipient, map[string]any{"chat_type": float64(1), "chat_at": float64(1700000000), "contents": "hello"}},
		{"fangzhou", "local", "", map[string]any{"chatType": "2", "chatContent": "hello", "chatTime": float64(1700000000123), "timestamp": float64(1700000000)}},
		{"fangzhou", "cross_server", "", map[string]any{"chatType": "1", "chatContent": "hello", "chatTime": float64(1700000000123), "timestamp": float64(1700000000)}},
		{"wanxin", "local", "", map[string]any{"chat_type": float64(2), "contents": "hello", "chat_at": float64(1700000000), "timestamp": float64(1700000000)}},
		{"wanxin", "cross_server", "", map[string]any{"chat_type": float64(10), "contents": "hello", "chat_at": float64(1700000000), "timestamp": float64(1700000000)}},
	} {
		t.Run(tc.channel+tc.kind, func(t *testing.T) {
			out, err := adaptChatEvent(chatBody(tc.kind, tc.extra), tc.channel)
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Event string         `json:"event"`
				Ext   map[string]any `json:"ext"`
			}
			if json.Unmarshal(out, &got) != nil || got.Event != "chat" {
				t.Fatal(string(out))
			}
			for _, nestedKey := range []string{"event", "ext"} {
				if _, ok := got.Ext[nestedKey]; ok {
					t.Fatalf("unexpected nested %q wrapper in ext: %s", nestedKey, out)
				}
			}
			if tc.kind == "local" || tc.kind == "cross_server" {
				for _, key := range []string{"recOpenId", "recAreaId", "recAreaName", "recRoleId", "recRoleName", "familyID", "familyName", "chat"} {
					if _, ok := got.Ext[key]; ok {
						t.Errorf("broadcast includes unexpected target field %q", key)
					}
				}
			}
			for k, v := range tc.expected {
				if got.Ext[k] != v {
					t.Errorf("%s = %v, want %v", k, got.Ext[k], v)
				}
			}
		})
	}
}
func TestWanxinFormatsMoneyInYuan(t *testing.T) {
	for _, tc := range []struct {
		kind  string
		extra string
		cents string
		want  string
	}{
		{"private", `"recipient":` + recipient, "0", "0"},
		{"local", "", "100", "1"},
		{"cross_server", "", "123400", "1234"},
		{"private", `"recipient":` + recipient, "1234", "12.34"},
		{"local", "", "105", "1.05"},
		{"cross_server", "", "150", "1.5"},
		{"local", "", "5", "0.05"},
	} {
		t.Run(tc.kind+"_"+tc.cents, func(t *testing.T) {
			body := []byte(strings.Replace(string(chatBody(tc.kind, tc.extra)), `"role_level":10`, `"role_level":10,"recharge_total_cent":`+tc.cents, 1))
			out, err := adaptChatEvent(body, "wanxin")
			if err != nil {
				t.Fatal(err)
			}
			var event struct {
				Ext map[string]any `json:"ext"`
			}
			if err := json.Unmarshal(out, &event); err != nil {
				t.Fatal(err)
			}
			got, ok := event.Ext["money"].(string)
			if !ok || got != tc.want {
				t.Fatalf("money = %#v (%T), want %q", event.Ext["money"], event.Ext["money"], tc.want)
			}
		})
	}

	out, err := adaptChatEvent(chatBody("local", ""), "wanxin")
	if err != nil {
		t.Fatal(err)
	}
	var event struct {
		Ext map[string]any `json:"ext"`
	}
	if err := json.Unmarshal(out, &event); err != nil {
		t.Fatal(err)
	}
	if _, exists := event.Ext["money"]; exists {
		t.Fatalf("unexpected money field when recharge_total_cent is omitted: %#v", event.Ext["money"])
	}
}

func TestChatRejectsUntrustedOrInvalid(t *testing.T) {
	family := chatBody("family", `"family":{"id":"f1","name":"family"}`)
	for _, tc := range []struct {
		body    []byte
		channel string
		want    error
	}{
		{family, "", model.ErrInvalidConfig}, {family, "wanxin", model.ErrInvalidConfig}, {family, "unknown", model.ErrInvalidConfig}, {family, "ark", model.ErrInvalidConfig},
		{chatBody("world", `"family":{"id":"f1","name":"family"}`), "fangzhou", model.ErrInvalidChat},
		{chatBody("local", `"recipient":`+recipient), "fangzhou", model.ErrInvalidChat},
		{chatBody("cross_server", `"family":{"id":"f1","name":"family"}`), "wanxin", model.ErrInvalidChat},
		{chatBody("local", ""), "", model.ErrInvalidConfig},
		{chatBody("cross_server", ""), "unknown", model.ErrInvalidConfig},
		{chatBody("private", `"recipient":`+recipient+`,"family":{"id":"f1","name":"family"}`), "fangzhou", model.ErrInvalidChat},
		{[]byte(strings.Replace(string(family), `"content":"hello"`, `"content":"one","content":"two"`, 1)), "fangzhou", model.ErrInvalidChat},
		{[]byte(`{"event":"chat","ext":{"chatType":"3"}}`), "fangzhou", model.ErrInvalidChat},
		{[]byte(strings.Replace(string(family), `"content":"hello"`, `"Content":"hello"`, 1)), "fangzhou", model.ErrInvalidChat},
		{[]byte(strings.Replace(string(family), `"content":"hello"`, `"content":"hello","message_id":null`, 1)), "fangzhou", model.ErrInvalidChat},
		{[]byte(strings.Replace(string(family), `"role_level":10`, `"role_level":-1`, 1)), "fangzhou", model.ErrInvalidChat},
		{chatBody("private", `"recipient":`+strings.Replace(recipient, `"original_server_id":"s2"`, `"original_server_id":""`, 1)), "fangzhou", model.ErrInvalidChat},
		{chatBody("private", `"recipient":`+strings.Replace(recipient, `"role_id":"r2"`, `"role_id":"r2","vip_level":1`, 1)), "fangzhou", model.ErrInvalidChat},
	} {
		if _, err := adaptChatEvent(tc.body, tc.channel); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v want %v", tc.channel, err, tc.want)
		}
	}
	original := []byte(` {"event":"online","ext":{"anything":true}} `)
	out, err := adaptChatEvent(original, "")
	if err != nil || string(out) != string(original) {
		t.Fatalf("non-chat changed: %s %v", out, err)
	}
}
