package api

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/meta"
	"hitall.com/middle-platform/analytics-service/internal/query"
)

const (
	chatRecordDefaultPageSize = 50
	chatRecordMaxPageSize     = 100
	chatRecordMaxRange        = 7 * 24 * time.Hour
	chatRecordExportLimit     = 10000
	chatRecordMaxFilterLen    = 128
	chatRecordMaxIPLen        = 64
	chatRecordMaxChannelApps  = 100
	chatReplayWindow          = 10 * time.Second
)

type envAppScope struct {
	Env    string
	AppIDs []int64
}

type chatRecordFilter struct {
	Anchor           *chatRecordRow
	Newer            bool
	GameID           int64
	RegionIDs        []int64
	ServerGroupIDs   []int64
	ChannelAppIDs    []int64
	EnvAppScopes     []envAppScope
	UseEnvAppScopes  bool
	ServerKeys       []string
	ServerRanges     []string
	ResolvedBindings []meta.ChannelBinding
	Env              string
	StartTime        time.Time
	EndTime          time.Time
	HasTimeRange     bool
	MinEventTimeMS   int64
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

type chatHandler struct {
	ch         *ch.Client
	configDB   *sql.DB
	metaCache  *meta.Cache
	queryGate  chan struct{}
	exportGate chan struct{}
	queryFn    func(ctx context.Context, sql string, args ...any) (driver.Rows, error)
}

func registerChatRoutes(mux *http.ServeMux, s StatusProvider) {
	h := &chatHandler{
		ch:         s.CH,
		configDB:   s.ConfigDB,
		metaCache:  s.MetaCache,
		queryGate:  make(chan struct{}, 6),
		exportGate: make(chan struct{}, 1),
	}
	if s.CH != nil && s.CH.Conn() != nil {
		h.queryFn = s.CH.Conn().Query
	}
	mux.HandleFunc("GET /api/analytics/v1/chat/status", h.status)
	mux.HandleFunc("GET /api/analytics/v1/chat/records", h.limit(h.queryGate, 5*time.Second, "聊天监控查询繁忙，请稍后重试", h.list))
	mux.HandleFunc("GET /api/analytics/v1/chat/records/export", h.limit(h.exportGate, 20*time.Second, "聊天记录导出繁忙，请稍后重试", h.export))
	mux.HandleFunc("GET /api/analytics/v1/chat/records/{id}/context", h.limit(h.queryGate, 5*time.Second, "聊天监控查询繁忙，请稍后重试", h.messageContext))
	mux.HandleFunc("GET /api/analytics/v1/chat/records/{id}", h.limit(h.queryGate, 5*time.Second, "聊天监控查询繁忙，请稍后重试", h.detail))
}

func (h *chatHandler) limit(gate chan struct{}, timeout time.Duration, busyMessage string, fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if h.queryFn == nil {
			writeJSON(w, http.StatusServiceUnavailable, apiResponse{Code: http.StatusServiceUnavailable, Message: "聊天监控查询服务未初始化"})
			return
		}
		select {
		case gate <- struct{}{}:
			defer func() { <-gate }()
		default:
			writeJSON(w, http.StatusTooManyRequests, apiResponse{Code: http.StatusTooManyRequests, Message: busyMessage})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		fn(w, r.WithContext(ctx))
	}
}

func (h *chatHandler) status(w http.ResponseWriter, r *http.Request) {
	enabled := true
	if h.configDB != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		var flag int
		err := h.configDB.QueryRowContext(ctx,
			`SELECT enabled FROM sdk_event_definition WHERE event_scope='game' AND event_code='role_chat' LIMIT 1`,
		).Scan(&flag)
		if errors.Is(err, sql.ErrNoRows) {
			enabled = false
		} else if err == nil {
			enabled = flag != 0
		} else {
			slog.WarnContext(r.Context(), "查询 role_chat 事件开关失败", "error", err)
		}
	}
	writeOK(w, map[string]any{"role_chat_enabled": enabled})
}

