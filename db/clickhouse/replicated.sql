CREATE DATABASE IF NOT EXISTS sdk_analytics;

CREATE TABLE sdk_analytics.sdk_event_archive
(
    id FixedString(32),
    channel_app_id Int64,
    env LowCardinality(String),
    event_type LowCardinality(String),
    open_id String DEFAULT '',
    role_id String DEFAULT '',
    role_name String DEFAULT '',
    server_id String DEFAULT '',
    server_name String DEFAULT '',
    role_level Nullable(Int32),
    vip_level Nullable(Int32),
    data String CODEC(ZSTD(3)),
    event_time DateTime64(3, 'Asia/Shanghai'),
    created_at DateTime64(3, 'Asia/Shanghai')
)
ENGINE = ReplicatedReplacingMergeTree('/clickhouse/tables/{shard}/sdk_analytics/{table}', '{replica}')
PARTITION BY toYYYYMM(event_time)
ORDER BY (channel_app_id, env, event_type, event_time, id);

CREATE TABLE sdk_analytics.sdk_chat_message
(
    id FixedString(32),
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
    raw_data String CODEC(ZSTD(3)),
    created_at DateTime64(3, 'Asia/Shanghai')
)
ENGINE = ReplicatedReplacingMergeTree('/clickhouse/tables/{shard}/sdk_analytics/{table}', '{replica}')
PARTITION BY toYYYYMM(event_time)
ORDER BY (channel_app_id, env, event_time, id);
