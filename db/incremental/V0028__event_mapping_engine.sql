-- 事件配置目录；不存储游戏事件或投递记录。先备份，人工执行，服务不建表。
CREATE TABLE sdk_event_definition (
 id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
 event_scope VARCHAR(16) COLLATE utf8mb4_bin NOT NULL,
 event_code VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
 event_name VARCHAR(128) NOT NULL,
 aliases JSON NOT NULL,
 validation_mode VARCHAR(24) COLLATE utf8mb4_bin NOT NULL DEFAULT 'schema',
 ext_schema JSON NOT NULL,
 enabled TINYINT NOT NULL DEFAULT 1,
 created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
 updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
 UNIQUE KEY uk_sdk_event_definition (event_scope,event_code),
 CHECK (event_scope IN ('game','server')),
 CHECK (validation_mode IN ('schema','legacy_role','legacy_server','legacy_chat')),
 CHECK (enabled IN (0,1)),
 CHECK (JSON_TYPE(aliases)='ARRAY'),
 CHECK (JSON_TYPE(ext_schema)='OBJECT')
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='SDK事件定义';
CREATE TABLE sdk_event_platform (
 id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
 code VARCHAR(64) COLLATE utf8mb4_bin NOT NULL UNIQUE,
 name VARCHAR(128) NOT NULL,
 protocol_code VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
 enabled TINYINT NOT NULL DEFAULT 1,
 created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
 updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
 CHECK (enabled IN (0,1))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='SDK上报平台';
CREATE TABLE sdk_platform_event_mapping (
 id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
 platform_id BIGINT NOT NULL,
 definition_id BIGINT NOT NULL,
 platform_event VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
 mapping_config JSON NOT NULL,
 enabled TINYINT NOT NULL DEFAULT 1,
 version INT NOT NULL DEFAULT 1,
 created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
 updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
 UNIQUE KEY uk_sdk_platform_event (platform_id,definition_id),
 FOREIGN KEY (platform_id) REFERENCES sdk_event_platform(id) ON DELETE RESTRICT,
 FOREIGN KEY (definition_id) REFERENCES sdk_event_definition(id) ON DELETE RESTRICT,
 CHECK (enabled IN (0,1)),
 CHECK (JSON_TYPE(mapping_config)='ARRAY')
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='平台事件字段映射';
START TRANSACTION;
INSERT INTO sdk_event_platform (code,name,protocol_code) VALUES
('fangzhou','方舟','legacy_openapi_v1'),('wanxin','玩心','legacy_openapi_v1');
INSERT INTO sdk_event_definition (event_scope,event_code,event_name,aliases,validation_mode,ext_schema) VALUES
('game','role_login','登录','["login"]','legacy_role','{}'),
('game','role_create','创角','[]','legacy_role','{}'),
('game','role_offline','离线','["offline"]','legacy_role','{}'),
('game','role_create_effective','有效创角','["efficient_create_role"]','legacy_role','{}'),
('game','role_active','活跃','[]','legacy_role','{}'),
('server','server_open','开服','[]','legacy_server','{}');
INSERT INTO sdk_platform_event_mapping (platform_id,definition_id,platform_event,mapping_config)
SELECT p.id,d.id,'login','[{"from":"/ext/role/open_id","to":"/ext/openId","required":true},{"from":"/ext/role/role_id","to":"/ext/roleId","required":true},{"from":"/ext/role/role_name","to":"/ext/roleName","required":true},{"from":"/ext/role/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/role/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/role/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/role/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/role/role_level","to":"/ext/roleLevel"},{"from":"/ext/login_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/role/vip_level","to":"/ext/vipGrade"},{"from":"/ext/role/reincarnation_level","to":"/ext/roleTurnup"},{"from":"/ext/role/recharge_total_cent","to":"/ext/money"},{"from":"/ext/role/ip","to":"/ext/loginIp","omitEmpty":true},{"from":"/ext/family/id","to":"/ext/familyId"},{"from":"/ext/family/name","to":"/ext/familyName"},{"from":"/ext/login_at_ms","to":"/ext/loginTime","required":true},{"from":"/ext/offline_at_ms","to":"/ext/offlineTime","default":0}]'
FROM sdk_event_platform p JOIN sdk_event_definition d ON d.event_scope='game' AND d.event_code='role_login'
WHERE p.code='fangzhou';
INSERT INTO sdk_platform_event_mapping (platform_id,definition_id,platform_event,mapping_config)
SELECT p.id,d.id,'role_create','[{"from":"/ext/role/open_id","to":"/ext/openId","required":true},{"from":"/ext/role/role_id","to":"/ext/roleId","required":true},{"from":"/ext/role/role_name","to":"/ext/roleName","required":true},{"from":"/ext/role/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/role/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/role/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/role/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/role/role_level","to":"/ext/roleLevel"},{"from":"/ext/created_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/created_at_ms","to":"/ext/createTime","required":true},{"from":"/ext/os","to":"/ext/os","omitEmpty":true},{"from":"/ext/device_brand","to":"/ext/brand","omitEmpty":true},{"from":"/ext/role/ip","to":"/ext/ip","omitEmpty":true}]'
FROM sdk_event_platform p JOIN sdk_event_definition d ON d.event_scope='game' AND d.event_code='role_create'
WHERE p.code='fangzhou';
INSERT INTO sdk_platform_event_mapping (platform_id,definition_id,platform_event,mapping_config)
SELECT p.id,d.id,'offline','[{"from":"/ext/role/open_id","to":"/ext/openId","required":true},{"from":"/ext/role/role_id","to":"/ext/roleId","required":true},{"from":"/ext/role/role_name","to":"/ext/roleName","required":true},{"from":"/ext/role/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/role/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/role/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/role/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/role/role_level","to":"/ext/roleLevel"},{"from":"/ext/offline_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/role/vip_level","to":"/ext/vipGrade"},{"from":"/ext/role/reincarnation_level","to":"/ext/roleTurnup"},{"from":"/ext/role/recharge_total_cent","to":"/ext/money"},{"from":"/ext/role/ip","to":"/ext/loginIp","omitEmpty":true},{"from":"/ext/family/id","to":"/ext/familyId"},{"from":"/ext/family/name","to":"/ext/familyName"},{"from":"/ext/login_at_ms","to":"/ext/loginTime","required":true},{"from":"/ext/offline_at_ms","to":"/ext/offlineTime","default":0}]'
FROM sdk_event_platform p JOIN sdk_event_definition d ON d.event_scope='game' AND d.event_code='role_offline'
WHERE p.code='fangzhou';
INSERT INTO sdk_platform_event_mapping (platform_id,definition_id,platform_event,mapping_config)
SELECT p.id,d.id,'role_create_effective','[{"from":"/ext/role/open_id","to":"/ext/openId","required":true},{"from":"/ext/role/role_id","to":"/ext/roleId","required":true},{"from":"/ext/role/role_name","to":"/ext/roleName","required":true},{"from":"/ext/role/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/role/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/role/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/role/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/role/role_level","to":"/ext/roleLevel"},{"from":"/ext/effective_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/role/vip_level","to":"/ext/vipGrade"},{"from":"/ext/effective_value","to":"/ext/effectiveValue","default":1}]'
FROM sdk_event_platform p JOIN sdk_event_definition d ON d.event_scope='game' AND d.event_code='role_create_effective'
WHERE p.code='fangzhou';
INSERT INTO sdk_platform_event_mapping (platform_id,definition_id,platform_event,mapping_config)
SELECT p.id,d.id,'role_login','[{"from":"/ext/role/open_id","to":"/ext/openId","required":true},{"from":"/ext/role/role_id","to":"/ext/roleId","required":true},{"from":"/ext/role/role_name","to":"/ext/roleName","required":true},{"from":"/ext/role/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/role/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/role/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/role/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/role/role_level","to":"/ext/roleLevel","transform":"int64_to_string"},{"from":"/ext/active_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/role/vip_level","to":"/ext/vipGrade","transform":"int64_to_string"},{"from":"/ext/active_value","to":"/ext/activeValue","transform":"int64_to_string","required":true},{"from":"/ext/family/id","to":"/ext/familyId"},{"from":"/ext/family/name","to":"/ext/familyName"}]'
FROM sdk_event_platform p JOIN sdk_event_definition d ON d.event_scope='game' AND d.event_code='role_active'
WHERE p.code='fangzhou';
INSERT INTO sdk_platform_event_mapping (platform_id,definition_id,platform_event,mapping_config)
SELECT p.id,d.id,'open_server_notice','[{"from":"/ext/server_id","to":"/ext/server_id","required":true},{"from":"/ext/server_name","to":"/ext/server_name","required":true},{"from":"/ext/server_open_type","to":"/ext/server_open_type","default":2},{"from":"/ext/open_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/open_at_ms","to":"/ext/event_time","transform":"int64_to_string","required":true}]'
FROM sdk_event_platform p JOIN sdk_event_definition d ON d.event_scope='server' AND d.event_code='server_open'
WHERE p.code='wanxin';
INSERT INTO sdk_event_definition (event_scope,event_code,event_name,aliases,validation_mode,ext_schema)
VALUES ('game','role_chat','聊天','["chat"]','legacy_chat','{}');
INSERT INTO sdk_platform_event_mapping (platform_id,definition_id,platform_event,mapping_config)
SELECT p.id,d.id,'chat','[{"from":"/ext/sender/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/sender/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/sender/open_id","to":"/ext/openId","required":true},{"from":"/ext/sender/role_id","to":"/ext/roleId","required":true},{"from":"/ext/sender/role_name","to":"/ext/roleName","required":true},{"from":"/ext/sender/role_level","to":"/ext/roleLevel","required":true},{"from":"/ext/sender/vip_level","to":"/ext/vipGrade","required":true},{"from":"/ext/content","to":"/ext/chatContent","required":true},{"from":"/ext/sent_at_ms","to":"/ext/chatTime","required":true},{"from":"/ext/sent_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/sender/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/sender/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/sender/ip","to":"/ext/sendIp","omitEmpty":true},{"from":"/ext/sender/recharge_total_cent","to":"/ext/totalAmount"},{"from":"/ext/chat_type","to":"/ext/chatType","required":true,"transform":"enum_mapping","values":{"cross_server":"1","local":"2","family":"3","private":"4"}},{"from":"/ext/family/id","to":"/ext/familyID","required":true,"when":{"path":"/ext/chat_type","equals":"family"}},{"from":"/ext/family/name","to":"/ext/familyName","required":true,"when":{"path":"/ext/chat_type","equals":"family"}},{"from":"/ext/recipient/open_id","to":"/ext/recOpenId","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/original_server_id","to":"/ext/recAreaId","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/original_server_name","to":"/ext/recAreaName","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/role_id","to":"/ext/recRoleId","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/role_name","to":"/ext/recRoleName","required":true,"when":{"path":"/ext/chat_type","equals":"private"}}]'
FROM sdk_event_platform p JOIN sdk_event_definition d ON d.event_scope='game' AND d.event_code='role_chat'
WHERE p.code='fangzhou';
INSERT INTO sdk_platform_event_mapping (platform_id,definition_id,platform_event,mapping_config)
SELECT p.id,d.id,'chat','[{"from":"/ext/sender/original_server_id","to":"/ext/server_id","required":true},{"from":"/ext/sender/original_server_name","to":"/ext/server_name","required":true},{"from":"/ext/sender/open_id","to":"/ext/channel_user_id","required":true},{"from":"/ext/sender/role_id","to":"/ext/role_id","required":true},{"from":"/ext/sender/role_name","to":"/ext/role_name","required":true},{"from":"/ext/sender/role_level","to":"/ext/role_level","required":true},{"from":"/ext/sender/vip_level","to":"/ext/vip_level","required":true},{"from":"/ext/content","to":"/ext/contents","required":true},{"from":"/ext/sent_at_ms","to":"/ext/chat_at","transform":"unix_ms_to_sec","required":true},{"from":"/ext/sent_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/sender/ip","to":"/ext/user_ip","omitEmpty":true},{"from":"/ext/sender/recharge_total_cent","to":"/ext/money","transform":"cents_to_yuan_string"},{"from":"/ext/chat_type","to":"/ext/chat_type","required":true,"transform":"enum_mapping","values":{"private":1,"local":2,"cross_server":10}},{"from":"/ext/recipient/original_server_id","to":"/ext/chat/server_id","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/open_id","to":"/ext/chat/channel_user_id","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/role_id","to":"/ext/chat/role_id","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/role_name","to":"/ext/chat/role_name","required":true,"when":{"path":"/ext/chat_type","equals":"private"}}]'
FROM sdk_event_platform p JOIN sdk_event_definition d ON d.event_scope='game' AND d.event_code='role_chat'
WHERE p.code='wanxin';
COMMIT;
