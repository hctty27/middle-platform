package ch

import (
	"context"
	"fmt"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
)

func syncInsertCtx(ctx context.Context) context.Context {
	return clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"async_insert": 0}))
}

func (c *Client) InsertRoleEvents(ctx context.Context, rows []RoleEventRow) error {
	if len(rows) == 0 {
		return nil
	}
	query := fmt.Sprintf(`INSERT INTO %s.dwd_role_event (
		event_id, game_id, channel_app_id, env, event_type, event_time,
		open_id, role_id, role_name, original_server_id, original_server_name,
		current_server_id, current_server_name,
		role_level, previous_level, vip_level, reincarnation_level, recharge_total_cent,
		profession_id, profession_name,
		stage_id, previous_stage_id, stage_num,
		online_duration_sec, active_value, effective_value,
		os, device_brand, ip, ingested_at
	)`, c.database)
	batch, err := c.conn.PrepareBatch(syncInsertCtx(ctx), query)
	if err != nil {
		return err
	}
	defer batch.Close()
	for _, r := range rows {
		if err := batch.Append(
			r.EventID, r.GameID, r.ChannelAppID, r.Env, r.EventType, r.EventTime,
			r.OpenID, r.RoleID, r.RoleName, r.OriginalServerID, r.OriginalServerName,
			r.CurrentServerID, r.CurrentServerName,
			r.RoleLevel, r.PreviousLevel, r.VIPLevel, r.ReincarnationLevel, r.RechargeTotalCent,
			r.ProfessionID, r.ProfessionName,
			r.StageID, r.PreviousStageID, r.StageNum,
			r.OnlineDurationSec, r.ActiveValue, r.EffectiveValue,
			r.OS, r.DeviceBrand, r.IP, r.IngestedAt,
		); err != nil {
			return err
		}
	}
	return batch.Send()
}

func (c *Client) InsertServerOnline(ctx context.Context, rows []ServerOnlineRow) error {
	if len(rows) == 0 {
		return nil
	}
	query := fmt.Sprintf(`INSERT INTO %s.dwd_server_online (
		game_id, region_id, server_group_id, env, server_id, server_name,
		stat_time_5m, event_time,
		online_count, ios_online_count, android_online_count, pc_online_count, h5_online_count, other_online_count,
		ingested_at
	)`, c.database)
	batch, err := c.conn.PrepareBatch(syncInsertCtx(ctx), query)
	if err != nil {
		return err
	}
	defer batch.Close()
	for _, r := range rows {
		if err := batch.Append(
			r.GameID, r.RegionID, r.ServerGroupID, r.Env, r.ServerID, r.ServerName,
			r.StatTime5m, r.EventTime,
			r.OnlineCount, r.IOSOnlineCount, r.AndroidOnlineCount, r.PCOnlineCount, r.H5OnlineCount, r.OtherOnlineCount,
			r.IngestedAt,
		); err != nil {
			return err
		}
	}
	return batch.Send()
}

func (c *Client) InsertServerOpen(ctx context.Context, rows []ServerOpenRow) error {
	if len(rows) == 0 {
		return nil
	}
	query := fmt.Sprintf(`INSERT INTO %s.dwd_server_open (
		game_id, region_id, server_group_id, env, server_id, server_name,
		server_open_type, open_time, ingested_at
	)`, c.database)
	batch, err := c.conn.PrepareBatch(syncInsertCtx(ctx), query)
	if err != nil {
		return err
	}
	defer batch.Close()
	for _, r := range rows {
		if err := batch.Append(
			r.GameID, r.RegionID, r.ServerGroupID, r.Env, r.ServerID, r.ServerName,
			r.ServerOpenType, r.OpenTime, r.IngestedAt,
		); err != nil {
			return err
		}
	}
	return batch.Send()
}

