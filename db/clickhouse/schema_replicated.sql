-- 目标数据库：ops_analytics（自建复制集群模板，需提前配置 Keeper 及 {shard}/{replica} 宏）。
-- 适配 ClickHouse 26.8；与 sdk_analytics.sdk_event_archive 完全解耦。
-- 包含 5 张明细事实表 + 4 张物化汇总底表 + 4 个增量物化视图。
-- 全部时间字段统一使用 Asia/Shanghai 时区。

CREATE DATABASE IF NOT EXISTS ops_analytics;

-- ============================================================
-- 一、明细事实层（5 张）
-- ============================================================

CREATE TABLE IF NOT EXISTS ops_analytics.dwd_role_event
(
    event_id FixedString(32),
    game_id Int64,
    channel_app_id Int64,
    env LowCardinality(String),
    event_type LowCardinality(String),
    event_time DateTime64(3, 'Asia/Shanghai'),
    open_id String DEFAULT '',
    role_id String DEFAULT '',
    role_name String DEFAULT '',
    original_server_id String DEFAULT '',
    original_server_name String DEFAULT '',
    current_server_id String DEFAULT '',
    current_server_name String DEFAULT '',
    role_level Int32 DEFAULT 0,
    previous_level Int32 DEFAULT 0,
    vip_level Int32 DEFAULT 0,
    reincarnation_level Int32 DEFAULT 0,
    recharge_total_cent Int64 DEFAULT 0,
    profession_id String DEFAULT '',
    profession_name String DEFAULT '',
    stage_id String DEFAULT '',
    previous_stage_id String DEFAULT '',
    stage_num Int64 DEFAULT 0,
    online_duration_sec UInt32 DEFAULT 0,
    active_value Int64 DEFAULT 0,
    effective_value Int64 DEFAULT 0,
    os LowCardinality(String) DEFAULT '',
    device_brand String DEFAULT '',
    ip String DEFAULT '',
    ingested_at DateTime64(3, 'Asia/Shanghai')
)
ENGINE = ReplicatedReplacingMergeTree('/clickhouse/tables/{shard}/ops_analytics/{table}', '{replica}', ingested_at)
PARTITION BY toYYYYMM(event_time)
ORDER BY (game_id, env, event_type, toDate(event_time), channel_app_id, original_server_id, open_id, role_id, event_time, event_id);

CREATE TABLE IF NOT EXISTS ops_analytics.dwd_server_online
(
    game_id Int64,
    region_id Int64,
    server_group_id Int64,
    env LowCardinality(String),
    server_id String,
    server_name String DEFAULT '',
    stat_time_5m DateTime('Asia/Shanghai'),
    event_time DateTime64(3, 'Asia/Shanghai'),
    online_count UInt32 DEFAULT 0,
    ios_online_count UInt32 DEFAULT 0,
    android_online_count UInt32 DEFAULT 0,
    pc_online_count UInt32 DEFAULT 0,
    h5_online_count UInt32 DEFAULT 0,
    other_online_count UInt32 DEFAULT 0,
    ingested_at DateTime64(3, 'Asia/Shanghai')
)
ENGINE = ReplicatedReplacingMergeTree('/clickhouse/tables/{shard}/ops_analytics/{table}', '{replica}', ingested_at)
PARTITION BY toYYYYMM(stat_time_5m)
ORDER BY (game_id, env, region_id, server_group_id, server_id, stat_time_5m);

CREATE TABLE IF NOT EXISTS ops_analytics.dwd_server_open
(
    game_id Int64,
    region_id Int64,
    server_group_id Int64,
    env LowCardinality(String),
    server_id String,
    server_name String DEFAULT '',
    server_open_type UInt8 DEFAULT 0,
    open_time DateTime64(3, 'Asia/Shanghai'),
    ingested_at DateTime64(3, 'Asia/Shanghai')
)
ENGINE = ReplicatedReplacingMergeTree('/clickhouse/tables/{shard}/ops_analytics/{table}', '{replica}', ingested_at)
ORDER BY (game_id, env, region_id, server_group_id, server_id);

CREATE TABLE IF NOT EXISTS ops_analytics.dwd_game_order
(
    order_id UInt64,
    game_id Int64,
    channel_app_id Int64 DEFAULT 0,
    appid String,
    env LowCardinality(String),
    game_order_id String,
    platform_order_no String DEFAULT '',
    open_id String DEFAULT '',
    role_id String DEFAULT '',
    original_server_id String DEFAULT '',
    current_server_id String DEFAULT '',
    product_id String DEFAULT '',
    product_name String DEFAULT '',
    amount_cent UInt64,
    paid_amount_cent UInt64 DEFAULT 0,
    currency LowCardinality(String) DEFAULT 'CNY',
    payment_status UInt8 DEFAULT 0,
    notify_status UInt8 DEFAULT 0,
    created_at DateTime('Asia/Shanghai'),
    paid_at Nullable(DateTime('Asia/Shanghai')),
    updated_at DateTime('Asia/Shanghai')
)
ENGINE = ReplicatedReplacingMergeTree('/clickhouse/tables/{shard}/ops_analytics/{table}', '{replica}', updated_at)
PARTITION BY toYYYYMM(created_at)
ORDER BY (game_id, env, order_id);

