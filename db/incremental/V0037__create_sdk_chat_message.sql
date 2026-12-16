-- V0037: 在可写 config_center 权威库手工执行；不要在 config_access 执行。
-- 聊天事件（role_chat）专用表，由 sdk-event-worker 分流直写并支持多维度运营监控查询。
CREATE TABLE IF NOT EXISTS sdk_chat_message (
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
