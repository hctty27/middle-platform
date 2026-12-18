package api

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	chatRecordDefaultPageSize = 50
	chatRecordMaxPageSize     = 100
	chatRecordMaxRange        = 7 * 24 * time.Hour
	chatRecordExportLimit     = 10000
	chatRecordMaxFilterLen    = 128
	chatRecordMaxIPLen        = 64
	chatRecordMaxChannelApps  = 100
)

type chatRecordFilter struct {
	Anchor           *chatRecordRow
	Newer            bool
	GameID           int64
	ChannelAppIDs    []int64
	Env              string
	StartTime        time.Time
	EndTime          time.Time
	HasTimeRange     bool
	ChatTypes        []string
	OpenID           string
	RoleID           string
	PeerRoleID       string
	RoleName         string
	IP               string
	ServerID         string
	ServerIDMin      *int64
	ServerIDMax      *int64
	Keyword          string
	IncludeRecipient bool
	Limit            int
	CursorTimeMS     int64
	CursorID         string
	HasCursor        bool
	AfterTime        time.Time
	AfterID          string
	HasAfterCursor   bool
	ReplayTime       time.Time
	ReplayID         string
	SyncEpoch        string
}

type chatRecordRow struct {
	ID                  string    `json:"id"`
	ChannelAppID        int64     `json:"channelAppId"`
	ChannelAppCode      string    `json:"channelAppCode"`
	ChannelAppName      string    `json:"channelAppName"`
	Env                 string    `json:"env"`
	EventTimeMS         int64     `json:"eventTimeMs"`
	ChatType            string    `json:"chatType"`
	Content             string    `json:"content"`
	MessageID           *string   `json:"messageId,omitempty"`
	SenderOpenID        string    `json:"senderOpenId"`
	SenderRoleID        string    `json:"senderRoleId"`
	SenderRoleName      string    `json:"senderRoleName"`
	SenderServerID      string    `json:"senderServerId"`
	SenderServerNum     *int64    `json:"senderServerNum,omitempty"`
	SenderServerName    string    `json:"senderServerName"`
	SenderRoleLevel     int64     `json:"senderRoleLevel"`
	SenderVipLevel      int64     `json:"senderVipLevel"`
	SenderRechargeCent  *int64    `json:"senderRechargeCent,omitempty"`
	SenderIP            *string   `json:"senderIp,omitempty"`
	RecipientOpenID     *string   `json:"recipientOpenId,omitempty"`
	RecipientRoleID     *string   `json:"recipientRoleId,omitempty"`
	RecipientRoleName   *string   `json:"recipientRoleName,omitempty"`
	RecipientServerID   *string   `json:"recipientServerId,omitempty"`
	RecipientServerName *string   `json:"recipientServerName,omitempty"`
	FamilyID            *string   `json:"familyId,omitempty"`
	FamilyName          *string   `json:"familyName,omitempty"`
	CreatedAt           time.Time `json:"createdAt"`
}

type chatRecordDetail struct {
	chatRecordRow
	RawData json.RawMessage `json:"rawData"`
}

type adminChatRecords struct {
	syncEpoch  string
	notice     string
	archive    *sql.DB
	db         *sql.DB
	queryGate  chan struct{}
	exportGate chan struct{}
}

func registerChatRecordRoutes(mux *http.ServeMux, db, archive *sql.DB, syncEpoch, notice string) {
	a := &adminChatRecords{syncEpoch: syncEpoch, archive: archive, notice: notice,
		db:         db,
		queryGate:  make(chan struct{}, 6),
		exportGate: make(chan struct{}, 1),
	}
	mux.HandleFunc("GET /api/sdk/admin/chat-records", a.limit(a.queryGate, 5*time.Second, "聊天监控查询繁忙，请稍后重试", a.list))
	mux.HandleFunc("GET /api/sdk/admin/chat-records/export", a.limit(a.exportGate, 20*time.Second, "聊天记录导出繁忙，请稍后重试", a.export))
	mux.HandleFunc("GET /api/sdk/admin/chat-records/{id}/context", a.limit(a.queryGate, 5*time.Second, "聊天监控查询繁忙，请稍后重试", a.messageContext))
	mux.HandleFunc("GET /api/sdk/admin/chat-records/{id}", a.limit(a.queryGate, 5*time.Second, "聊天监控查询繁忙，请稍后重试", a.detail))
}

