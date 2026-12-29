-- 仅限 Atomic 库、单机标准旧表。先按 ops/OPS-ANALYTICS-SERVER-KEY.md 停读写、停合并、备份！
-- 使用同一 clickhouse-client --multiquery 会话，遇错即停；禁止跳过错误或盲目重跑。
-- 本文件会切换两张表。交换后 __server_key_swap 名下是旧表，保留供回滚。
SET final = 0;
SET optimize_on_insert = 0;

SELECT throwIf(count() != 1, 'Expected an Atomic database')
FROM system.databases WHERE name = 'ops_analytics' AND engine = 'Atomic';

SELECT throwIf(count() != 2, 'Expected both legacy standalone server tables')
FROM system.tables
WHERE database = 'ops_analytics' AND engine = 'ReplacingMergeTree' AND
    ((name = 'dwd_server_open' AND sorting_key = 'game_id, env, server_id') OR
     (name = 'dwd_server_online' AND sorting_key = 'game_id, env, server_id, stat_time_5m'));

SELECT throwIf(count() != 0, 'Swap tables already exist; inspect previous migration')
FROM system.tables WHERE database = 'ops_analytics'
  AND name IN ('dwd_server_open__server_key_swap', 'dwd_server_online__server_key_swap');

SYSTEM STOP MERGES ops_analytics.dwd_server_open;
SYSTEM STOP MERGES ops_analytics.dwd_server_online;
SELECT throwIf(count() != 0, 'Wait for old merges to finish and check the backup')
FROM system.merges WHERE database = 'ops_analytics' AND table IN ('dwd_server_open', 'dwd_server_online');

-- 只复制列定义；保留版本列和在线月分区，显式指定新排序键。
CREATE TABLE ops_analytics.dwd_server_open__server_key_swap AS ops_analytics.dwd_server_open
ENGINE = ReplacingMergeTree(ingested_at)
ORDER BY (game_id, env, region_id, server_group_id, server_id);

CREATE TABLE ops_analytics.dwd_server_online__server_key_swap AS ops_analytics.dwd_server_online
ENGINE = ReplacingMergeTree(ingested_at)
PARTITION BY toYYYYMM(stat_time_5m)
ORDER BY (game_id, env, region_id, server_group_id, server_id, stat_time_5m);

SELECT throwIf(count() != 2, 'Unexpected new server sorting keys')
FROM system.tables WHERE database = 'ops_analytics' AND
    ((name = 'dwd_server_open__server_key_swap' AND sorting_key = 'game_id, env, region_id, server_group_id, server_id') OR
     (name = 'dwd_server_online__server_key_swap' AND sorting_key = 'game_id, env, region_id, server_group_id, server_id, stat_time_5m'));

SYSTEM STOP MERGES ops_analytics.dwd_server_open__server_key_swap;
SYSTEM STOP MERGES ops_analytics.dwd_server_online__server_key_swap;

-- 必须读取旧表原始行，不能从视图或按旧键去重后的结果回填。
INSERT INTO ops_analytics.dwd_server_open__server_key_swap
SELECT * FROM ops_analytics.dwd_server_open;
INSERT INTO ops_analytics.dwd_server_online__server_key_swap
SELECT * FROM ops_analytics.dwd_server_online;

-- 两表都通过才切换：物理行数等于原表，新表 FINAL 行数等于原表完整键数。
SELECT 'open' AS fact,
    (SELECT count() FROM ops_analytics.dwd_server_open) AS source_rows,
    (SELECT count() FROM ops_analytics.dwd_server_open__server_key_swap) AS copied_rows,
    (SELECT uniqExact(tuple(game_id, env, region_id, server_group_id, server_id))
     FROM ops_analytics.dwd_server_open) AS expected_keys,
    (SELECT count() FROM ops_analytics.dwd_server_open__server_key_swap FINAL) AS actual_keys,
    throwIf(source_rows != copied_rows OR expected_keys != actual_keys, 'open count mismatch') AS checked;

SELECT 'online' AS fact,
    (SELECT count() FROM ops_analytics.dwd_server_online) AS source_rows,
    (SELECT count() FROM ops_analytics.dwd_server_online__server_key_swap) AS copied_rows,
    (SELECT uniqExact(tuple(game_id, env, region_id, server_group_id, server_id, stat_time_5m))
     FROM ops_analytics.dwd_server_online) AS expected_keys,
    (SELECT count() FROM ops_analytics.dwd_server_online__server_key_swap FINAL) AS actual_keys,
    throwIf(source_rows != copied_rows OR expected_keys != actual_keys, 'online count mismatch') AS checked;

-- 每次交换仅一对原子生效。中途失败按 UUID 判断哪些已交换，不要重跑整个文件。
EXCHANGE TABLES ops_analytics.dwd_server_open AND ops_analytics.dwd_server_open__server_key_swap;
EXCHANGE TABLES ops_analytics.dwd_server_online AND ops_analytics.dwd_server_online__server_key_swap;

SYSTEM START MERGES ops_analytics.dwd_server_open;
SYSTEM START MERGES ops_analytics.dwd_server_online;
-- 旧表继续停合并（重启会失效，不能代替独立备份）。
SYSTEM STOP MERGES ops_analytics.dwd_server_open__server_key_swap;
SYSTEM STOP MERGES ops_analytics.dwd_server_online__server_key_swap;
