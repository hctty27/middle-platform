-- V0042: 新增角色关卡通过事件（role_stage_pass），默认仅归档不转发渠道。
-- 依赖 V0030（Schema 校验）与 V0032（default_archive）；幂等可重复执行。
-- 保留各渠道包其他配置、已有已选事件及已经启用的 mode='all' 策略。
START TRANSACTION;
SELECT revision FROM config_revision WHERE id = 1 FOR UPDATE;

INSERT INTO sdk_event_definition
 (event_scope,event_code,event_name,aliases,validation_mode,ext_schema,enabled,default_archive)
VALUES ('game','role_stage_pass','角色关卡通过','[]','schema','{"type":"object","additionalProperties":false,"properties":{"role":{"type":"object","additionalProperties":false,"properties":{"open_id":{"type":"string","x-non-blank":true},"role_id":{"type":"string","x-non-blank":true},"role_name":{"type":"string","x-non-blank":true},"original_server_id":{"type":"string","x-non-blank":true},"original_server_name":{"type":"string","x-non-blank":true},"role_level":{"type":"integer","minimum":0},"vip_level":{"type":"integer","minimum":0},"profession_id":{"type":"string"},"profession_name":{"type":"string"},"reincarnation_level":{"type":"integer","minimum":0},"recharge_total_cent":{"type":"integer","minimum":0},"ip":{"type":"string"},"current_server_id":{"type":"string"},"current_server_name":{"type":"string"}},"required":["open_id","role_id","role_name","original_server_id","original_server_name"]},"stage_id":{"type":"string","x-non-blank":true},"stage_name":{"type":"string","x-non-blank":true},"previous_stage_id":{"type":"string","x-non-blank":true}},"required":["role","stage_id"]}',1,1)
ON DUPLICATE KEY UPDATE id=id;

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
SET config = JSON_ARRAY_APPEND(config, '$.eventArchive.eventTypes', 'role_stage_pass'),
    updated_at = UTC_TIMESTAMP()
WHERE JSON_UNQUOTE(JSON_EXTRACT(config, '$.eventArchive.mode')) = 'selected'
  AND JSON_CONTAINS(JSON_EXTRACT(config, '$.eventArchive.eventTypes'), JSON_QUOTE('role_stage_pass')) = 0;

COMMIT;
