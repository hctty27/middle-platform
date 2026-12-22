package ch

import (
	"encoding/json"
	"testing"
	"time"

	"hitall.com/middle-platform/shared/opsanalytics"
)

func TestParseRoleMessage(t *testing.T) {
	id, _ := opsanalytics.NewEventID()
	loginMS := int64(1766380000000)
	offlineMS := loginMS + 375*1000
	now := time.UnixMilli(offlineMS + 1000)

	row, err := ParseRoleMessage(opsanalytics.RoleMessage{
		EventID:      id,
		GameID:       1,
		ChannelAppID: 2,
		Env:          "prod",
		EventType:    "role_offline",
		EventTimeMS:  offlineMS,
		Ext: json.RawMessage(`{
			"role": {
				"open_id": "o1",
				"role_id": "r1",
				"role_name": "Hero",
				"original_server_id": "101",
				"original_server_name": "S101",
				"role_level": 42,
				"vip_level": 3,
				"recharge_total_cent": 6400
			},
			"login_at_ms": 1766380000000
		}`),
	}, now)
	if err != nil {
		t.Fatalf("ParseRoleMessage failed: %v", err)
	}
	if row.OnlineDurationSec != 375 {
		t.Fatalf("online_duration_sec = %d, want 375", row.OnlineDurationSec)
	}
	if row.CurrentServerID != "101" {
		t.Fatalf("current_server_id fallback = %q, want 101", row.CurrentServerID)
	}

	// Huge duration should be capped at 7 days
	rowCap, err := ParseRoleMessage(opsanalytics.RoleMessage{
		EventID:      id,
		GameID:       1,
		ChannelAppID: 2,
		Env:          "prod",
		EventType:    "role_offline",
		EventTimeMS:  loginMS + (10 * 86400 * 1000),
		Ext:          json.RawMessage(`{"role":{"open_id":"o1"},"login_at_ms":1766380000000}`),
	}, now)
	if err != nil {
		t.Fatalf("cap parse failed: %v", err)
	}
	if rowCap.OnlineDurationSec != maxOnlineDurationSec {
		t.Fatalf("capped duration = %d, want %d", rowCap.OnlineDurationSec, maxOnlineDurationSec)
	}

	// Stage pass numeric parsing
	rowStage, err := ParseRoleMessage(opsanalytics.RoleMessage{
		EventID:      id,
		GameID:       1,
		ChannelAppID: 2,
		Env:          "test",
		EventType:    "role_stage_pass",
		EventTimeMS:  offlineMS,
		Ext:          json.RawMessage(`{"role":{"open_id":"o1","role_id":"r1","original_server_id":"1"},"stage_id":"105","previous_stage_id":"104"}`),
	}, now)
	if err != nil {
		t.Fatalf("stage parse failed: %v", err)
	}
	if rowStage.StageID != "105" || rowStage.StageNum != 105 || rowStage.PreviousStageID != "104" {
		t.Fatalf("unexpected stage fields: %+v", rowStage)
	}
}

func TestParseServerMessages(t *testing.T) {
	id, _ := opsanalytics.NewEventID()
	// 2026-12-22 14:07:33 Asia/Shanghai -> truncates to 14:05:00
	evTime := time.Date(2026, 12, 22, 14, 7, 33, 500_000_000, ShanghaiLoc)
	now := evTime.Add(time.Second)

	online, err := ParseServerOnlineMessage(opsanalytics.ServerMessage{
		EventID: id, GameID: 1, RegionID: 2, ServerGroupID: 3,
		Env: "prod", EventType: "server_online", EventTimeMS: evTime.UnixMilli(),
		Ext: json.RawMessage(`{"server_id":"101","server_name":"S101","online_count":88,"ios_online_count":20,"h5_online_count":68}`),
	}, now)
	if err != nil {
		t.Fatalf("ParseServerOnlineMessage failed: %v", err)
	}
	want5m := time.Date(2026, 12, 22, 14, 5, 0, 0, ShanghaiLoc)
	if !online.StatTime5m.Equal(want5m) {
		t.Fatalf("stat_time_5m = %v, want %v", online.StatTime5m, want5m)
	}
	if online.OnlineCount != 88 || online.IOSOnlineCount != 20 || online.H5OnlineCount != 68 {
		t.Fatalf("unexpected counts: %+v", online)
	}

	open, err := ParseServerOpenMessage(opsanalytics.ServerMessage{
		EventID: id, GameID: 1, RegionID: 2, ServerGroupID: 3,
		Env: "prod", EventType: "server_open", EventTimeMS: evTime.UnixMilli(),
		Ext: json.RawMessage(`{"server_id":"102","server_name":"S102","server_open_type":2}`),
	}, now)
	if err != nil {
		t.Fatalf("ParseServerOpenMessage failed: %v", err)
	}
	if open.ServerID != "102" || open.ServerOpenType != 2 {
		t.Fatalf("unexpected server_open row: %+v", open)
	}
}
