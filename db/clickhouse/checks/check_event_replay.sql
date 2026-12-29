-- clickhouse-client --param_day=2026-12-25 --param_game=1 --queries-file checks/check_event_replay.sql
-- 指定游戏和日期，基于仍保留的事件明细重算。差值为旧汇总多计量（回填缺失时可能为负）。
SELECT env, sum(logins) AS excess_logins, sum(seconds) AS excess_online_seconds
FROM (
    SELECT env, toInt64(sum(login_count)) AS logins, toInt64(sum(online_duration_sec)) AS seconds
    FROM ops_analytics.dwd_user_daily_activity
    WHERE stat_date = {day:Date} AND game_id = {game:Int64}
    GROUP BY env
    UNION ALL
    SELECT env, -toInt64(sum(login_count)), -toInt64(sum(online_duration_sec))
    FROM ops_analytics.v_daily_activity
    WHERE stat_date = {day:Date} AND game_id = {game:Int64}
    GROUP BY env
)
GROUP BY env;
