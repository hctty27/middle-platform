package ingest

import (
	"testing"
	"time"
)

func TestParseArchiveRecord(t *testing.T) {
	meta := map[int64]ChannelMeta{
		10: {GameID: 1, ProdServerGroupID: 100, ProdRegionID: 20, TestServerGroupID: 101, TestRegionID: 21},
		11: {GameID: 1}, // unbound channel app
		12: {GameID: 1, ProdRegionID: 20, ProdServerGroupID: 100},
		13: {GameID: 1, ProdRegionID: 20, ProdServerGroupID: 102},
	}
	seen := map[string]struct{}{}
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	// Role login preserves original 32-char ID
	kind, role, _, _, err := ParseArchiveRecord(rawArchiveRecord{
		ID: "0123456789abcdef0123456789abcdef", ChannelAppID: 10, EventType: "role_login", Env: "prod",
		Data:      []byte(`{"event":"role_login","event_time_ms":1766380800000,"ext":{"role":{"open_id":"o1","role_id":"r1","role_name":"A","original_server_id":"1"}}}`),
		CreatedAt: now,
	}, meta, seen)
	if err != nil || kind != "role" || role.EventID != "0123456789abcdef0123456789abcdef" || role.GameID != 1 {
		t.Fatalf("role parse failed: kind=%s err=%v role=%+v", kind, err, role)
	}

	// role_chat is skipped
	kind, _, _, _, err = ParseArchiveRecord(rawArchiveRecord{
		ID: "0123456789abcdef0123456789abcde0", ChannelAppID: 10, EventType: "role_chat", Env: "prod",
		Data: []byte(`{}`), CreatedAt: now,
	}, meta, seen)
	if err != nil || kind != "skip" {
		t.Fatalf("role_chat must be skipped: kind=%s err=%v", kind, err)
	}

	// server_online dedups across channel apps within the same 5m window
	onlineJSON := []byte(`{"event":"server_online","event_time_ms":1766380800000,"ext":{"server_id":"1","server_name":"S1","online_count":50}}`)
	kind, _, on, _, err := ParseArchiveRecord(rawArchiveRecord{
		ID: "11111111111111111111111111111111", ChannelAppID: 10, EventType: "server_online", Env: "prod",
		Data: onlineJSON, CreatedAt: now,
	}, meta, seen)
	if err != nil || kind != "server_online" || on.RegionID != 20 || on.ServerGroupID != 100 || on.OnlineCount != 50 {
		t.Fatalf("first server_online failed: kind=%s err=%v on=%+v", kind, err, on)
	}
	kind, _, _, _, err = ParseArchiveRecord(rawArchiveRecord{
		ID: "22222222222222222222222222222222", ChannelAppID: 12, EventType: "server_online", Env: "prod",
		Data: onlineJSON, CreatedAt: now,
	}, meta, seen)
	if err != nil || kind != "dedup_online" {
		t.Fatalf("duplicate server_online should dedup: kind=%s err=%v", kind, err)
	}

	kind, _, on, _, err = ParseArchiveRecord(rawArchiveRecord{
		ID: "44444444444444444444444444444444", ChannelAppID: 13, EventType: "server_online", Env: "prod",
		Data: onlineJSON, CreatedAt: now,
	}, meta, seen)
	if err != nil || kind != "server_online" || on.ServerGroupID != 102 {
		t.Fatalf("same number in sibling group dropped: %s %v", kind, err)
	}

	// server_open on unbound channel app still parses with region_id=0
	kind, _, _, op, err := ParseArchiveRecord(rawArchiveRecord{
		ID: "33333333333333333333333333333333", ChannelAppID: 11, EventType: "server_open", Env: "test",
		Data:      []byte(`{"event":"server_open","event_time_ms":1766380800000,"ext":{"server_id":"2","server_name":"S2","server_open_type":1}}`),
		CreatedAt: now,
	}, meta, seen)
	if err != nil || kind != "server_open" || op.RegionID != 0 || op.ServerID != "2" {
		t.Fatalf("unbound server_open failed: kind=%s err=%v op=%+v", kind, err, op)
	}
}