-- 5. 结构化聊天明细（替代旧 sdk_chat_message；不含 raw_data；不加入 analytics_ro 只读视图）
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
ENGINE = ReplicatedReplacingMergeTree('/clickhouse/tables/{shard}/ops_analytics/{table}', '{replica}', ingested_at)
PARTITION BY toYYYYMM(event_time)
ORDER BY (game_id, env, channel_app_id, event_time, id);

-- ============================================================
-- 二、物化汇总底表（4 张 + 4 个增量 MV）
-- ============================================================

CREATE TABLE IF NOT EXISTS ops_analytics.dim_user_first_seen
(
    game_id Int64,
    env LowCardinality(String),
    open_id String,
    first_reg_time SimpleAggregateFunction(min, DateTime64(3, 'Asia/Shanghai')),
    first_channel_app_id AggregateFunction(argMin, Int64, DateTime64(3, 'Asia/Shanghai')),
    first_server_id AggregateFunction(argMin, String, DateTime64(3, 'Asia/Shanghai')),
    first_role_id AggregateFunction(argMin, String, DateTime64(3, 'Asia/Shanghai')),
    first_os AggregateFunction(argMin, String, DateTime64(3, 'Asia/Shanghai'))
)
ENGINE = ReplicatedAggregatingMergeTree('/clickhouse/tables/{shard}/ops_analytics/{table}', '{replica}')
ORDER BY (game_id, env, open_id);

CREATE MATERIALIZED VIEW IF NOT EXISTS ops_analytics.mv_user_first_seen
TO ops_analytics.dim_user_first_seen
AS
SELECT
    game_id,
    env,
    open_id,
    min(event_time) AS first_reg_time,
    argMinState(channel_app_id, event_time) AS first_channel_app_id,
    argMinState(original_server_id, event_time) AS first_server_id,
    argMinState(role_id, event_time) AS first_role_id,
    argMinState(toString(os), event_time) AS first_os
FROM ops_analytics.dwd_role_event
WHERE event_type = 'role_create' AND open_id != ''
GROUP BY game_id, env, open_id;

CREATE TABLE IF NOT EXISTS ops_analytics.dim_user_first_pay
(
    game_id Int64,
    env LowCardinality(String),
    open_id String,
    first_pay_time SimpleAggregateFunction(min, DateTime('Asia/Shanghai')),
    first_pay_amount_cent AggregateFunction(argMin, UInt64, DateTime('Asia/Shanghai')),
    first_pay_channel_app_id AggregateFunction(argMin, Int64, DateTime('Asia/Shanghai')),
    first_pay_server_id AggregateFunction(argMin, String, DateTime('Asia/Shanghai'))
)
ENGINE = ReplicatedAggregatingMergeTree('/clickhouse/tables/{shard}/ops_analytics/{table}', '{replica}')
ORDER BY (game_id, env, open_id);

CREATE MATERIALIZED VIEW IF NOT EXISTS ops_analytics.mv_user_first_pay
TO ops_analytics.dim_user_first_pay
AS
SELECT
    game_id,
    env,
    open_id,
    min(assumeNotNull(paid_at)) AS first_pay_time,
    argMinState(if(paid_amount_cent > 0, paid_amount_cent, amount_cent), assumeNotNull(paid_at)) AS first_pay_amount_cent,
    argMinState(channel_app_id, assumeNotNull(paid_at)) AS first_pay_channel_app_id,
    argMinState(original_server_id, assumeNotNull(paid_at)) AS first_pay_server_id
FROM ops_analytics.dwd_game_order
WHERE payment_status = 1 AND paid_at IS NOT NULL AND open_id != ''
GROUP BY game_id, env, open_id;

