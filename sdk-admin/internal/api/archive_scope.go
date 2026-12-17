package api

import (
	"context"
	"database/sql"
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

// Round both ends of a half-open filter up to the next representable instant.
func ceilMillis(t time.Time) int64 {
	if t.Nanosecond()%int(time.Millisecond) != 0 {
		return t.UnixMilli() + 1
	}
	return t.UnixMilli()
}
