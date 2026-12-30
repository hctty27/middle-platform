-- 在独立运营分析 MySQL 库（ops_analytics）中执行，可重入。
-- 为 analytics_user 增加 feature_permissions_json 列，将业务权限拆分为 query / monitor / chat 三个独立开关。
-- NULL 表示历史账号，服务启动后自动按旧 role 兼容映射：
--   viewer      -> ["query"]
--   operator    -> ["query", "monitor"]
--   super_admin -> ["query", "monitor", "chat"]

SET @has_col = EXISTS(
    SELECT 1 FROM information_schema.COLUMNS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'analytics_user' AND COLUMN_NAME = 'feature_permissions_json'
);
SET @ddl = IF(@has_col, 'SELECT 1',
    'ALTER TABLE analytics_user ADD COLUMN feature_permissions_json JSON NULL COMMENT ''功能模块权限 JSON 数组：query/monitor/chat；NULL 按历史 role 兼容映射'' AFTER max_lookback_days');
PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;

INSERT INTO schema_migrations (version, description, applied_by, applied_at)
VALUES ('V0008', 'Add feature_permissions_json on analytics_user to split query/monitor/chat permissions', 'manual', UTC_TIMESTAMP())
ON DUPLICATE KEY UPDATE
    description = VALUES(description),
    applied_at = VALUES(applied_at);
