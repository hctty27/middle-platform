package eventarchive

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"hitall.com/middle-platform/sdk-service/internal/service"
)

const mysqlEventColumns = "id,channel_app_id,env,event_type,data,created_at"

func mysqlColumns(chat bool) string {
	if !chat {
		return mysqlEventColumns
	}
	return strings.Replace(chColumns(true), "event_time", "event_time_ms", 1)
}

func migrationCreated(row chRow) time.Time { return row.values[len(row.values)-1].(time.Time) }

// JSON object ordering and whitespace can change in MySQL. Never send large
// integers through float64, or compare just a subset of the structured fields.
func migrationDigest(row chRow) (string, error) {
	v := append([]any(nil), row.values...)
	rawIndex := 11
	if row.chat {
		rawIndex = 24
	}
	raw := v[rawIndex].(string)
	if !json.Valid([]byte(raw)) {
		return "", ErrInvalidRecord
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&v[rawIndex]); err != nil {
		return "", ErrInvalidRecord
	}
	for i, x := range v {
		if t, ok := x.(time.Time); ok {
			v[i] = t.UnixMilli()
		}
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "", ErrInvalidRecord
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func sameMigrationRow(a, b chRow) bool {
	if a.chat != b.chat {
		return false
	}
	x, e := migrationDigest(a)
	y, f := migrationDigest(b)
	return e == nil && f == nil && x == y
}

// Scan in the shared DDL order. Use typed destinations because MySQL may
// return numeric columns as bytes, whereas ClickHouse returns native values.
func scanMigrationRow(rows *sql.Rows, chat, mysql bool) (chRow, error) {
	columns := chColumns(chat)
	if mysql {
		columns = mysqlColumns(chat)
	}
	names := strings.Split(columns, ",")
	args := make([]any, len(names))
	for i, name := range names {
		switch strings.TrimSpace(name) {
		case "event_time", "created_at":
			args[i] = new(time.Time)
		case "channel_app_id", "sender_role_level", "sender_vip_level", "event_time_ms":
			args[i] = new(int64)
		case "sender_server_num", "sender_recharge_cent":
			args[i] = new(sql.NullInt64)
		case "role_level", "vip_level":
			args[i] = new(sql.NullInt32)
		default:
			args[i] = new(sql.NullString)
		}
	}
	if err := rows.Scan(args...); err != nil {
		return chRow{}, err
	}
	v := make([]any, len(args))
	for i, a := range args {
		switch p := a.(type) {
		case *time.Time:
			v[i] = p.UTC()
		case *int64:
			v[i] = *p
		case *sql.NullInt64:
			if p.Valid {
				v[i] = p.Int64
			}
		case *sql.NullInt32:
			if p.Valid {
				v[i] = p.Int32
			}
		case *sql.NullString:
			if p.Valid {
				v[i] = p.String
			}
		}
	}
	if mysql && chat {
		v[3] = time.UnixMilli(v[3].(int64)).UTC()
	}
	return chRow{chat: chat, values: v}, nil
}

func mysqlValues(row chRow) []any {
	v := row.values
	if !row.chat {
		return []any{v[0], v[1], v[2], v[3], v[11], v[13]}
	}
	out := append([]any(nil), v...)
	out[3] = v[3].(time.Time).UnixMilli()
	return out
}

type migrationQuery interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func placeholders(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }

// Lookup is deliberately independent of window/app/env: the same ID in a
// different partition, package, or table must not silently be treated as new.
func migrationLookup(ctx context.Context, db migrationQuery, mysql bool, ids []any) (map[string][]chRow, error) {
	result := make(map[string][]chRow, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	for _, chat := range []bool{false, true} {
		columns := chColumns(chat)
		if mysql {
			columns = mysqlColumns(chat)
		}
		rows, err := db.QueryContext(ctx, "SELECT "+columns+" FROM "+chTable(chat)+" WHERE id IN ("+placeholders(len(ids))+")", ids...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			row, err := scanMigrationRow(rows, chat, mysql)
			if err != nil {
				rows.Close()
				return nil, err
			}
			id := row.values[0].(string)
			result[id] = append(result[id], row)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// MySQL lookup returns event first, chat second. For overlapping chat, use
// the authoritative chat timestamp but compare every other converted field.
func normalizeFrozen(rows []chRow) (chRow, error) {
	if len(rows) == 0 || len(rows) > 2 {
		return chRow{}, ErrInvalidRecord
	}
	row := rows[0]
	if !row.chat {
		v := row.values
		r := service.EventArchiveRecord{ID: v[0].(string), ChannelAppID: v[1].(int64), Env: v[2].(string), EventType: v[3].(string), Data: json.RawMessage(v[4].(string))}
		var err error
		row, err = toCHRow(r, migrationCreated(rows[len(rows)-1]))
		if err != nil {
			return chRow{}, ErrInvalidRecord
		}
		if len(rows) == 2 && !sameMigrationRow(row, rows[1]) {
			return chRow{}, ErrInvalidRecord
		}
	}
	if last := rows[len(rows)-1]; last.chat {
		row = last
		id := row.values[0].(string)
		_, err := hex.DecodeString(id)
		t := row.values[3].(time.Time)
		if len(id) != 32 || err != nil || t.UnixMilli() < 1e12 || t.Year() > 2299 || migrationCreated(row).IsZero() {
			return chRow{}, ErrInvalidRecord
		}
		if _, err := migrationDigest(row); err != nil {
			return chRow{}, ErrInvalidRecord
		}
	}
	return row, nil
}

func frozenRow(ctx context.Context, db *sql.DB, r service.EventArchiveRecord) (chRow, bool, error) {
	found, err := migrationLookup(ctx, db, true, []any{r.ID})
	if err != nil {
		return chRow{}, false, err
	}
	rows := found[r.ID]
	if len(rows) == 0 {
		return chRow{}, false, nil
	}
	row, err := normalizeFrozen(rows)
	if err != nil {
		return chRow{}, false, err
	}
	incoming, err := toCHRow(r, migrationCreated(row))
	if err != nil || !sameMigrationRow(row, incoming) {
		return chRow{}, false, ErrInvalidRecord
	}
	return row, true, nil
}
