// Package schema 只读校验人工执行的 MySQL 表结构，运行时绝不执行建表或升级。
package schema

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"hitall.com/middle-platform/shared/bootstrap"
)

// Validate 校验权威库所需的表、字段、索引及约束，不依赖旧迁移版本记录。
func Validate(ctx context.Context, dsn string) error {
	cfg, err := bootstrap.ParseMySQLUTC(dsn)
	if err != nil {
		return err
	}
	if cfg.DBName == "" {
		return errors.New("必须配置数据库名称")
	}
	cfg.Timeout = 5 * time.Second
	cfg.ReadTimeout = 10 * time.Second
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		return err
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err = validateSchema(ctx, conn); err != nil {
		return fmt.Errorf("数据库结构不符合要求: %w；请手动执行 db/config_center/ 中已审核的 SQL", err)
	}
	return nil
}

func hasTable(ctx context.Context, conn *sql.Conn, name string) (bool, error) {
	var n int
	err := conn.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name=?", name).Scan(&n)
	return n == 1, err
}

func validateSchema(ctx context.Context, conn *sql.Conn) error {
	// 运行态表和关键字段必须真实存在，不能只相信迁移记录。
	statements := []string{
		"SELECT revision,epoch FROM config_revision WHERE id=1",
		"SELECT id,game_id,region_id,env_type,node_type FROM config_node LIMIT 0",
		"SELECT revision,node_id,operation FROM config_node_change_log LIMIT 0",
		"SELECT id,code,signing_secret FROM config_subscriber LIMIT 0",
		"SELECT acknowledged_revision,acknowledged_epoch FROM config_subscriber_delivery_state LIMIT 0",
	}
	{
		statements = append(statements, "SELECT id,appid,game_id,env,game_order_id,amount,attach,game_notify_url,platform_order_no,paid_at,payment_status,notify_status,notify_attempts,last_notify_at,last_notify_error,notify_success_at,next_notify_at,created_at,updated_at FROM game_order LIMIT 0")
	}
	for _, statement := range statements {
		rows, err := conn.QueryContext(ctx, statement)
		if err != nil {
			return fmt.Errorf("数据库表结构校验失败: %w", err)
		}
		if err := rows.Close(); err != nil {
			return err
		}
	}
	var invalidSubscriberSecrets int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM config_subscriber
		WHERE OCTET_LENGTH(signing_secret)<32 OR TRIM(signing_secret)<>signing_secret
			OR TRIM(code)<>code OR code=''`).Scan(&invalidSubscriberSecrets); err != nil {
		return err
	}
	if invalidSubscriberSecrets > 0 {
		return errors.New("所有启用及停用的 config_subscriber 密钥都必须至少 32 字节且无首尾空格；请先更新订阅密钥")
	}
	for _, obsolete := range []string{"config_channel_app_binding", "config_change_log", "config_delivery_state", "sdk_service_binding"} {
		exists, err := hasTable(ctx, conn, obsolete)
		if err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("旧版数据表 %s 仍然存在", obsolete)
		}
	}
	for _, constraint := range []string{"chk_config_node_env_type"} {
		var count int
		if err := conn.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM information_schema.table_constraints WHERE constraint_schema=DATABASE() AND constraint_name=?", constraint).Scan(&count); err != nil {
			return err
		}
		if count == 0 {
			return fmt.Errorf("缺少数据库约束 %s", constraint)
		}
	}
	var clause string
	if err := conn.QueryRowContext(ctx, `SELECT check_clause FROM information_schema.check_constraints
		WHERE constraint_schema=DATABASE() AND constraint_name='chk_config_node_env_type'`).Scan(&clause); err != nil {
		return err
	}
	if strings.Contains(clause, "production") || !strings.Contains(clause, "prod") || !strings.Contains(clause, "test") || strings.Contains(clause, "review") {
		return errors.New("大区环境 CHECK 约束已过时，请手工执行 db/config_center/archive/V0026__config_center_test_prod.sql")
	}
	{
		var count int
		if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.statistics
			WHERE table_schema=DATABASE() AND table_name='config_subscriber'
			AND index_name='uq_config_subscriber_signing_secret'
			AND column_name='signing_secret' AND seq_in_index=1 AND non_unique=0`).Scan(&count); err != nil {
			return err
		}
		if count != 1 {
			return errors.New("config_subscriber.signing_secret 必须具有唯一索引")
		}
	}
	{
		for _, index := range []struct {
			name, column string
			position     int
		}{
			{"uk_app_game_order", "appid", 1},
			{"uk_app_game_order", "game_order_id", 2},
			{"uk_platform_order", "platform_order_no", 1},
		} {
			var count int
			err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.statistics
				WHERE table_schema=DATABASE() AND table_name='game_order'
				AND index_name=? AND column_name=? AND seq_in_index=? AND non_unique=0`,
				index.name, index.column, index.position).Scan(&count)
			if err != nil {
				return err
			}
			if count != 1 {
				return fmt.Errorf("game_order 唯一索引 %s 缺少字段 %s", index.name, index.column)
			}
		}
	}
	if err := validateSecondPrecision(ctx, conn); err != nil {
		return err
	}
	return nil
}

func validateSecondPrecision(ctx context.Context, conn *sql.Conn) error {
	columns := []struct {
		table  string
		column string
	}{
		{"config_node", "created_at"},
		{"config_node", "updated_at"},
		{"sdk_node_config", "created_at"},
		{"sdk_node_config", "updated_at"},
		{"config_node_change_log", "created_at"},
		{"config_subscriber", "created_at"},
		{"config_subscriber", "updated_at"},
		{"config_subscriber_delivery_state", "lease_until"},
		{"config_subscriber_delivery_state", "next_attempt_at"},
		{"config_subscriber_delivery_state", "updated_at"},
		{"sdk_channel_app", "created_at"},
		{"sdk_channel_app", "updated_at"},
		{"game_order", "paid_at"},
		{"game_order", "last_notify_at"},
		{"game_order", "notify_success_at"},
		{"game_order", "next_notify_at"},
		{"game_order", "created_at"},
		{"game_order", "updated_at"},
		{"sdk_service", "created_at"},
		{"sdk_service", "updated_at"},
		{"sdk_service_channel", "created_at"},
		{"sdk_service_channel", "updated_at"},
	}
	for _, column := range columns {
		var dataType string
		var precision sql.NullInt64
		err := conn.QueryRowContext(ctx, `SELECT data_type, datetime_precision
			FROM information_schema.columns
			WHERE table_schema=DATABASE() AND table_name=? AND column_name=?`,
			column.table, column.column).Scan(&dataType, &precision)
		if err != nil {
			return fmt.Errorf("检查时间字段 %s.%s 失败: %w", column.table, column.column, err)
		}
		if dataType != "datetime" || !precision.Valid || precision.Int64 != 0 {
			return fmt.Errorf("时间字段 %s.%s 必须使用 DATETIME(0)", column.table, column.column)
		}
	}
	return nil
}
