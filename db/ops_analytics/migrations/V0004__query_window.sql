-- 在独立运营分析 MySQL 库（ops_analytics）中执行，可重入。
-- 为 analytics_user 与 analytics_monitor_rule 增加可查数据期限列 max_lookback_days（NULL 表示不限）。
-- 仅在首次添加列时将存量非超级管理员用户初始化为默认 45 天；重复执行不会覆盖管理员后续改为不限的账号。

SET @has_user_col = EXISTS(
    SELECT 1 FROM information_schema.COLUMNS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'analytics_user' AND COLUMN_NAME = 'max_lookback_days'
);
SET @ddl = IF(@has_user_col, 'SELECT 1',
    'ALTER TABLE analytics_user ADD COLUMN max_lookback_days INT NULL COMMENT ''最多可查最近天数（含今日），NULL 表示不限'' AFTER data_scopes_json');
PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;

SET @backfill = IF(@has_user_col, 'SELECT 1',
    'UPDATE analytics_user SET max_lookback_days = 45 WHERE role <> ''super_admin'' AND max_lookback_days IS NULL');
PREPARE stmt FROM @backfill;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;

SET @has_rule_col = EXISTS(
    SELECT 1 FROM information_schema.COLUMNS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'analytics_monitor_rule' AND COLUMN_NAME = 'max_lookback_days'
);
SET @ddl = IF(@has_rule_col, 'SELECT 1',
    'ALTER TABLE analytics_monitor_rule ADD COLUMN max_lookback_days INT NULL COMMENT ''语义 SQL 规则继承的最多可查最近天数，NULL 表示不限'' AFTER custom_sql');
PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;
