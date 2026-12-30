-- 已有运营分析库升级：先选择 ops_analytics，在同一连接执行本文件，可重入。
-- 支持飞书企业自建应用私聊通知（channel_type = 'feishu_app'）与规则可选同时私聊通知本人/指定 SSO 用户。

SET @ddl = IF(EXISTS(
    SELECT 1 FROM information_schema.COLUMNS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'analytics_notify_channel' AND COLUMN_NAME = 'webhook_url'
), 'ALTER TABLE analytics_notify_channel MODIFY COLUMN webhook_url VARCHAR(512) NOT NULL DEFAULT '''' COMMENT ''机器人 Webhook URL（feishu_webhook 使用）''', 'SELECT 1');
PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;

SET @ddl = IF(EXISTS(
    SELECT 1 FROM information_schema.COLUMNS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'analytics_notify_channel' AND COLUMN_NAME = 'target_config_json'
), 'SELECT 1', 'ALTER TABLE analytics_notify_channel ADD COLUMN target_config_json TEXT NULL COMMENT ''JSON：应用私聊等渠道目标配置（如 sso_user_ids）'' AFTER signing_secret');
PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;

SET @ddl = IF(EXISTS(
    SELECT 1 FROM information_schema.COLUMNS
    WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'analytics_monitor_rule' AND COLUMN_NAME = 'notify_sso_user_id'
), 'SELECT 1', 'ALTER TABLE analytics_monitor_rule ADD COLUMN notify_sso_user_id BIGINT NOT NULL DEFAULT 0 COMMENT ''可选：同时飞书应用私聊通知的 SSO 用户 ID（0 为不启用）'' AFTER notify_channel_ids_json');
PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;
