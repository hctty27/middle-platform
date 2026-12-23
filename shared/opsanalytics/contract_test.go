package opsanalytics

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEventTypePredicates(t *testing.T) {
	roleAllowed := []string{
		"role_create", "role_login", "role_offline",
		"role_level_up", "role_stage_pass", "role_active", "role_create_effective",
	}
	for _, ev := range roleAllowed {
		if !IsAnalyticsRoleEvent(ev) {
			t.Fatalf("expected role event %q to be allowed", ev)
		}
	}
	for _, ev := range []string{"role_chat", "server_online", "unknown"} {
		if IsAnalyticsRoleEvent(ev) {
			t.Fatalf("expected role event %q to be rejected", ev)
		}
	}
	for _, ev := range []string{"server_online", "server_open"} {
		if !IsAnalyticsServerEvent(ev) {
			t.Fatalf("expected server event %q to be allowed", ev)
		}
	}
	if IsAnalyticsServerEvent("role_login") {
		t.Fatal("role_login must not be treated as server event")
	}
	if !IsAnalyticsChatEvent("role_chat") || IsAnalyticsChatEvent("role_login") {
		t.Fatal("unexpected IsAnalyticsChatEvent result")
	}
	if ChatSubject(DefaultSubjectPrefix) != SubjectChat {
		t.Fatalf("unexpected ChatSubject: %s", ChatSubject(DefaultSubjectPrefix))
	}
	if strings.HasPrefix(DLQSubjectFor(DefaultSubjectPrefix), DefaultSubjectPrefix+".") {
		t.Fatalf("DLQ subject %q overlaps stream filter %q", DLQSubjectFor(DefaultSubjectPrefix), StreamFilterSubject(DefaultSubjectPrefix))
	}
}

func TestValidateMessages(t *testing.T) {
	id, err := NewEventID()
	if err != nil {
		t.Fatalf("NewEventID failed: %v", err)
	}
	role := RoleMessage{
		EventID:      id,
		GameID:       10,
		ChannelAppID: 20,
		Env:          "prod",
		EventType:    "role_stage_pass",
		EventTimeMS:  1766380800000,
		Ext:          json.RawMessage(`{"stage_id":"105"}`),
	}
	if err := role.Validate(); err != nil {
		t.Fatalf("valid role message failed: %v", err)
	}
	role.EventType = "role_chat"
	if err := role.Validate(); err == nil {
		t.Fatal("expected role_chat to fail validation")
	}

	srv := ServerMessage{
		EventID:       id,
		GameID:        10,
		RegionID:      11,
		ServerGroupID: 12,
		Env:           "test",
		EventType:     "server_online",
		EventTimeMS:   1766380800000,
		Ext:           json.RawMessage(`{"server_id":"1","online_count":10}`),
	}
	if err := srv.Validate(); err != nil {
		t.Fatalf("valid server message failed: %v", err)
	}
	srv.ServerGroupID = 0
	if err := srv.Validate(); err == nil {
		t.Fatal("expected missing server_group_id to fail validation")
	}

	chat := ChatMessage{
		EventID:      id,
		GameID:       10,
		ChannelAppID: 20,
		Env:          "prod",
		EventTimeMS:  1766380800000,
		Ext:          json.RawMessage(`{"chat_type":"local","content":"hi"}`),
	}
	if err := chat.Validate(); err != nil {
		t.Fatalf("valid chat message failed: %v", err)
	}
	chat.GameID = 0
	if err := chat.Validate(); err == nil {
		t.Fatal("expected missing game_id to fail chat validation")
	}
	chat.GameID = 10
	chat.EventID = "bad"
	if err := chat.Validate(); err == nil {
		t.Fatal("expected bad event_id to fail chat validation")
	}
}

func TestValidateNATSURL(t *testing.T) {
	good := []string{
		"nats://10.10.10.4:4222",
		"nats://user:pass@10.10.10.4:4222,tls://10.10.10.5:4222",
	}
	for _, u := range good {
		if err := ValidateNATSURL(u); err != nil {
			t.Fatalf("expected valid URL %q: %v", u, err)
		}
	}
	bad := []string{
		"",
		"http://10.10.10.4:4222",
		"nats://10.10.10.4:4222/path",
		"nats://10.10.10.4:4222, ",
	}
	for _, u := range bad {
		if err := ValidateNATSURL(u); err == nil {
			t.Fatalf("expected invalid URL %q to fail", u)
		}
	}
}
