-- 在独立运营分析 MySQL 库中执行。旧授权不变；部分授权不写入整游戏授权表。
SET @ddl = IF(EXISTS(
    SELECT 1 FROM information_schema.COLUMNS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'analytics_user' AND COLUMN_NAME = 'data_scopes_json'
), 'SELECT 1', 'ALTER TABLE analytics_user ADD COLUMN data_scopes_json JSON NULL COMMENT ''部分游戏的大区和区服组授权''');
PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;