func chatRecordAdminError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, response{Code: status, Message: message})
}

func (a *adminChatRecords) limit(gate chan struct{}, timeout time.Duration, busyMessage string, fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		select {
		case gate <- struct{}{}:
			defer func() { <-gate }()
		default:
			chatRecordAdminError(w, http.StatusTooManyRequests, busyMessage)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		fn(w, r.WithContext(ctx))
	}
}

func parseChatHistoryCursor(value string) (int64, string, bool) {
	if value == "" || len(value) > 256 {
		return 0, "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return 0, "", false
	}
	parts := strings.SplitN(string(raw), "|", 2)
	if len(parts) != 2 || !validEventRecordID(parts[1]) {
		return 0, "", false
	}
	eventTimeMS, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || eventTimeMS <= 0 {
		return 0, "", false
	}
	return eventTimeMS, strings.ToLower(parts[1]), true
}

func encodeChatHistoryCursor(eventTimeMS int64, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(eventTimeMS, 10) + "|" + id))
}

func parseChatAfterCursor(value string) (time.Time, string, bool) {
	return parseEventRecordCursor(value)
}

func encodeChatAfterCursor(createdAt time.Time, id string) string {
	return encodeEventRecordCursor(createdAt, id)
}

func parseCommaInt64List(raw string, maxCount int) ([]int64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, true
	}
	parts := strings.Split(raw, ",")
	if len(parts) > maxCount {
		return nil, false
	}
	seen := make(map[int64]struct{}, len(parts))
	out := make([]int64, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, false
		}
		v, err := strconv.ParseInt(part, 10, 64)
		if err != nil || v <= 0 {
			return nil, false
		}
		if _, dup := seen[v]; !dup {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	return out, true
}

func parseChatTypes(raw string) ([]string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, true
	}
	parts := strings.Split(raw, ",")
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		switch part {
		case "private", "family", "local", "cross_server":
		default:
			return nil, false
		}
		if _, dup := seen[part]; !dup {
			seen[part] = struct{}{}
			out = append(out, part)
		}
	}
	return out, true
}

func parseOptionalTrimmedParam(value string, maxRunes int) (string, bool) {
	trimmed := strings.TrimSpace(value)
	if len([]rune(trimmed)) > maxRunes {
		return "", false
	}
	return trimmed, true
}

func parseOptionalNonNegativeInt64(value string) (*int64, bool) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil, true
	}
	n, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || n < 0 {
		return nil, false
	}
	return &n, true
}

var chatLikeReplacer = strings.NewReplacer("|", "||", "%", "|%", "_", "|_")

func escapeChatLike(value string) string {
	return "%" + chatLikeReplacer.Replace(value) + "%"
}