func validChatRecordID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func parseChatEventCursor(value string) (time.Time, string, bool) {
	if value == "" || len(value) > 256 {
		return time.Time{}, "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return time.Time{}, "", false
	}
	parts := strings.SplitN(string(raw), "|", 2)
	if len(parts) != 2 || !validChatRecordID(parts[1]) {
		return time.Time{}, "", false
	}
	createdAt, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return time.Time{}, "", false
	}
	return createdAt.UTC(), strings.ToLower(parts[1]), true
}

func encodeChatEventCursor(createdAt time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(createdAt.UTC().Format(time.RFC3339Nano) + "|" + id))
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
	if len(parts) != 2 || !validChatRecordID(parts[1]) {
		return 0, "", false
	}
	ms, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || ms <= 0 {
		return 0, "", false
	}
	return ms, strings.ToLower(parts[1]), true
}

func encodeChatHistoryCursor(eventTimeMS int64, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(eventTimeMS, 10) + "|" + id))
}

func validChatEnv(env string) bool {
	return env == "prod" || env == "test" || env == "all"
}

func parseCommaStringList(raw string, maxCount int) ([]string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, true
	}
	parts := strings.Split(raw, ",")
	if len(parts) > maxCount {
		return nil, false
	}
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, false
		}
		if _, dup := seen[part]; !dup {
			seen[part] = struct{}{}
			out = append(out, part)
		}
	}
	return out, true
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

