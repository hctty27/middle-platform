package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const testChatID = "0123456789abcdef0123456789abcdef"

func TestChatRecordHistoryFilterAndCursors(t *testing.T) {
	start := "2026-12-15T00:00:00Z"
	end := "2026-12-16T00:00:00Z"
	cursor := encodeChatHistoryCursor(1765800237000, testChatID)

	rawQuery := "gameId=11&env=prod&channelAppIds=101,102,101&chatTypes=private,family" +
		"&startTime=" + url.QueryEscape(start) +
		"&endTime=" + url.QueryEscape(end) +
		"&openId=u1&roleId=r1&peerRoleId=r2&roleName=" + url.QueryEscape("听潮_100%") +
		"&ip=1.2.3.4&serverId=16&serverIdMin=10&serverIdMax=20&keyword=" + url.QueryEscape("拉人") +
		"&includeRecipient=true&limit=80&cursor=" + url.QueryEscape(cursor)

	req := httptest.NewRequest(http.MethodGet, "/?"+rawQuery, nil)
	filter, errMsg := chatRecordListFilter(req, false)
	if errMsg != "" {
		t.Fatalf("unexpected filter error: %s", errMsg)
	}
	if filter.GameID != 11 || filter.Env != "prod" || len(filter.ChannelAppIDs) != 2 ||
		len(filter.ChatTypes) != 2 || !filter.IncludeRecipient || filter.Limit != 80 ||
		!filter.HasCursor || filter.CursorTimeMS != 1765800237000 || filter.CursorID != testChatID ||
		filter.PeerRoleID != "r2" || *filter.ServerIDMin != 10 || *filter.ServerIDMax != 20 {
		t.Fatalf("unexpected parsed filter: %+v", filter)
	}

	where, args := buildChatWhereClause(filter)
	if !strings.Contains(where, "m.channel_app_id IN (?,?)") ||
		!strings.Contains(where, "m.chat_type IN (?,?)") ||
		!strings.Contains(where, "ESCAPE '|'") ||
		!strings.Contains(where, "m.sender_role_id=? AND m.recipient_role_id=?") {
		t.Fatalf("unexpected where clause: %s", where)
	}
	if len(args) == 0 {
		t.Fatal("expected SQL args")
	}
}

func TestChatRecordAfterCursorFilter(t *testing.T) {
	afterTime := time.Date(2026, 12, 16, 2, 0, 0, 123000000, time.UTC)
	afterCursor := encodeChatAfterCursor(afterTime, testChatID)

	req := httptest.NewRequest(http.MethodGet, "/?gameId=7&env=test&afterCursor="+url.QueryEscape(afterCursor), nil)
	filter, errMsg := chatRecordListFilter(req, false)
	if errMsg != "" {
		t.Fatalf("unexpected error: %s", errMsg)
	}
	if !filter.HasAfterCursor || !filter.AfterTime.Equal(afterTime) || filter.AfterID != testChatID || filter.HasTimeRange {
		t.Fatalf("unexpected live tail filter: %+v", filter)
	}
}

func TestChatRecordFilterRejectsInvalidInputs(t *testing.T) {
	base := "gameId=1&env=prod&startTime=2026-12-15T00:00:00Z&endTime=2026-12-16T00:00:00Z"
	after := encodeChatAfterCursor(time.Now().UTC(), testChatID)
	cursor := encodeChatHistoryCursor(1765800237000, testChatID)

	cases := []string{
		"",
		"gameId=0&env=prod&startTime=2026-12-15T00:00:00Z&endTime=2026-12-16T00:00:00Z",
		"gameId=1&env=review&startTime=2026-12-15T00:00:00Z&endTime=2026-12-16T00:00:00Z",
		"gameId=1&env=prod&startTime=2026-12-01T00:00:00Z&endTime=2026-12-10T00:00:00Z", // > 7 days
		base + "&channelAppIds=1,bad",
		base + "&chatTypes=world",
		base + "&peerRoleId=r2",
		base + "&serverIdMin=20&serverIdMax=10",
		base + "&limit=101",
		base + "&cursor=invalid",
		base + "&afterCursor=invalid",
		base + "&cursor=" + url.QueryEscape(cursor) + "&afterCursor=" + url.QueryEscape(after),
	}
	for _, query := range cases {
		req := httptest.NewRequest(http.MethodGet, "/?"+query, nil)
		if _, errMsg := chatRecordListFilter(req, false); errMsg == "" {
			t.Errorf("expected invalid query to be rejected: %s", query)
		}
	}

	exportReq := httptest.NewRequest(http.MethodGet, "/?"+base+"&cursor="+url.QueryEscape(cursor), nil)
	if _, errMsg := chatRecordListFilter(exportReq, true); errMsg == "" {
		t.Error("expected export with cursor to be rejected")
	}
}

func TestChatRecordCSVHelpersAndRoutes(t *testing.T) {
	if got := escapeChatLike("a%b_c|d"); got != "%a|%b|_c||d%" {
		t.Fatalf("unexpected escaped LIKE: %s", got)
	}
	for _, cell := range []string{"=1+1", "+cmd", "-2+3", "@SUM(A1)", " =evil"} {
		if got := sanitizeCSVCell(cell); !strings.HasPrefix(got, "'") {
			t.Fatalf("expected formula cell %q to be prefixed with quote, got %q", cell, got)
		}
	}
	if got := sanitizeCSVCell("正常聊天内容"); got != "正常聊天内容" {
		t.Fatalf("unexpected normal cell modification: %q", got)
	}

	mux := http.NewServeMux()
	registerChatRecordRoutes(mux, nil, nil, "", "")

	listRes := httptest.NewRecorder()
	mux.ServeHTTP(listRes, httptest.NewRequest(http.MethodGet, "/api/sdk/admin/chat-records", nil))
	if listRes.Code != http.StatusBadRequest {
		t.Fatalf("list returned %d, want 400", listRes.Code)
	}

	exportRes := httptest.NewRecorder()
	mux.ServeHTTP(exportRes, httptest.NewRequest(http.MethodGet, "/api/sdk/admin/chat-records/export", nil))
	if exportRes.Code != http.StatusBadRequest {
		t.Fatalf("export returned %d, want 400", exportRes.Code)
	}

	detailRes := httptest.NewRecorder()
	mux.ServeHTTP(detailRes, httptest.NewRequest(http.MethodGet, "/api/sdk/admin/chat-records/bad-id?gameId=1&env=prod", nil))
	if detailRes.Code != http.StatusBadRequest {
		t.Fatalf("detail returned %d, want 400", detailRes.Code)
	}
}
