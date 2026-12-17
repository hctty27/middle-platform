package eventarchive

import (
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/nats-io/nats.go"
	"hitall.com/middle-platform/sdk-service/internal/service"
)

const chatEventType = "role_chat"

type chatActorPayload struct {
	OpenID             string `json:"open_id"`
	RoleID             string `json:"role_id"`
	RoleName           string `json:"role_name"`
	OriginalServerID   string `json:"original_server_id"`
	OriginalServerName string `json:"original_server_name"`
	RoleLevel          int64  `json:"role_level"`
	VipLevel           int64  `json:"vip_level"`
	RechargeTotalCent  *int64 `json:"recharge_total_cent"`
	IP                 string `json:"ip"`
}

type chatFamilyPayload struct {
	FamilyID   string `json:"family_id"`
	FamilyName string `json:"family_name"`
}

type chatExtPayload struct {
	ChatType  string             `json:"chat_type"`
	Content   string             `json:"content"`
	MessageID string             `json:"message_id"`
	Sender    *chatActorPayload  `json:"sender"`
	Recipient *chatActorPayload  `json:"recipient"`
	Family    *chatFamilyPayload `json:"family"`
}

type chatEventPayload struct {
	EventTimeMS int64           `json:"event_time_ms"`
	Ext         *chatExtPayload `json:"ext"`
}

type chatMessageRow struct {
	ID                  string
	ChannelAppID        int64
	Env                 string
	EventTimeMS         int64
	ChatType            string
	Content             string
	MessageID           sql.NullString
	SenderOpenID        string
	SenderRoleID        string
	SenderRoleName      string
	SenderServerID      string
	SenderServerNum     sql.NullInt64
	SenderServerName    string
	SenderRoleLevel     int64
	SenderVipLevel      int64
	SenderRechargeCent  sql.NullInt64
	SenderIP            sql.NullString
	RecipientOpenID     sql.NullString
	RecipientRoleID     sql.NullString
	RecipientRoleName   sql.NullString
	RecipientServerID   sql.NullString
	RecipientServerName sql.NullString
	FamilyID            sql.NullString
	FamilyName          sql.NullString
	RawData             json.RawMessage
}

type chatBatchEntry struct {
	msg *nats.Msg
	row chatMessageRow
}

func truncateRunes(value string, maxRunes int) string {
	if maxRunes <= 0 || len(value) <= maxRunes {
		return value
	}
	count := 0
	for idx := range value {
		if count == maxRunes {
			return value[:idx]
		}
		count++
	}
	return value
}

func nullableString(value string, maxRunes int) sql.NullString {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: truncateRunes(trimmed, maxRunes), Valid: true}
}

func parseServerNum(serverID string) sql.NullInt64 {
	if len(serverID) == 0 || len(serverID) > 18 {
		return sql.NullInt64{}
	}
	for i := 0; i < len(serverID); i++ {
		if serverID[i] < '0' || serverID[i] > '9' {
			return sql.NullInt64{}
		}
	}
	n, err := strconv.ParseInt(serverID, 10, 64)
	if err != nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: n, Valid: true}
}

func validChatType(chatType string) bool {
	switch chatType {
	case "private", "family", "local", "cross_server":
		return true
	default:
		return false
	}
}

func validChatActor(actor *chatActorPayload) bool {
	if actor == nil {
		return false
	}
	return strings.TrimSpace(actor.OpenID) != "" &&
		strings.TrimSpace(actor.RoleID) != "" &&
		strings.TrimSpace(actor.RoleName) != "" &&
		strings.TrimSpace(actor.OriginalServerID) != "" &&
		strings.TrimSpace(actor.OriginalServerName) != ""
}

