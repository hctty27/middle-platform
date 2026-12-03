package service

import (
	"bytes"
	"encoding/json"
	"testing"

	"hitall.com/middle-platform/sdk-service/internal/model"
)

func TestStandardEventPlatformOutputUnchanged(t *testing.T) {
	const at = "1793700000123"
	for _, tc := range []struct{ name, oldName, fields, oldFields string }{
		{"role_login", "login", `"family":{"family_id":"f1","family_name":"家族"}`, `"login_at_ms":`+at+`,"family":{"id":"f1","name":"家族"}`},
		{"role_create", "role_create", `"os":"ios","device_brand":"phone"`, `"created_at_ms":`+at+`,"os":"ios","device_brand":"phone"`},
		{"role_offline", "offline", `"login_at_ms":1793699999000`, `"login_at_ms":1793699999000,"offline_at_ms":`+at},
		{"role_create_effective", "efficient_create_role", `"effective_value":0`, `"effective_at_ms":`+at+`,"effective_value":0`},
		{"role_active", "role_active", `"active_value":42`, `"active_at_ms":`+at+`,"active_value":42`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := roleEventBody(tc.oldName, roleDetails, tc.oldFields)
			fresh := []byte(`{"event":"`+tc.name+`","event_time_ms":`+at+`,"ext":{"role":`+roleDetails+`,`+tc.fields+`}}`)
			var oldEnvelope gameEventEnvelope
			if err := json.Unmarshal(old, &oldEnvelope); err != nil { t.Fatal(err) }
			want, err := adaptRoleEvent(oldEnvelope, "fangzhou")
			if err != nil { t.Fatal(err) }
			got, err := adaptReportedEvent(fresh, "fangzhou")
			if err != nil || !bytes.Equal(want, got) { t.Fatalf("old=%s new=%s err=%v", want, got, err) }
		})
	}
	for _, channel := range []string{"fangzhou", "wanxin"} {
		old := []byte(`{"event":"chat","ext":{"chat_type":"local","content":"hello","sent_at_ms":`+at+`,"sender":`+roleDetails+`}}`)
		// The shared role object permits reincarnation_level; legacy chat does not.
		fresh := []byte(`{"event":"role_chat","event_time_ms":`+at+`,"ext":{"chat_type":"local","content":"hello","sender":`+roleDetails+`}}`)
		var oldEnvelope gameEventEnvelope
		if err := json.Unmarshal(old, &oldEnvelope); err != nil { t.Fatal(err) }
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(oldEnvelope.Ext, &fields); err != nil { t.Fatal(err) }
		var sender map[string]json.RawMessage
		if err := json.Unmarshal(fields["sender"], &sender); err != nil { t.Fatal(err) }
		delete(sender, "reincarnation_level")
		fields["sender"], _ = json.Marshal(sender)
		oldEnvelope.Ext, _ = json.Marshal(fields)
		old, _ = json.Marshal(oldEnvelope)
		want, err := adaptChatEvent(old, channel)
		if err != nil { t.Fatal(err) }
		got, err := adaptReportedEvent(fresh, channel)
		if err != nil || !bytes.Equal(want, got) { t.Fatalf("old=%s new=%s err=%v", want, got, err) }
	}
}

func TestStandardEventRejectsMixedOrUnknownProtocol(t *testing.T) {
	for _, body := range []string{
		`{"event":"unknown","event_time_ms":1,"ext":{}}`,
		`{"event":"login","ext":{"role":`+roleIdentity+`}}`,
		`{"event":"offline","ext":{"role":`+roleIdentity+`}}`,
		`{"event":"efficient_create_role","ext":{"role":`+roleIdentity+`}}`,
		`{"event":"chat","ext":{"chat_type":"local","content":"x","sent_at_ms":1,"sender":`+roleIdentity+`}}`,
		`{"event":"role_login","ext":{}}`,
		`{"event":"role_login","event_time_ms":1,"ext":{"role":`+roleIdentity+`,"login_at_ms":1}}`,
		`{"event":"role_active","event_time_ms":1,"ext":{"role":`+roleIdentity+`,"active_value":"1"}}`,
		`{"event":"role_create_effective","event_time_ms":1,"ext":{"role":`+roleIdentity+`,"active_value":1}}`,
		`{"event":"role_login","event_time_ms":1,"ext":{"role":`+roleIdentity+`,"family":{"id":"f","name":"x"}}}`,
	} {
		if out, err := adaptReportedEvent([]byte(body), "fangzhou"); err == nil || out != nil { t.Fatalf("accepted %s", body) }
	}
}

func TestStandardServerEventPlatformOutputUnchanged(t *testing.T) {
	at := int64(1793700000123)
	for _, kind := range []string{"", `,"server_open_type":1`, `,"server_open_type":2`} {
		fresh := model.ServerEventRequest{Event:"server_open", EventTimeMS:&at, Ext:json.RawMessage(`{"server_id":"s1","server_name":"一区"`+kind+`}`)}
		got, err := prepareServerEvent(fresh)
		if err != nil { t.Fatal(err) }
		old := model.ServerEventRequest{Event:"server_open", Ext:json.RawMessage(`{"server_id":"s1","server_name":"一区","open_at_ms":1793700000123}`)}
		if _, err := prepareServerEvent(old); err == nil { t.Fatal("accepted old server event format") }
		if len(got)==0 { t.Fatal("empty platform body") }
	}
}
