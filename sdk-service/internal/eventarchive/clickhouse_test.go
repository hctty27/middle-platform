package eventarchive

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"hitall.com/middle-platform/sdk-service/internal/service"
)

func chSample(chat bool) service.EventArchiveRecord {
	r := service.EventArchiveRecord{ID: "1234567890abcdef1234567890abcdef", ChannelAppID: 71, Env: "test", EventType: "role_login", Data: json.RawMessage(`{"event_time_ms":1793700000123,"ext":{"role":{"open_id":"abc","role_id":"x","original_server_id":"007","role_level":0,"vip_level":3}},"large":9007199254740993}`)}
	if chat {
		r.ID = "2234567890abcdef1234567890abcdef"
		r.EventType = "role_chat"
		r.Data = json.RawMessage(`{"event_time_ms":1793700000123,"ext":{"chat_type":"local","content":"测试聊天","sender":{"open_id":"abc","role_id":"x","role_name":"甲","original_server_id":"007","original_server_name":"一区"}}}`)
	}
	return r
}

func TestClickHouseConversion(t *testing.T) {
	now := time.UnixMilli(1793700000999).Add(10 * time.Microsecond)
	for _, chat := range []bool{false, true} {
		r := chSample(chat)
		row, err := toCHRow(r, now)
		if err != nil {
			t.Fatal(err)
		}
		again, err := toCHRow(r, now.In(time.FixedZone("UTC+8", 28800)))
		if err != nil || !reflect.DeepEqual(row, again) {
			t.Fatal("unstable replay")
		}
		names := strings.Split(chColumns(chat), ",")
		if len(names) != len(row.values) || row.chat != chat {
			t.Fatal("schema mismatch")
		}
		m := map[string]any{}
		for i, col := range names {
			m[col] = row.values[i]
		}
		if m["created_at"] != now.UTC().Truncate(time.Millisecond) || m["event_time"] != time.UnixMilli(1793700000123).UTC() {
			t.Fatal("incorrect timestamps")
		}
		if chat {
			if m["raw_data"] != string(r.Data) || m["sender_server_num"] != int64(7) || m["recipient_role_id"] != nil || m["sender_ip"] != nil {
				t.Fatal("chat mapping")
			}
		} else if m["data"] != string(r.Data) || m["open_id"] != "abc" || m["server_id"] != "007" || m["role_level"] != int32(0) || m["vip_level"] != int32(3) {
			t.Fatal("event mapping")
		}
		lines, err := manifestLines([]chRow{row})
		var entry liveEntry
		if err != nil || json.Unmarshal(lines, &entry) != nil || entry.ID != r.ID || entry.Created != now.UnixMilli() || entry.Chat != chat || len(entry.Digest) != 64 || strings.Contains(string(lines), "测试聊天") {
			t.Fatal("invalid manifest")
		}
	}
}
func TestRoleLevelUpClickHouseProjection(t *testing.T) {
	now := time.UnixMilli(1793700000999)
	r := service.EventArchiveRecord{
		ID:           "3234567890abcdef1234567890abcdef",
		ChannelAppID: 71,
		Env:          "prod",
		EventType:    "role_level_up",
		Data:         json.RawMessage(`{"event":"role_level_up","event_time_ms":1793700000123,"ext":{"role":{"open_id":"u1","role_id":"r1","role_name":"角色甲","original_server_id":"1001","original_server_name":"一区","role_level":25,"vip_level":4},"previous_level":24}}`),
	}
	row, err := toCHRow(r, now)
	if err != nil {
		t.Fatal(err)
	}
	if row.chat {
		t.Fatal("role_level_up must go to sdk_event_archive")
	}
	names := strings.Split(chColumns(false), ",")
	m := map[string]any{}
	for i, col := range names {
		m[col] = row.values[i]
	}
	if m["event_type"] != "role_level_up" ||
		m["open_id"] != "u1" ||
		m["role_id"] != "r1" ||
		m["role_name"] != "角色甲" ||
		m["server_id"] != "1001" ||
		m["server_name"] != "一区" ||
		m["role_level"] != int32(25) ||
		m["vip_level"] != int32(4) ||
		m["data"] != string(r.Data) {
		t.Fatalf("unexpected role_level_up projection: %+v", m)
	}
}
func TestRoleStagePassClickHouseProjection(t *testing.T) {
	now := time.UnixMilli(1793700000999)
	r := service.EventArchiveRecord{
		ID:           "4234567890abcdef1234567890abcdef",
		ChannelAppID: 71,
		Env:          "prod",
		EventType:    "role_stage_pass",
		Data:         json.RawMessage(`{"event":"role_stage_pass","event_time_ms":1793700000123,"ext":{"role":{"open_id":"u1","role_id":"r1","role_name":"角色甲","original_server_id":"1001","original_server_name":"一区","role_level":25,"vip_level":4},"stage_id":"100105","stage_name":"第一章-第5关","previous_stage_id":"100104"}}`),
	}
	row, err := toCHRow(r, now)
	if err != nil {
		t.Fatal(err)
	}
	if row.chat {
		t.Fatal("role_stage_pass must go to sdk_event_archive")
	}
	names := strings.Split(chColumns(false), ",")
	m := map[string]any{}
	for i, col := range names {
		m[col] = row.values[i]
	}
	if m["event_type"] != "role_stage_pass" ||
		m["open_id"] != "u1" ||
		m["role_id"] != "r1" ||
		m["role_name"] != "角色甲" ||
		m["server_id"] != "1001" ||
		m["server_name"] != "一区" ||
		m["role_level"] != int32(25) ||
		m["vip_level"] != int32(4) ||
		m["data"] != string(r.Data) {
		t.Fatalf("unexpected role_stage_pass projection: %+v", m)
	}
}

