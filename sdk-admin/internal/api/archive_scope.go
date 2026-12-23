package api

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"time"
)

func withArchiveNotice(archive *sql.DB, notice string, data map[string]any) map[string]any {
	if archive != nil {
		if notice := strings.TrimSpace(notice); notice != "" {
			data["archiveNotice"] = notice
		}
	}
	return data
}

type archiveApp struct{ code, name string }

// Only IDs returned by the configuration database may be bound in archive queries.
// The existing HMAC middleware authenticates the admin gateway, which checks user permissions.
func archiveApps(ctx context.Context, db *sql.DB, game int64, requested []int64) (map[int64]archiveApp, error) {
	query := "SELECT id,code,name FROM sdk_channel_app WHERE game_id=?"
	args := []any{game}
	if len(requested) > 0 {
		query += " AND id IN (" + appendInPlaceholders(len(requested)) + ")"
		for _, id := range requested {
			args = append(args, id)
		}
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	apps := make(map[int64]archiveApp)
	for rows.Next() {
		var id int64
		var app archiveApp
		if err := rows.Scan(&id, &app.code, &app.name); err != nil {
			return nil, err
		}
		apps[id] = app
	}
	return apps, rows.Err()
}

// parseEventRecordCursor 解析分页游标（RFC3339Nano|32位hex id）。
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
