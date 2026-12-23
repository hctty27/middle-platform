-- 2026-12-22: 增量变更（dwd_game_order 增加商品/礼包字段 + 新增 4 张只读语义视图）
-- 适配 ClickHouse 26.8；执行后需配合刷新 analytics-service 同步版本。

ALTER TABLE sdk_ops_analytics.dwd_game_order
    ADD COLUMN IF NOT EXISTS product_id String DEFAULT '' AFTER current_server_id,
    ADD COLUMN IF NOT EXISTS product_name String DEFAULT '' AFTER product_id;

-- ============================================================
-- 语义只读视图（4 张，供内置 AI 与明细底表导出复用）
-- 均为单源无跨表 JOIN，确保 WHERE game_id = ... 下推到排序键。
-- ============================================================

-- 1. 角色宽表视图
CREATE OR REPLACE VIEW sdk_ops_analytics.v_roles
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
FROM sdk_ops_analytics.dim_role_profile
GROUP BY game_id, env, role_id;

-- 2. 成功充值订单明细视图
CREATE OR REPLACE VIEW sdk_ops_analytics.v_orders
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
FROM sdk_ops_analytics.dwd_game_order FINAL
WHERE payment_status = 1 AND paid_at IS NOT NULL;

-- 3. 每日活跃汇总视图（按日期 x 渠道 x 创角服 x open_id）
CREATE OR REPLACE VIEW sdk_ops_analytics.v_daily_activity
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
FROM sdk_ops_analytics.dwd_user_daily_activity
GROUP BY game_id, env, stat_date, channel_app_id, original_server_id, open_id;

-- 4. 开服记录视图
CREATE OR REPLACE VIEW sdk_ops_analytics.v_server_open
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
FROM sdk_ops_analytics.dwd_server_open FINAL;