CREATE TABLE IF NOT EXISTS ops_analytics.dim_role_profile
(
    game_id Int64,
    env LowCardinality(String),
    role_id String,
    open_id AggregateFunction(argMax, String, DateTime64(3, 'Asia/Shanghai')),
    channel_app_id AggregateFunction(argMax, Int64, DateTime64(3, 'Asia/Shanghai')),
    original_server_id AggregateFunction(argMax, String, DateTime64(3, 'Asia/Shanghai')),
    current_server_id AggregateFunction(argMaxIf, String, DateTime64(3, 'Asia/Shanghai'), UInt8),
    role_name AggregateFunction(argMaxIf, String, DateTime64(3, 'Asia/Shanghai'), UInt8),
    profession_id AggregateFunction(argMaxIf, String, DateTime64(3, 'Asia/Shanghai'), UInt8),
    last_stage_id AggregateFunction(argMaxIf, String, DateTime64(3, 'Asia/Shanghai'), UInt8),
    created_at SimpleAggregateFunction(min, DateTime64(3, 'Asia/Shanghai')),
    last_active_at SimpleAggregateFunction(max, DateTime64(3, 'Asia/Shanghai')),
    max_role_level SimpleAggregateFunction(max, Int32),
    max_vip_level SimpleAggregateFunction(max, Int32),
    max_stage_num SimpleAggregateFunction(max, Int64),
    max_recharge_total_cent SimpleAggregateFunction(max, Int64)
)
ENGINE = ReplicatedAggregatingMergeTree('/clickhouse/tables/{shard}/ops_analytics/{table}', '{replica}')
ORDER BY (game_id, env, role_id);

CREATE MATERIALIZED VIEW IF NOT EXISTS ops_analytics.mv_role_profile
TO ops_analytics.dim_role_profile
AS
SELECT
    game_id,
    env,
    role_id,
    argMaxState(open_id, event_time) AS open_id,
    argMaxState(channel_app_id, event_time) AS channel_app_id,
    argMaxState(original_server_id, event_time) AS original_server_id,
    argMaxIfState(current_server_id, event_time, toUInt8(current_server_id != '')) AS current_server_id,
    argMaxIfState(role_name, event_time, toUInt8(role_name != '')) AS role_name,
    argMaxIfState(profession_id, event_time, toUInt8(profession_id != '')) AS profession_id,
    argMaxIfState(stage_id, event_time, toUInt8(stage_id != '')) AS last_stage_id,
    min(event_time) AS created_at,
    max(event_time) AS last_active_at,
    max(role_level) AS max_role_level,
    max(vip_level) AS max_vip_level,
    max(stage_num) AS max_stage_num,
    max(recharge_total_cent) AS max_recharge_total_cent
FROM ops_analytics.dwd_role_event
WHERE role_id != ''
GROUP BY game_id, env, role_id;

CREATE TABLE IF NOT EXISTS ops_analytics.dwd_user_daily_activity
(
    game_id Int64,
    env LowCardinality(String),
    stat_date Date,
    channel_app_id Int64,
    original_server_id String,
    open_id String,
    has_create SimpleAggregateFunction(max, UInt8),
    has_effective_create SimpleAggregateFunction(max, UInt8),
    has_login SimpleAggregateFunction(max, UInt8),
    has_active SimpleAggregateFunction(max, UInt8),
    login_count SimpleAggregateFunction(sum, UInt64),
    online_duration_sec SimpleAggregateFunction(sum, UInt64),
    max_role_level SimpleAggregateFunction(max, Int32),
    max_stage_num SimpleAggregateFunction(max, Int64),
    role_ids AggregateFunction(uniq, String)
)
ENGINE = ReplicatedAggregatingMergeTree('/clickhouse/tables/{shard}/ops_analytics/{table}', '{replica}')
PARTITION BY toYYYYMM(stat_date)
ORDER BY (game_id, env, stat_date, channel_app_id, original_server_id, open_id);

CREATE MATERIALIZED VIEW IF NOT EXISTS ops_analytics.mv_user_daily_activity
TO ops_analytics.dwd_user_daily_activity
AS
SELECT
    game_id,
    env,
    toDate(event_time) AS stat_date,
    channel_app_id,
    original_server_id,
    open_id,
    max(toUInt8(event_type = 'role_create')) AS has_create,
    max(toUInt8(event_type = 'role_create_effective')) AS has_effective_create,
    max(toUInt8(event_type = 'role_login')) AS has_login,
    max(toUInt8(event_type = 'role_active')) AS has_active,
    sum(toUInt64(event_type = 'role_login')) AS login_count,
    sum(toUInt64(online_duration_sec)) AS online_duration_sec,
    max(role_level) AS max_role_level,
    max(stage_num) AS max_stage_num,
    uniqState(role_id) AS role_ids
FROM ops_analytics.dwd_role_event
WHERE open_id != ''
GROUP BY game_id, env, stat_date, channel_app_id, original_server_id, open_id;

-- ============================================================
-- 三、语义只读视图（4 张，供内置 AI 与明细底表导出复用）
-- 均为单源无跨表 JOIN，确保 WHERE game_id = ... 下推到排序键。
-- ============================================================

