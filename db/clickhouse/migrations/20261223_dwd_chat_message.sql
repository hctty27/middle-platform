-- 增量迁移：新增结构化聊天明细表 ops_analytics.dwd_chat_message（不含 raw_data）。
-- 隐私隔离：不授予 analytics_ro 对本表的查询权限，也不加入 v_* 只读视图。

CREATE TABLE IF NOT EXISTS ops_analytics.dwd_chat_message
(
    id FixedString(32),
    game_id Int64,
    channel_app_id Int64,
    env LowCardinality(String),
    event_time DateTime64(3, 'Asia/Shanghai'),
    chat_type LowCardinality(String),
    content String,
    message_id Nullable(String),
    sender_open_id String,
    sender_role_id String,
    sender_role_name String,
    sender_server_id String,
    sender_server_num Nullable(Int64),
    sender_server_name String,
    sender_role_level Int64,
    sender_vip_level Int64,
    sender_recharge_cent Nullable(Int64),
    sender_ip Nullable(String),
    recipient_open_id Nullable(String),
    recipient_role_id Nullable(String),
    recipient_role_name Nullable(String),
    recipient_server_id Nullable(String),
    recipient_server_name Nullable(String),
    family_id Nullable(String),
    family_name Nullable(String),
    ingested_at DateTime64(3, 'Asia/Shanghai')
)
ENGINE = ReplacingMergeTree(ingested_at)
PARTITION BY toYYYYMM(event_time)
ORDER BY (game_id, env, channel_app_id, event_time, id);