func parseChatListFilter(r *http.Request, forExport bool) (chatRecordFilter, string) {
	q := r.URL.Query()
	gameID, err := strconv.ParseInt(q.Get("gameId"), 10, 64)
	if err != nil || gameID <= 0 {
		return chatRecordFilter{}, "请选择游戏"
	}
	env := q.Get("env")
	if !validChatEnv(env) {
		return chatRecordFilter{}, "环境参数不合法"
	}
	regionIDs, ok := parseCommaInt64List(q.Get("regionIds"), query.MaxSliceFilterItems)
	if !ok {
		return chatRecordFilter{}, "大区筛选参数不合法"
	}
	serverGroupIDs, ok := parseCommaInt64List(q.Get("serverGroupIds"), query.MaxSliceFilterItems)
	if !ok {
		return chatRecordFilter{}, "区服组筛选参数不合法"
	}
	channelAppIDs, ok := parseCommaInt64List(q.Get("channelAppIds"), chatRecordMaxChannelApps)
	if !ok {
		return chatRecordFilter{}, "渠道应用筛选参数不合法"
	}
	serverKeys, ok := parseCommaStringList(q.Get("serverIds"), query.MaxSliceFilterItems)
	if !ok {
		return chatRecordFilter{}, "区服筛选参数不合法"
	}
	serverRanges, ok := parseCommaStringList(q.Get("serverRanges"), query.MaxSliceFilterItems)
	if !ok {
		return chatRecordFilter{}, "区服区间筛选参数不合法"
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
		return chatRecordFilter{}, "导出不支持分页游标参数"
	}
	if cursor != "" && afterCursor != "" {
		return chatRecordFilter{}, "cursor 与 afterCursor 不能同时传入"
	}
	filter := chatRecordFilter{
		GameID:           gameID,
		RegionIDs:        regionIDs,
		ServerGroupIDs:   serverGroupIDs,
		ChannelAppIDs:    channelAppIDs,
		ServerKeys:       serverKeys,
		ServerRanges:     serverRanges,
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
		watermark, progress, hasProgress := strings.Cut(afterCursor, ".")
		if hasProgress {
			var valid bool
			filter.ReplayTime, filter.ReplayID, valid = parseChatEventCursor(progress)
			if !valid {
				return chatRecordFilter{}, "增量游标格式不合法"
			}
		}
		afterTime, afterID, validAfter := parseChatEventCursor(watermark)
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

// authorizeChatScope 按 游戏 / 大区 / 区服组 与 max_lookback_days 严格校验并收敛 channelAppIds。
// 返回 emptyScope=true 表示当前授权范围在该环境下无任何绑定渠道包，调用方应直接返回空结果。
func authorizeChatScope(p auth.Principal, cache *meta.Cache, f *chatRecordFilter, now time.Time) (emptyScope bool, err error) {
	qf := query.Filter{
		GameID:         f.GameID,
		Env:            f.Env,
		RegionIDs:      f.RegionIDs,
		ServerGroupIDs: f.ServerGroupIDs,
		ChannelAppIDs:  f.ChannelAppIDs,
		ServerIDs:      f.ServerKeys,
		ServerRanges:   f.ServerRanges,
	}
	if err := qf.Authorize(p, cache); err != nil {
		return false, err
	}
	f.ResolvedBindings = qf.Bindings

	nodeRestricted := qf.Scope.Restricted() || len(f.RegionIDs) > 0 || len(f.ServerGroupIDs) > 0
	if len(f.ChannelAppIDs) > 0 && !nodeRestricted {
		for _, id := range f.ChannelAppIDs {
			app, ok := cache.ChannelApp(id)
			if !ok || app.GameID != f.GameID {
				return false, query.ErrForbidden
			}
		}
	}
	if nodeRestricted {
		reqApps := make(map[int64]bool, len(f.ChannelAppIDs))
		for _, id := range f.ChannelAppIDs {
			reqApps[id] = true
		}
		allowedByEnv := map[string]map[int64]bool{}
		for _, b := range qf.Bindings {
			if f.Env != "all" && b.Env != f.Env {
				continue
			}
			if b.AppID <= 0 || !qf.Scope.Allows(b.RegionID, b.GroupID) {
				continue
			}
			if len(reqApps) > 0 && !reqApps[b.AppID] {
				continue
			}
			if allowedByEnv[b.Env] == nil {
				allowedByEnv[b.Env] = map[int64]bool{}
			}
			allowedByEnv[b.Env][b.AppID] = true
		}
		if len(f.ChannelAppIDs) > 0 {
			for _, id := range f.ChannelAppIDs {
				found := false
				for _, envSet := range allowedByEnv {
					if envSet[id] {
						found = true
						break
					}
				}
				if !found {
					return false, query.ErrForbidden
				}
			}
		}
		f.UseEnvAppScopes = true
		f.EnvAppScopes = nil
		for _, env := range []string{"prod", "test"} {
			envSet := allowedByEnv[env]
			if len(envSet) == 0 {
				continue
			}
			ids := make([]int64, 0, len(envSet))
			for id := range envSet {
				ids = append(ids, id)
			}
			slices.Sort(ids)
			f.EnvAppScopes = append(f.EnvAppScopes, envAppScope{Env: env, AppIDs: ids})
		}
		if len(f.EnvAppScopes) == 0 {
			return true, nil
		}
	}

	if minDate, days, limited := p.MinQueryDate(now); limited {
		minStart, parseErr := time.ParseInLocation("2006-01-02", minDate, ch.ShanghaiLoc)
		if parseErr != nil {
			return false, parseErr
		}
		f.MinEventTimeMS = minStart.UnixMilli()
		if f.HasTimeRange && f.StartTime.Before(minStart) {
			return false, fmt.Errorf("%w: 当前账号仅可查询最近 %d 天（%s 起）的数据，如需查看更早数据请联系管理员调整权限", query.ErrForbidden, days, minDate)
		}
	}
	return false, nil
}

func appendInPlaceholders(count int) string {
	if count <= 0 {
		return ""
	}
	return strings.Repeat(",?", count)[1:]
}

func derefString(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func chatContextScope(row chatRecordRow) (string, []any) {
	if strings.TrimSpace(row.SenderServerID) == "" {
		return "0=1", nil
	}
	switch row.ChatType {
	case "local":
		return "m.sender_server_id=?", []any{row.SenderServerID}
	case "family":
		if family := derefString(row.FamilyID); strings.TrimSpace(family) != "" {
			return "m.sender_server_id=? AND m.family_id=?", []any{row.SenderServerID, family}
		}
	case "private":
		peer, peerServer := derefString(row.RecipientRoleID), derefString(row.RecipientServerID)
		if strings.TrimSpace(row.SenderRoleID) != "" && strings.TrimSpace(peer) != "" && strings.TrimSpace(peerServer) != "" {
			dir := "(m.sender_server_id=? AND m.sender_role_id=? AND m.recipient_server_id=? AND m.recipient_role_id=?)"
			return "(" + dir + " OR " + dir + ")", []any{
				row.SenderServerID, row.SenderRoleID, peerServer, peer,
				peerServer, peer, row.SenderServerID, row.SenderRoleID,
			}
		}
	}
	return "0=1", nil
}

func chatServerFilterClause(f chatRecordFilter) (string, []any) {
	if len(f.ServerKeys) == 0 && len(f.ServerRanges) == 0 {
		return "", nil
	}
	appIDsFor := func(env string, regionID, groupID int64) []int64 {
		seen := map[int64]bool{}
		var out []int64
		for _, b := range f.ResolvedBindings {
			if b.Env != env || b.RegionID != regionID || b.GroupID != groupID || b.AppID <= 0 {
				continue
			}
			if !seen[b.AppID] {
				seen[b.AppID] = true
				out = append(out, b.AppID)
			}
		}
		slices.Sort(out)
		return out
	}
	var clauses []string
	var args []any
	for _, raw := range f.ServerKeys {
		sk, exact, err := query.ParseServerKey(raw)
		if err != nil {
			return "0=1", nil
		}
		if !exact {
			clauses = append(clauses, "m.sender_server_id=?")
			args = append(args, sk.ServerID)
			continue
		}
		ids := appIDsFor(sk.Env, sk.RegionID, sk.ServerGroupID)
		if len(ids) == 0 {
			continue
		}
		clauses = append(clauses, "(m.env=? AND m.channel_app_id IN ("+appendInPlaceholders(len(ids))+") AND m.sender_server_id=?)")
		args = append(args, sk.Env)
		for _, id := range ids {
			args = append(args, id)
		}
		args = append(args, sk.ServerID)
	}
	for _, raw := range f.ServerRanges {
		sr, err := query.ParseServerRange(raw)
		if err != nil {
			return "0=1", nil
		}
		ids := appIDsFor(sr.Env, sr.RegionID, sr.ServerGroupID)
		if len(ids) == 0 {
			continue
		}
		clauses = append(clauses, "(m.env=? AND m.channel_app_id IN ("+appendInPlaceholders(len(ids))+") AND match(m.sender_server_id,'^[0-9]+$') AND toUInt64OrZero(m.sender_server_id)>=? AND toUInt64OrZero(m.sender_server_id)<=?)")
		args = append(args, sr.Env)
		for _, id := range ids {
			args = append(args, id)
		}
		args = append(args, sr.From, sr.To)
	}
	if len(clauses) == 0 {
		return "0=1", nil
	}
	return "(" + strings.Join(clauses, " OR ") + ")", args
}

func buildChatQuery(dbName string, f chatRecordFilter, id string, limit int) (string, []any) {
	if dbName == "" {
		dbName = "ops_analytics"
	}
	where := "WHERE m.game_id=?"
	args := []any{f.GameID}
	if f.UseEnvAppScopes {
		if len(f.EnvAppScopes) == 0 {
			where += " AND 0=1"
		} else {
			parts := make([]string, 0, len(f.EnvAppScopes))
			for _, sc := range f.EnvAppScopes {
				parts = append(parts, "(m.env=? AND m.channel_app_id IN ("+appendInPlaceholders(len(sc.AppIDs))+"))")
				args = append(args, sc.Env)
				for _, appID := range sc.AppIDs {
					args = append(args, appID)
				}
			}
			where += " AND (" + strings.Join(parts, " OR ") + ")"
		}
	} else {
		if f.Env == "all" {
			where += " AND m.env IN ('prod','test')"
		} else {
			where += " AND m.env=?"
			args = append(args, f.Env)
		}
		if len(f.ChannelAppIDs) > 0 {
			where += " AND m.channel_app_id IN (" + appendInPlaceholders(len(f.ChannelAppIDs)) + ")"
			for _, appID := range f.ChannelAppIDs {
				args = append(args, appID)
			}
		}
	}
	if srvClause, srvArgs := chatServerFilterClause(f); srvClause != "" {
		where += " AND " + srvClause
		args = append(args, srvArgs...)
	}
	contains := func(column, text string) string {
		args = append(args, text)
		return "positionCaseInsensitiveUTF8(" + column + ",?)>0"
	}
	if f.HasTimeRange {
		where += " AND m.event_time>=fromUnixTimestamp64Milli(toInt64(?)) AND m.event_time<fromUnixTimestamp64Milli(toInt64(?))"
		args = append(args, f.StartTime.UnixMilli(), f.EndTime.UnixMilli())
	} else if f.MinEventTimeMS > 0 {
		where += " AND m.event_time>=fromUnixTimestamp64Milli(toInt64(?))"
		args = append(args, f.MinEventTimeMS)
	}
	if len(f.ChatTypes) > 0 {
		where += " AND m.chat_type IN (" + appendInPlaceholders(len(f.ChatTypes)) + ")"
		for _, t := range f.ChatTypes {
			args = append(args, t)
		}
	}
	if f.OpenID != "" {
		if f.IncludeRecipient {
			where += " AND (m.sender_open_id=? OR m.recipient_open_id=?)"
			args = append(args, f.OpenID, f.OpenID)
		} else {
			where += " AND m.sender_open_id=?"
			args = append(args, f.OpenID)
		}
	}
	if f.PeerRoleID != "" {
		where += " AND m.chat_type='private' AND ((m.sender_role_id=? AND m.recipient_role_id=?) OR (m.sender_role_id=? AND m.recipient_role_id=?))"
		args = append(args, f.RoleID, f.PeerRoleID, f.PeerRoleID, f.RoleID)
	} else if f.RoleID != "" {
		if f.IncludeRecipient {
			where += " AND (m.sender_role_id=? OR m.recipient_role_id=?)"
			args = append(args, f.RoleID, f.RoleID)
		} else {
			where += " AND m.sender_role_id=?"
			args = append(args, f.RoleID)
		}
	}
	if f.RoleName != "" {
		match := contains("m.sender_role_name", f.RoleName)
		if f.IncludeRecipient {
			match = "(" + match + " OR " + contains("m.recipient_role_name", f.RoleName) + ")"
		}
		where += " AND " + match
	}
	if f.IP != "" {
		where += " AND m.sender_ip=?"
		args = append(args, f.IP)
	}
	if f.ServerID != "" {
		where += " AND m.sender_server_id=?"
		args = append(args, f.ServerID)
	}
	if f.ServerIDMin != nil {
		where += " AND m.sender_server_num>=?"
		args = append(args, *f.ServerIDMin)
	}
	if f.ServerIDMax != nil {
		where += " AND m.sender_server_num<=?"
		args = append(args, *f.ServerIDMax)
	}
	if f.Keyword != "" {
		where += " AND " + contains("m.content", f.Keyword)
	}
	if f.Anchor != nil {
		scope, values := chatContextScope(*f.Anchor)
		where += " AND " + scope
		args = append(args, values...)
	}

	switch {
	case f.Newer:
		where += " AND (m.event_time,m.id)>(fromUnixTimestamp64Milli(toInt64(?)),?)"
		args = append(args, f.CursorTimeMS, f.CursorID)
		where += " ORDER BY m.event_time ASC,m.id ASC"
	case id != "":
		where += " AND m.id=?"
		args = append(args, id)
	case f.HasAfterCursor:
		if f.ReplayID != "" {
			where += " AND (m.ingested_at,m.id)>(fromUnixTimestamp64Milli(toInt64(?)),?)"
			args = append(args, f.ReplayTime.UnixMilli(), f.ReplayID)
		} else {
			where += " AND m.ingested_at>=fromUnixTimestamp64Milli(toInt64(?))"
			args = append(args, f.AfterTime.Add(-chatReplayWindow).UnixMilli())
		}
		where += " ORDER BY m.ingested_at ASC,m.id ASC"
	default:
		if f.HasCursor {
			where += " AND (m.event_time,m.id)<(fromUnixTimestamp64Milli(toInt64(?)),?)"
			args = append(args, f.CursorTimeMS, f.CursorID)
		}
		where += " ORDER BY m.event_time DESC,m.id DESC"
	}

	const cols = "m.id,m.channel_app_id,m.env,toUnixTimestamp64Milli(m.event_time)," +
		"m.chat_type,m.content,m.message_id," +
		"m.sender_open_id,m.sender_role_id,m.sender_role_name,m.sender_server_id,m.sender_server_num," +
		"m.sender_server_name,m.sender_role_level,m.sender_vip_level,m.sender_recharge_cent,m.sender_ip," +
		"m.recipient_open_id,m.recipient_role_id,m.recipient_role_name,m.recipient_server_id,m.recipient_server_name," +
		"m.family_id,m.family_name,m.ingested_at"
	sqlText := "SELECT " + cols + " FROM " + dbName + ".dwd_chat_message AS m FINAL " + where + " LIMIT ?"
	args = append(args, limit)
	return sqlText, args
}

func (h *chatHandler) query(ctx context.Context, f chatRecordFilter, id string, limit int) ([]chatRecordRow, error) {
	dbName := "ops_analytics"
	if h.ch != nil && h.ch.Database() != "" {
		dbName = h.ch.Database()
	}
	sqlText, args := buildChatQuery(dbName, f, id, limit)
	rows, err := h.queryFn(ctx, sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]chatRecordRow, 0, min(limit, 256))
	for rows.Next() {
		var item chatRecordRow
		if err := rows.Scan(
			&item.ID, &item.ChannelAppID, &item.Env, &item.EventTimeMS,
			&item.ChatType, &item.Content, &item.MessageID,
			&item.SenderOpenID, &item.SenderRoleID, &item.SenderRoleName, &item.SenderServerID, &item.SenderServerNum,
			&item.SenderServerName, &item.SenderRoleLevel, &item.SenderVipLevel, &item.SenderRechargeCent, &item.SenderIP,
			&item.RecipientOpenID, &item.RecipientRoleID, &item.RecipientRoleName, &item.RecipientServerID, &item.RecipientServerName,
			&item.FamilyID, &item.FamilyName, &item.CreatedAt,
		); err != nil {
			return nil, err
		}
		if app, ok := h.metaCache.ChannelApp(item.ChannelAppID); ok {
			item.ChannelAppCode, item.ChannelAppName = app.Code, app.Name
		} else {
			code := strconv.FormatInt(item.ChannelAppID, 10)
			item.ChannelAppCode, item.ChannelAppName = code, "#"+code
		}
		item.CreatedAt = item.CreatedAt.UTC()
		items = append(items, item)
	}
	return items, rows.Err()
}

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
	next := encodeChatEventCursor(high, id)
	if more {
		last := rows[len(rows)-1]
		next += "." + encodeChatEventCursor(last.CreatedAt, last.ID)
	}
	return items, next
}

func (h *chatHandler) list(w http.ResponseWriter, r *http.Request) {
	f, errMsg := parseChatListFilter(r, false)
	if errMsg != "" {
		writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: errMsg})
		return
	}
	empty, err := authorizeChatScope(principalFrom(r), h.metaCache, &f, time.Now().In(ch.ShanghaiLoc))
	if err != nil {
		writeErr(w, r, err)
		return
	}
	if empty {
		data := map[string]any{"items": []chatRecordRow{}, "nextCursor": ""}
		if f.HasAfterCursor {
			data["afterCursor"] = encodeChatEventCursor(f.AfterTime, f.AfterID)
		} else if !f.HasCursor {
			data["syncCursor"] = encodeChatEventCursor(time.Now().UTC(), "00000000000000000000000000000000")
		}
		writeOK(w, data)
		return
	}

	items, err := h.query(r.Context(), f, "", f.Limit+1)
	if err != nil {
		slog.WarnContext(r.Context(), "聊天监控查询失败", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, apiResponse{Code: http.StatusServiceUnavailable, Message: "聊天监控查询服务暂时不可用"})
		return
	}
	if f.HasAfterCursor {
		items, next := chatRefreshPage(f, items)
		writeOK(w, map[string]any{"items": items, "afterCursor": next})
		return
	}

	nextCursor := ""
	if len(items) > f.Limit {
		items = items[:f.Limit]
		last := items[len(items)-1]
		nextCursor = encodeChatHistoryCursor(last.EventTimeMS, last.ID)
	}
	syncCursor := ""
	if !f.HasCursor {
		if len(items) > 0 {
			maxItem := items[0]
			for _, item := range items[1:] {
				if item.CreatedAt.After(maxItem.CreatedAt) || (item.CreatedAt.Equal(maxItem.CreatedAt) && item.ID > maxItem.ID) {
					maxItem = item
				}
			}
			syncCursor = encodeChatEventCursor(maxItem.CreatedAt, maxItem.ID)
		} else {
			syncCursor = encodeChatEventCursor(time.Now().UTC(), "00000000000000000000000000000000")
		}
	}
	writeOK(w, map[string]any{
		"items":      items,
		"nextCursor": nextCursor,
		"syncCursor": syncCursor,
	})
}