-- 1. 角色宽表视图
CREATE OR REPLACE VIEW ops_analytics.v_roles
DEFINER = CURRENT_USER SQL SECURITY DEFINER
AS
SELECT
    game_id,
    env,
    role_id,
    argMaxMerge(open_id) AS open_id,
    argMaxMerge(channel_app_id) AS channel_app_id,
    argMaxMerge(original_server_id) AS original_server_id,
    argMaxIfMerge(current_server_id) AS current_server_id,
    argMaxIfMerge(role_name) AS role_name,
    argMaxIfMerge(profession_id) AS profession_id,
    argMaxIfMerge(last_stage_id) AS last_stage_id,
    min(dim_role_profile.created_at) AS created_at,
    toDate(created_at) AS created_date,
    max(dim_role_profile.last_active_at) AS last_active_at,
    toDate(last_active_at) AS last_active_date,
    max(dim_role_profile.max_role_level) AS max_role_level,
    max(dim_role_profile.max_vip_level) AS max_vip_level,
    max(dim_role_profile.max_stage_num) AS max_stage_num,
    round(max(dim_role_profile.max_recharge_total_cent) / 100.0, 2) AS recharge_total_yuan
FROM ops_analytics.dim_role_profile
GROUP BY game_id, env, role_id;

-- 2. 成功充值订单明细视图
CREATE OR REPLACE VIEW ops_analytics.v_orders
DEFINER = CURRENT_USER SQL SECURITY DEFINER
AS
SELECT
    order_id,
    game_id,
    channel_app_id,
    appid,
    env,
    game_order_id,
    platform_order_no,
    open_id,
    role_id,
    original_server_id,
    current_server_id,
    product_id,
    product_name,
    round(amount_cent / 100.0, 2) AS order_amount_yuan,
    round(if(paid_amount_cent > 0, paid_amount_cent, amount_cent) / 100.0, 2) AS paid_amount_yuan,
    currency,
    created_at,
    toDate(created_at) AS created_date,
    assumeNotNull(paid_at) AS paid_at,
    toDate(assumeNotNull(paid_at)) AS paid_date
FROM ops_analytics.dwd_game_order FINAL
WHERE payment_status = 1 AND paid_at IS NOT NULL;

-- 3. 每日活跃汇总视图（按日期 x 渠道 x 创角服 x open_id）
CREATE OR REPLACE VIEW ops_analytics.v_daily_activity
DEFINER = CURRENT_USER SQL SECURITY DEFINER
AS
SELECT
    game_id,
    env,
    stat_date,
    channel_app_id,
    original_server_id,
    open_id,
    max(has_create) AS has_create,
    max(has_effective_create) AS has_effective_create,
    max(has_login) AS has_login,
    max(has_active) AS has_active,
    sum(dwd_user_daily_activity.login_count) AS login_count,
    sum(dwd_user_daily_activity.online_duration_sec) AS online_duration_sec,
    round(online_duration_sec / 60.0, 2) AS online_minutes,
    max(dwd_user_daily_activity.max_role_level) AS max_role_level,
    max(dwd_user_daily_activity.max_stage_num) AS max_stage_num,
    uniqMerge(role_ids) AS active_role_count
FROM ops_analytics.dwd_user_daily_activity
GROUP BY game_id, env, stat_date, channel_app_id, original_server_id, open_id;

-- 4. 开服记录视图
CREATE OR REPLACE VIEW ops_analytics.v_server_open
DEFINER = CURRENT_USER SQL SECURITY DEFINER
AS
SELECT
    game_id,
    region_id,
    server_group_id,
    env,
    server_id,
    server_name,
    server_open_type,
    open_time,
    toDate(open_time) AS open_date
FROM ops_analytics.dwd_server_open FINAL;

-- 5. 5 分钟区服在线快照视图
CREATE OR REPLACE VIEW ops_analytics.v_server_online
DEFINER = CURRENT_USER SQL SECURITY DEFINER
AS
SELECT
    game_id,
    region_id,
    server_group_id,
    env,
    server_id,
    server_name,
    stat_time_5m,
    toDate(stat_time_5m) AS stat_date,
    online_count,
    ios_online_count,
    android_online_count,
    pc_online_count,
    h5_online_count,
    other_online_count
FROM ops_analytics.dwd_server_online FINAL;

-- ============================================================
-- 轻量人工迁移版本台账（运行时不强依赖）
-- ============================================================
CREATE TABLE IF NOT EXISTS ops_analytics.schema_migrations
(
    version String,
    description String DEFAULT '',
    applied_by String DEFAULT '',
    applied_at DateTime('Asia/Shanghai') DEFAULT now('Asia/Shanghai')
)
ENGINE = ReplicatedReplacingMergeTree('/clickhouse/tables/{shard}/ops_analytics/{table}', '{replica}', applied_at)
ORDER BY (version);
