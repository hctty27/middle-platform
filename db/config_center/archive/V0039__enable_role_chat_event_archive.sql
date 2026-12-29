-- V0039: 默认开启聊天事件（role_chat）归档，并为所有存量渠道应用补齐 role_chat 保存配置。
-- 保留各渠道包其他配置、已有已选事件及已经启用的 mode='all' 策略；幂等可重复执行。
START TRANSACTION;
SELECT revision FROM config_revision WHERE id = 1 FOR UPDATE;

UPDATE sdk_event_definition
SET default_archive = 1
WHERE event_scope = 'game'
  AND event_code = 'role_chat';

UPDATE sdk_channel_app
SET config = JSON_SET(
        config,
        '$.eventArchive',
        JSON_OBJECT('enabled', CAST('true' AS JSON), 'mode', 'selected', 'eventTypes', JSON_ARRAY())
    ),
    updated_at = UTC_TIMESTAMP()
WHERE JSON_CONTAINS_PATH(config, 'one', '$.eventArchive') = 0
   OR JSON_TYPE(JSON_EXTRACT(config, '$.eventArchive')) != 'OBJECT';

UPDATE sdk_channel_app
SET config = JSON_SET(
        config,
        '$.eventArchive.enabled', CAST('true' AS JSON),
        '$.eventArchive.mode', 'selected'
    ),
    updated_at = UTC_TIMESTAMP()
WHERE JSON_UNQUOTE(JSON_EXTRACT(config, '$.eventArchive.enabled')) = 'false';

UPDATE sdk_channel_app
SET config = JSON_SET(config, '$.eventArchive.eventTypes', JSON_ARRAY()),
    updated_at = UTC_TIMESTAMP()
WHERE JSON_UNQUOTE(JSON_EXTRACT(config, '$.eventArchive.mode')) = 'selected'
  AND (
      JSON_CONTAINS_PATH(config, 'one', '$.eventArchive.eventTypes') = 0
      OR JSON_TYPE(JSON_EXTRACT(config, '$.eventArchive.eventTypes')) != 'ARRAY'
  );

UPDATE sdk_channel_app
SET config = JSON_ARRAY_APPEND(config, '$.eventArchive.eventTypes', 'role_chat'),
    updated_at = UTC_TIMESTAMP()
WHERE JSON_UNQUOTE(JSON_EXTRACT(config, '$.eventArchive.mode')) = 'selected'
  AND JSON_CONTAINS(JSON_EXTRACT(config, '$.eventArchive.eventTypes'), JSON_QUOTE('role_chat')) = 0;

COMMIT;
