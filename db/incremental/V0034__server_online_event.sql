-- V0034: 方舟区服在线事件；先停止事件目录写入，保留已存在的自定义配置。
-- 依赖 V0030（Schema 校验）与 V0032（default_archive）。
START TRANSACTION;
INSERT INTO sdk_event_definition
 (event_scope,event_code,event_name,aliases,validation_mode,ext_schema,enabled,default_archive)
VALUES ('server','server_online','在线','[]','schema','{"type":"object","additionalProperties":false,"properties":{"server_id":{"type":"string","minLength":1,"maxLength":128,"x-trimmed":true},"server_name":{"type":"string","minLength":1,"maxLength":256,"x-trimmed":true},"online_count":{"type":"integer","minimum":0},"ios_online_count":{"type":"integer","minimum":0},"android_online_count":{"type":"integer","minimum":0},"pc_online_count":{"type":"integer","minimum":0},"h5_online_count":{"type":"integer","minimum":0},"other_online_count":{"type":"integer","minimum":0}},"required":["server_id","server_name","online_count"]}',1,0)
ON DUPLICATE KEY UPDATE id=id;

INSERT INTO sdk_platform_event_mapping (platform_id,definition_id,platform_event,mapping_config,enabled,version)
SELECT p.id,d.id,'online','[{"from":"/ext/server_id","to":"/ext/areaId","required":true},{"from":"/ext/server_name","to":"/ext/areaName","required":true},{"from":"/event_time_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/online_count","to":"/ext/onlineCount","required":true},{"from":"/ext/ios_online_count","to":"/ext/iosOnlineCount"},{"from":"/ext/android_online_count","to":"/ext/androidOnlineCount"},{"from":"/ext/pc_online_count","to":"/ext/pcOnlineCount"},{"from":"/ext/h5_online_count","to":"/ext/h5OnlineCount"},{"from":"/ext/other_online_count","to":"/ext/otherOnlineCount"}]',1,1
FROM sdk_event_platform p
JOIN sdk_event_definition d ON d.event_scope='server' AND d.event_code='server_online'
LEFT JOIN sdk_platform_event_mapping m ON m.platform_id=p.id AND m.definition_id=d.id
WHERE p.code='fangzhou' AND m.id IS NULL;
COMMIT;
