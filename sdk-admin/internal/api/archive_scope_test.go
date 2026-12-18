package api

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type archiveTestDB struct {
	query  string
	args   []driver.NamedValue
	values []driver.Value
	fail   bool
}

func (d *archiveTestDB) Driver() driver.Driver { return orderTestDriver{} }
func (d *archiveTestDB) Connect(context.Context) (driver.Conn, error) {
	return &archiveTestConn{db: d}, nil
}

type archiveTestConn struct {
	orderTestConn
	db *archiveTestDB
}

func (c *archiveTestConn) QueryContext(_ context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	d := c.db
	d.query = q
	d.args = args
	if d.fail || strings.Count(q, "?") != len(args) {
		return nil, errors.New("query failed")
	}
	return &orderTestRows{values: d.values, consumed: d.values == nil}, nil
}
func TestArchiveRoutes(t *testing.T) {
	const id = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const raw = `{"value":9007199254740993}`
	const dates = "&startTime=2026-01-31T15:59:59.999Z&endTime=2026-01-31T16:00:00.001Z"
	const event = "?gameId=1&env=test&channelAppId=22"
	const chat = "?gameId=1&env=test"
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, beijingLocation)
	eventRow := []driver.Value{id, int64(22), "login", "test", now, "open", "role", "name", "1", "server", int64(3), nil, now}
	chatRow := []driver.Value{id, int64(22), "test", now.UnixMilli(), "private", "你好", nil, "open", "role", "name", "1", nil, "server", int64(3), int64(4), int64(0), "ip", nil, nil, "", nil, nil, nil, nil, now}
	for _, tc := range []struct {
		path, fragment, want string
		row                  []driver.Value
	}{
		{"event-records" + event + dates + "&eventType=login&cursor=" + encodeEventRecordCursor(now, id), "ORDER BY e.created_at DESC,e.id DESC", `"channelAppName":"app"`, eventRow},
		{"event-records" + event + dates + "&timeField=event&pageSize=20&eventType=login,role_login&roleId=role&serverId=1&roleName=name&cursor=" + encodeEventRecordCursor(now, id), "ORDER BY e.event_time DESC,e.id DESC", `"roleId":"role"`, eventRow},
		{"event-records/" + id + event, "e.id=?", raw, append(eventRow, raw)},
		{"chat-records" + chat + dates + "&channelAppIds=22,23&keyword=你好&cursor=" + encodeChatHistoryCursor(now.UnixMilli(), id), "ORDER BY m.event_time DESC,m.id DESC", `"recipientRoleName":""`, chatRow},
		{"chat-records/" + id + chat, "m.id=?", raw, append(chatRow, raw)},
		{"chat-records/export" + chat + dates, "ORDER BY m.event_time DESC,m.id DESC", "2026-02-01 00:00:00,app (code)", chatRow},
		{"chat-records" + chat + "&afterCursor=" + encodeChatAfterCursor(now, id), "ORDER BY m.created_at ASC,m.id ASC", `"afterCursor"`, chatRow},
	} {
		t.Run(tc.path, func(t *testing.T) {
			mysql := &archiveTestDB{values: []driver.Value{int64(22), "code", "app"}}
			ch := &archiveTestDB{values: tc.row}
			db, archive := sql.OpenDB(mysql), sql.OpenDB(ch)
			defer db.Close()
			defer archive.Close()
			mux := http.NewServeMux()
			registerChatRecordRoutes(mux, db, archive, "", "回补中")
			registerEventRecordRoutes(mux, db, archive, "回补中")
			run := func() *httptest.ResponseRecorder {
				rr := httptest.NewRecorder()
				mux.ServeHTTP(rr, httptest.NewRequest("GET", "/api/sdk/admin/"+tc.path, nil))
				return rr
			}
			rr := run()
			if rr.Code != 200 || !strings.Contains(rr.Body.String(), tc.want) {
				t.Fatalf("%d %s %s", rr.Code, rr.Body.String(), ch.query)
			}
			if !strings.Contains(tc.path, "afterCursor=") && strings.Contains(rr.Body.String(), `"items"`) && !strings.Contains(rr.Body.String(), `"archiveNotice":"回补中"`) {
				t.Fatal("missing configured archive notice")
			}
			if !strings.Contains(mysql.query, "sdk_channel_app WHERE game_id=?") || mysql.args[0].Value != int64(1) {
				t.Fatal(mysql.query)
			}
			for _, fragment := range []string{" FINAL WHERE ", "channel_app_id", "env=?", tc.fragment} {
				if !strings.Contains(ch.query, fragment) {
					t.Fatal(ch.query)
				}
			}
			if strings.HasPrefix(tc.path, "chat") && !strings.Contains(ch.query, "m.channel_app_id IN (?)") {
				t.Fatal(ch.query)
			}
			if strings.Contains(ch.query, " JOIN ") || strings.Contains(ch.query, "你好") {
				t.Fatal(ch.query)
			}
			for _, arg := range ch.args {
				if arg.Value == int64(23) {
					t.Fatal("out-of-game ID forwarded")
				}
			}
			ch.fail = true
			if run().Code != 503 {
				t.Fatal("archive failure must not fall back to a stale table")
			}
			mysql.values = nil
			ch.query = ""
			rr = run()
			if ch.query != "" || (strings.Contains(tc.path, id+"?") && rr.Code != 404) {
				t.Fatalf("empty scope: %d %s", rr.Code, ch.query)
			}
		})
	}
}