func (h *chatHandler) detail(w http.ResponseWriter, r *http.Request) {
	gameID, gameErr := strconv.ParseInt(r.URL.Query().Get("gameId"), 10, 64)
	env := r.URL.Query().Get("env")
	id := strings.ToLower(r.PathValue("id"))
	if gameErr != nil || gameID <= 0 || (env != "prod" && env != "test") || !validChatRecordID(id) {
		writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "聊天记录标识或查询范围不合法"})
		return
	}
	f := chatRecordFilter{GameID: gameID, Env: env}
	empty, err := authorizeChatScope(principalFrom(r), h.metaCache, &f, time.Now().In(ch.ShanghaiLoc))
	if err != nil {
		writeErr(w, r, err)
		return
	}
	if empty {
		writeJSON(w, http.StatusNotFound, apiResponse{Code: http.StatusNotFound, Message: "聊天记录不存在"})
		return
	}
	items, err := h.query(r.Context(), f, id, 1)
	if err != nil {
		slog.WarnContext(r.Context(), "聊天详情查询失败", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, apiResponse{Code: http.StatusServiceUnavailable, Message: "聊天监控查询服务暂时不可用"})
		return
	}
	if len(items) == 0 {
		writeJSON(w, http.StatusNotFound, apiResponse{Code: http.StatusNotFound, Message: "聊天记录不存在"})
		return
	}
	writeOK(w, items[0])
}