func chatRecordListFilter(r *http.Request, forExport bool) (chatRecordFilter, string) {
	q := r.URL.Query()
	gameID, err := strconv.ParseInt(q.Get("gameId"), 10, 64)
	if err != nil || gameID <= 0 {
		return chatRecordFilter{}, "请选择游戏"
	}
	env := q.Get("env")
	if env != "prod" && env != "test" {
		return chatRecordFilter{}, "环境参数不合法"
	}

	channelAppIDs, ok := parseCommaInt64List(q.Get("channelAppIds"), chatRecordMaxChannelApps)
	if !ok {
		return chatRecordFilter{}, "渠道应用筛选参数不合法"
	}
	chatTypes, ok := parseChatTypes(q.Get("chatTypes"))
	if !ok {
		return chatRecordFilter{}, "聊天频道参数不合法"
	}

	openID, ok := parseOptionalTrimmedParam(q.Get("openId"), chatRecordMaxFilterLen)
	if !ok {
		return chatRecordFilter{}, "openId 参数过长"
	}
	roleID, ok := parseOptionalTrimmedParam(q.Get("roleId"), chatRecordMaxFilterLen)
	if !ok {
		return chatRecordFilter{}, "角色 ID 参数过长"
	}
	peerRoleID, ok := parseOptionalTrimmedParam(q.Get("peerRoleId"), chatRecordMaxFilterLen)
	if !ok || (peerRoleID != "" && roleID == "") {
		return chatRecordFilter{}, "双人私聊筛选必须同时指定角色 ID"
	}
	roleName, ok := parseOptionalTrimmedParam(q.Get("roleName"), chatRecordMaxFilterLen)
	if !ok {
		return chatRecordFilter{}, "玩家名称参数过长"
	}
	ip, ok := parseOptionalTrimmedParam(q.Get("ip"), chatRecordMaxIPLen)
	if !ok {
		return chatRecordFilter{}, "IP 参数过长"
	}
	serverID, ok := parseOptionalTrimmedParam(q.Get("serverId"), chatRecordMaxFilterLen)
	if !ok {
		return chatRecordFilter{}, "区服 ID 参数过长"
	}
	keyword, ok := parseOptionalTrimmedParam(q.Get("keyword"), chatRecordMaxFilterLen)
	if !ok {
		return chatRecordFilter{}, "聊天内容关键词过长"
	}

	serverIDMin, ok := parseOptionalNonNegativeInt64(q.Get("serverIdMin"))
	if !ok {
		return chatRecordFilter{}, "区服 ID 最小值不合法"
	}
	serverIDMax, ok := parseOptionalNonNegativeInt64(q.Get("serverIdMax"))
	if !ok {
		return chatRecordFilter{}, "区服 ID 最大值不合法"
	}
	if serverIDMin != nil && serverIDMax != nil && *serverIDMin > *serverIDMax {
		return chatRecordFilter{}, "区服 ID 最小值不能大于最大值"
	}

	includeRecipient := false
	if inc := strings.TrimSpace(q.Get("includeRecipient")); inc != "" {
		parsed, parseErr := strconv.ParseBool(inc)
		if parseErr != nil {
			return chatRecordFilter{}, "includeRecipient 参数不合法"
		}
		includeRecipient = parsed
	}

	limit := chatRecordDefaultPageSize
	if limitStr := strings.TrimSpace(q.Get("limit")); limitStr != "" {
		n, limitErr := strconv.Atoi(limitStr)
		if limitErr != nil || n < 1 || n > chatRecordMaxPageSize {
			return chatRecordFilter{}, "分页条数需在 1 到 100 之间"
		}
		limit = n
	}

	cursor := strings.TrimSpace(q.Get("cursor"))
	afterCursor := strings.TrimSpace(q.Get("afterCursor"))
	if forExport && (cursor != "" || afterCursor != "") {
		return chatRecordFilter{}, "导出接口不支持游标参数"
	}
	if cursor != "" && afterCursor != "" {
		return chatRecordFilter{}, "cursor 与 afterCursor 不能同时传入"
	}

	filter := chatRecordFilter{
		GameID:           gameID,
		ChannelAppIDs:    channelAppIDs,
		Env:              env,
		ChatTypes:        chatTypes,
		OpenID:           openID,
		RoleID:           roleID,
		PeerRoleID:       peerRoleID,
		RoleName:         roleName,
		IP:               ip,
		ServerID:         serverID,
		ServerIDMin:      serverIDMin,
		ServerIDMax:      serverIDMax,
		Keyword:          keyword,
		IncludeRecipient: includeRecipient,
		Limit:            limit,
	}

	startText := strings.TrimSpace(q.Get("startTime"))
	endText := strings.TrimSpace(q.Get("endTime"))
	if afterCursor != "" {
		var hasEpoch bool
		afterCursor, filter.SyncEpoch, hasEpoch = strings.Cut(afterCursor, "~")
		if hasEpoch && (filter.SyncEpoch == "" || len(filter.SyncEpoch) > 20) {
			return chatRecordFilter{}, "增量游标格式不合法"
		}
		watermark, progress, hasProgress := strings.Cut(afterCursor, ".")
		if hasProgress {
			var valid bool
			filter.ReplayTime, filter.ReplayID, valid = parseChatAfterCursor(progress)
			if !valid {
				return chatRecordFilter{}, "增量游标格式不合法"
			}
		}
		afterTime, afterID, validAfter := parseChatAfterCursor(watermark)
		if !validAfter {
			return chatRecordFilter{}, "增量游标格式不合法"
		}
		filter.AfterTime = afterTime
		filter.AfterID = afterID
		filter.HasAfterCursor = true
		if startText != "" || endText != "" {
			start, startErr := time.Parse(time.RFC3339Nano, startText)
			end, endErr := time.Parse(time.RFC3339Nano, endText)
			if startErr != nil || endErr != nil || !end.After(start) || end.Sub(start) > chatRecordMaxRange {
				return chatRecordFilter{}, "时间范围不合法或超过 7 天上限"
			}
			filter.StartTime = start.UTC()
			filter.EndTime = end.UTC()
			filter.HasTimeRange = true
		}
		return filter, ""
	}

	start, startErr := time.Parse(time.RFC3339Nano, startText)
	end, endErr := time.Parse(time.RFC3339Nano, endText)
	if startErr != nil || endErr != nil || !end.After(start) {
		return chatRecordFilter{}, "请选择有效的开始和结束时间"
	}
	if end.Sub(start) > chatRecordMaxRange {
		return chatRecordFilter{}, "单次查询时间跨度不能超过 7 天"
	}
	filter.StartTime = start.UTC()
	filter.EndTime = end.UTC()
	filter.HasTimeRange = true

	if cursor != "" {
		cursorTimeMS, cursorID, validCursor := parseChatHistoryCursor(cursor)
		if !validCursor {
			return chatRecordFilter{}, "分页游标格式不合法"
		}
		filter.CursorTimeMS = cursorTimeMS
		filter.CursorID = cursorID
		filter.HasCursor = true
	}
	return filter, ""
}

