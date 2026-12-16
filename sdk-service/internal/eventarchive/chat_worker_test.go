package eventarchive

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"hitall.com/middle-platform/sdk-service/internal/service"
)

func TestParseChatMessageAllChannels(t *testing.T) {
	t.Run("private with numeric server and optional fields", func(t *testing.T) {
		rec := service.EventArchiveRecord{
			ID:           "0123456789abcdef0123456789abcdef",
			ChannelAppID: 12,
			EventType:    "role_chat",
			Env:          "prod",
			Data: json.RawMessage(`{
				"event":"role_chat",
				"event_time_ms":1765800237000,
				"ext":{
					"chat_type":"private",
					"content":"忙吗 过一下元神",
					"message_id":"msg-101",
					"sender":{
						"open_id":"open-s1",
						"role_id":"2554182",
						"role_name":"听潮",
						"original_server_id":"16",
						"original_server_name":"红月16服",
						"role_level":120,
						"vip_level":16,
						"recharge_total_cent":64800,
						"ip":"42.6.159.18"
					},
					"recipient":{
						"open_id":"open-r1",
						"role_id":"2553819",
						"role_name":"浊酒",
						"original_server_id":"16",
						"original_server_name":"红月16服"
					}
				}
			}`),
		}
		row, err := parseChatMessage(rec)
		if err != nil {
			t.Fatalf("unexpected parse error: %v", err)
		}
		if row.EventTimeMS != 1765800237000 || row.ChatType != "private" || row.Content != "忙吗 过一下元神" {
			t.Fatalf("unexpected core fields: %+v", row)
		}
		if !row.SenderServerNum.Valid || row.SenderServerNum.Int64 != 16 {
			t.Fatalf("expected numeric server id 16, got %+v", row.SenderServerNum)
		}
		if !row.SenderRechargeCent.Valid || row.SenderRechargeCent.Int64 != 64800 {
			t.Fatalf("expected recharge 64800, got %+v", row.SenderRechargeCent)
		}
		if !row.SenderIP.Valid || row.SenderIP.String != "42.6.159.18" {
			t.Fatalf("expected sender IP, got %+v", row.SenderIP)
		}
		if !row.RecipientRoleID.Valid || row.RecipientRoleID.String != "2553819" ||
			!row.RecipientRoleName.Valid || row.RecipientRoleName.String != "浊酒" {
			t.Fatalf("unexpected recipient: %+v", row)
		}
		if row.FamilyID.Valid || row.FamilyName.Valid {
			t.Fatalf("unexpected family fields on private message: %+v", row)
		}
	})

	t.Run("family with non-numeric server", func(t *testing.T) {
		rec := service.EventArchiveRecord{
			ID:           "fedcba9876543210fedcba9876543210",
			ChannelAppID: 15,
			EventType:    "role_chat",
			Env:          "test",
			Data: json.RawMessage(`{
				"event":"role_chat",
				"event_time_ms":1765800300000,
				"ext":{
					"chat_type":"family",
					"content":"晚上打BOSS",
					"sender":{
						"open_id":"open-s2",
						"role_id":"r2",
						"role_name":"飞虎",
						"original_server_id":"s11",
						"original_server_name":"朔风11服",
						"role_level":85,
						"vip_level":5
					},
					"family":{
						"family_id":"f-88",
						"family_name":"凌霄殿"
					}
				}
			}`),
		}
		row, err := parseChatMessage(rec)
		if err != nil {
			t.Fatalf("unexpected parse error: %v", err)
		}
		if row.SenderServerNum.Valid {
			t.Fatalf("expected null SenderServerNum for s11, got %+v", row.SenderServerNum)
		}
		if !row.FamilyID.Valid || row.FamilyID.String != "f-88" || !row.FamilyName.Valid || row.FamilyName.String != "凌霄殿" {
			t.Fatalf("unexpected family fields: %+v", row)
		}
	})

	for _, channel := range []string{"local", "cross_server"} {
		t.Run(channel, func(t *testing.T) {
			rec := service.EventArchiveRecord{
				ID:           "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				ChannelAppID: 1,
				EventType:    "role_chat",
				Env:          "prod",
				Data: json.RawMessage(`{
					"event":"role_chat",
					"event_time_ms":1765800300000,
					"ext":{
						"chat_type":"` + channel + `",
						"content":"世界频道喊话",
						"sender":{
							"open_id":"u1",
							"role_id":"r1",
							"role_name":"侠客",
							"original_server_id":"101",
							"original_server_name":"101服",
							"role_level":10,
							"vip_level":0
						}
					}
				}`),
			}
			row, err := parseChatMessage(rec)
			if err != nil {
				t.Fatalf("unexpected parse error for %s: %v", channel, err)
			}
			if row.ChatType != channel || row.RecipientRoleID.Valid || row.FamilyID.Valid {
				t.Fatalf("unexpected row for %s: %+v", channel, row)
			}
		})
	}
}