func (h *chatHandler) messageContext(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	gameID, gameErr := strconv.ParseInt(q.Get("gameId"), 10, 64)
	appID, appErr := strconv.ParseInt(q.Get("channelAppId"), 10, 64)
	ms, timeErr := strconv.ParseInt(q.Get("eventTimeMs"), 10, 64)
	env, id := q.Get("env"), strings.ToLower(r.PathValue("id"))
	if gameErr != nil || gameID <= 0 || appErr != nil || appID <= 0 || timeErr != nil || ms <= 0 || (env != "prod" && env != "test") || !validChatRecordID(id) {
		writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: "聊天记录标识或查询范围不合法"})
		return
	}
	at := time.UnixMilli(ms)
	f := chatRecordFilter{
		GameID:        gameID,
		ChannelAppIDs: []int64{appID},
		Env:           env,
		HasTimeRange:  true,
		StartTime:     at,
		EndTime:       at.Add(time.Millisecond),
	}
	empty, err := authorizeChatScope(principalFrom(r), h.metaCache, &f, time.Now().In(ch.ShanghaiLoc))
	if err != nil {
		writeErr(w, r, err)
		return
	}
	if empty {
		writeJSON(w, http.StatusNotFound, apiResponse{Code: http.StatusNotFound, Message: "聊天记录不存在"})
		return
	}
	anchors, err := h.query(r.Context(), f, id, 1)
	if err != nil {
		slog.WarnContext(r.Context(), "聊天上下文锚点查询失败", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, apiResponse{Code: http.StatusServiceUnavailable, Message: "聊天监控查询服务暂时不可用"})
		return
	}
	if len(anchors) == 0 {
		writeJSON(w, http.StatusNotFound, apiResponse{Code: http.StatusNotFound, Message: "聊天记录不存在"})
		return
	}
	anchor := anchors[0]
	if _, args := chatContextScope(anchor); len(args) == 0 {
		writeJSON(w, http.StatusUnprocessableEntity, apiResponse{Code: http.StatusUnprocessableEntity, Message: "无法确定会话范围，不能查看上下文"})
		return
	}
	f.Anchor = &anchor
	f.ChatTypes = []string{anchor.ChatType}
	f.HasCursor, f.CursorTimeMS, f.CursorID = true, anchor.EventTimeMS, anchor.ID
	beforeStart := at.Add(-chatRecordMaxRange)
	if f.MinEventTimeMS > 0 && beforeStart.UnixMilli() < f.MinEventTimeMS {
		beforeStart = time.UnixMilli(f.MinEventTimeMS)
	}
	f.StartTime = beforeStart
	before, err := h.query(r.Context(), f, "", 20)
	if err != nil {
		slog.WarnContext(r.Context(), "聊天上下文前序查询失败", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, apiResponse{Code: http.StatusServiceUnavailable, Message: "聊天监控查询服务暂时不可用"})
		return
	}
	f.Newer = true
	f.StartTime, f.EndTime = at, at.Add(chatRecordMaxRange)
	after, err := h.query(r.Context(), f, "", 20)
	if err != nil {
		slog.WarnContext(r.Context(), "聊天上下文后续查询失败", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, apiResponse{Code: http.StatusServiceUnavailable, Message: "聊天监控查询服务暂时不可用"})
		return
	}
	slices.Reverse(before)
	writeOK(w, map[string]any{"items": append(append(before, anchor), after...)})
}

