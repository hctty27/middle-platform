package eventarchive

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"hitall.com/middle-platform/sdk-service/internal/service"
)

type chRow struct {
	chat   bool
	values []any
}

func chTable(chat bool) string {
	if chat {
		return "sdk_chat_message"
	}
	return "sdk_event_archive"
}
func chColumns(chat bool) string {
	if chat {
		return "id,channel_app_id,env,event_time,chat_type,content,message_id,sender_open_id,sender_role_id,sender_role_name,sender_server_id,sender_server_num,sender_server_name,sender_role_level,sender_vip_level,sender_recharge_cent,sender_ip,recipient_open_id,recipient_role_id,recipient_role_name,recipient_server_id,recipient_server_name,family_id,family_name,raw_data,created_at"
	}
	return "id,channel_app_id,env,event_type,open_id,role_id,role_name,server_id,server_name,role_level,vip_level,data,event_time,created_at"
}
func optionalLevel(v *int32) any {
	if v == nil || *v < 0 {
		return nil
	}
	return *v
}

func toCHRow(r service.EventArchiveRecord, created time.Time) (chRow, error) {
	if id, err := hex.DecodeString(r.ID); err != nil || len(id) != 16 || r.ChannelAppID <= 0 || (r.Env != "prod" && r.Env != "test") || r.EventType == "" || created.IsZero() {
		return chRow{}, ErrInvalidRecord
	}
	created = created.UTC().Truncate(time.Millisecond)
	var payload struct {
		MS  int64           `json:"event_time_ms"`
		Ext json.RawMessage `json:"ext"`
	}
	if json.Unmarshal(r.Data, &payload) != nil || payload.MS < 1e12 || payload.MS >= 10413792000000 {
		return chRow{}, ErrInvalidRecord
	}
	eventTime := time.UnixMilli(payload.MS).UTC()
	if r.EventType == chatEventType {
		row, err := parseChatMessage(r)
		if err != nil {
			return chRow{}, err
		}
		args := appendChatValues(make([]any, 0, 26), row)
		args[3] = eventTime
		args[24] = string(row.RawData)
		for i, arg := range args {
			switch x := arg.(type) {
			case sql.NullString:
				args[i], _ = x.Value()
			case sql.NullInt64:
				args[i], _ = x.Value()
			}
		}
		return chRow{chat: true, values: append(args, created)}, nil
	}
	var ext struct {
		Role struct {
			OpenID     string `json:"open_id"`
			RoleID     string `json:"role_id"`
			Name       string `json:"role_name"`
			ServerID   string `json:"original_server_id"`
			ServerName string `json:"original_server_name"`
			Level      *int32 `json:"role_level"`
			VIP        *int32 `json:"vip_level"`
		} `json:"role"`
	}
	// Optional projections must not reject an otherwise valid archive payload.
	_ = json.Unmarshal(payload.Ext, &ext)
	role := ext.Role
	return chRow{values: []any{r.ID, r.ChannelAppID, r.Env, r.EventType, role.OpenID, role.RoleID, role.Name, role.ServerID, role.ServerName, optionalLevel(role.Level), optionalLevel(role.VIP), string(r.Data), eventTime, created}}, nil
}

func writeCH(ctx context.Context, db *sql.DB, rows []chRow) error {
	if len(rows) == 0 {
		return nil
	}
	chat := rows[0].chat
	ctx = clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"async_insert": 0}))
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, "INSERT INTO "+chTable(chat)+" ("+chColumns(chat)+")")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, row := range rows {
		if row.chat != chat {
			return errors.New("ClickHouse 批次不能混合两张表")
		}
		if _, err = stmt.ExecContext(ctx, row.values...); err != nil {
			return err
		}
	}
	return tx.Commit()
}
