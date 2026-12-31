-- 在独立运营分析 MySQL 库（ops_analytics）中执行，可重入。
-- 为 analytics_user 增加 expires_at 列，用于设置账号有效截止日期（按 Asia/Shanghai 自然日，含当天有效）。
-- NULL 表示永久有效；存量账号保持 NULL，不影响现有用户。

SET @has_col = EXISTS(
    SELECT 1 FROM information_schema.COLUMNS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'analytics_user' AND COLUMN_NAME = 'expires_at'
);
SET @ddl = IF(@has_col, 'SELECT 1',
    'ALTER TABLE analytics_user ADD COLUMN expires_at DATE NULL COMMENT ''账号有效截止日期（含当天，Asia/Shanghai），NULL 表示永久有效'' AFTER feature_permissions_json');
PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;

INSERT INTO schema_migrations (version, description, applied_by, applied_at)
VALUES ('V0009', 'Add expires_at DATE NULL on analytics_user for account expiration date', 'manual', UTC_TIMESTAMP())
ON DUPLICATE KEY UPDATE
    description = VALUES(description),
    applied_at = VALUES(applied_at);