func appendInPlaceholders(count int) string {
	if count <= 0 {
		return ""
	}
	return strings.Repeat(",?", count)[1:]
}

func buildChatWhereClause(filter chatRecordFilter) (string, []any) {
	return chatWhere(filter, false)
}

func chatWhere(filter chatRecordFilter, clickhouse bool) (string, []any) {
	where := "WHERE a.game_id=? AND m.env=?"
	args := []any{filter.GameID, filter.Env}
	if clickhouse {
		where = "WHERE m.env=?"
		args = args[1:]
	}
	contains := func(column, text string) string {
		if clickhouse {
			args = append(args, text)
			return "positionCaseInsensitiveUTF8(" + column + ",?)>0"
		}
		args = append(args, escapeChatLike(text))
		return column + " LIKE ? ESCAPE '|'"
	}

	if len(filter.ChannelAppIDs) > 0 {
		where += " AND m.channel_app_id IN (" + appendInPlaceholders(len(filter.ChannelAppIDs)) + ")"
		for _, id := range filter.ChannelAppIDs {
			args = append(args, id)
		}
	}
	if filter.HasTimeRange && clickhouse {
		where += " AND m.event_time>=fromUnixTimestamp64Milli(toInt64(?)) AND m.event_time<fromUnixTimestamp64Milli(toInt64(?))"
		args = append(args, filter.StartTime.UnixMilli(), filter.EndTime.UnixMilli())
	} else if filter.HasTimeRange {
		where += " AND m.event_time_ms>=? AND m.event_time_ms<?"
		args = append(args, filter.StartTime.UnixMilli(), filter.EndTime.UnixMilli())
	}
	if len(filter.ChatTypes) > 0 {
		where += " AND m.chat_type IN (" + appendInPlaceholders(len(filter.ChatTypes)) + ")"
		for _, t := range filter.ChatTypes {
			args = append(args, t)
		}
	}
	if filter.OpenID != "" {
		if filter.IncludeRecipient {
			where += " AND (m.sender_open_id=? OR m.recipient_open_id=?)"
			args = append(args, filter.OpenID, filter.OpenID)
		} else {
			where += " AND m.sender_open_id=?"
			args = append(args, filter.OpenID)
		}
	}
	if filter.PeerRoleID != "" {
		where += " AND m.chat_type='private' AND ((m.sender_role_id=? AND m.recipient_role_id=?) OR (m.sender_role_id=? AND m.recipient_role_id=?))"
		args = append(args, filter.RoleID, filter.PeerRoleID, filter.PeerRoleID, filter.RoleID)
	} else if filter.RoleID != "" {
		if filter.IncludeRecipient {
			where += " AND (m.sender_role_id=? OR m.recipient_role_id=?)"
			args = append(args, filter.RoleID, filter.RoleID)
		} else {
			where += " AND m.sender_role_id=?"
			args = append(args, filter.RoleID)
		}
	}
	if filter.RoleName != "" {
		match := contains("m.sender_role_name", filter.RoleName)
		if filter.IncludeRecipient {
			match = "(" + match + " OR " + contains("m.recipient_role_name", filter.RoleName) + ")"
		}
		where += " AND " + match
	}
	if filter.IP != "" {
		where += " AND m.sender_ip=?"
		args = append(args, filter.IP)
	}
	if filter.ServerID != "" {
		where += " AND m.sender_server_id=?"
		args = append(args, filter.ServerID)
	}
	if filter.ServerIDMin != nil {
		where += " AND m.sender_server_num>=?"
		args = append(args, *filter.ServerIDMin)
	}
	if filter.ServerIDMax != nil {
		where += " AND m.sender_server_num<=?"
		args = append(args, *filter.ServerIDMax)
	}
	if filter.Keyword != "" {
		where += " AND " + contains("m.content", filter.Keyword)
	}
	if filter.Anchor != nil {
		scope, values := chatContextScope(*filter.Anchor, clickhouse)
		where += " AND " + scope
		args = append(args, values...)
	}
	return where, args
}

