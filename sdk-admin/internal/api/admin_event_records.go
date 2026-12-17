package api

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const eventRecordPageSize = 50

type eventRecordFilter struct {
	GameID       int64
	ChannelAppID int64
	Env          string
	EventType    string
	StartTime    time.Time
	EndTime      time.Time
	CursorTime   time.Time
	CursorID     string
	HasCursor    bool
}

type eventRecordRow struct {
	ID             string    `json:"id"`
	ChannelAppID   int64     `json:"channelAppId"`
	ChannelAppCode string    `json:"channelAppCode"`
	ChannelAppName string    `json:"channelAppName"`
	EventType      string    `json:"eventType"`
	Env            string    `json:"env"`
	CreatedAt      time.Time `json:"createdAt"`
}

type eventRecordDetail struct {
	eventRecordRow
	Data json.RawMessage `json:"data"`
}

type adminEventRecords struct {
	notice  string
	archive *sql.DB
	db      *sql.DB
	gate    chan struct{}
}

func registerEventRecordRoutes(mux *http.ServeMux, db, archive *sql.DB, notice string) {
	a := &adminEventRecords{archive: archive, notice: notice, db: db, gate: make(chan struct{}, 2)}
	mux.HandleFunc("GET /api/sdk/admin/event-records", a.limit(a.list))
	mux.HandleFunc("GET /api/sdk/admin/event-records/{id}", a.limit(a.detail))
}

func eventRecordAdminError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, response{Code: status, Message: message})
}

func (a *adminEventRecords) limit(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		select {
		case a.gate <- struct{}{}:
			defer func() { <-a.gate }()
		default:
			eventRecordAdminError(w, http.StatusTooManyRequests, "事件记录查询繁忙，请稍后重试")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		fn(w, r.WithContext(ctx))
	}
}

func parseEventRecordCursor(value string) (time.Time, string, bool) {
	if value == "" || len(value) > 256 {
		return time.Time{}, "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return time.Time{}, "", false
	}
	parts := strings.SplitN(string(raw), "|", 2)
	if len(parts) != 2 || len(parts[1]) != 32 {
		return time.Time{}, "", false
	}
	if _, err := hex.DecodeString(parts[1]); err != nil {
		return time.Time{}, "", false
	}
	createdAt, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return time.Time{}, "", false
	}
	return createdAt.UTC(), strings.ToLower(parts[1]), true
}

func encodeEventRecordCursor(createdAt time.Time, id string) string {
	value := createdAt.UTC().Format(time.RFC3339Nano) + "|" + id
	return base64.RawURLEncoding.EncodeToString([]byte(value))
}

func validEventRecordID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func eventRecordListFilter(r *http.Request) (eventRecordFilter, bool) {
	q := r.URL.Query()
	gameID, err := strconv.ParseInt(q.Get("gameId"), 10, 64)
	if err != nil || gameID <= 0 {
		return eventRecordFilter{}, false
	}
	channelAppID, err := strconv.ParseInt(q.Get("channelAppId"), 10, 64)
	if err != nil || channelAppID <= 0 {
		return eventRecordFilter{}, false
	}
	env := q.Get("env")
	if env != "prod" && env != "test" {
		return eventRecordFilter{}, false
	}

	startText, endText := q.Get("startTime"), q.Get("endTime")
	start, startErr := time.Parse(time.RFC3339Nano, startText)
	end, endErr := time.Parse(time.RFC3339Nano, endText)
	if startErr != nil || endErr != nil || !end.After(start) {
		return eventRecordFilter{}, false
	}

	eventType := q.Get("eventType")
	if eventType != "" && !eventCodePattern.MatchString(eventType) {
		return eventRecordFilter{}, false
	}

	filter := eventRecordFilter{
		GameID:       gameID,
		ChannelAppID: channelAppID,
		Env:          env,
		EventType:    eventType,
		StartTime:    start.UTC(),
		EndTime:      end.UTC(),
	}
	if cursor := q.Get("cursor"); cursor != "" {
		cursorTime, cursorID, ok := parseEventRecordCursor(cursor)
		if !ok {
			return eventRecordFilter{}, false
		}
		filter.CursorTime = cursorTime
		filter.CursorID = cursorID
		filter.HasCursor = true
	}
	return filter, true
}

func eventRecordDetailScope(r *http.Request) (int64, int64, string, bool) {
	gameID, gameErr := strconv.ParseInt(r.URL.Query().Get("gameId"), 10, 64)
	channelAppID, appErr := strconv.ParseInt(r.URL.Query().Get("channelAppId"), 10, 64)
	env := r.URL.Query().Get("env")
	if gameErr != nil || appErr != nil || gameID <= 0 || channelAppID <= 0 ||
		(env != "prod" && env != "test") || !validEventRecordID(r.PathValue("id")) {
		return 0, 0, "", false
	}
	return gameID, channelAppID, env, true
}