func TestChatReplayContinuation(t *testing.T) {
	at := time.UnixMilli(123456789)
	first, second, high := strings.Repeat("1", 32), strings.Repeat("2", 32), strings.Repeat("3", 32)
	f := chatRecordFilter{AfterTime: at, AfterID: high, HasAfterCursor: true, Limit: 2}
	late := chatRecordRow{CreatedAt: at, ID: first}
	items, next := chatRefreshPage(f, []chatRecordRow{late, late, {CreatedAt: at, ID: second}})
	if len(items) != 1 {
		t.Fatal(items)
	}
	parsed, msg := chatRecordListFilter(httptest.NewRequest("GET", "/?gameId=1&env=test&afterCursor="+next, nil), false)
	if msg != "" || parsed.AfterID != high || parsed.ReplayID != first || !parsed.ReplayTime.Equal(at) {
		t.Fatal(parsed, msg)
	}
	_, next = chatRefreshPage(parsed, []chatRecordRow{{CreatedAt: at, ID: second}})
	if next != encodeChatAfterCursor(at, high) {
		t.Fatal("replay regressed watermark")
	}
}

func TestChatClickHouseFilters(t *testing.T) {
	n := int64(9)
	where, args := chatWhere(chatRecordFilter{ChannelAppIDs: []int64{1, 2}, IP: "ip", OpenID: "open", RoleName: "玩家", IncludeRecipient: true, ServerIDMin: &n, ServerIDMax: &n, Keyword: "中%_"}, true)
	for _, fragment := range []string{"IN (?,?)", "recipient_open_id=?", "positionCaseInsensitiveUTF8(m.recipient_role_name,?)", "m.sender_ip=?", "sender_server_num>=?", "sender_server_num<=?", "positionCaseInsensitiveUTF8(m.content,?)"} {
		if !strings.Contains(where, fragment) {
			t.Fatal(where)
		}
	}
	if args[len(args)-1] != "中%_" || strings.Count(where, "?") != len(args) {
		t.Fatal(args)
	}
}

func TestChatEpochForcesHistoryReload(t *testing.T) {
	mux := http.NewServeMux()
	registerChatRecordRoutes(mux, nil, nil, "2", "")
	cursor := encodeChatAfterCursor(time.Now(), strings.Repeat("0", 32))
	for _, suffix := range []string{"", "~1"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/sdk/admin/chat-records?gameId=1&env=test&afterCursor="+cursor+suffix, nil))
		if rec.Code != http.StatusConflict {
			t.Fatal(rec.Code)
		}
	}
}
