package eventarchive

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hitall.com/middle-platform/sdk-service/internal/service"
)

const migrationID = "1234567890abcdef1234567890abcdef"

var migrationTime = time.Date(2026, 3, 31, 16, 0, 0, 123000000, time.UTC)

func testMigration(t *testing.T) Migration {
	return Migration{Mode: "history", Channel: 1, Env: "prod", Table: "event", Directory: t.TempDir(), Snapshot: "source", Target: "target", From: migrationTime.Add(-time.Second), Until: migrationTime.Add(time.Second)}
}
func eventFixture(chat bool) service.EventArchiveRecord {
	r := service.EventArchiveRecord{ID: migrationID, ChannelAppID: 1, Env: "prod", EventType: "login", Data: json.RawMessage(`{"event_time_ms":1774972800123,"n":9007199254740993}`)}
	if chat {
		r.EventType = chatEventType
		r.Data = json.RawMessage(`{"event_time_ms":1774972800123,"ext":{"chat_type":"local","content":"你好","sender":{"open_id":"a","role_id":"r","role_name":"n","original_server_id":"42","original_server_name":"s","recharge_total_cent":123}}}`)
	}
	return r
}
func frozenFixture(r service.EventArchiveRecord) chRow {
	return chRow{values: []any{r.ID, r.ChannelAppID, r.Env, r.EventType, string(r.Data), migrationTime}}
}