const chatSelectColumns = "m.id,m.channel_app_id,a.code,a.name,m.env,m.event_time_ms," + chatPayloadColumns

const chatPayloadColumns = "m.chat_type,m.content,m.message_id," +
	"m.sender_open_id,m.sender_role_id,m.sender_role_name,m.sender_server_id,m.sender_server_num," +
	"m.sender_server_name,m.sender_role_level,m.sender_vip_level,m.sender_recharge_cent,m.sender_ip," +
	"m.recipient_open_id,m.recipient_role_id,m.recipient_role_name,m.recipient_server_id,m.recipient_server_name," +
	"m.family_id,m.family_name,m.created_at"

func scanChatRow(apps map[int64]archiveApp, scanner interface{ Scan(...any) error }, extra ...any) (chatRecordRow, error) {
	var item chatRecordRow
	var messageID, senderIP, recOpen, recRole, recName, recSrvID, recSrvName, famID, famName sql.NullString
	var serverNum, rechargeCent sql.NullInt64

	dest := []any{
		&item.ID, &item.ChannelAppID, &item.ChannelAppCode, &item.ChannelAppName, &item.Env,
		&item.EventTimeMS, &item.ChatType, &item.Content, &messageID,
		&item.SenderOpenID, &item.SenderRoleID, &item.SenderRoleName, &item.SenderServerID, &serverNum,
		&item.SenderServerName, &item.SenderRoleLevel, &item.SenderVipLevel, &rechargeCent, &senderIP,
		&recOpen, &recRole, &recName, &recSrvID, &recSrvName,
		&famID, &famName, &item.CreatedAt,
	}
	if apps != nil {
		dest = append(dest[:2], dest[4:]...)
	}
	dest = append(dest, extra...)
	if err := scanner.Scan(dest...); err != nil {
		return chatRecordRow{}, err
	}
	if apps != nil {
		app, ok := apps[item.ChannelAppID]
		if !ok {
			return chatRecordRow{}, fmt.Errorf("unexpected archive channel app")
		}
		item.ChannelAppCode, item.ChannelAppName = app.code, app.name
		item.CreatedAt = item.CreatedAt.UTC()
	}
	item.MessageID = nullStringPtr(messageID)
	item.SenderServerNum = nullInt64Ptr(serverNum)
	item.SenderRechargeCent = nullInt64Ptr(rechargeCent)
	item.SenderIP = nullStringPtr(senderIP)
	item.RecipientOpenID = nullStringPtr(recOpen)
	item.RecipientRoleID = nullStringPtr(recRole)
	item.RecipientRoleName = nullStringPtr(recName)
	item.RecipientServerID = nullStringPtr(recSrvID)
	item.RecipientServerName = nullStringPtr(recSrvName)
	item.FamilyID = nullStringPtr(famID)
	item.FamilyName = nullStringPtr(famName)
	return item, nil
}

