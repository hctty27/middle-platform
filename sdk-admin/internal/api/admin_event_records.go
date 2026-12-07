package api

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	db   *sql.DB
	gate chan struct{}
}

func registerEventRecordRoutes(mux *http.ServeMux, db *sql.DB) {
	a := &adminEventRecords{db: db, gate: make(chan struct{}, 2)}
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

	query := "SELECT e.id,e.channel_app_id,a.code,a.name,e.event_type,e.env,e.created_at " +
		"FROM sdk_event_archive e JOIN sdk_channel_app a ON a.id=e.channel_app_id " +
		"WHERE a.game_id=? AND e.channel_app_id=? AND e.env=? AND e.created_at>=? AND e.created_at<?"
	args := []any{filter.GameID, filter.ChannelAppID, filter.Env, filter.StartTime, filter.EndTime}
	if filter.EventType != "" {
		query += " AND e.event_type=?"
		args = append(args, filter.EventType)
	}
	if filter.HasCursor {
		query += " AND (e.created_at<? OR (e.created_at=? AND e.id<?))"
		args = append(args, filter.CursorTime, filter.CursorTime, filter.CursorID)
	}
	query += " ORDER BY e.created_at DESC,e.id DESC LIMIT ?"
	args = append(args, eventRecordPageSize+1)

	rows, err := a.db.QueryContext(r.Context(), query, args...)
	if err != nil {
		eventRecordDBError(w, r, err)
		return
	}
	defer rows.Close()

	items := make([]eventRecordRow, 0, eventRecordPageSize+1)
	for rows.Next() {
		var item eventRecordRow
		if err := rows.Scan(&item.ID, &item.ChannelAppID, &item.ChannelAppCode, &item.ChannelAppName,
			&item.EventType, &item.Env, &item.CreatedAt); err != nil {
			eventRecordDBError(w, r, err)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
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
		Data: map[string]any{"items": items, "nextCursor": nextCursor},
	})
}

func (a *adminEventRecords) detail(w http.ResponseWriter, r *http.Request) {
	gameID, channelAppID, env, ok := eventRecordDetailScope(r)
	if !ok {
		eventRecordAdminError(w, http.StatusBadRequest, "事件记录标识或查询范围不合法")
		return
	}

	var item eventRecordDetail
	var raw []byte
	err := a.db.QueryRowContext(r.Context(),
		"SELECT e.id,e.channel_app_id,a.code,a.name,e.event_type,e.env,e.created_at,e.data "+
			"FROM sdk_event_archive e JOIN sdk_channel_app a ON a.id=e.channel_app_id "+
			"WHERE a.game_id=? AND e.channel_app_id=? AND e.env=? AND e.id=?",
		gameID, channelAppID, env, r.PathValue("id"),
	).Scan(&item.ID, &item.ChannelAppID, &item.ChannelAppCode, &item.ChannelAppName,
		&item.EventType, &item.Env, &item.CreatedAt, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		eventRecordAdminError(w, http.StatusNotFound, "事件记录不存在")
		return
	}
	if err != nil {
		eventRecordDBError(w, r, err)
		return
	}
	item.Data = append(json.RawMessage(nil), raw...)
	writeJSON(w, http.StatusOK, response{Code: 0, Message: "success", Data: item})
}