func TestMigrationChatOverlap(t *testing.T) {
	r := eventFixture(true)
	old := frozenFixture(r)
	chat, err := toCHRow(r, migrationTime.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got, err := normalizeFrozen([]chRow{old, chat})
	if err != nil || !sameMigrationRow(chat, got) {
		t.Fatal("chat must win", err)
	}
	single, err := normalizeFrozen([]chRow{old})
	if err != nil || !single.chat || migrationCreated(single) != migrationTime {
		t.Fatal("legacy-only chat", err)
	}
	v := mysqlValues(chat)
	if v[3] != int64(1774972800123) || v[6] != nil || v[11] != int64(42) || v[15] != int64(123) || v[25] != migrationTime.Add(time.Hour) {
		t.Fatal("chat rollback lost precision or NULL")
	}
	if _, err := normalizeFrozen([]chRow{frozenFixture(eventFixture(false)), chat}); !errors.Is(err, ErrInvalidRecord) {
		t.Fatal("unexpected non-chat collision")
	}
	chat.values[6] = ""
	if _, err := normalizeFrozen([]chRow{old, chat}); !errors.Is(err, ErrInvalidRecord) {
		t.Fatal("empty string and NULL treated as equal")
	}
	direct, err := normalizeFrozen([]chRow{chat})
	if err != nil || direct.values[6] != "" {
		t.Fatal("structured chat rewritten from raw payload")
	}
}
func TestMigrationDigest(t *testing.T) {
	r := eventFixture(false)
	a, _ := toCHRow(r, migrationTime)
	r.Data = json.RawMessage(`{ "n":9007199254740993, "event_time_ms":1774972800123 }`)
	b, _ := toCHRow(r, migrationTime)
	if !sameMigrationRow(a, b) {
		t.Fatal("semantic equality failed")
	}
	b.values[11] = strings.Replace(string(r.Data), "0993", "0992", 1)
	if sameMigrationRow(a, b) {
		t.Fatal("integer precision lost")
	}
}
func TestMigrationWindowCursor(t *testing.T) {
	m := testMigration(t)
	windows := m.windows()
	if len(windows) != 2 || windows[0].From != migrationTime.Truncate(time.Second) || windows[0].From != windows[1].Until {
		t.Fatal(windows)
	}
	first, _ := m.pageQuery(windows[0], migrationCursor{})
	if strings.Contains(first, "id >") {
		t.Fatal(first)
	}
	next, args := m.pageQuery(windows[0], migrationCursor{migrationTime, migrationID})
	if !strings.Contains(next, "created_at > ? OR (created_at = ? AND id > ?)") || args[5] != args[6] || args[7] != migrationID || args[8] != 2000 {
		t.Fatal(next, args)
	}
}
func TestMigrationCheckpointReplay(t *testing.T) {
	m := testMigration(t)
	release, err := m.lock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.lock(); err == nil {
		t.Fatal("concurrent lock accepted")
	}
	release()
	changed := m
	changed.Snapshot = "other"
	if _, err := changed.lock(); err == nil {
		t.Fatal("new snapshot resumed")
	}
	w := m.windows()[0]
	j, err := m.openJournal(w)
	if err != nil {
		t.Fatal(err)
	}
	j.Cursor = migrationCursor{migrationTime, migrationID}
	j.Scanned = 1
	if err := j.commit([]migrationEntry{{ID: migrationID}}); err != nil {
		t.Fatal(err)
	}
	if _, err := j.file.WriteString("torn batch"); err != nil {
		t.Fatal(err)
	}
	j.file.Close()
	resumed, err := m.openJournal(w)
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.file.Close()
	info, _ := resumed.file.Stat()
	if resumed.Cursor != j.Cursor || resumed.Offset != info.Size() {
		t.Fatal("replayed beyond durable prefix")
	}
}

func TestMigrationCompareAndReverse(t *testing.T) {
	src := frozenFixture(eventFixture(false))
	dst, err := normalizeFrozen([]chRow{src})
	if err != nil {
		t.Fatal(err)
	}
	r := migrationRunner{Migration: testMigration(t)}
	w := migrationWindow{}
	if _, row := r.compare(w, migrationID, []chRow{src}, nil); !sameMigrationRow(row, dst) {
		t.Fatal("history not inserted")
	}
	if e, row := r.compare(w, migrationID, []chRow{src}, []chRow{dst, dst}); e.Issue != "" || row.values != nil {
		t.Fatal("identical replay not skipped")
	}
	other, _ := toCHRow(eventFixture(false), migrationTime.Add(time.Millisecond))
	if e, _ := r.compare(w, migrationID, []chRow{src}, []chRow{dst, other}); e.Issue == "" {
		t.Fatal("raw conflict hidden")
	}
	r.Mode = "verify"
	if e, _ := r.compare(w, migrationID, []chRow{src}, nil); e.Issue != "missing_target" {
		t.Fatal(e)
	}
	w.TargetScan = true
	if e, _ := r.compare(w, migrationID, nil, []chRow{dst}); e.Issue != "unexpected_target" {
		t.Fatal(e)
	}
	digest, _ := migrationDigest(dst)
	line, _ := json.Marshal(liveEntry{migrationID, false, digest, 1, "prod", migrationTime.UnixMilli()})
	r.Manifest = filepath.Join(r.Directory, "N")
	if err := os.WriteFile(r.Manifest, []byte(string(line)+"\n"+string(line)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r.live, err = r.liveRows()
	if err != nil || len(r.live) != 1 {
		t.Fatal(err)
	}
	r.Mode = "reverse"
	if e, row := r.compare(w, migrationID, nil, []chRow{dst}); e.Issue != "" || !sameMigrationRow(row, dst) || len(r.live) != 0 {
		t.Fatal("missing rollback row")
	}
	if err := r.restore(context.Background(), []chRow{dst}); err == nil {
		t.Fatal("unapproved write")
	}
	if e, row := r.compare(w, migrationID, []chRow{src}, []chRow{dst}); e.Issue != "" || row.values != nil {
		t.Fatal("existing rollback row overwritten")
	}
}

// A read-only database/sql fixture: any non-query method fails the test.
type migrationConnector struct {
	driver.Connector
	query func(string, []driver.NamedValue) (driver.Rows, error)
}

func (c migrationConnector) Connect(context.Context) (driver.Conn, error) {
	return migrationConn{query: c.query}, nil
}

type migrationConn struct {
	driver.Conn
	query func(string, []driver.NamedValue) (driver.Rows, error)
}

func (c migrationConn) Close() error { return nil }
func (c migrationConn) QueryContext(_ context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	return c.query(q, args)
}

type migrationRows struct {
	cols []string
	data [][]driver.Value
}

func (r *migrationRows) Columns() []string { return r.cols }
func (r *migrationRows) Close() error      { return nil }
func (r *migrationRows) Next(dest []driver.Value) error {
	if len(r.data) == 0 {
		return io.EOF
	}
	copy(dest, r.data[0])
	r.data = r.data[1:]
	return nil
}

func TestMigrationFrozenWorkerLookup(t *testing.T) {
	rec := eventFixture(false)
	var fail, missing bool
	db := sql.OpenDB(migrationConnector{query: func(q string, args []driver.NamedValue) (driver.Rows, error) {
		if strings.Contains(q, chTable(true)) {
			if fail {
				return nil, io.ErrUnexpectedEOF
			}
			return &migrationRows{cols: strings.Split(mysqlColumns(true), ",")}, nil
		}
		rows := &migrationRows{cols: strings.Split(mysqlEventColumns, ",")}
		if !missing {
			rows.data = [][]driver.Value{{rec.ID, rec.ChannelAppID, rec.Env, rec.EventType, []byte(rec.Data), migrationTime}}
		}
		return rows, nil
	}})
	defer db.Close()
	ctx := context.Background()
	got, ok, err := frozenRow(ctx, db, rec)
	if err != nil || !ok || migrationCreated(got) != migrationTime {
		t.Fatal(ok, err)
	}
	other := rec
	other.Env = "test"
	if _, _, err := frozenRow(ctx, db, other); !errors.Is(err, ErrInvalidRecord) {
		t.Fatal(err)
	}
	missing = true
	if _, ok, err := frozenRow(ctx, db, rec); ok || err != nil {
		t.Fatal(ok, err)
	}
	fail = true
	if _, _, err := frozenRow(ctx, db, rec); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
}

func TestMigrationPreflightSameMillisecond(t *testing.T) {
	m := testMigration(t)
	m.Mode = "preflight"
	m.From = migrationTime
	pages := 0
	rec := eventFixture(false)
	db := sql.OpenDB(migrationConnector{query: func(q string, args []driver.NamedValue) (driver.Rows, error) {
		if strings.HasPrefix(q, "SELECT created_at,id") {
			rows := &migrationRows{cols: []string{"created_at", "id"}}
			pages++
			if pages == 2 && args[7].Value != fmt.Sprintf("%032x", 2000) {
				t.Fatal("bad page cursor")
			}
			for i := (pages-1)*2000 + 1; i <= pages*2000 && i <= 2001; i++ {
				rows.data = append(rows.data, []driver.Value{migrationTime, fmt.Sprintf("%032x", i)})
			}
			return rows, nil
		}
		if strings.Contains(q, chTable(true)) {
			return &migrationRows{cols: strings.Split(mysqlColumns(true), ",")}, nil
		}
		rows := &migrationRows{cols: strings.Split(mysqlEventColumns, ",")}
		for _, id := range args {
			rows.data = append(rows.data, []driver.Value{id.Value, int64(1), "prod", "login", []byte(rec.Data), migrationTime})
		}
		return rows, nil
	}})
	defer db.Close()
	var report strings.Builder
	if err := m.Migrate(context.Background(), db, nil, &report); err != nil || pages != 2 || !strings.Contains(report.String(), "accepted=2001") {
		t.Fatal(err, pages, report.String())
	}
}