func TestCHInvalidTimestamp(t *testing.T) {
	r := chSample(false)
	for _, raw := range []string{`{}`, `{"event_time_ms":1793700000}`, `{"event_time_ms":1793700000123456}`, `{"event_time_ms":"invalid"}`} {
		r.Data = []byte(raw)
		if _, err := toCHRow(r, time.Now()); !errors.Is(err, ErrInvalidRecord) {
			t.Fatal("invalid time accepted")
		}
	}
}
func TestCHBufferLimits(t *testing.T) {
	now := time.Now()
	for _, chat := range []bool{false, true} {
		var b chBuffer
		b.add(&nats.Msg{Data: []byte("x")}, chRow{chat: chat}, now)
		if b.due(now) || b.due(now.Add(time.Second)) != chat || !b.due(now.Add(2*time.Second)) {
			t.Fatal("flush deadline")
		}
		b.bytes = chBatchBytes
		if !b.due(now) {
			t.Fatal("byte limit ignored")
		}
	}
}
func TestCHSchemaOrder(t *testing.T) {
	for _, name := range []string{"standalone", "replicated"} {
		raw, err := os.ReadFile("../../../db/clickhouse/" + name + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		for _, chat := range []bool{false, true} {
			_, ddl, ok := strings.Cut(strings.ReplaceAll(string(raw), "\r\n", "\n"), "CREATE TABLE sdk_analytics."+chTable(chat)+"\n(\n")
			if !ok {
				t.Fatal("table missing")
			}
			columns, _, _ := strings.Cut(ddl, "\n)")
			var names []string
			for _, line := range strings.Split(columns, "\n") {
				names = append(names, strings.Fields(line)[0])
			}
			if strings.Join(names, ",") != chColumns(chat) || strings.Count(columns, "DateTime64(") != 2 {
				t.Fatal("DDL and row order differ")
			}
		}
	}
}

// This fixture requires an empty disposable database provisioned with standalone.sql.
func TestCHNativeRoundTrip(t *testing.T) {
	dsn := os.Getenv("SDK_ARCHIVE_DISPOSABLE_CLICKHOUSE_TEST_DSN")
	if dsn == "" {
		t.Skip("no disposable ClickHouse fixture")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	w, err := openCHWriter(ctx, dsn, "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer w.close()
	var database string
	if err = w.db.QueryRowContext(ctx, "SELECT currentDatabase()").Scan(&database); err != nil || !strings.HasPrefix(database, "test_archive_") {
		t.Fatal("requires test_archive_* database")
	}
	for _, chat := range []bool{false, true} {
		r := chSample(chat)
		row, err := toCHRow(r, time.UnixMilli(1793700000999))
		if err != nil {
			t.Fatal(err)
		}
		if err = writeCH(ctx, w.db, []chRow{row, row}); err != nil {
			t.Fatalf("write: %T", err)
		}
		rows, err := w.db.QueryContext(ctx, "SELECT "+chColumns(chat)+" FROM "+chTable(chat)+" FINAL WHERE id=?", r.ID)
		if err != nil {
			t.Fatalf("query: %T", err)
		}
		defer rows.Close()
		if !rows.Next() {
			t.Fatal("missing row")
		}
		got, err := scanMigrationRow(rows, chat, false)
		if err != nil || !sameMigrationRow(row, got) || rows.Next() || rows.Err() != nil {
			t.Fatal("round trip mismatch")
		}
	}
}
