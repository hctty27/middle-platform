package ingest

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/shared/opsanalytics"
)

// ChannelMeta 描述历史归档记录反查所需的渠道包与区服组归属。
type ChannelMeta struct {
	GameID            int64
	ProdServerGroupID int64
	TestServerGroupID int64
	ProdRegionID      int64
	TestRegionID      int64
}

// ArchiveBackfillOptions 控制历史归档 / 聊天迁移范围与批大小。
type ArchiveBackfillOptions struct {
	Storage   string // "mysql" | "clickhouse"
	FromUTC   *time.Time
	ToUTC     *time.Time
	BatchSize int
}

// ArchiveBackfillStats 记录旧 sdk_event_archive 迁移结果。
type ArchiveBackfillStats struct {
	Scanned             uint64
	RoleWritten         uint64
	ServerOnlineWritten uint64
	ServerOpenWritten   uint64
	ServerOnlineDeduped uint64
	Skipped             uint64
	Invalid             uint64
}

// ChatBackfillStats 记录旧 sdk_chat_message 迁移结果。
type ChatBackfillStats struct {
	Scanned uint64
	Written uint64
	Skipped uint64
}

// LoadChannelMeta 从 config_center 加载 channel_app_id -> game_id/region_id/server_group_id 映射。
func LoadChannelMeta(ctx context.Context, db *sql.DB) (map[int64]ChannelMeta, error) {
	regionByGroup := make(map[int64]int64)
	gRows, err := db.QueryContext(ctx, `SELECT id, COALESCE(region_id, 0) FROM config_node WHERE node_type = 'server_group'`)
	if err != nil {
		return nil, fmt.Errorf("加载 server_group 归属失败: %w", err)
	}
	defer gRows.Close()
	for gRows.Next() {
		var gid, rid int64
		if err := gRows.Scan(&gid, &rid); err != nil {
			return nil, err
		}
		regionByGroup[gid] = rid
	}
	if err := gRows.Err(); err != nil {
		return nil, err
	}

	out := make(map[int64]ChannelMeta)
	rows, err := db.QueryContext(ctx, `SELECT id, game_id, COALESCE(prod_server_group_id, 0), COALESCE(test_server_group_id, 0) FROM sdk_channel_app`)
	if err != nil {
		return nil, fmt.Errorf("加载 sdk_channel_app 映射失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var appID int64
		var m ChannelMeta
		if err := rows.Scan(&appID, &m.GameID, &m.ProdServerGroupID, &m.TestServerGroupID); err != nil {
			return nil, err
		}
		if m.ProdServerGroupID > 0 {
			m.ProdRegionID = regionByGroup[m.ProdServerGroupID]
		}
		if m.TestServerGroupID > 0 {
			m.TestRegionID = regionByGroup[m.TestServerGroupID]
		}
		out[appID] = m
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (m ChannelMeta) serverScope(env string) (regionID, groupID int64) {
	switch env {
	case "prod":
		return m.ProdRegionID, m.ProdServerGroupID
	case "test":
		return m.TestRegionID, m.TestServerGroupID
	default:
		return 0, 0
	}
}

func validHexID32(s string) bool {
	if len(s) != 32 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

type rawArchiveRecord struct {
	ID           string
	ChannelAppID int64
	EventType    string
	Env          string
	Data         []byte
	FallbackTime time.Time
	CreatedAt    time.Time
}

type archiveEnvelope struct {
	EventTimeMS int64           `json:"event_time_ms"`
	Ext         json.RawMessage `json:"ext"`
}

// ParseArchiveRecord 将旧 sdk_event_archive 单行解析为目标明细行（跳过 role_chat 与未知事件）。
func ParseArchiveRecord(
	rec rawArchiveRecord,
	metaMap map[int64]ChannelMeta,
	seenOnline map[string]struct{},
) (kind string, role ch.RoleEventRow, online ch.ServerOnlineRow, open ch.ServerOpenRow, err error) {
	if rec.EventType == "role_chat" {
		return "skip", role, online, open, nil
	}
	isRole := opsanalytics.IsAnalyticsRoleEvent(rec.EventType)
	isServer := opsanalytics.IsAnalyticsServerEvent(rec.EventType)
	if !isRole && !isServer {
		return "skip", role, online, open, nil
	}
	if rec.Env != "prod" && rec.Env != "test" {
		return "invalid", role, online, open, opsanalytics.ErrInvalidMessage
	}
	cm, ok := metaMap[rec.ChannelAppID]
	if !ok || cm.GameID <= 0 {
		return "skip", role, online, open, nil
	}

	var env archiveEnvelope
	if err := json.Unmarshal(rec.Data, &env); err != nil {
		return "invalid", role, online, open, err
	}
	eventMS := env.EventTimeMS
	if eventMS < opsanalytics.MinEventTimeMS || eventMS >= opsanalytics.MaxEventTimeMS {
		fb := rec.FallbackTime
		if fb.IsZero() {
			fb = rec.CreatedAt
		}
		eventMS = fb.UnixMilli()
	}
	if eventMS < opsanalytics.MinEventTimeMS || eventMS >= opsanalytics.MaxEventTimeMS || len(env.Ext) == 0 || !json.Valid(env.Ext) {
		return "invalid", role, online, open, opsanalytics.ErrInvalidMessage
	}
	ingested := rec.CreatedAt
	if ingested.IsZero() {
		ingested = time.UnixMilli(eventMS)
	}

	if isRole {
		eventID := strings.ToLower(strings.TrimSpace(rec.ID))
		if !validHexID32(eventID) {
			eventID, err = opsanalytics.NewEventID()
			if err != nil {
				return "invalid", role, online, open, err
			}
		}
		msg := opsanalytics.RoleMessage{
			EventID:      eventID,
			GameID:       cm.GameID,
			ChannelAppID: rec.ChannelAppID,
			Env:          rec.Env,
			EventType:    rec.EventType,
			EventTimeMS:  eventMS,
			Ext:          env.Ext,
		}
		row, parseErr := ch.ParseRoleMessage(msg, ingested)
		if parseErr != nil {
			return "invalid", role, online, open, parseErr
		}
		return "role", row, online, open, nil
	}

	regionID, groupID := cm.serverScope(rec.Env)
	if rec.EventType == "server_online" {
		row, parseErr := parseHistoricalServerOnline(cm.GameID, regionID, groupID, rec.Env, eventMS, env.Ext, ingested)
		if parseErr != nil {
			return "invalid", role, online, open, parseErr
		}
		dedupKey := fmt.Sprintf("%d|%s|%d|%d|%s|%d", row.GameID, row.Env, row.RegionID, row.ServerGroupID, row.ServerID, row.StatTime5m.Unix())
		if seenOnline != nil {
			if _, dup := seenOnline[dedupKey]; dup {
				return "dedup_online", role, online, open, nil
			}
			seenOnline[dedupKey] = struct{}{}
		}
		return "server_online", role, row, open, nil
	}

	row, parseErr := parseHistoricalServerOpen(cm.GameID, regionID, groupID, rec.Env, eventMS, env.Ext, ingested)
	if parseErr != nil {
		return "invalid", role, online, open, parseErr
	}
	return "server_open", role, online, row, nil
}

func parseHistoricalServerOnline(gameID, regionID, groupID int64, env string, eventMS int64, rawExt json.RawMessage, ingested time.Time) (ch.ServerOnlineRow, error) {
	if regionID > 0 && groupID > 0 {
		return ch.ParseServerOnlineMessage(opsanalytics.ServerMessage{
			GameID: gameID, RegionID: regionID, ServerGroupID: groupID,
			Env: env, EventType: "server_online", EventTimeMS: eventMS, Ext: rawExt,
		}, ingested)
	}
	var ext struct {
		ServerID           string  `json:"server_id"`
		ServerName         string  `json:"server_name"`
		OnlineCount        *uint32 `json:"online_count"`
		IOSOnlineCount     *uint32 `json:"ios_online_count"`
		AndroidOnlineCount *uint32 `json:"android_online_count"`
		PCOnlineCount      *uint32 `json:"pc_online_count"`
		H5OnlineCount      *uint32 `json:"h5_online_count"`
		OtherOnlineCount   *uint32 `json:"other_online_count"`
	}
	if err := json.Unmarshal(rawExt, &ext); err != nil {
		return ch.ServerOnlineRow{}, err
	}
	serverID := strings.TrimSpace(ext.ServerID)
	if serverID == "" {
		return ch.ServerOnlineRow{}, opsanalytics.ErrInvalidMessage
	}
	eventTime := time.UnixMilli(eventMS).In(ch.ShanghaiLoc)
	u32 := func(p *uint32) uint32 {
		if p == nil {
			return 0
		}
		return *p
	}
	return ch.ServerOnlineRow{
		GameID: gameID, RegionID: regionID, ServerGroupID: groupID, Env: env,
		ServerID: serverID, ServerName: strings.TrimSpace(ext.ServerName),
		StatTime5m: eventTime.Truncate(5 * time.Minute), EventTime: eventTime,
		OnlineCount: u32(ext.OnlineCount), IOSOnlineCount: u32(ext.IOSOnlineCount),
		AndroidOnlineCount: u32(ext.AndroidOnlineCount), PCOnlineCount: u32(ext.PCOnlineCount),
		H5OnlineCount: u32(ext.H5OnlineCount), OtherOnlineCount: u32(ext.OtherOnlineCount),
		IngestedAt: ingested.In(ch.ShanghaiLoc).Truncate(time.Millisecond),
	}, nil
}

func parseHistoricalServerOpen(gameID, regionID, groupID int64, env string, eventMS int64, rawExt json.RawMessage, ingested time.Time) (ch.ServerOpenRow, error) {
	if regionID > 0 && groupID > 0 {
		return ch.ParseServerOpenMessage(opsanalytics.ServerMessage{
			GameID: gameID, RegionID: regionID, ServerGroupID: groupID,
			Env: env, EventType: "server_open", EventTimeMS: eventMS, Ext: rawExt,
		}, ingested)
	}
	var ext struct {
		ServerID       string `json:"server_id"`
		ServerName     string `json:"server_name"`
		ServerOpenType uint8  `json:"server_open_type"`
		OpenAtMS       *int64 `json:"open_at_ms"`
	}
	if err := json.Unmarshal(rawExt, &ext); err != nil {
		return ch.ServerOpenRow{}, err
	}
	serverID := strings.TrimSpace(ext.ServerID)
	if serverID == "" {
		return ch.ServerOpenRow{}, opsanalytics.ErrInvalidMessage
	}
	openMS := eventMS
	if ext.OpenAtMS != nil && *ext.OpenAtMS >= opsanalytics.MinEventTimeMS && *ext.OpenAtMS < opsanalytics.MaxEventTimeMS {
		openMS = *ext.OpenAtMS
	}
	return ch.ServerOpenRow{
		GameID: gameID, RegionID: regionID, ServerGroupID: groupID, Env: env,
		ServerID: serverID, ServerName: strings.TrimSpace(ext.ServerName),
		ServerOpenType: ext.ServerOpenType,
		OpenTime:       time.UnixMilli(openMS).In(ch.ShanghaiLoc),
		IngestedAt:     ingested.In(ch.ShanghaiLoc).Truncate(time.Millisecond),
	}, nil
}

// BackfillArchive 将旧 MySQL 或旧 ClickHouse sdk_event_archive 幂等回灌到 ops_analytics。
func BackfillArchive(
	ctx context.Context,
	metaMap map[int64]ChannelMeta,
	srcMySQL *sql.DB,
	srcCH *ch.Client,
	dstCH AnalyticsWriter,
	opts ArchiveBackfillOptions,
) (ArchiveBackfillStats, error) {
	var stats ArchiveBackfillStats
	batchSize := opts.BatchSize
	if batchSize <= 0 || batchSize > 5000 {
		batchSize = 1000
	}
	seenOnline := make(map[string]struct{})

	flushBatch := func(records []rawArchiveRecord) error {
		var roles []ch.RoleEventRow
		var onlines []ch.ServerOnlineRow
		var opens []ch.ServerOpenRow
		for _, rec := range records {
			stats.Scanned++
			kind, r, on, op, err := ParseArchiveRecord(rec, metaMap, seenOnline)
			switch kind {
			case "role":
				roles = append(roles, r)
			case "server_online":
				onlines = append(onlines, on)
			case "server_open":
				opens = append(opens, op)
			case "dedup_online":
				stats.ServerOnlineDeduped++
			case "skip":
				stats.Skipped++
			default:
				stats.Invalid++
				if stats.Invalid <= 10 || stats.Invalid%1000 == 0 {
					slog.Warn("跳过无效历史归档记录", "id", rec.ID, "event_type", rec.EventType, "error", err)
				}
			}
		}
		if len(roles) > 0 {
			if err := dstCH.InsertRoleEvents(ctx, roles); err != nil {
				return fmt.Errorf("写入 dwd_role_event 失败: %w", err)
			}
			stats.RoleWritten += uint64(len(roles))
		}
		if len(onlines) > 0 {
			if err := dstCH.InsertServerOnline(ctx, onlines); err != nil {
				return fmt.Errorf("写入 dwd_server_online 失败: %w", err)
			}
			stats.ServerOnlineWritten += uint64(len(onlines))
		}
		if len(opens) > 0 {
			if err := dstCH.InsertServerOpen(ctx, opens); err != nil {
				return fmt.Errorf("写入 dwd_server_open 失败: %w", err)
			}
			stats.ServerOpenWritten += uint64(len(opens))
		}
		return nil
	}

	if opts.Storage == "clickhouse" {
		if srcCH == nil {
			return stats, fmt.Errorf("缺少源 ClickHouse 连接")
		}
		var hasCursor bool
		var cursorMS int64
		var cursorID string
		for {
			where := "WHERE event_type != 'role_chat'"
			var args []any
			if opts.FromUTC != nil {
				where += " AND event_time >= fromUnixTimestamp64Milli(toInt64(?))"
				args = append(args, opts.FromUTC.UnixMilli())
			}
			if opts.ToUTC != nil {
				where += " AND event_time < fromUnixTimestamp64Milli(toInt64(?))"
				args = append(args, opts.ToUTC.UnixMilli())
			}
			if hasCursor {
				where += " AND (event_time, id) > (fromUnixTimestamp64Milli(toInt64(?)), ?)"
				args = append(args, cursorMS, cursorID)
			}
			query := fmt.Sprintf(
				"SELECT id, channel_app_id, event_type, env, data, event_time, created_at FROM %s.sdk_event_archive FINAL %s ORDER BY event_time ASC, id ASC LIMIT ?",
				srcCH.Database(), where,
			)
			args = append(args, batchSize)
			rows, err := srcCH.Conn().Query(ctx, query, args...)
			if err != nil {
				return stats, fmt.Errorf("查询源 ClickHouse sdk_event_archive 失败: %w", err)
			}
			var batch []rawArchiveRecord
			for rows.Next() {
				var rec rawArchiveRecord
				var dataStr string
				if err := rows.Scan(&rec.ID, &rec.ChannelAppID, &rec.EventType, &rec.Env, &dataStr, &rec.FallbackTime, &rec.CreatedAt); err != nil {
					rows.Close()
					return stats, err
				}
				rec.Data = []byte(dataStr)
				batch = append(batch, rec)
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return stats, err
			}
			rows.Close()
			if len(batch) == 0 {
				break
			}
			if err := flushBatch(batch); err != nil {
				return stats, err
			}
			last := batch[len(batch)-1]
			hasCursor, cursorMS, cursorID = true, last.FallbackTime.UnixMilli(), last.ID
			if len(batch) < batchSize {
				break
			}
		}
		return stats, nil
	}

	if srcMySQL == nil {
		return stats, fmt.Errorf("缺少源 MySQL 连接")
	}
	var hasCursor bool
	var cursorTime time.Time
	var cursorID string
	for {
		where := "WHERE event_type != 'role_chat'"
		var args []any
		if opts.FromUTC != nil {
			where += " AND created_at >= ?"
			args = append(args, *opts.FromUTC)
		}
		if opts.ToUTC != nil {
			where += " AND created_at < ?"
			args = append(args, *opts.ToUTC)
		}
		if hasCursor {
			where += " AND (created_at > ? OR (created_at = ? AND id > ?))"
			args = append(args, cursorTime, cursorTime, cursorID)
		}
		query := fmt.Sprintf(
			"SELECT id, channel_app_id, event_type, env, data, created_at FROM sdk_event_archive %s ORDER BY created_at ASC, id ASC LIMIT ?",
			where,
		)
		args = append(args, batchSize)
		rows, err := srcMySQL.QueryContext(ctx, query, args...)
		if err != nil {
			return stats, fmt.Errorf("查询源 MySQL sdk_event_archive 失败: %w", err)
		}
		var batch []rawArchiveRecord
		for rows.Next() {
			var rec rawArchiveRecord
			if err := rows.Scan(&rec.ID, &rec.ChannelAppID, &rec.EventType, &rec.Env, &rec.Data, &rec.CreatedAt); err != nil {
				rows.Close()
				return stats, err
			}
			rec.FallbackTime = rec.CreatedAt
			batch = append(batch, rec)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return stats, err
		}
		rows.Close()
		if len(batch) == 0 {
			break
		}
		if err := flushBatch(batch); err != nil {
			return stats, err
		}
		last := batch[len(batch)-1]
		hasCursor, cursorTime, cursorID = true, last.CreatedAt, last.ID
		if len(batch) < batchSize {
			break
		}
	}
	return stats, nil
}

func sqlNullStrPtr(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	s := v.String
	return &s
}

func sqlNullIntPtr(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	n := v.Int64
	return &n
}

// BackfillChat 将旧 MySQL 或旧 ClickHouse sdk_chat_message 结构化迁移至 ops_analytics.dwd_chat_message（不读 raw_data）。
func BackfillChat(
	ctx context.Context,
	metaMap map[int64]ChannelMeta,
	srcMySQL *sql.DB,
	srcCH *ch.Client,
	dstCH AnalyticsWriter,
	opts ArchiveBackfillOptions,
) (ChatBackfillStats, error) {
	var stats ChatBackfillStats
	batchSize := opts.BatchSize
	if batchSize <= 0 || batchSize > 5000 {
		batchSize = 1000
	}

	if opts.Storage == "clickhouse" {
		if srcCH == nil {
			return stats, fmt.Errorf("缺少源 ClickHouse 连接")
		}
		var hasCursor bool
		var cursorMS int64
		var cursorID string
		for {
			where := "WHERE 1=1"
			var args []any
			if opts.FromUTC != nil {
				where += " AND event_time >= fromUnixTimestamp64Milli(toInt64(?))"
				args = append(args, opts.FromUTC.UnixMilli())
			}
			if opts.ToUTC != nil {
				where += " AND event_time < fromUnixTimestamp64Milli(toInt64(?))"
				args = append(args, opts.ToUTC.UnixMilli())
			}
			if hasCursor {
				where += " AND (event_time, id) > (fromUnixTimestamp64Milli(toInt64(?)), ?)"
				args = append(args, cursorMS, cursorID)
			}
			query := fmt.Sprintf(`SELECT
				id, channel_app_id, env, event_time, chat_type, content, message_id,
				sender_open_id, sender_role_id, sender_role_name, sender_server_id, sender_server_num,
				sender_server_name, sender_role_level, sender_vip_level, sender_recharge_cent, sender_ip,
				recipient_open_id, recipient_role_id, recipient_role_name, recipient_server_id, recipient_server_name,
				family_id, family_name, created_at
				FROM %s.sdk_chat_message FINAL %s ORDER BY event_time ASC, id ASC LIMIT ?`,
				srcCH.Database(), where,
			)
			args = append(args, batchSize)
			rows, err := srcCH.Conn().Query(ctx, query, args...)
			if err != nil {
				return stats, fmt.Errorf("查询源 ClickHouse sdk_chat_message 失败: %w", err)
			}
			var batch []ch.ChatMessageRow
			var lastEvent time.Time
			var lastID string
			scanned := 0
			for rows.Next() {
				var r ch.ChatMessageRow
				if err := rows.Scan(
					&r.ID, &r.ChannelAppID, &r.Env, &r.EventTime, &r.ChatType, &r.Content, &r.MessageID,
					&r.SenderOpenID, &r.SenderRoleID, &r.SenderRoleName, &r.SenderServerID, &r.SenderServerNum,
					&r.SenderServerName, &r.SenderRoleLevel, &r.SenderVipLevel, &r.SenderRechargeCent, &r.SenderIP,
					&r.RecipientOpenID, &r.RecipientRoleID, &r.RecipientRoleName, &r.RecipientServerID, &r.RecipientServerName,
					&r.FamilyID, &r.FamilyName, &r.IngestedAt,
				); err != nil {
					rows.Close()
					return stats, err
				}
				scanned++
				stats.Scanned++
				lastEvent, lastID = r.EventTime, r.ID
				cm, ok := metaMap[r.ChannelAppID]
				if !ok || cm.GameID <= 0 {
					stats.Skipped++
					continue
				}
				r.GameID = cm.GameID
				r.EventTime = r.EventTime.In(ch.ShanghaiLoc)
				r.IngestedAt = r.IngestedAt.In(ch.ShanghaiLoc).Truncate(time.Millisecond)
				batch = append(batch, r)
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return stats, err
			}
			rows.Close()
			if scanned == 0 {
				break
			}
			if len(batch) > 0 {
				if err := dstCH.InsertChatMessages(ctx, batch); err != nil {
					return stats, fmt.Errorf("写入 dwd_chat_message 失败: %w", err)
				}
				stats.Written += uint64(len(batch))
			}
			hasCursor, cursorMS, cursorID = true, lastEvent.UnixMilli(), lastID
			if scanned < batchSize {
				break
			}
		}
		return stats, nil
	}

	if srcMySQL == nil {
		return stats, fmt.Errorf("缺少源 MySQL 连接")
	}
	var hasCursor bool
	var cursorTime time.Time
	var cursorID string
	for {
		where := "WHERE 1=1"
		var args []any
		if opts.FromUTC != nil {
			where += " AND created_at >= ?"
			args = append(args, *opts.FromUTC)
		}
		if opts.ToUTC != nil {
			where += " AND created_at < ?"
			args = append(args, *opts.ToUTC)
		}
		if hasCursor {
			where += " AND (created_at > ? OR (created_at = ? AND id > ?))"
			args = append(args, cursorTime, cursorTime, cursorID)
		}
		query := fmt.Sprintf(`SELECT
			id, channel_app_id, env, event_time_ms, chat_type, content, message_id,
			sender_open_id, sender_role_id, sender_role_name, sender_server_id, sender_server_num,
			sender_server_name, sender_role_level, sender_vip_level, sender_recharge_cent, sender_ip,
			recipient_open_id, recipient_role_id, recipient_role_name, recipient_server_id, recipient_server_name,
			family_id, family_name, created_at
			FROM sdk_chat_message %s ORDER BY created_at ASC, id ASC LIMIT ?`,
			where,
		)
		args = append(args, batchSize)
		rows, err := srcMySQL.QueryContext(ctx, query, args...)
		if err != nil {
			return stats, fmt.Errorf("查询源 MySQL sdk_chat_message 失败: %w", err)
		}
		var batch []ch.ChatMessageRow
		var lastCreated time.Time
		var lastID string
		scanned := 0
		for rows.Next() {
			var r ch.ChatMessageRow
			var eventMS int64
			var msgID, ip, recOpen, recRole, recName, recSrvID, recSrvName, famID, famName sql.NullString
			var srvNum, recharge sql.NullInt64
			if err := rows.Scan(
				&r.ID, &r.ChannelAppID, &r.Env, &eventMS, &r.ChatType, &r.Content, &msgID,
				&r.SenderOpenID, &r.SenderRoleID, &r.SenderRoleName, &r.SenderServerID, &srvNum,
				&r.SenderServerName, &r.SenderRoleLevel, &r.SenderVipLevel, &recharge, &ip,
				&recOpen, &recRole, &recName, &recSrvID, &recSrvName,
				&famID, &famName, &r.IngestedAt,
			); err != nil {
				rows.Close()
				return stats, err
			}
			scanned++
			stats.Scanned++
			lastCreated, lastID = r.IngestedAt, r.ID
			cm, ok := metaMap[r.ChannelAppID]
			if !ok || cm.GameID <= 0 {
				stats.Skipped++
				continue
			}
			r.GameID = cm.GameID
			r.EventTime = time.UnixMilli(eventMS).In(ch.ShanghaiLoc)
			r.IngestedAt = r.IngestedAt.In(ch.ShanghaiLoc).Truncate(time.Millisecond)
			r.MessageID = sqlNullStrPtr(msgID)
			r.SenderServerNum = sqlNullIntPtr(srvNum)
			r.SenderRechargeCent = sqlNullIntPtr(recharge)
			r.SenderIP = sqlNullStrPtr(ip)
			r.RecipientOpenID = sqlNullStrPtr(recOpen)
			r.RecipientRoleID = sqlNullStrPtr(recRole)
			r.RecipientRoleName = sqlNullStrPtr(recName)
			r.RecipientServerID = sqlNullStrPtr(recSrvID)
			r.RecipientServerName = sqlNullStrPtr(recSrvName)
			r.FamilyID = sqlNullStrPtr(famID)
			r.FamilyName = sqlNullStrPtr(famName)
			batch = append(batch, r)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return stats, err
		}
		rows.Close()
		if scanned == 0 {
			break
		}
		if len(batch) > 0 {
			if err := dstCH.InsertChatMessages(ctx, batch); err != nil {
				return stats, fmt.Errorf("写入 dwd_chat_message 失败: %w", err)
			}
			stats.Written += uint64(len(batch))
		}
		hasCursor, cursorTime, cursorID = true, lastCreated, lastID
		if scanned < batchSize {
			break
		}
	}
	return stats, nil
}