func TestParseChatMessageRejectsInvalidPayloads(t *testing.T) {
	cases := map[string]string{
		"bad_json":         `{`,
		"missing_time":     `{"ext":{"chat_type":"local","content":"hi","sender":{"open_id":"u1","role_id":"r1","role_name":"n","original_server_id":"1","original_server_name":"s1"}}}`,
		"bad_chat_type":    `{"event_time_ms":1,"ext":{"chat_type":"world","content":"hi","sender":{"open_id":"u1","role_id":"r1","role_name":"n","original_server_id":"1","original_server_name":"s1"}}}`,
		"blank_content":    `{"event_time_ms":1,"ext":{"chat_type":"local","content":"   ","sender":{"open_id":"u1","role_id":"r1","role_name":"n","original_server_id":"1","original_server_name":"s1"}}}`,
		"missing_private":  `{"event_time_ms":1,"ext":{"chat_type":"private","content":"hi","sender":{"open_id":"u1","role_id":"r1","role_name":"n","original_server_id":"1","original_server_name":"s1"}}}`,
		"missing_family":   `{"event_time_ms":1,"ext":{"chat_type":"family","content":"hi","sender":{"open_id":"u1","role_id":"r1","role_name":"n","original_server_id":"1","original_server_name":"s1"}}}`,
		"missing_sender":   `{"event_time_ms":1,"ext":{"chat_type":"local","content":"hi"}}`,
		"negative_vip":     `{"event_time_ms":1,"ext":{"chat_type":"local","content":"hi","sender":{"open_id":"u1","role_id":"r1","role_name":"n","original_server_id":"1","original_server_name":"s1","role_level":1,"vip_level":-1}}}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := parseChatMessage(service.EventArchiveRecord{
				ID:           "0123456789abcdef0123456789abcdef",
				ChannelAppID: 1,
				EventType:    "role_chat",
				Env:          "prod",
				Data:         json.RawMessage(raw),
			})
			if err == nil {
				t.Fatalf("expected error for %s, got nil", name)
			}
		})
	}
}

func TestChatBatchSQLShape(t *testing.T) {
	entries := []chatBatchEntry{
		{row: chatMessageRow{
			ID: "0123456789abcdef0123456789abcdef", ChannelAppID: 1, Env: "prod",
			EventTimeMS: 1000, ChatType: "local", Content: "hi",
			SenderOpenID: "o1", SenderRoleID: "r1", SenderRoleName: "n1",
			SenderServerID: "1", SenderServerNum: sql.NullInt64{Int64: 1, Valid: true},
			SenderServerName: "s1", RawData: json.RawMessage(`{}`),
		}},
		{row: chatMessageRow{
			ID: "fedcba9876543210fedcba9876543210", ChannelAppID: 2, Env: "test",
			EventTimeMS: 2000, ChatType: "cross_server", Content: "hello",
			SenderOpenID: "o2", SenderRoleID: "r2", SenderRoleName: "n2",
			SenderServerID: "s2", SenderServerName: "s2", RawData: json.RawMessage(`{}`),
		}},
	}
	query, args := chatBatchSQL(entries)
	if !strings.HasPrefix(query, "INSERT INTO sdk_chat_message ") || !strings.HasSuffix(query, " ON DUPLICATE KEY UPDATE id=id") {
		t.Fatalf("unexpected query prefix/suffix: %s", query)
	}
	if len(args) != 50 {
		t.Fatalf("expected 50 args (2 rows * 25 columns), got %d", len(args))
	}
	if got := strings.Count(query, "?"); got != len(args) {
		t.Fatalf("placeholder count %d != args count %d", got, len(args))
	}
}
