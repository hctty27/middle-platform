-- 仅用于已有的运营分析 MySQL 库。先选择 ops_analytics，在同一连接中执行整个文件。
-- NULL 表示旧 Key，不能从 created_by 推断历史调用人。
SET @ddl = IF(EXISTS(
    SELECT 1 FROM information_schema.COLUMNS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'analytics_mcp_key' AND COLUMN_NAME = 'owner_user_id'
), 'SELECT 1', 'ALTER TABLE analytics_mcp_key ADD COLUMN owner_user_id BIGINT NULL COMMENT ''个人 Key 所属 analytics_user.id，历史手动 Key 为 NULL''');
PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;

SET @ddl = IF(EXISTS(
    SELECT 1 FROM information_schema.STATISTICS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'analytics_mcp_key' AND INDEX_NAME = 'uk_mcp_owner'
    GROUP BY INDEX_NAME HAVING COUNT(*) = 1 AND MAX(NON_UNIQUE) = 0 AND MAX(COLUMN_NAME) = 'owner_user_id'
), 'SELECT 1', 'ALTER TABLE analytics_mcp_key ADD UNIQUE KEY uk_mcp_owner (owner_user_id)');
PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;

SET @ddl = IF(EXISTS(
    SELECT 1 FROM information_schema.COLUMNS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'analytics_mcp_audit_log' AND COLUMN_NAME = 'sso_user_id'
), 'SELECT 1', 'ALTER TABLE analytics_mcp_audit_log ADD COLUMN sso_user_id BIGINT NULL COMMENT ''个人 Key 调用人的 SSO 数字 ID，历史 Key 为 NULL''');
PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;