func eventRecordDBError(w http.ResponseWriter, r *http.Request, err error) {
	slog.WarnContext(r.Context(), "事件记录管理数据库操作失败", "error", err)
	eventRecordAdminError(w, http.StatusServiceUnavailable, "事件记录查询服务暂时不可用")
}

func (a *adminEventRecords) list(w http.ResponseWriter, r *http.Request) {
	filter, ok := eventRecordListFilter(r)
	if !ok {
		eventRecordAdminError(w, http.StatusBadRequest, "事件记录查询参数不合法")
		return
	}

	items, _, err := a.query(r.Context(), filter, "")
	if err != nil {
		eventRecordDBError(w, r, err)
		return
	}
	nextCursor := ""
	if len(items) > eventRecordPageSize {
		items = items[:eventRecordPageSize]
		last := items[len(items)-1]
		nextCursor = encodeEventRecordCursor(last.CreatedAt, last.ID)
	}
	writeJSON(w, http.StatusOK, response{
		Code: 0, Message: "success",
		Data: withArchiveNotice(a.archive, a.notice, map[string]any{"items": items, "nextCursor": nextCursor}),
	})
}

func (a *adminEventRecords) detail(w http.ResponseWriter, r *http.Request) {
	gameID, channelAppID, env, ok := eventRecordDetailScope(r)
	if !ok {
		eventRecordAdminError(w, http.StatusBadRequest, "事件记录标识或查询范围不合法")
		return
	}

	items, raw, err := a.query(r.Context(), eventRecordFilter{GameID: gameID, ChannelAppID: channelAppID, Env: env}, strings.ToLower(r.PathValue("id")))
	if err != nil {
		eventRecordDBError(w, r, err)
		return
	}
	if len(items) == 0 {
		eventRecordAdminError(w, http.StatusNotFound, "事件记录不存在")
		return
	}
	item := eventRecordDetail{eventRecordRow: items[0]}
	item.Data = append(json.RawMessage(nil), raw...)
	writeJSON(w, http.StatusOK, response{Code: 0, Message: "success", Data: item})
}

func (a *adminEventRecords) query(ctx context.Context, f eventRecordFilter, id string) ([]eventRecordRow, []byte, error) {
	db := a.db
	columns := "e.id,e.channel_app_id,a.code,a.name,e.event_type,e.env,e.created_at"
	from := " FROM sdk_event_archive e JOIN sdk_channel_app a ON a.id=e.channel_app_id WHERE a.game_id=? AND e.channel_app_id=? AND e.env=?"
	args := []any{f.GameID, f.ChannelAppID, f.Env}
	var app archiveApp
	if a.archive != nil {
		apps, err := archiveApps(ctx, a.db, f.GameID, []int64{f.ChannelAppID})
		if err != nil || len(apps) == 0 {
			return []eventRecordRow{}, nil, err
		}
		app = apps[f.ChannelAppID]
		db = a.archive
		columns = "e.id,e.channel_app_id,e.event_type,e.env,e.created_at"
		from = " FROM sdk_event_archive AS e FINAL WHERE e.channel_app_id=? AND e.env=?"
		args = args[1:]
	}
	if id != "" {
		columns += ",e.data"
		from += " AND e.id=? LIMIT 1"
		args = append(args, id)
	} else {
		timestamp := "?"
		var start, end, cursor any = f.StartTime, f.EndTime, f.CursorTime
		if a.archive != nil {
			timestamp = "fromUnixTimestamp64Milli(toInt64(?))"
			start, end, cursor = ceilMillis(f.StartTime), ceilMillis(f.EndTime), f.CursorTime.UnixMilli()
		}
		from += " AND e.created_at>=" + timestamp + " AND e.created_at<" + timestamp
		args = append(args, start, end)
		if f.EventType != "" {
			from += " AND e.event_type=?"
			args = append(args, f.EventType)
		}
		if f.HasCursor {
			from += " AND (e.created_at<" + timestamp + " OR (e.created_at=" + timestamp + " AND e.id<?))"
			args = append(args, cursor, cursor, f.CursorID)
		}
		from += " ORDER BY e.created_at DESC,e.id DESC LIMIT ?"
		args = append(args, eventRecordPageSize+1)
	}
	rows, err := db.QueryContext(ctx, "SELECT "+columns+from, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	items := make([]eventRecordRow, 0, eventRecordPageSize+1)
	var raw []byte
	for rows.Next() {
		item := eventRecordRow{ChannelAppCode: app.code, ChannelAppName: app.name}
		dest := []any{&item.ID, &item.ChannelAppID}
		if a.archive == nil {
			dest = append(dest, &item.ChannelAppCode, &item.ChannelAppName)
		}
		dest = append(dest, &item.EventType, &item.Env, &item.CreatedAt)
		if id != "" {
			dest = append(dest, &raw)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, nil, err
		}
		item.CreatedAt = item.CreatedAt.UTC()
		items = append(items, item)
	}
	return items, raw, rows.Err()
}
