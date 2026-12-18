package api

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestChatContextScope(t *testing.T) {
	peer, server, family := "Peer", "2", "Guild"
	for _, ch := range []bool{false, true} {
		base := chatRecordRow{SenderServerID: "1", SenderRoleID: "Sender", ChatType: "private", RecipientRoleID: &peer, RecipientServerID: &server}
		where, args := chatContextScope(base, ch)
		if !reflect.DeepEqual(args, []any{"1", "Sender", "2", "Peer", "2", "Peer", "1", "Sender"}) || strings.Count(where, "m.recipient_server_id") != 2 || strings.Count(where, "m.recipient_role_id") != 2 || !strings.Contains(where, " OR ") || strings.Contains(where, "BINARY") == ch {
			t.Fatal(where, args)
		}
		base.RecipientServerID = nil
		for _, kind := range []string{"family", "private", "cross_server", "unknown"} {
			base.ChatType = kind
			if where, args := chatContextScope(base, ch); where != "0=1" || len(args) != 0 {
				t.Fatal(kind, where, args)
			}
		}
		base.ChatType = "family"
		base.FamilyID = &family
		if where, args := chatContextScope(base, ch); !strings.Contains(where, "m.family_id") || !reflect.DeepEqual(args, []any{"1", "Guild"}) {
			t.Fatal(where, args)
		}
		base.SenderServerID = " "
		if _, args := chatContextScope(base, ch); len(args) != 0 {
			t.Fatal(args)
		}
	}
}

type contextChatDB struct {
	archiveTestDB
	t          *testing.T
	clickhouse bool
	calls      int
}

func (db *contextChatDB) Connect(context.Context) (driver.Conn, error) {
	return &contextChatConn{db: db}, nil
}

type contextChatConn struct {
	orderTestConn
	db *contextChatDB
}

func (c *contextChatConn) QueryContext(_ context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	db := c.db
	db.calls++
	if strings.Count(q, "?") != len(args) || !strings.Contains(q, "m.channel_app_id IN (?)") || !strings.Contains(q, "m.env=?") || (!db.clickhouse && !strings.Contains(q, "a.game_id=?")) {
		db.t.Fatal(q, args)
	}
	// All records share the same millisecond: IDs must break ties in both directions.
	digit := "b"
	if db.calls > 1 {
		digit = "a"
		order, cmp := " DESC,m.id DESC", "<"
		if db.calls == 3 {
			digit, order, cmp = "c", " ASC,m.id ASC", ">"
		}
		if !strings.Contains(q, order) || !strings.Contains(q, "m.id"+cmp) && !strings.Contains(q, "m.id)"+cmp) || !strings.Contains(q, "m.chat_type IN (?)") || !strings.Contains(q, "m.sender_server_id=") || args[len(args)-1].Value != int64(20) {
			db.t.Fatal(q, args)
		}
	}
	row := []driver.Value{strings.Repeat(digit, 32), int64(22)}
	if !db.clickhouse {
		row = append(row, "code", "app")
	}
	row = append(row, "test", int64(1700000000000), "local", "text", nil, "open", "role", "name", "1", nil, "server", int64(3), int64(4), nil, nil, nil, nil, nil, nil, nil, nil, nil, time.Now())
	if db.calls == 1 {
		row = append(row, "{}")
	}
	return &orderTestRows{values: row}, nil
}
func TestChatContextRoute(t *testing.T) {
	for _, ch := range []bool{false, true} {
		source := &contextChatDB{t: t, clickhouse: ch}
		db := sql.OpenDB(source)
		defer db.Close()
		var archive *sql.DB
		if ch {
			archive = db
			db = sql.OpenDB(&archiveTestDB{values: []driver.Value{int64(22), "code", "app"}})
			defer db.Close()
		}
		mux := http.NewServeMux()
		registerChatRecordRoutes(mux, db, archive, "", "")
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest("GET", "/api/sdk/admin/chat-records/"+strings.Repeat("b", 32)+"/context?gameId=1&channelAppId=22&env=test&eventTimeMs=1700000000000", nil))
		var result struct {
			Data struct{ Items []chatRecordRow }
		}
		if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &result) != nil || len(result.Data.Items) != 3 {
			t.Fatal(rr.Code, rr.Body.String())
		}
		for i, item := range result.Data.Items {
			if item.ID[0] != "abc"[i] {
				t.Fatal(item.ID)
			}
		}
	}
}
