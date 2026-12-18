package api

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Only use identifiers from the archived message, never client-provided peers.
// The MySQL default collation can equate distinct case-sensitive identifiers.
func chatContextScope(row chatRecordRow, clickhouse bool) (string, []any) {
	if strings.TrimSpace(row.SenderServerID) == "" {
		return "0=1", nil
	}
	eq := "=CAST(? AS BINARY)"
	if clickhouse {
		eq = "=?"
	}
	server := "m.sender_server_id" + eq
	switch row.ChatType {
	case "local":
		return server, []any{row.SenderServerID}
	case "family":
		if family := derefString(row.FamilyID); strings.TrimSpace(family) != "" {
			return server + " AND m.family_id" + eq, []any{row.SenderServerID, family}
		}
	case "private":
		peer, peerServer := derefString(row.RecipientRoleID), derefString(row.RecipientServerID)
		if strings.TrimSpace(row.SenderRoleID) != "" && strings.TrimSpace(peer) != "" && strings.TrimSpace(peerServer) != "" {
			direction := "(" + server + " AND m.sender_role_id" + eq + " AND m.recipient_server_id" + eq + " AND m.recipient_role_id" + eq + ")"
			return "(" + direction + " OR " + direction + ")", []any{row.SenderServerID, row.SenderRoleID, peerServer, peer, peerServer, peer, row.SenderServerID, row.SenderRoleID}
		}
	}
	// Cross-server messages have no room identifier.
	return "0=1", nil
}

func (a *adminChatRecords) messageContext(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	game, gameErr := strconv.ParseInt(q.Get("gameId"), 10, 64)
	app, appErr := strconv.ParseInt(q.Get("channelAppId"), 10, 64)
	ms, timeErr := strconv.ParseInt(q.Get("eventTimeMs"), 10, 64)
	env, id := q.Get("env"), strings.ToLower(r.PathValue("id"))
	if gameErr != nil || game <= 0 || appErr != nil || app <= 0 || timeErr != nil || ms <= 0 || (env != "prod" && env != "test") || !validEventRecordID(id) {
		chatRecordAdminError(w, 400, "聊天记录标识或查询范围不合法")
		return
	}
	at := time.UnixMilli(ms)
	f := chatRecordFilter{GameID: game, ChannelAppIDs: []int64{app}, Env: env, HasTimeRange: true, StartTime: at, EndTime: at.Add(time.Millisecond)}
	anchors, _, err := a.query(r.Context(), f, id, 1)
	if err != nil {
		chatRecordDBError(w, r, err)
		return
	}
	if len(anchors) == 0 {
		chatRecordAdminError(w, 404, "聊天记录不存在")
		return
	}
	anchor := anchors[0]
	if _, args := chatContextScope(anchor, a.archive != nil); len(args) == 0 {
		chatRecordAdminError(w, 422, "无法确定会话范围，不能查看上下文")
		return
	}
	f.Anchor = &anchor
	f.ChatTypes = []string{anchor.ChatType}
	f.HasCursor, f.CursorTimeMS, f.CursorID = true, anchor.EventTimeMS, anchor.ID
	f.StartTime = at.Add(-chatRecordMaxRange)
	before, _, err := a.query(r.Context(), f, "", 20)
	if err != nil {
		chatRecordDBError(w, r, err)
		return
	}
	f.Newer = true
	f.StartTime, f.EndTime = at, at.Add(chatRecordMaxRange)
	after, _, err := a.query(r.Context(), f, "", 20)
	if err != nil {
		chatRecordDBError(w, r, err)
		return
	}
	slices.Reverse(before)
	writeJSON(w, http.StatusOK, response{Code: 0, Message: "success", Data: map[string]any{"items": append(append(before, anchor), after...)}})
}
