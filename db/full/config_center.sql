-- 目标数据库：config_center。仅在全新空库中手动执行，不适用于存量数据库。
-- 仅用于新建空的 config_center 库；包含当前全部业务表，禁止在已有库执行。
-- 手工运行本文件前请先创建数据库并备份。版本记录不再由服务维护。

CREATE TABLE config_revision (
    id TINYINT NOT NULL PRIMARY KEY,
    revision BIGINT NOT NULL,
    epoch CHAR(36) NOT NULL,
    CONSTRAINT chk_config_revision_singleton CHECK (id = 1)
) ENGINE=InnoDB COMMENT='全局配置同步世代与版本游标';

INSERT INTO config_revision (id, revision, epoch) VALUES (1, 0, UUID());

CREATE TABLE config_node (
    id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    game_id BIGINT NULL,
    region_id BIGINT NULL,
    node_type VARCHAR(20) NOT NULL,
    env_type VARCHAR(16) COLLATE utf8mb4_bin NULL COMMENT 'test/prod; NULL=legacy unclassified',
    market_type VARCHAR(16) COLLATE utf8mb4_bin NULL COMMENT '游戏运营地区：domestic国内，overseas海外',
    code VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
    name VARCHAR(128) NOT NULL,
    status TINYINT NOT NULL DEFAULT 1,
    config JSON NOT NULL,
    remark VARCHAR(500) NULL,
    created_at DATETIME(0) NOT NULL,
    updated_at DATETIME(0) NOT NULL,
    UNIQUE KEY uq_config_node_sibling (node_type, code, ((COALESCE(region_id, game_id, 0)))),
    KEY idx_config_node_game_type (game_id, node_type),
    KEY idx_config_node_region_type (region_id, node_type),
    CONSTRAINT chk_config_node_type CHECK (node_type IN ('game', 'region', 'server_group')),
    CONSTRAINT chk_config_node_ancestry CHECK (
        (node_type = 'game' AND game_id IS NULL AND region_id IS NULL)
        OR (node_type = 'region' AND COALESCE(game_id, 0) > 0 AND region_id IS NULL)
        OR (node_type = 'server_group' AND COALESCE(game_id, 0) > 0 AND COALESCE(region_id, 0) > 0)
    ),
    CONSTRAINT chk_config_node_status CHECK (status IN (0, 1)),
    CONSTRAINT chk_config_node_env_type CHECK (
        (node_type = 'region' AND (env_type IS NULL OR env_type IN ('test', 'prod')))
        OR (node_type <> 'region' AND env_type IS NULL)
    ),
    CONSTRAINT chk_config_node_market_type CHECK (
        (node_type = 'game' AND market_type IS NOT NULL AND market_type IN ('domestic', 'overseas'))
        OR (node_type <> 'game' AND market_type IS NULL)
    )
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci
  COMMENT='游戏、大区、区服组三级配置节点';

CREATE TABLE sdk_node_config (
 node_id BIGINT NOT NULL PRIMARY KEY COMMENT '关联 config_node.id',
 config JSON NOT NULL COMMENT 'SDK 节点专属配置',
 created_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP,
 updated_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
 CONSTRAINT fk_sdk_node FOREIGN KEY(node_id) REFERENCES config_node(id) ON DELETE CASCADE,
 CONSTRAINT chk_sdk_node_config CHECK(JSON_TYPE(config)='OBJECT')
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='SDK 节点专属配置';

CREATE TABLE config_node_change_log (
    revision BIGINT NOT NULL PRIMARY KEY,
    node_id BIGINT NOT NULL,
    operation VARCHAR(10) NOT NULL,
    created_at DATETIME(0) NOT NULL,
    KEY idx_change_node (node_id),
    CONSTRAINT chk_change_operation CHECK (operation IN ('UPSERT', 'DELETE'))
) ENGINE=InnoDB COMMENT='三级配置节点变更日志';

CREATE TABLE config_subscriber (
    id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    code VARCHAR(128) COLLATE utf8mb4_bin NOT NULL UNIQUE,
    callback_url VARCHAR(1024) NOT NULL,
    signing_secret VARCHAR(255) COLLATE utf8mb4_bin NOT NULL,
    enabled TINYINT NOT NULL DEFAULT 1,
    created_at DATETIME(0) NOT NULL,
    updated_at DATETIME(0) NOT NULL,
    UNIQUE KEY uq_config_subscriber_signing_secret(signing_secret)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='配置订阅者与回调接入信息';

CREATE TABLE config_subscriber_delivery_state (
    subscriber_id BIGINT NOT NULL PRIMARY KEY,
    acknowledged_revision BIGINT NOT NULL DEFAULT 0,
    lease_owner VARCHAR(64) NULL,
    lease_until DATETIME(0) NULL,
    next_attempt_at DATETIME(0) NOT NULL,
    failure_count INT NOT NULL DEFAULT 0,
    last_error VARCHAR(500) NULL,
    updated_at DATETIME(0) NOT NULL,
    acknowledged_epoch CHAR(36) NULL,
    FOREIGN KEY (subscriber_id) REFERENCES config_subscriber(id) ON DELETE CASCADE
) ENGINE=InnoDB COMMENT='订阅者回调投递状态、租约和失败重试';

CREATE TABLE sdk_channel_app (
    id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    game_id BIGINT NOT NULL,
    code VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
    name VARCHAR(128) NOT NULL,
    status TINYINT NOT NULL DEFAULT 1,
    config JSON NOT NULL,
    remark VARCHAR(500) NULL,
    created_at DATETIME(0) NOT NULL,
    updated_at DATETIME(0) NOT NULL,
    prod_server_group_id BIGINT NULL COMMENT '正式服区服组',
    test_server_group_id BIGINT NULL COMMENT '测试服区服组',
    UNIQUE KEY uq_channel_app_code (code),
    KEY idx_channel_app_game (game_id),
    CONSTRAINT chk_channel_app_status CHECK (status IN (0, 1)),
    CONSTRAINT fk_app_prod_group FOREIGN KEY (prod_server_group_id) REFERENCES config_node(id) ON DELETE RESTRICT,
    CONSTRAINT fk_app_test_group FOREIGN KEY (test_server_group_id) REFERENCES config_node(id) ON DELETE RESTRICT
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci
  COMMENT='游戏级渠道应用公共配置';

-- 已有 config_center 库缺少 game_order 时，在备份并确认表不存在后人工执行。
-- 不会修改旧业务表，也不更新已废弃的迁移版本记录。
CREATE TABLE game_order (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT COMMENT '内部主键',
    appid VARCHAR(128) COLLATE utf8mb4_bin NOT NULL COMMENT '应用 Code',
    game_id BIGINT NOT NULL COMMENT '登记时所属游戏 ID，通知补偿固定读取该游戏的主密钥',
    env VARCHAR(16) COLLATE utf8mb4_bin NOT NULL COMMENT 'prod/test; review retained for historical orders',
    game_order_id VARCHAR(128) COLLATE utf8mb4_bin NOT NULL COMMENT '游戏订单号',
    amount BIGINT UNSIGNED NOT NULL COMMENT '下单金额，人民币分',
    paid_amount BIGINT UNSIGNED DEFAULT NULL COMMENT '实际支付金额，人民币分',
    attach TEXT NOT NULL COMMENT '原始透传字符串',
    role_id VARCHAR(128) COLLATE utf8mb4_bin DEFAULT NULL COMMENT '角色 ID',
    original_server_id VARCHAR(128) COLLATE utf8mb4_bin DEFAULT NULL COMMENT '创角原始区服 ID（合服不变）',
    current_server_id VARCHAR(128) COLLATE utf8mb4_bin DEFAULT NULL COMMENT '下单时当前区服 ID',
    open_id TEXT DEFAULT NULL COMMENT '用户开放标识',
    product_id VARCHAR(128) COLLATE utf8mb4_bin DEFAULT NULL COMMENT '商品/礼包 ID（可选）',
    product_name VARCHAR(256) COLLATE utf8mb4_bin DEFAULT NULL COMMENT '商品/礼包名称（可选）',
    game_notify_url VARCHAR(2048) NOT NULL COMMENT '大区 payNotifyUrl 快照',
    platform_order_no VARCHAR(128) COLLATE utf8mb4_bin DEFAULT NULL COMMENT '平台订单号',
    paid_at DATETIME(0) DEFAULT NULL COMMENT '支付完成 UTC 时间',
    payment_status TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0未支付 1已支付',
    notify_status TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0待通知 1成功 2失败 3待人工发货 4禁止发货',
    notify_attempts INT UNSIGNED NOT NULL DEFAULT 0 COMMENT '通知次数',
    last_notify_at DATETIME(0) DEFAULT NULL COMMENT '最近通知开始 UTC 时间',
    last_notify_error VARCHAR(512) NOT NULL DEFAULT '' COMMENT '脱敏错误',
    notify_success_at DATETIME(0) DEFAULT NULL COMMENT '首次成功 UTC 时间',
    next_notify_at DATETIME(0) DEFAULT NULL COMMENT '下次自动补偿 UTC 时间',
    created_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    PRIMARY KEY (id),
    UNIQUE KEY uk_app_game_order (appid,game_order_id),
    UNIQUE KEY uk_platform_order (platform_order_no),
    KEY idx_due_notify (payment_status,notify_status,next_notify_at),
    KEY idx_env_created (env,created_at),
    KEY idx_game_env_created (game_id,env,created_at,id),
    KEY idx_game_env_paid (game_id,env,paid_at),
    KEY idx_game_order_no (game_id,game_order_id),
    KEY idx_game_notify (game_id,payment_status,notify_status,env),
    KEY idx_updated_id (updated_at,id),
    CONSTRAINT chk_order_env CHECK (env IN ('prod','test','review')),
    CONSTRAINT chk_order_amount CHECK (amount>0),
    CONSTRAINT chk_order_payment CHECK (payment_status IN (0,1)),
    CONSTRAINT chk_order_notify CHECK (notify_status IN (0,1,2,3,4))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin COMMENT='游戏充值订单登记';

-- 统一安装脚本：SDK 功能目录和渠道按环境开关。
CREATE TABLE sdk_service (
    id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    code VARCHAR(64) COLLATE utf8mb4_bin NOT NULL COMMENT '全局唯一服务编码',
    name VARCHAR(100) NOT NULL COMMENT '服务名称',
    description VARCHAR(500) NOT NULL DEFAULT '' COMMENT '服务说明',
    enabled TINYINT NOT NULL DEFAULT 1 COMMENT '全局开关',
    created_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    UNIQUE KEY uk_sdk_service_code (code),
    CONSTRAINT chk_sdk_service_enabled CHECK (enabled IN (0,1))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='SDK 服务目录及全局开关';

CREATE TABLE sdk_service_channel (
    id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    service_id BIGINT NOT NULL COMMENT '关联 sdk_service.id',
    channel_app_id BIGINT NOT NULL COMMENT '关联 config_channel_app.id',
    env VARCHAR(16) COLLATE utf8mb4_bin NOT NULL COMMENT 'prod/test',
    enabled TINYINT NOT NULL DEFAULT 0 COMMENT '目标开关',
    config JSON NOT NULL COMMENT '服务扩展配置',
    created_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    UNIQUE KEY uk_sdk_service_channel (service_id,channel_app_id,env),
    KEY idx_sdk_channel_app_env (channel_app_id,env),
    CONSTRAINT fk_sdk_channel_service FOREIGN KEY (service_id)
        REFERENCES sdk_service(id) ON DELETE RESTRICT,
    CONSTRAINT chk_sdk_channel_env CHECK (env IN ('prod','test')),
    CONSTRAINT chk_sdk_channel_enabled CHECK (enabled IN (0,1)),
    CONSTRAINT chk_sdk_channel_config CHECK (JSON_TYPE(config)='OBJECT')
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='SDK 渠道包功能绑定';

-- 预置已实现的服务，充值不受此开关影响。
INSERT INTO sdk_service (code,name,description,enabled) VALUES
('event_report','事件上报','游戏事件向发行平台上报',1),
('user_check','核验用户信息','游戏经 SDK Service 向平台核验用户信息',1),
('role_query','角色查询','平台实时查询游戏角色信息',1),
('server_query','区服查询','平台实时分页查询游戏区服信息',1),
('role_control','封禁与解禁','平台封号、解封、禁言、解禁言统一操作',1),
('subscribe_message','订阅消息推送','游戏经 SDK Service 向平台发送订阅消息',1);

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
 default_archive TINYINT NOT NULL DEFAULT 0 COMMENT '新建渠道包时是否默认保存',
 created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
 updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
 UNIQUE KEY uk_sdk_event_definition (event_scope,event_code),
 CHECK (event_scope IN ('game','server')),
 CHECK (validation_mode IN ('schema','legacy_role','legacy_server','legacy_chat')),
 CHECK (enabled IN (0,1)),
 CHECK (default_archive IN (0,1)),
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
('game','role_login','登录','[]','legacy_role','{}'),
('game','role_create','创角','[]','legacy_role','{}'),
('game','role_offline','离线','[]','legacy_role','{}'),
('game','role_create_effective','有效创角','[]','legacy_role','{}'),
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
VALUES ('game','role_chat','聊天','[]','legacy_chat','{}');
INSERT INTO sdk_platform_event_mapping (platform_id,definition_id,platform_event,mapping_config)
SELECT p.id,d.id,'chat','[{"from":"/ext/sender/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/sender/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/sender/open_id","to":"/ext/openId","required":true},{"from":"/ext/sender/role_id","to":"/ext/roleId","required":true},{"from":"/ext/sender/role_name","to":"/ext/roleName","required":true},{"from":"/ext/sender/role_level","to":"/ext/roleLevel","required":true},{"from":"/ext/sender/vip_level","to":"/ext/vipGrade","required":true},{"from":"/ext/content","to":"/ext/chatContent","required":true},{"from":"/ext/sent_at_ms","to":"/ext/chatTime","required":true},{"from":"/ext/sent_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/sender/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/sender/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/sender/ip","to":"/ext/sendIp","omitEmpty":true},{"from":"/ext/sender/recharge_total_cent","to":"/ext/totalAmount"},{"from":"/ext/chat_type","to":"/ext/chatType","required":true,"transform":"enum_mapping","values":{"cross_server":"1","local":"2","family":"3","private":"4"}},{"from":"/ext/family/id","to":"/ext/familyID","required":true,"when":{"path":"/ext/chat_type","equals":"family"}},{"from":"/ext/family/name","to":"/ext/familyName","required":true,"when":{"path":"/ext/chat_type","equals":"family"}},{"from":"/ext/recipient/open_id","to":"/ext/recOpenId","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/original_server_id","to":"/ext/recAreaId","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/original_server_name","to":"/ext/recAreaName","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/role_id","to":"/ext/recRoleId","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/role_name","to":"/ext/recRoleName","required":true,"when":{"path":"/ext/chat_type","equals":"private"}}]'
FROM sdk_event_platform p JOIN sdk_event_definition d ON d.event_scope='game' AND d.event_code='role_chat'
WHERE p.code='fangzhou';
INSERT INTO sdk_platform_event_mapping (platform_id,definition_id,platform_event,mapping_config)
SELECT p.id,d.id,'chat','[{"from":"/ext/sender/original_server_id","to":"/ext/server_id","required":true},{"from":"/ext/sender/original_server_name","to":"/ext/server_name","required":true},{"from":"/ext/sender/open_id","to":"/ext/channel_user_id","required":true},{"from":"/ext/sender/role_id","to":"/ext/role_id","required":true},{"from":"/ext/sender/role_name","to":"/ext/role_name","required":true},{"from":"/ext/sender/role_level","to":"/ext/role_level","required":true},{"from":"/ext/sender/vip_level","to":"/ext/vip_level","required":true},{"from":"/ext/content","to":"/ext/contents","required":true},{"from":"/ext/sent_at_ms","to":"/ext/chat_at","transform":"unix_ms_to_sec","required":true},{"from":"/ext/sent_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/sender/ip","to":"/ext/user_ip","omitEmpty":true},{"from":"/ext/sender/recharge_total_cent","to":"/ext/money","transform":"cents_to_yuan_string"},{"from":"/ext/chat_type","to":"/ext/chat_type","required":true,"transform":"enum_mapping","values":{"private":1,"local":2,"cross_server":10}},{"from":"/ext/recipient/original_server_id","to":"/ext/chat/server_id","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/open_id","to":"/ext/chat/channel_user_id","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/role_id","to":"/ext/chat/role_id","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/role_name","to":"/ext/chat/role_name","required":true,"when":{"path":"/ext/chat_type","equals":"private"}}]'
FROM sdk_event_platform p JOIN sdk_event_definition d ON d.event_scope='game' AND d.event_code='role_chat'
WHERE p.code='wanxin';
COMMIT;

-- V0030: migrate standard event contracts and their original mapping paths atomically.
-- Stop writes to the event catalog while applying this migration.
-- Customized rules on legacy standard events require manual review before retry.
CREATE TEMPORARY TABLE sdk_event_schema_migration_guard (ok TINYINT NOT NULL CHECK (ok=1));
START TRANSACTION;
INSERT INTO sdk_event_schema_migration_guard (ok)
SELECT IF(EXISTS(
 SELECT 1 FROM sdk_platform_event_mapping m
 JOIN sdk_event_definition d ON d.id=m.definition_id
 JOIN sdk_event_platform p ON p.id=m.platform_id
 WHERE d.validation_mode<>'schema' AND ((d.event_scope='game' AND d.event_code='role_login') OR (d.event_scope='game' AND d.event_code='role_create') OR (d.event_scope='game' AND d.event_code='role_offline') OR (d.event_scope='game' AND d.event_code='role_create_effective') OR (d.event_scope='game' AND d.event_code='role_active') OR (d.event_scope='game' AND d.event_code='role_chat') OR (d.event_scope='server' AND d.event_code='server_open'))
 AND NOT ((d.event_scope='game' AND d.event_code='role_login' AND p.code='fangzhou' AND m.mapping_config=CAST('[{"from":"/ext/role/open_id","to":"/ext/openId","required":true},{"from":"/ext/role/role_id","to":"/ext/roleId","required":true},{"from":"/ext/role/role_name","to":"/ext/roleName","required":true},{"from":"/ext/role/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/role/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/role/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/role/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/role/role_level","to":"/ext/roleLevel"},{"from":"/ext/login_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/role/vip_level","to":"/ext/vipGrade"},{"from":"/ext/role/reincarnation_level","to":"/ext/roleTurnup"},{"from":"/ext/role/recharge_total_cent","to":"/ext/money"},{"from":"/ext/role/ip","to":"/ext/loginIp","omitEmpty":true},{"from":"/ext/family/id","to":"/ext/familyId"},{"from":"/ext/family/name","to":"/ext/familyName"},{"from":"/ext/login_at_ms","to":"/ext/loginTime","required":true},{"from":"/ext/offline_at_ms","to":"/ext/offlineTime","default":0}]' AS JSON))
 OR (d.event_scope='game' AND d.event_code='role_create' AND p.code='fangzhou' AND m.mapping_config=CAST('[{"from":"/ext/role/open_id","to":"/ext/openId","required":true},{"from":"/ext/role/role_id","to":"/ext/roleId","required":true},{"from":"/ext/role/role_name","to":"/ext/roleName","required":true},{"from":"/ext/role/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/role/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/role/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/role/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/role/role_level","to":"/ext/roleLevel"},{"from":"/ext/created_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/created_at_ms","to":"/ext/createTime","required":true},{"from":"/ext/os","to":"/ext/os","omitEmpty":true},{"from":"/ext/device_brand","to":"/ext/brand","omitEmpty":true},{"from":"/ext/role/ip","to":"/ext/ip","omitEmpty":true}]' AS JSON))
 OR (d.event_scope='game' AND d.event_code='role_offline' AND p.code='fangzhou' AND m.mapping_config=CAST('[{"from":"/ext/role/open_id","to":"/ext/openId","required":true},{"from":"/ext/role/role_id","to":"/ext/roleId","required":true},{"from":"/ext/role/role_name","to":"/ext/roleName","required":true},{"from":"/ext/role/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/role/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/role/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/role/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/role/role_level","to":"/ext/roleLevel"},{"from":"/ext/offline_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/role/vip_level","to":"/ext/vipGrade"},{"from":"/ext/role/reincarnation_level","to":"/ext/roleTurnup"},{"from":"/ext/role/recharge_total_cent","to":"/ext/money"},{"from":"/ext/role/ip","to":"/ext/loginIp","omitEmpty":true},{"from":"/ext/family/id","to":"/ext/familyId"},{"from":"/ext/family/name","to":"/ext/familyName"},{"from":"/ext/login_at_ms","to":"/ext/loginTime","required":true},{"from":"/ext/offline_at_ms","to":"/ext/offlineTime","default":0}]' AS JSON))
 OR (d.event_scope='game' AND d.event_code='role_create_effective' AND p.code='fangzhou' AND m.mapping_config=CAST('[{"from":"/ext/role/open_id","to":"/ext/openId","required":true},{"from":"/ext/role/role_id","to":"/ext/roleId","required":true},{"from":"/ext/role/role_name","to":"/ext/roleName","required":true},{"from":"/ext/role/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/role/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/role/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/role/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/role/role_level","to":"/ext/roleLevel"},{"from":"/ext/effective_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/role/vip_level","to":"/ext/vipGrade"},{"from":"/ext/effective_value","to":"/ext/effectiveValue","default":1}]' AS JSON))
 OR (d.event_scope='game' AND d.event_code='role_active' AND p.code='fangzhou' AND m.mapping_config=CAST('[{"from":"/ext/role/open_id","to":"/ext/openId","required":true},{"from":"/ext/role/role_id","to":"/ext/roleId","required":true},{"from":"/ext/role/role_name","to":"/ext/roleName","required":true},{"from":"/ext/role/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/role/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/role/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/role/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/role/role_level","to":"/ext/roleLevel","transform":"int64_to_string"},{"from":"/ext/active_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/role/vip_level","to":"/ext/vipGrade","transform":"int64_to_string"},{"from":"/ext/active_value","to":"/ext/activeValue","transform":"int64_to_string","required":true},{"from":"/ext/family/id","to":"/ext/familyId"},{"from":"/ext/family/name","to":"/ext/familyName"}]' AS JSON))
 OR (d.event_scope='server' AND d.event_code='server_open' AND p.code='wanxin' AND m.mapping_config=CAST('[{"from":"/ext/server_id","to":"/ext/server_id","required":true},{"from":"/ext/server_name","to":"/ext/server_name","required":true},{"from":"/ext/server_open_type","to":"/ext/server_open_type","default":2},{"from":"/ext/open_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/open_at_ms","to":"/ext/event_time","transform":"int64_to_string","required":true}]' AS JSON))
 OR (d.event_scope='game' AND d.event_code='role_chat' AND p.code='fangzhou' AND m.mapping_config=CAST('[{"from":"/ext/sender/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/sender/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/sender/open_id","to":"/ext/openId","required":true},{"from":"/ext/sender/role_id","to":"/ext/roleId","required":true},{"from":"/ext/sender/role_name","to":"/ext/roleName","required":true},{"from":"/ext/sender/role_level","to":"/ext/roleLevel","required":true},{"from":"/ext/sender/vip_level","to":"/ext/vipGrade","required":true},{"from":"/ext/content","to":"/ext/chatContent","required":true},{"from":"/ext/sent_at_ms","to":"/ext/chatTime","required":true},{"from":"/ext/sent_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/sender/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/sender/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/sender/ip","to":"/ext/sendIp","omitEmpty":true},{"from":"/ext/sender/recharge_total_cent","to":"/ext/totalAmount"},{"from":"/ext/chat_type","to":"/ext/chatType","required":true,"transform":"enum_mapping","values":{"cross_server":"1","local":"2","family":"3","private":"4"}},{"from":"/ext/family/id","to":"/ext/familyID","required":true,"when":{"path":"/ext/chat_type","equals":"family"}},{"from":"/ext/family/name","to":"/ext/familyName","required":true,"when":{"path":"/ext/chat_type","equals":"family"}},{"from":"/ext/recipient/open_id","to":"/ext/recOpenId","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/original_server_id","to":"/ext/recAreaId","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/original_server_name","to":"/ext/recAreaName","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/role_id","to":"/ext/recRoleId","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/role_name","to":"/ext/recRoleName","required":true,"when":{"path":"/ext/chat_type","equals":"private"}}]' AS JSON))
 OR (d.event_scope='game' AND d.event_code='role_chat' AND p.code='wanxin' AND m.mapping_config=CAST('[{"from":"/ext/sender/original_server_id","to":"/ext/server_id","required":true},{"from":"/ext/sender/original_server_name","to":"/ext/server_name","required":true},{"from":"/ext/sender/open_id","to":"/ext/channel_user_id","required":true},{"from":"/ext/sender/role_id","to":"/ext/role_id","required":true},{"from":"/ext/sender/role_name","to":"/ext/role_name","required":true},{"from":"/ext/sender/role_level","to":"/ext/role_level","required":true},{"from":"/ext/sender/vip_level","to":"/ext/vip_level","required":true},{"from":"/ext/content","to":"/ext/contents","required":true},{"from":"/ext/sent_at_ms","to":"/ext/chat_at","transform":"unix_ms_to_sec","required":true},{"from":"/ext/sent_at_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/sender/ip","to":"/ext/user_ip","omitEmpty":true},{"from":"/ext/sender/recharge_total_cent","to":"/ext/money","transform":"cents_to_yuan_string"},{"from":"/ext/chat_type","to":"/ext/chat_type","required":true,"transform":"enum_mapping","values":{"private":1,"local":2,"cross_server":10}},{"from":"/ext/recipient/original_server_id","to":"/ext/chat/server_id","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/open_id","to":"/ext/chat/channel_user_id","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/role_id","to":"/ext/chat/role_id","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/role_name","to":"/ext/chat/role_name","required":true,"when":{"path":"/ext/chat_type","equals":"private"}}]' AS JSON)))
),0,1);
UPDATE sdk_platform_event_mapping m JOIN sdk_event_definition d ON d.id=m.definition_id JOIN sdk_event_platform p ON p.id=m.platform_id
SET m.mapping_config=CAST('[{"from":"/ext/role/open_id","to":"/ext/openId","required":true},{"from":"/ext/role/role_id","to":"/ext/roleId","required":true},{"from":"/ext/role/role_name","to":"/ext/roleName","required":true},{"from":"/ext/role/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/role/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/role/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/role/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/role/role_level","to":"/ext/roleLevel"},{"from":"/event_time_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/role/vip_level","to":"/ext/vipGrade"},{"from":"/ext/role/reincarnation_level","to":"/ext/roleTurnup"},{"from":"/ext/role/recharge_total_cent","to":"/ext/money"},{"from":"/ext/role/ip","to":"/ext/loginIp","omitEmpty":true},{"from":"/ext/family/family_id","to":"/ext/familyId"},{"from":"/ext/family/family_name","to":"/ext/familyName"},{"from":"/event_time_ms","to":"/ext/loginTime","required":true},{"from":"/ext/offline_at_ms","to":"/ext/offlineTime","default":0}]' AS JSON),m.version=m.version+1
WHERE d.validation_mode<>'schema' AND d.event_scope='game' AND d.event_code='role_login' AND p.code='fangzhou';
UPDATE sdk_platform_event_mapping m JOIN sdk_event_definition d ON d.id=m.definition_id JOIN sdk_event_platform p ON p.id=m.platform_id
SET m.mapping_config=CAST('[{"from":"/ext/role/open_id","to":"/ext/openId","required":true},{"from":"/ext/role/role_id","to":"/ext/roleId","required":true},{"from":"/ext/role/role_name","to":"/ext/roleName","required":true},{"from":"/ext/role/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/role/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/role/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/role/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/role/role_level","to":"/ext/roleLevel"},{"from":"/event_time_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/event_time_ms","to":"/ext/createTime","required":true},{"from":"/ext/os","to":"/ext/os","omitEmpty":true},{"from":"/ext/device_brand","to":"/ext/brand","omitEmpty":true},{"from":"/ext/role/ip","to":"/ext/ip","omitEmpty":true}]' AS JSON),m.version=m.version+1
WHERE d.validation_mode<>'schema' AND d.event_scope='game' AND d.event_code='role_create' AND p.code='fangzhou';
UPDATE sdk_platform_event_mapping m JOIN sdk_event_definition d ON d.id=m.definition_id JOIN sdk_event_platform p ON p.id=m.platform_id
SET m.mapping_config=CAST('[{"from":"/ext/role/open_id","to":"/ext/openId","required":true},{"from":"/ext/role/role_id","to":"/ext/roleId","required":true},{"from":"/ext/role/role_name","to":"/ext/roleName","required":true},{"from":"/ext/role/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/role/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/role/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/role/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/role/role_level","to":"/ext/roleLevel"},{"from":"/event_time_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/role/vip_level","to":"/ext/vipGrade"},{"from":"/ext/role/reincarnation_level","to":"/ext/roleTurnup"},{"from":"/ext/role/recharge_total_cent","to":"/ext/money"},{"from":"/ext/role/ip","to":"/ext/loginIp","omitEmpty":true},{"from":"/ext/family/family_id","to":"/ext/familyId"},{"from":"/ext/family/family_name","to":"/ext/familyName"},{"from":"/ext/login_at_ms","to":"/ext/loginTime","required":true},{"from":"/event_time_ms","to":"/ext/offlineTime","default":0}]' AS JSON),m.version=m.version+1
WHERE d.validation_mode<>'schema' AND d.event_scope='game' AND d.event_code='role_offline' AND p.code='fangzhou';
UPDATE sdk_platform_event_mapping m JOIN sdk_event_definition d ON d.id=m.definition_id JOIN sdk_event_platform p ON p.id=m.platform_id
SET m.mapping_config=CAST('[{"from":"/ext/role/open_id","to":"/ext/openId","required":true},{"from":"/ext/role/role_id","to":"/ext/roleId","required":true},{"from":"/ext/role/role_name","to":"/ext/roleName","required":true},{"from":"/ext/role/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/role/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/role/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/role/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/role/role_level","to":"/ext/roleLevel"},{"from":"/event_time_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/role/vip_level","to":"/ext/vipGrade"},{"from":"/ext/effective_value","to":"/ext/effectiveValue","default":1}]' AS JSON),m.version=m.version+1
WHERE d.validation_mode<>'schema' AND d.event_scope='game' AND d.event_code='role_create_effective' AND p.code='fangzhou';
UPDATE sdk_platform_event_mapping m JOIN sdk_event_definition d ON d.id=m.definition_id JOIN sdk_event_platform p ON p.id=m.platform_id
SET m.mapping_config=CAST('[{"from":"/ext/role/open_id","to":"/ext/openId","required":true},{"from":"/ext/role/role_id","to":"/ext/roleId","required":true},{"from":"/ext/role/role_name","to":"/ext/roleName","required":true},{"from":"/ext/role/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/role/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/role/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/role/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/role/role_level","to":"/ext/roleLevel","transform":"int64_to_string"},{"from":"/event_time_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/role/vip_level","to":"/ext/vipGrade","transform":"int64_to_string"},{"from":"/ext/active_value","to":"/ext/activeValue","transform":"int64_to_string","required":true},{"from":"/ext/family/family_id","to":"/ext/familyId"},{"from":"/ext/family/family_name","to":"/ext/familyName"}]' AS JSON),m.version=m.version+1
WHERE d.validation_mode<>'schema' AND d.event_scope='game' AND d.event_code='role_active' AND p.code='fangzhou';
UPDATE sdk_platform_event_mapping m JOIN sdk_event_definition d ON d.id=m.definition_id JOIN sdk_event_platform p ON p.id=m.platform_id
SET m.mapping_config=CAST('[{"from":"/ext/server_id","to":"/ext/server_id","required":true},{"from":"/ext/server_name","to":"/ext/server_name","required":true},{"from":"/ext/server_open_type","to":"/ext/server_open_type","default":2},{"from":"/event_time_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/event_time_ms","to":"/ext/event_time","transform":"int64_to_string","required":true}]' AS JSON),m.version=m.version+1
WHERE d.validation_mode<>'schema' AND d.event_scope='server' AND d.event_code='server_open' AND p.code='wanxin';
UPDATE sdk_platform_event_mapping m JOIN sdk_event_definition d ON d.id=m.definition_id JOIN sdk_event_platform p ON p.id=m.platform_id
SET m.mapping_config=CAST('[{"from":"/ext/sender/original_server_id","to":"/ext/areaId","required":true},{"from":"/ext/sender/original_server_name","to":"/ext/areaName","required":true},{"from":"/ext/sender/open_id","to":"/ext/openId","required":true},{"from":"/ext/sender/role_id","to":"/ext/roleId","required":true},{"from":"/ext/sender/role_name","to":"/ext/roleName","required":true},{"from":"/ext/sender/role_level","to":"/ext/roleLevel","required":true},{"from":"/ext/sender/vip_level","to":"/ext/vipGrade","required":true},{"from":"/ext/content","to":"/ext/chatContent","required":true},{"from":"/event_time_ms","to":"/ext/chatTime","required":true},{"from":"/event_time_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/sender/profession_id","to":"/ext/professionId","omitEmpty":true},{"from":"/ext/sender/profession_name","to":"/ext/professionName","omitEmpty":true},{"from":"/ext/sender/ip","to":"/ext/sendIp","omitEmpty":true},{"from":"/ext/sender/recharge_total_cent","to":"/ext/totalAmount"},{"from":"/ext/chat_type","to":"/ext/chatType","required":true,"transform":"enum_mapping","values":{"cross_server":"1","local":"2","family":"3","private":"4"}},{"from":"/ext/family/family_id","to":"/ext/familyID","required":true,"when":{"path":"/ext/chat_type","equals":"family"}},{"from":"/ext/family/family_name","to":"/ext/familyName","required":true,"when":{"path":"/ext/chat_type","equals":"family"}},{"from":"/ext/recipient/open_id","to":"/ext/recOpenId","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/original_server_id","to":"/ext/recAreaId","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/original_server_name","to":"/ext/recAreaName","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/role_id","to":"/ext/recRoleId","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/role_name","to":"/ext/recRoleName","required":true,"when":{"path":"/ext/chat_type","equals":"private"}}]' AS JSON),m.version=m.version+1
WHERE d.validation_mode<>'schema' AND d.event_scope='game' AND d.event_code='role_chat' AND p.code='fangzhou';
UPDATE sdk_platform_event_mapping m JOIN sdk_event_definition d ON d.id=m.definition_id JOIN sdk_event_platform p ON p.id=m.platform_id
SET m.mapping_config=CAST('[{"from":"/ext/sender/original_server_id","to":"/ext/server_id","required":true},{"from":"/ext/sender/original_server_name","to":"/ext/server_name","required":true},{"from":"/ext/sender/open_id","to":"/ext/channel_user_id","required":true},{"from":"/ext/sender/role_id","to":"/ext/role_id","required":true},{"from":"/ext/sender/role_name","to":"/ext/role_name","required":true},{"from":"/ext/sender/role_level","to":"/ext/role_level","required":true},{"from":"/ext/sender/vip_level","to":"/ext/vip_level","required":true},{"from":"/ext/content","to":"/ext/contents","required":true},{"from":"/event_time_ms","to":"/ext/chat_at","transform":"unix_ms_to_sec","required":true},{"from":"/event_time_ms","to":"/ext/timestamp","transform":"unix_ms_to_sec","required":true},{"from":"/ext/sender/ip","to":"/ext/user_ip","omitEmpty":true},{"from":"/ext/sender/recharge_total_cent","to":"/ext/money","transform":"cents_to_yuan_string"},{"from":"/ext/chat_type","to":"/ext/chat_type","required":true,"transform":"enum_mapping","values":{"private":1,"local":2,"cross_server":10}},{"from":"/ext/recipient/original_server_id","to":"/ext/chat/server_id","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/open_id","to":"/ext/chat/channel_user_id","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/role_id","to":"/ext/chat/role_id","required":true,"when":{"path":"/ext/chat_type","equals":"private"}},{"from":"/ext/recipient/role_name","to":"/ext/chat/role_name","required":true,"when":{"path":"/ext/chat_type","equals":"private"}}]' AS JSON),m.version=m.version+1
WHERE d.validation_mode<>'schema' AND d.event_scope='game' AND d.event_code='role_chat' AND p.code='wanxin';
UPDATE sdk_event_definition SET validation_mode='schema',ext_schema=CAST('{"type":"object","additionalProperties":false,"properties":{"role":{"type":"object","additionalProperties":false,"properties":{"open_id":{"type":"string","x-non-blank":true},"role_id":{"type":"string","x-non-blank":true},"role_name":{"type":"string","x-non-blank":true},"original_server_id":{"type":"string","x-non-blank":true},"original_server_name":{"type":"string","x-non-blank":true},"role_level":{"type":"integer","minimum":0},"vip_level":{"type":"integer","minimum":0},"profession_id":{"type":"string"},"profession_name":{"type":"string"},"reincarnation_level":{"type":"integer","minimum":0},"recharge_total_cent":{"type":"integer","minimum":0},"ip":{"type":"string"},"current_server_id":{"type":"string"},"current_server_name":{"type":"string"}},"required":["open_id","role_id","role_name","original_server_id","original_server_name"]},"family":{"type":"object","additionalProperties":false,"properties":{"family_id":{"type":"string","x-non-blank":true},"family_name":{"type":"string","x-non-blank":true}},"required":["family_id","family_name"]}},"required":["role"]}' AS JSON)
WHERE validation_mode<>'schema' AND event_scope='game' AND event_code='role_login';
UPDATE sdk_event_definition SET validation_mode='schema',ext_schema=CAST('{"type":"object","additionalProperties":false,"properties":{"role":{"type":"object","additionalProperties":false,"properties":{"open_id":{"type":"string","x-non-blank":true},"role_id":{"type":"string","x-non-blank":true},"role_name":{"type":"string","x-non-blank":true},"original_server_id":{"type":"string","x-non-blank":true},"original_server_name":{"type":"string","x-non-blank":true},"role_level":{"type":"integer","minimum":0},"vip_level":{"type":"integer","minimum":0},"profession_id":{"type":"string"},"profession_name":{"type":"string"},"reincarnation_level":{"type":"integer","minimum":0},"recharge_total_cent":{"type":"integer","minimum":0},"ip":{"type":"string"},"current_server_id":{"type":"string"},"current_server_name":{"type":"string"}},"required":["open_id","role_id","role_name","original_server_id","original_server_name"]},"os":{"type":"string"},"device_brand":{"type":"string"}},"required":["role"]}' AS JSON)
WHERE validation_mode<>'schema' AND event_scope='game' AND event_code='role_create';
UPDATE sdk_event_definition SET validation_mode='schema',ext_schema=CAST('{"type":"object","additionalProperties":false,"properties":{"role":{"type":"object","additionalProperties":false,"properties":{"open_id":{"type":"string","x-non-blank":true},"role_id":{"type":"string","x-non-blank":true},"role_name":{"type":"string","x-non-blank":true},"original_server_id":{"type":"string","x-non-blank":true},"original_server_name":{"type":"string","x-non-blank":true},"role_level":{"type":"integer","minimum":0},"vip_level":{"type":"integer","minimum":0},"profession_id":{"type":"string"},"profession_name":{"type":"string"},"reincarnation_level":{"type":"integer","minimum":0},"recharge_total_cent":{"type":"integer","minimum":0},"ip":{"type":"string"},"current_server_id":{"type":"string"},"current_server_name":{"type":"string"}},"required":["open_id","role_id","role_name","original_server_id","original_server_name"]},"family":{"type":"object","additionalProperties":false,"properties":{"family_id":{"type":"string","x-non-blank":true},"family_name":{"type":"string","x-non-blank":true}},"required":["family_id","family_name"]},"login_at_ms":{"type":"integer","minimum":1,"x-max-event-time":true}},"required":["role","login_at_ms"]}' AS JSON)
WHERE validation_mode<>'schema' AND event_scope='game' AND event_code='role_offline';
UPDATE sdk_event_definition SET validation_mode='schema',ext_schema=CAST('{"type":"object","additionalProperties":false,"properties":{"role":{"type":"object","additionalProperties":false,"properties":{"open_id":{"type":"string","x-non-blank":true},"role_id":{"type":"string","x-non-blank":true},"role_name":{"type":"string","x-non-blank":true},"original_server_id":{"type":"string","x-non-blank":true},"original_server_name":{"type":"string","x-non-blank":true},"role_level":{"type":"integer","minimum":0},"vip_level":{"type":"integer","minimum":0},"profession_id":{"type":"string"},"profession_name":{"type":"string"},"reincarnation_level":{"type":"integer","minimum":0},"recharge_total_cent":{"type":"integer","minimum":0},"ip":{"type":"string"},"current_server_id":{"type":"string"},"current_server_name":{"type":"string"}},"required":["open_id","role_id","role_name","original_server_id","original_server_name"]},"effective_value":{"type":"integer","minimum":0}},"required":["role"]}' AS JSON)
WHERE validation_mode<>'schema' AND event_scope='game' AND event_code='role_create_effective';
UPDATE sdk_event_definition SET validation_mode='schema',ext_schema=CAST('{"type":"object","additionalProperties":false,"properties":{"role":{"type":"object","additionalProperties":false,"properties":{"open_id":{"type":"string","x-non-blank":true},"role_id":{"type":"string","x-non-blank":true},"role_name":{"type":"string","x-non-blank":true},"original_server_id":{"type":"string","x-non-blank":true},"original_server_name":{"type":"string","x-non-blank":true},"role_level":{"type":"integer","minimum":0},"vip_level":{"type":"integer","minimum":0},"profession_id":{"type":"string"},"profession_name":{"type":"string"},"reincarnation_level":{"type":"integer","minimum":0},"recharge_total_cent":{"type":"integer","minimum":0},"ip":{"type":"string"},"current_server_id":{"type":"string"},"current_server_name":{"type":"string"}},"required":["open_id","role_id","role_name","original_server_id","original_server_name"]},"family":{"type":"object","additionalProperties":false,"properties":{"family_id":{"type":"string","x-non-blank":true},"family_name":{"type":"string","x-non-blank":true}},"required":["family_id","family_name"]},"active_value":{"type":"integer","minimum":0}},"required":["role","active_value"]}' AS JSON)
WHERE validation_mode<>'schema' AND event_scope='game' AND event_code='role_active';
UPDATE sdk_event_definition SET validation_mode='schema',ext_schema=CAST('{"type":"object","additionalProperties":false,"properties":{"chat_type":{"type":"string","enum":["private","family","local","cross_server"]},"content":{"type":"string","x-non-blank":true},"sender":{"type":"object","additionalProperties":false,"properties":{"open_id":{"type":"string","x-non-blank":true},"role_id":{"type":"string","x-non-blank":true},"role_name":{"type":"string","x-non-blank":true},"original_server_id":{"type":"string","x-non-blank":true},"original_server_name":{"type":"string","x-non-blank":true},"role_level":{"type":"integer","minimum":0},"vip_level":{"type":"integer","minimum":0},"profession_id":{"type":"string"},"profession_name":{"type":"string"},"reincarnation_level":{"type":"integer","minimum":0},"recharge_total_cent":{"type":"integer","minimum":0},"ip":{"type":"string"},"current_server_id":{"type":"string"},"current_server_name":{"type":"string"}},"required":["open_id","role_id","role_name","original_server_id","original_server_name","role_level","vip_level"]},"recipient":{"type":"object","additionalProperties":false,"properties":{"open_id":{"type":"string","x-non-blank":true},"role_id":{"type":"string","x-non-blank":true},"role_name":{"type":"string","x-non-blank":true},"original_server_id":{"type":"string","x-non-blank":true},"original_server_name":{"type":"string","x-non-blank":true},"role_level":{"type":"integer","minimum":0},"vip_level":{"type":"integer","minimum":0},"profession_id":{"type":"string"},"profession_name":{"type":"string"},"reincarnation_level":{"type":"integer","minimum":0},"recharge_total_cent":{"type":"integer","minimum":0},"ip":{"type":"string"},"current_server_id":{"type":"string"},"current_server_name":{"type":"string"}},"required":["open_id","role_id","role_name","original_server_id","original_server_name"]},"family":{"type":"object","additionalProperties":false,"properties":{"family_id":{"type":"string","x-non-blank":true},"family_name":{"type":"string","x-non-blank":true}},"required":["family_id","family_name"]},"message_id":{"type":"string"}},"required":["chat_type","content","sender"],"x-conditions":[{"when":{"path":"/chat_type","equals":"private"},"required":["recipient"],"forbidden":["family"]},{"when":{"path":"/chat_type","equals":"family"},"required":["family"],"forbidden":["recipient"]},{"when":{"path":"/chat_type","equals":"local"},"forbidden":["recipient","family"]},{"when":{"path":"/chat_type","equals":"cross_server"},"forbidden":["recipient","family"]}]}' AS JSON)
WHERE validation_mode<>'schema' AND event_scope='game' AND event_code='role_chat';
UPDATE sdk_event_definition SET validation_mode='schema',ext_schema=CAST('{"type":"object","additionalProperties":false,"properties":{"server_id":{"type":"string","minLength":1,"maxLength":128,"x-trimmed":true},"server_name":{"type":"string","minLength":1,"maxLength":256,"x-trimmed":true},"server_open_type":{"type":"integer","enum":[1,2]}},"required":["server_id","server_name"]}' AS JSON)
WHERE validation_mode<>'schema' AND event_scope='server' AND event_code='server_open';
COMMIT;
DROP TEMPORARY TABLE sdk_event_schema_migration_guard;

CREATE TABLE sdk_event_archive (
 id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT '归档记录ID',
 channel_app_id BIGINT NOT NULL,
 event_type VARCHAR(128) NOT NULL,
 env VARCHAR(8) NOT NULL,
 data JSON NOT NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 PRIMARY KEY (id),
 KEY idx_app_env_time (channel_app_id, env, created_at),
 KEY idx_app_event_time (channel_app_id, env, event_type, created_at),
 CONSTRAINT chk_archive_env CHECK (env IN ('test','prod'))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE sdk_chat_message (
 id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT '归档记录ID（复用事件ID保幂等）',
 channel_app_id BIGINT NOT NULL COMMENT '渠道应用ID',
 env VARCHAR(8) NOT NULL COMMENT '环境：prod/test',
 event_time_ms BIGINT NOT NULL COMMENT '游戏内聊天时间(Unix ms)',
 chat_type VARCHAR(32) NOT NULL COMMENT '频道：private/family/local/cross_server',
 content TEXT NOT NULL COMMENT '聊天内容',
 message_id VARCHAR(128) NULL COMMENT '游戏消息ID',
 sender_open_id VARCHAR(128) NOT NULL COMMENT '发送者openId',
 sender_role_id VARCHAR(128) NOT NULL COMMENT '发送者角色ID',
 sender_role_name VARCHAR(128) NOT NULL COMMENT '发送者角色名',
 sender_server_id VARCHAR(128) NOT NULL COMMENT '发送者原始区服ID',
 sender_server_num BIGINT NULL COMMENT '发送者区服数值(纯数字时解析，用于大于/小于区间筛选)',
 sender_server_name VARCHAR(128) NOT NULL COMMENT '发送者原始区服名',
 sender_role_level BIGINT NOT NULL DEFAULT 0 COMMENT '发送者等级',
 sender_vip_level BIGINT NOT NULL DEFAULT 0 COMMENT '发送者VIP等级',
 sender_recharge_cent BIGINT NULL COMMENT '发送者累充(分)',
 sender_ip VARCHAR(64) NULL COMMENT '发送者IP',
 recipient_open_id VARCHAR(128) NULL COMMENT '私聊接收者openId',
 recipient_role_id VARCHAR(128) NULL COMMENT '私聊接收者角色ID',
 recipient_role_name VARCHAR(128) NULL COMMENT '私聊接收者角色名',
 recipient_server_id VARCHAR(128) NULL COMMENT '私聊接收者区服ID',
 recipient_server_name VARCHAR(128) NULL COMMENT '私聊接收者区服名',
 family_id VARCHAR(128) NULL COMMENT '帮派ID',
 family_name VARCHAR(128) NULL COMMENT '帮派名',
 raw_data JSON NOT NULL COMMENT '原始游戏请求JSON（用于详情抽屉，保留全部扩展字段）',
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) COMMENT '入库时间(UTC)',
 PRIMARY KEY (id),
 KEY idx_app_env_time (channel_app_id, env, event_time_ms, id),
 KEY idx_env_time (env, event_time_ms, id),
 KEY idx_env_created (env, created_at, id),
 KEY idx_env_sender_role (env, sender_role_id, event_time_ms),
 KEY idx_env_sender_open (env, sender_open_id, event_time_ms),
 KEY idx_env_sender_ip (env, sender_ip, event_time_ms),
 KEY idx_env_sender_name (env, sender_role_name, event_time_ms),
 KEY idx_env_server_num (env, sender_server_num, event_time_ms),
 KEY idx_env_recipient_role (env, recipient_role_id, event_time_ms),
 KEY idx_env_recipient_open (env, recipient_open_id, event_time_ms),
 CONSTRAINT chk_chat_env CHECK (env IN ('test','prod'))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- 新建渠道包默认保存事件
UPDATE sdk_event_definition SET default_archive=1
WHERE event_scope='game' AND event_code IN ('role_create','role_login','role_offline','role_chat');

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

-- V0040: 新增角色升级事件（role_level_up），默认仅归档不转发渠道。
-- 依赖 V0030（Schema 校验）与 V0032（default_archive）。
START TRANSACTION;
INSERT INTO sdk_event_definition
 (event_scope,event_code,event_name,aliases,validation_mode,ext_schema,enabled,default_archive)
VALUES ('game','role_level_up','角色升级','[]','schema','{"type":"object","additionalProperties":false,"properties":{"role":{"type":"object","additionalProperties":false,"properties":{"open_id":{"type":"string","x-non-blank":true},"role_id":{"type":"string","x-non-blank":true},"role_name":{"type":"string","x-non-blank":true},"original_server_id":{"type":"string","x-non-blank":true},"original_server_name":{"type":"string","x-non-blank":true},"role_level":{"type":"integer","minimum":0},"vip_level":{"type":"integer","minimum":0},"profession_id":{"type":"string"},"profession_name":{"type":"string"},"reincarnation_level":{"type":"integer","minimum":0},"recharge_total_cent":{"type":"integer","minimum":0},"ip":{"type":"string"},"current_server_id":{"type":"string"},"current_server_name":{"type":"string"}},"required":["open_id","role_id","role_name","original_server_id","original_server_name","role_level"]},"previous_level":{"type":"integer","minimum":0}},"required":["role"]}',1,1)
ON DUPLICATE KEY UPDATE id=id;
COMMIT;

-- V0042: 新增角色关卡通过事件（role_stage_pass），默认仅归档不转发渠道。
-- 依赖 V0030（Schema 校验）与 V0032（default_archive）。
START TRANSACTION;
INSERT INTO sdk_event_definition
 (event_scope,event_code,event_name,aliases,validation_mode,ext_schema,enabled,default_archive)
VALUES ('game','role_stage_pass','角色关卡通过','[]','schema','{"type":"object","additionalProperties":false,"properties":{"role":{"type":"object","additionalProperties":false,"properties":{"open_id":{"type":"string","x-non-blank":true},"role_id":{"type":"string","x-non-blank":true},"role_name":{"type":"string","x-non-blank":true},"original_server_id":{"type":"string","x-non-blank":true},"original_server_name":{"type":"string","x-non-blank":true},"role_level":{"type":"integer","minimum":0},"vip_level":{"type":"integer","minimum":0},"profession_id":{"type":"string"},"profession_name":{"type":"string"},"reincarnation_level":{"type":"integer","minimum":0},"recharge_total_cent":{"type":"integer","minimum":0},"ip":{"type":"string"},"current_server_id":{"type":"string"},"current_server_name":{"type":"string"}},"required":["open_id","role_id","role_name","original_server_id","original_server_name"]},"stage_id":{"type":"string","x-non-blank":true},"stage_name":{"type":"string","x-non-blank":true},"previous_stage_id":{"type":"string","x-non-blank":true}},"required":["role","stage_id"]}',1,1)
ON DUPLICATE KEY UPDATE id=id;
COMMIT;

-- V0046: 运营分析工作区持久化表（钉选看板卡片 & AI 分析对话历史）
-- 仅在启用独立工作区持久化时使用；未执行时核心看板与 AI 对话仍可正常运行。

CREATE TABLE IF NOT EXISTS analytics_pinned_card (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT COMMENT '卡片主键',
    owner_subject VARCHAR(128) COLLATE utf8mb4_bin NOT NULL COMMENT '所属主体标识',
    game_id BIGINT NOT NULL COMMENT '所属游戏 ID',
    title VARCHAR(200) NOT NULL COMMENT '卡片标题',
    description VARCHAR(500) NOT NULL DEFAULT '' COMMENT '说明备注',
    source_type VARCHAR(32) COLLATE utf8mb4_bin NOT NULL COMMENT 'standard_api 或 semantic_sql',
    tool_name VARCHAR(64) COLLATE utf8mb4_bin NOT NULL COMMENT '工具名',
    query_payload LONGTEXT NOT NULL COMMENT 'JSON：sql / params / chart_spec',
    created_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    PRIMARY KEY (id),
    KEY idx_owner_game (owner_subject, game_id, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='运营分析钉选看板卡片';

CREATE TABLE IF NOT EXISTS analytics_ai_session (
    id VARCHAR(64) COLLATE utf8mb4_bin NOT NULL COMMENT '会话 ID',
    owner_subject VARCHAR(128) COLLATE utf8mb4_bin NOT NULL COMMENT '所属主体标识',
    game_id BIGINT NOT NULL COMMENT '所属游戏 ID',
    title VARCHAR(200) NOT NULL COMMENT '会话标题',
    context_json TEXT NOT NULL COMMENT 'JSON：默认筛选上下文',
    messages_json MEDIUMTEXT NOT NULL COMMENT 'JSON：对话消息与证据快照',
    created_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    PRIMARY KEY (id),
    KEY idx_session_owner_game (owner_subject, game_id, updated_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='运营分析 AI 对话历史';