func parseChatMessage(r service.EventArchiveRecord) (chatMessageRow, error) {
	var payload chatEventPayload
	if err := json.Unmarshal(r.Data, &payload); err != nil {
		return chatMessageRow{}, ErrInvalidRecord
	}
	if payload.EventTimeMS <= 0 || payload.Ext == nil || !validChatType(payload.Ext.ChatType) ||
		strings.TrimSpace(payload.Ext.Content) == "" || !validChatActor(payload.Ext.Sender) {
		return chatMessageRow{}, ErrInvalidRecord
	}
	sender := payload.Ext.Sender
	if sender.RoleLevel < 0 || sender.VipLevel < 0 {
		return chatMessageRow{}, ErrInvalidRecord
	}

	row := chatMessageRow{
		ID:               r.ID,
		ChannelAppID:     r.ChannelAppID,
		Env:              r.Env,
		EventTimeMS:      payload.EventTimeMS,
		ChatType:         payload.Ext.ChatType,
		Content:          payload.Ext.Content,
		MessageID:        nullableString(payload.Ext.MessageID, 128),
		SenderOpenID:     truncateRunes(strings.TrimSpace(sender.OpenID), 128),
		SenderRoleID:     truncateRunes(strings.TrimSpace(sender.RoleID), 128),
		SenderRoleName:   truncateRunes(strings.TrimSpace(sender.RoleName), 128),
		SenderServerID:   truncateRunes(strings.TrimSpace(sender.OriginalServerID), 128),
		SenderServerNum:  parseServerNum(strings.TrimSpace(sender.OriginalServerID)),
		SenderServerName: truncateRunes(strings.TrimSpace(sender.OriginalServerName), 128),
		SenderRoleLevel:  sender.RoleLevel,
		SenderVipLevel:   sender.VipLevel,
		SenderIP:         nullableString(sender.IP, 64),
		RawData:          r.Data,
	}
	if sender.RechargeTotalCent != nil && *sender.RechargeTotalCent >= 0 {
		row.SenderRechargeCent = sql.NullInt64{Int64: *sender.RechargeTotalCent, Valid: true}
	}

	switch payload.Ext.ChatType {
	case "private":
		if !validChatActor(payload.Ext.Recipient) {
			return chatMessageRow{}, ErrInvalidRecord
		}
		rec := payload.Ext.Recipient
		row.RecipientOpenID = nullableString(rec.OpenID, 128)
		row.RecipientRoleID = nullableString(rec.RoleID, 128)
		row.RecipientRoleName = nullableString(rec.RoleName, 128)
		row.RecipientServerID = nullableString(rec.OriginalServerID, 128)
		row.RecipientServerName = nullableString(rec.OriginalServerName, 128)
	case "family":
		fam := payload.Ext.Family
		if fam == nil || strings.TrimSpace(fam.FamilyID) == "" || strings.TrimSpace(fam.FamilyName) == "" {
			return chatMessageRow{}, ErrInvalidRecord
		}
		row.FamilyID = nullableString(fam.FamilyID, 128)
		row.FamilyName = nullableString(fam.FamilyName, 128)
	}
	return row, nil
}

func chatBatchSQL(entries []chatBatchEntry) (string, []any) {
	const columnCount = 25
	values := make([]string, len(entries))
	args := make([]any, 0, len(entries)*columnCount)
	const placeholder = "(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)"
	for i, e := range entries {
		values[i] = placeholder
		args = appendChatValues(args, e.row)
	}
	return chatInsertPrefix + strings.Join(values, ",") + " ON DUPLICATE KEY UPDATE id=id", args
}

func appendChatValues(args []any, r chatMessageRow) []any {
	return append(args,
		r.ID, r.ChannelAppID, r.Env, r.EventTimeMS, r.ChatType, r.Content, r.MessageID,
		r.SenderOpenID, r.SenderRoleID, r.SenderRoleName, r.SenderServerID, r.SenderServerNum,
		r.SenderServerName, r.SenderRoleLevel, r.SenderVipLevel, r.SenderRechargeCent, r.SenderIP,
		r.RecipientOpenID, r.RecipientRoleID, r.RecipientRoleName, r.RecipientServerID, r.RecipientServerName,
		r.FamilyID, r.FamilyName, []byte(r.RawData),
	)
}

const chatInsertPrefix = "INSERT INTO sdk_chat_message " +
	"(id,channel_app_id,env,event_time_ms,chat_type,content,message_id," +
	"sender_open_id,sender_role_id,sender_role_name,sender_server_id,sender_server_num," +
	"sender_server_name,sender_role_level,sender_vip_level,sender_recharge_cent,sender_ip," +
	"recipient_open_id,recipient_role_id,recipient_role_name,recipient_server_id,recipient_server_name," +
	"family_id,family_name,raw_data) VALUES "
