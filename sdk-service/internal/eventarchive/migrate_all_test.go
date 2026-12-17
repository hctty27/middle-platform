package eventarchive

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"strings"
	"testing"
	"time"
)

func TestMigrationAllDiscovery(t *testing.T) {
	at := migrationTime
	data := [][]driver.Value{{int64(1), "prod", int64(0), at, at, int64(2)}, {int64(1), "prod", int64(1), at.Add(-time.Hour), at.Add(time.Hour), int64(3)}, {int64(1), "test", int64(1), at, at, int64(1)}, {int64(2), "test", int64(0), at, at, int64(1)}}
	db := sql.OpenDB(migrationConnector{query: func(q string, _ []driver.NamedValue) (driver.Rows, error) {
		if q != discoverArchive {
			t.Fatal(q)
		}
		return &migrationRows{cols: strings.Fields("channel env chat first last count"), data: data}, nil
	}})
	defer db.Close()
	groups, err := discoverGroups(context.Background(), db)
	if err != nil || len(groups) != 3 || groups[0].events != 2 || groups[0].chats != 3 || !groups[0].from.Equal(at.Add(-time.Hour)) || !groups[0].until.Equal(at.Add(time.Hour+time.Millisecond)) || groups[1].events != 0 || groups[2].chats != 0 {
		t.Fatal(groups, err)
	}
	data[0][1] = "unknown"
	if _, err = discoverGroups(context.Background(), db); err == nil {
		t.Fatal("bad environment accepted")
	}
	data = nil
	if g, err := discoverGroups(context.Background(), db); err != nil || len(g) != 0 {
		t.Fatal(g, err)
	}
}

func TestMigrationAllResume(t *testing.T) {
	m := Migration{All: true, Mode: "preflight", Table: "all", Directory: t.TempDir()}
	rec := eventFixture(false)
	at := migrationTime
	target, err := toCHRow(rec, at)
	if err != nil {
		t.Fatal(err)
	}
	pages := 0
	identity := "a,b"
	src := sql.OpenDB(migrationConnector{query: func(q string, args []driver.NamedValue) (driver.Rows, error) {
		switch {
		case strings.Contains(q, "@@server_uuid"):
			return &migrationRows{cols: []string{"uuid", "db"}, data: [][]driver.Value{{"server", "db"}}}, nil
		case q == discoverArchive:
			return &migrationRows{cols: strings.Fields("channel env chat first last count"), data: [][]driver.Value{{int64(1), "prod", int64(0), at, at, int64(1)}}}, nil
		case strings.HasPrefix(q, "SELECT created_at,id"):
			pages++
			if !args[2].Value.(time.Time).Equal(at) || !args[3].Value.(time.Time).Equal(at.Add(time.Millisecond)) {
				t.Fatal(args)
			}
			r := &migrationRows{cols: []string{"created_at", "id"}}
			if strings.Contains(q, chTable(false)) {
				r.data = [][]driver.Value{{at, rec.ID}}
			}
			return r, nil
		case strings.Contains(q, chTable(true)):
			return &migrationRows{cols: strings.Split(mysqlColumns(true), ",")}, nil
		default:
			return &migrationRows{cols: strings.Split(mysqlEventColumns, ","), data: [][]driver.Value{{rec.ID, int64(1), "prod", rec.EventType, []byte(rec.Data), at}}}, nil
		}
	}})
	defer src.Close()
	dst := sql.OpenDB(migrationConnector{query: func(q string, _ []driver.NamedValue) (driver.Rows, error) {
		if strings.Contains(q, "system.tables") {
			return &migrationRows{cols: []string{"identity"}, data: [][]driver.Value{{identity}}}, nil
		}
		chat := strings.Contains(q, chTable(true))
		r := &migrationRows{cols: strings.Split(chColumns(chat), ",")}
		if !chat {
			v := make([]driver.Value, len(target.values))
			for i, x := range target.values {
				v[i] = x
			}
			r.data = [][]driver.Value{v}
		}
		return r, nil
	}})
	defer dst.Close()
	for _, db := range []*sql.DB{nil, dst, dst} {
		var out strings.Builder
		if err := m.Migrate(context.Background(), src, db, &out); err != nil || !strings.Contains(out.String(), "total groups=1 source_events=1 source_chats=0 accepted=1") {
			t.Fatal(out.String(), err)
		}
		m.Mode = "history"
	}
	if pages != 4 {
		t.Fatal("completed history scanned again", pages)
	}
	identity = "new tables"
	if err := m.Migrate(context.Background(), src, dst, io.Discard); err == nil {
		t.Fatal("target mismatch accepted")
	}
}