func formatChatCSVTime(eventTimeMS int64) string {
	return time.UnixMilli(eventTimeMS).In(ch.ShanghaiLoc).Format("2006-01-02 15:04:05")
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

func sanitizeChatCSVCell(value string) string {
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

func formatChatRechargeYuan(cent *int64) string {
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

func writeChatCSV(w io.Writer, items []chatRecordRow) error {
	if _, err := w.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
		return err
	}
	writer := csv.NewWriter(w)
	if err := writer.Write([]string{
		"聊天时间(北京)", "渠道包", "环境", "频道",
		"发送区服", "发送区服ID", "发送角色名", "发送角色ID", "发送openId",
		"等级", "VIP", "累充(元)", "IP", "接收方/帮派", "聊天内容",
	}); err != nil {
		return err
	}
	for _, item := range items {
		envLabel := "正式"
		if item.Env == "test" {
			envLabel = "测试"
		}
		if err := writer.Write([]string{
			sanitizeChatCSVCell(formatChatCSVTime(item.EventTimeMS)),
			sanitizeChatCSVCell(item.ChannelAppName + " (" + item.ChannelAppCode + ")"),
			envLabel,
			chatTypeLabel(item.ChatType),
			sanitizeChatCSVCell(item.SenderServerName),
			sanitizeChatCSVCell(item.SenderServerID),
			sanitizeChatCSVCell(item.SenderRoleName),
			sanitizeChatCSVCell(item.SenderRoleID),
			sanitizeChatCSVCell(item.SenderOpenID),
			strconv.FormatInt(item.SenderRoleLevel, 10),
			strconv.FormatInt(item.SenderVipLevel, 10),
			formatChatRechargeYuan(item.SenderRechargeCent),
			sanitizeChatCSVCell(derefString(item.SenderIP)),
			sanitizeChatCSVCell(formatChatTarget(item)),
			sanitizeChatCSVCell(item.Content),
		}); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

func (h *chatHandler) export(w http.ResponseWriter, r *http.Request) {
	f, errMsg := parseChatListFilter(r, true)
	if errMsg != "" {
		writeJSON(w, http.StatusBadRequest, apiResponse{Code: http.StatusBadRequest, Message: errMsg})
		return
	}
	empty, err := authorizeChatScope(principalFrom(r), h.metaCache, &f, time.Now().In(ch.ShanghaiLoc))
	if err != nil {
		writeErr(w, r, err)
		return
	}
	filename := fmt.Sprintf("chat-records-%d-%s.csv", f.GameID, f.Env)
	slog.InfoContext(r.Context(), "导出聊天记录", "actor", subjectOf(r), "game_id", f.GameID, "env", f.Env)
	serveExport(w, r, filename, "text/csv; charset=utf-8", func(out io.Writer) error {
		if empty {
			return writeChatCSV(out, nil)
		}
		items, err := h.query(r.Context(), f, "", chatRecordExportLimit)
		if err != nil {
			return err
		}
		return writeChatCSV(out, items)
	})
}
