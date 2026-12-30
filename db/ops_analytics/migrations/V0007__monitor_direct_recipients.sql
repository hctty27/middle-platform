-- 将监控通知从「通知渠道 / 飞书群 Webhook」切换为规则直接绑定飞书企业自建应用私聊通知人。
-- 支持两类通知人：
--   1. notify_sso_user_ids_json：系统内 SSO 用户 ID 数组
--   2. notify_extra_mobiles_json：仅超管可配置的飞书公司手机号数组（系统外同事）
-- 执行前请确认已备份或确认 analytics_notify_channel 中无待迁移的渠道接收人。

ALTER TABLE analytics_monitor_rule
    ADD COLUMN notify_sso_user_ids_json TEXT NULL COMMENT 'JSON 数组：飞书应用私聊通知的 SSO 用户 ID' AFTER notify_on_recover,
    ADD COLUMN notify_extra_mobiles_json TEXT NULL COMMENT 'JSON 数组：超管额外配置的飞书私聊手机号（系统外同事）' AFTER notify_sso_user_ids_json;

UPDATE analytics_monitor_rule
SET
    notify_sso_user_ids_json = CASE
        WHEN notify_sso_user_id > 0 THEN CONCAT('[', notify_sso_user_id, ']')
        ELSE '[]'
    END,
    notify_extra_mobiles_json = '[]';

ALTER TABLE analytics_monitor_rule
    MODIFY COLUMN notify_sso_user_ids_json TEXT NOT NULL COMMENT 'JSON 数组：飞书应用私聊通知的 SSO 用户 ID',
    MODIFY COLUMN notify_extra_mobiles_json TEXT NOT NULL COMMENT 'JSON 数组：超管额外配置的飞书私聊手机号（系统外同事）',
    DROP COLUMN notify_channel_ids_json,
    DROP COLUMN notify_sso_user_id;

DROP TABLE IF EXISTS analytics_notify_channel;

INSERT INTO schema_migrations (version, description, applied_by, applied_at)
VALUES ('V0007', 'Remove notify channels and webhooks; direct monitor recipients and extra mobiles', 'manual', UTC_TIMESTAMP())
ON DUPLICATE KEY UPDATE
    description = VALUES(description),
    applied_at = VALUES(applied_at);
