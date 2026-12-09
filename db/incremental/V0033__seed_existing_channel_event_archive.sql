-- 一次性初始化存量包，保留其他配置、已选择事件和已经启用的全部模式。
START TRANSACTION;
SELECT revision FROM config_revision WHERE id=1 FOR UPDATE;

UPDATE sdk_channel_app
SET config=JSON_SET(config,'$.eventArchive',JSON_OBJECT(
 'enabled',CAST('true' AS JSON),'mode','selected','eventTypes',JSON_ARRAY())),
 updated_at=UTC_TIMESTAMP()
WHERE JSON_CONTAINS_PATH(config,'one','$.eventArchive')=0;

UPDATE sdk_channel_app
SET config=JSON_SET(config,'$.eventArchive.enabled',CAST('true' AS JSON),
 '$.eventArchive.mode','selected'),
 updated_at=UTC_TIMESTAMP()
WHERE JSON_UNQUOTE(JSON_EXTRACT(config,'$.eventArchive.enabled'))='false';

UPDATE sdk_channel_app
SET config=JSON_ARRAY_APPEND(config,'$.eventArchive.eventTypes','role_create'),
 updated_at=UTC_TIMESTAMP()
WHERE JSON_UNQUOTE(JSON_EXTRACT(config,'$.eventArchive.mode'))='selected'
 AND JSON_CONTAINS(JSON_EXTRACT(config,'$.eventArchive.eventTypes'),JSON_QUOTE('role_create'))=0;

UPDATE sdk_channel_app
SET config=JSON_ARRAY_APPEND(config,'$.eventArchive.eventTypes','role_login'),
 updated_at=UTC_TIMESTAMP()
WHERE JSON_UNQUOTE(JSON_EXTRACT(config,'$.eventArchive.mode'))='selected'
 AND JSON_CONTAINS(JSON_EXTRACT(config,'$.eventArchive.eventTypes'),JSON_QUOTE('role_login'))=0;

UPDATE sdk_channel_app
SET config=JSON_ARRAY_APPEND(config,'$.eventArchive.eventTypes','role_offline'),
 updated_at=UTC_TIMESTAMP()
WHERE JSON_UNQUOTE(JSON_EXTRACT(config,'$.eventArchive.mode'))='selected'
 AND JSON_CONTAINS(JSON_EXTRACT(config,'$.eventArchive.eventTypes'),JSON_QUOTE('role_offline'))=0;

COMMIT;
