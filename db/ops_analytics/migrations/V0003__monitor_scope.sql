-- 已有运营分析库升级：先选择 ops_analytics，在同一连接执行本文件，可重入。
-- 旧规则与事件保留全游戏范围 (0, 0)。事件是执行时的快照，不从当前规则反推历史范围。
SET @ddl = IF(EXISTS(
    SELECT 1 FROM information_schema.COLUMNS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'analytics_monitor_rule' AND COLUMN_NAME = 'region_id'
), 'SELECT 1', 'ALTER TABLE analytics_monitor_rule ADD COLUMN region_id BIGINT NOT NULL DEFAULT 0 COMMENT ''大区 ID，0 为整个游戏'' AFTER game_id');
PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;

SET @ddl = IF(EXISTS(
    SELECT 1 FROM information_schema.COLUMNS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'analytics_monitor_rule' AND COLUMN_NAME = 'server_group_id'
), 'SELECT 1', 'ALTER TABLE analytics_monitor_rule ADD COLUMN server_group_id BIGINT NOT NULL DEFAULT 0 COMMENT ''服组 ID，0 为不限定服组'' AFTER region_id');
PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;

SET @ddl = IF(EXISTS(
    SELECT 1 FROM information_schema.STATISTICS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'analytics_monitor_rule' AND INDEX_NAME = 'idx_game_scope'
), 'SELECT 1', 'ALTER TABLE analytics_monitor_rule ADD KEY idx_game_scope (game_id, region_id, server_group_id, id)');
PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;

SET @ddl = IF(EXISTS(
    SELECT 1 FROM information_schema.COLUMNS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'analytics_monitor_event' AND COLUMN_NAME = 'region_id'
), 'SELECT 1', 'ALTER TABLE analytics_monitor_event ADD COLUMN region_id BIGINT NOT NULL DEFAULT 0 COMMENT ''大区 ID 快照，0 为整个游戏'' AFTER game_id');
PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;

SET @ddl = IF(EXISTS(
    SELECT 1 FROM information_schema.COLUMNS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'analytics_monitor_event' AND COLUMN_NAME = 'server_group_id'
), 'SELECT 1', 'ALTER TABLE analytics_monitor_event ADD COLUMN server_group_id BIGINT NOT NULL DEFAULT 0 COMMENT ''服组 ID 快照，0 为不限定服组'' AFTER region_id');
PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;

SET @ddl = IF(EXISTS(
    SELECT 1 FROM information_schema.STATISTICS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'analytics_monitor_event' AND INDEX_NAME = 'idx_game_scope'
), 'SELECT 1', 'ALTER TABLE analytics_monitor_event ADD KEY idx_game_scope (game_id, region_id, server_group_id, id)');
PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;

SET @ddl = IF(EXISTS(
    SELECT 1 FROM information_schema.COLUMNS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'analytics_monitor_event' AND COLUMN_NAME = 'env'
), 'SELECT 1', 'ALTER TABLE analytics_monitor_event ADD COLUMN env VARCHAR(32) COLLATE utf8mb4_bin NOT NULL DEFAULT '''' COMMENT ''环境快照，空为历史或全部'' AFTER server_group_id');
PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;
