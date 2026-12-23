-- 新增 5 分钟区服在线快照只读语义视图（供自定义语义 SQL 与监控规则使用）
-- 注意：Linux 3.10 内核不支持 CREATE OR REPLACE VIEW（报 Code 48），旧内核主机请拆成 DROP VIEW IF EXISTS + CREATE VIEW 执行。
CREATE OR REPLACE VIEW sdk_ops_analytics.v_server_online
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
FROM sdk_ops_analytics.dwd_server_online FINAL;
