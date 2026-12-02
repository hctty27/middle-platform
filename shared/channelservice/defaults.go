package channelservice

import (
	"context"
	"database/sql"
)

// SeedDefaults must be called in the same transaction that creates the channel app.
func SeedDefaults(ctx context.Context, tx *sql.Tx, appID int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO sdk_service_channel
		(service_id, channel_app_id, env, enabled, config, created_at, updated_at)
		SELECT sv.id, ?, envs.env, 1, JSON_OBJECT(), UTC_TIMESTAMP(), UTC_TIMESTAMP()
		FROM sdk_service AS sv
		CROSS JOIN (SELECT 'test' AS env UNION ALL SELECT 'prod') AS envs`, appID)
	return err
}
