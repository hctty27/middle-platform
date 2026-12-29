-- 使用原视图的定义账号执行。基于保留的角色明细去重，部署应用前先更新视图。
CREATE OR REPLACE VIEW ops_analytics.v_daily_activity
DEFINER = CURRENT_USER SQL SECURITY DEFINER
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
    countIf(event_type = 'role_login') AS login_count,
    sum(toUInt64(e.online_duration_sec)) AS online_duration_sec,
    round(online_duration_sec / 60.0, 2) AS online_minutes,
    max(role_level) AS max_role_level,
    max(stage_num) AS max_stage_num,
    uniq(role_id) AS active_role_count
FROM ops_analytics.dwd_role_event AS e FINAL
WHERE open_id != ''
GROUP BY game_id, env, stat_date, channel_app_id, original_server_id, open_id;