const orderColumns = `order_id, game_id, channel_app_id, appid, env, game_order_id, platform_order_no,
		open_id, role_id, original_server_id, current_server_id, product_id, product_name,
		amount_cent, paid_amount_cent, currency,
		payment_status, notify_status, created_at, paid_at, updated_at`

func (c *Client) VerifyOrderTarget(ctx context.Context) error {
	rows, err := c.conn.Query(ctx, fmt.Sprintf("SELECT %s FROM %s.dwd_game_order LIMIT 0", orderColumns, c.database))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
	}
	return rows.Err()
}

func (c *Client) InsertGameOrders(ctx context.Context, rows []GameOrderRow) error {
	if len(rows) == 0 {
		return nil
	}
	query := fmt.Sprintf(`INSERT INTO %s.dwd_game_order (%s)`, c.database, orderColumns)
	batch, err := c.conn.PrepareBatch(syncInsertCtx(ctx), query)
	if err != nil {
		return err
	}
	defer batch.Close()
	for _, r := range rows {
		currency := r.Currency
		if currency == "" {
			currency = "CNY"
		}
		if err := batch.Append(
			r.OrderID, r.GameID, r.ChannelAppID, r.AppID, r.Env, r.GameOrderID, r.PlatformOrderNo,
			r.OpenID, r.RoleID, r.OriginalServerID, r.CurrentServerID, r.ProductID, r.ProductName,
			r.AmountCent, r.PaidAmountCent, currency,
			r.PaymentStatus, r.NotifyStatus, r.CreatedAt, r.PaidAt, r.UpdatedAt,
		); err != nil {
			return err
		}
	}
	return batch.Send()
}

// MaxOrderUpdatedAt 返回 dwd_game_order 当前最大 updated_at（空表返回 ok=false）。
func (c *Client) MaxOrderUpdatedAt(ctx context.Context) (time.Time, bool, error) {
	query := fmt.Sprintf("SELECT count(), max(updated_at) FROM %s.dwd_game_order", c.database)
	var cnt uint64
	var maxAt time.Time
	if err := c.conn.QueryRow(ctx, query).Scan(&cnt, &maxAt); err != nil {
		return time.Time{}, false, err
	}
	if cnt == 0 || maxAt.IsZero() {
		return time.Time{}, false, nil
	}
	return maxAt.UTC(), true, nil
}

// InsertChatMessages 批量写入结构化聊天明细（不含 raw_data）。
func (c *Client) InsertChatMessages(ctx context.Context, rows []ChatMessageRow) error {
	if len(rows) == 0 {
		return nil
	}
	query := fmt.Sprintf(`INSERT INTO %s.dwd_chat_message (
		id, game_id, channel_app_id, env, event_time, chat_type, content, message_id,
		sender_open_id, sender_role_id, sender_role_name, sender_server_id, sender_server_num,
		sender_server_name, sender_role_level, sender_vip_level, sender_recharge_cent, sender_ip,
		recipient_open_id, recipient_role_id, recipient_role_name, recipient_server_id, recipient_server_name,
		family_id, family_name, ingested_at
	)`, c.database)
	batch, err := c.conn.PrepareBatch(syncInsertCtx(ctx), query)
	if err != nil {
		return err
	}
	defer batch.Close()
	for _, r := range rows {
		if err := batch.Append(
			r.ID, r.GameID, r.ChannelAppID, r.Env, r.EventTime, r.ChatType, r.Content, r.MessageID,
			r.SenderOpenID, r.SenderRoleID, r.SenderRoleName, r.SenderServerID, r.SenderServerNum,
			r.SenderServerName, r.SenderRoleLevel, r.SenderVipLevel, r.SenderRechargeCent, r.SenderIP,
			r.RecipientOpenID, r.RecipientRoleID, r.RecipientRoleName, r.RecipientServerID, r.RecipientServerName,
			r.FamilyID, r.FamilyName, r.IngestedAt,
		); err != nil {
			return err
		}
	}
	return batch.Send()
}