func nullStringPtr(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	s := v.String
	return &s
}

func nullInt64Ptr(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	n := v.Int64
	return &n
}

func chatRecordDBError(w http.ResponseWriter, r *http.Request, err error) {
	slog.WarnContext(r.Context(), "聊天监控数据库操作失败", "error", err)
	chatRecordAdminError(w, http.StatusServiceUnavailable, "聊天监控查询服务暂时不可用")
}

const chatReplayWindow = 10 * time.Second

func (a *adminChatRecords) query(ctx context.Context, f chatRecordFilter, id string, limit int) ([]chatRecordRow, []byte, error) {
	db := a.db
	var apps map[int64]archiveApp
	columns := chatSelectColumns
	from := " FROM sdk_chat_message m JOIN sdk_channel_app a ON a.id=m.channel_app_id "
	historyTime := "m.event_time_ms"
	clickhouse := a.archive != nil
	if clickhouse {
		var err error
		apps, err = archiveApps(ctx, a.db, f.GameID, f.ChannelAppIDs)
		if err != nil || len(apps) == 0 {
			return []chatRecordRow{}, nil, err
		}
		f.ChannelAppIDs = make([]int64, 0, len(apps))
		for appID := range apps {
			f.ChannelAppIDs = append(f.ChannelAppIDs, appID)
		}
		db = a.archive
		historyTime = "m.event_time"
		columns = "m.id,m.channel_app_id,m.env,toUnixTimestamp64Milli(m.event_time)," + chatPayloadColumns
		from = " FROM sdk_chat_message AS m FINAL "
	}
	where, args := chatWhere(f, clickhouse)
	switch {
	case f.Newer:
		if clickhouse {
			where += " AND (m.event_time,m.id)>(fromUnixTimestamp64Milli(toInt64(?)),?)"
			args = append(args, f.CursorTimeMS, f.CursorID)
		} else {
			where += " AND (m.event_time_ms>? OR (m.event_time_ms=? AND m.id>?))"
			args = append(args, f.CursorTimeMS, f.CursorTimeMS, f.CursorID)
		}
		where += " ORDER BY " + historyTime + " ASC,m.id ASC"
	case id != "":
		columns += ",m.raw_data"
		where += " AND m.id=?"
		args = append(args, id)
	case f.HasAfterCursor:
		if !clickhouse {
			where += " AND (m.created_at>? OR (m.created_at=? AND m.id>?))"
			args = append(args, f.AfterTime, f.AfterTime, f.AfterID)
		} else if f.ReplayID != "" {
			where += " AND (m.created_at,m.id)>(fromUnixTimestamp64Milli(toInt64(?)),?)"
			args = append(args, f.ReplayTime.UnixMilli(), f.ReplayID)
		} else {
			where += " AND m.created_at>=fromUnixTimestamp64Milli(toInt64(?))"
			args = append(args, f.AfterTime.Add(-chatReplayWindow).UnixMilli())
		}
		where += " ORDER BY m.created_at ASC,m.id ASC"
	default:
		if f.HasCursor {
			if clickhouse {
				where += " AND (m.event_time,m.id)<(fromUnixTimestamp64Milli(toInt64(?)),?)"
				args = append(args, f.CursorTimeMS, f.CursorID)
			} else {
				where += " AND (m.event_time_ms<? OR (m.event_time_ms=? AND m.id<?))"
				args = append(args, f.CursorTimeMS, f.CursorTimeMS, f.CursorID)
			}
		}
		where += " ORDER BY " + historyTime + " DESC,m.id DESC"
	}
	rows, err := db.QueryContext(ctx, "SELECT "+columns+from+where+" LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	items := make([]chatRecordRow, 0, min(limit, 256))
	var raw []byte
	var extra []any
	if id != "" {
		extra = []any{&raw}
	}
	for rows.Next() {
		item, err := scanChatRow(apps, rows, extra...)
		if err != nil {
			return nil, nil, err
		}
		items = append(items, item)
	}
	return items, raw, rows.Err()
}

// A replay can span multiple pages. Keep its scan position separate from the
// high watermark so dense milliseconds never restart on the same first page.
// The monitor also merges by ID across polls, including previously seen rows.
func chatRefreshPage(f chatRecordFilter, rows []chatRecordRow) ([]chatRecordRow, string) {
	high, id := f.AfterTime, f.AfterID
	more := len(rows) > f.Limit
	if more {
		rows = rows[:f.Limit]
	}
	seen := make(map[string]bool, len(rows))
	items := make([]chatRecordRow, 0, len(rows))
	for _, item := range rows {
		if item.CreatedAt.After(high) || (item.CreatedAt.Equal(high) && item.ID > id) {
			high, id = item.CreatedAt, item.ID
		}
		if !seen[item.ID] {
			items = append(items, item)
			seen[item.ID] = true
		}
	}
	next := encodeChatAfterCursor(high, id)
	if more {
		last := rows[len(rows)-1]
		next += "." + encodeChatAfterCursor(last.CreatedAt, last.ID)
	}
	return items, next
}

func (a *adminChatRecords) list(w http.ResponseWriter, r *http.Request) {
	filter, errMsg := chatRecordListFilter(r, false)
	if errMsg != "" {
		chatRecordAdminError(w, http.StatusBadRequest, errMsg)
		return
	}

	// Operators bump the shared epoch after a backfill or replication gap
	// beyond the replay window. Reject stale polls until history is reloaded.
	if filter.HasAfterCursor && filter.SyncEpoch != a.syncEpoch {
		chatRecordAdminError(w, http.StatusConflict, "聊天归档已更新，请重新查询受影响的时间范围")
		return
	}
	limit := filter.Limit + 1
	if filter.HasAfterCursor && a.archive == nil {
		limit = filter.Limit
	}
	items, _, err := a.query(r.Context(), filter, "", limit)
	if err != nil {
		chatRecordDBError(w, r, err)
		return
	}
	if filter.HasAfterCursor {
		items, next := chatRefreshPage(filter, items)
		if a.syncEpoch != "" {
			next += "~" + a.syncEpoch
		}
		writeJSON(w, http.StatusOK, response{Code: 0, Message: "success", Data: map[string]any{"items": items, "afterCursor": next}})
		return
	}

	nextCursor := ""
	if len(items) > filter.Limit {
		items = items[:filter.Limit]
		last := items[len(items)-1]
		nextCursor = encodeChatHistoryCursor(last.EventTimeMS, last.ID)
	}

	syncCursor := ""
	if !filter.HasCursor {
		if len(items) > 0 {
			maxItem := items[0]
			for _, item := range items[1:] {
				if item.CreatedAt.After(maxItem.CreatedAt) || (item.CreatedAt.Equal(maxItem.CreatedAt) && item.ID > maxItem.ID) {
					maxItem = item
				}
			}
			syncCursor = encodeChatAfterCursor(maxItem.CreatedAt, maxItem.ID)
		} else {
			syncCursor = encodeChatAfterCursor(time.Now().UTC(), "00000000000000000000000000000000")
		}
		if a.syncEpoch != "" {
			syncCursor += "~" + a.syncEpoch
		}
	}

	writeJSON(w, http.StatusOK, response{
		Code:    0,
		Message: "success",
		Data: withArchiveNotice(a.archive, a.notice, map[string]any{
			"items":      items,
			"nextCursor": nextCursor,
			"syncCursor": syncCursor,
		}),
	})
}

func (a *adminChatRecords) detail(w http.ResponseWriter, r *http.Request) {
	gameID, gameErr := strconv.ParseInt(r.URL.Query().Get("gameId"), 10, 64)
	env := r.URL.Query().Get("env")
	id := strings.ToLower(r.PathValue("id"))
	if gameErr != nil || gameID <= 0 || (env != "prod" && env != "test") || !validEventRecordID(id) {
		chatRecordAdminError(w, http.StatusBadRequest, "聊天记录标识或查询范围不合法")
		return
	}

	items, raw, err := a.query(r.Context(), chatRecordFilter{GameID: gameID, Env: env}, id, 1)
	if err != nil {
		chatRecordDBError(w, r, err)
		return
	}
	if len(items) == 0 {
		chatRecordAdminError(w, http.StatusNotFound, "聊天记录不存在")
		return
	}
	row := items[0]
	detail := chatRecordDetail{
		chatRecordRow: row,
		RawData:       append(json.RawMessage(nil), raw...),
	}
	writeJSON(w, http.StatusOK, response{Code: 0, Message: "success", Data: detail})
}

var beijingLocation = time.FixedZone("Asia/Shanghai", 8*3600)

func formatChatCSVTime(eventTimeMS int64) string {
	return time.UnixMilli(eventTimeMS).In(beijingLocation).Format("2006-01-02 15:04:05")
}

func chatTypeLabel(chatType string) string {
	switch chatType {
	case "private":
		return "私聊"
	case "family":
		return "帮派"
	case "local":
		return "本服"
	case "cross_server":
		return "跨服"
	default:
		return chatType
	}
}

func sanitizeCSVCell(value string) string {
	trimmed := strings.TrimLeft(value, " ")
	if trimmed == "" {
		return value
	}
	switch trimmed[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + value
	default:
		return value
	}
}

func derefString(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func formatRechargeYuan(cent *int64) string {
	if cent == nil {
		return ""
	}
	return fmt.Sprintf("%.2f", float64(*cent)/100)
}

func formatChatTarget(item chatRecordRow) string {
	switch item.ChatType {
	case "private":
		name := derefString(item.RecipientRoleName)
		roleID := derefString(item.RecipientRoleID)
		srv := derefString(item.RecipientServerName)
		if srv != "" {
			return fmt.Sprintf("[%s] %s (%s)", srv, name, roleID)
		}
		if name != "" || roleID != "" {
			return fmt.Sprintf("%s (%s)", name, roleID)
		}
	case "family":
		name := derefString(item.FamilyName)
		id := derefString(item.FamilyID)
		if name != "" || id != "" {
			return fmt.Sprintf("帮派: %s (%s)", name, id)
		}
	}
	return ""
}

func (a *adminChatRecords) export(w http.ResponseWriter, r *http.Request) {
	filter, errMsg := chatRecordListFilter(r, true)
	if errMsg != "" {
		chatRecordAdminError(w, http.StatusBadRequest, errMsg)
		return
	}

	items, _, err := a.query(r.Context(), filter, "", chatRecordExportLimit)
	if err != nil {
		chatRecordDBError(w, r, err)
		return
	}

	filename := fmt.Sprintf("chat-records-%d-%s.csv", filter.GameID, filter.Env)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.WriteHeader(http.StatusOK)
	// Write UTF-8 BOM so Excel decodes Chinese characters without garbling.
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF})

	writer := csv.NewWriter(w)
	_ = writer.Write([]string{
		"聊天时间(北京)", "渠道包", "环境", "频道",
		"发送区服", "发送区服ID", "发送角色名", "发送角色ID", "发送openId",
		"等级", "VIP", "累充(元)", "IP", "接收方/帮派", "聊天内容",
	})
	for _, item := range items {
		envLabel := "正式"
		if item.Env == "test" {
			envLabel = "测试"
		}
		_ = writer.Write([]string{
			sanitizeCSVCell(formatChatCSVTime(item.EventTimeMS)),
			sanitizeCSVCell(item.ChannelAppName + " (" + item.ChannelAppCode + ")"),
			envLabel,
			chatTypeLabel(item.ChatType),
			sanitizeCSVCell(item.SenderServerName),
			sanitizeCSVCell(item.SenderServerID),
			sanitizeCSVCell(item.SenderRoleName),
			sanitizeCSVCell(item.SenderRoleID),
			sanitizeCSVCell(item.SenderOpenID),
			strconv.FormatInt(item.SenderRoleLevel, 10),
			strconv.FormatInt(item.SenderVipLevel, 10),
			formatRechargeYuan(item.SenderRechargeCent),
			sanitizeCSVCell(derefString(item.SenderIP)),
			sanitizeCSVCell(formatChatTarget(item)),
			sanitizeCSVCell(item.Content),
		})
	}
	writer.Flush()
}
