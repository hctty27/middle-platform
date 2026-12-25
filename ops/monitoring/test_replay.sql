-- 仅用于全新、无生产挂载的临时 ClickHouse 容器，在全量建表后执行。
INSERT INTO ops_analytics.dwd_role_event
(event_id, game_id, channel_app_id, env, event_type, event_time, open_id, role_id, online_duration_sec, ingested_at)
SELECT if(number < 2,'11111111111111111111111111111111','22222222222222222222222222222222'),
       908070, 42, 'test', if(number < 2,'role_login','role_offline'),
       toDateTime64('2026-12-25 09:00:00',3,'Asia/Shanghai'), 'replay-check', 'r1',
       if(number < 2,0,120), now64(3)
FROM numbers(4);

SELECT throwIf(count() != 1 OR sum(login_count) != 1 OR sum(online_duration_sec) != 120,
               'duplicate activity was counted')
FROM ops_analytics.v_daily_activity
WHERE game_id = 908070 AND env = 'test' AND stat_date = '2026-12-25' AND open_id = 'replay-check';
