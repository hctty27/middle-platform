-- 目标库：ops_analytics（独立单机 ClickHouse 实例）。
-- 用途：新增轻量人工迁移版本台账表 schema_migrations。
-- 查询当前台账：SELECT version, description, applied_by, applied_at FROM ops_analytics.schema_migrations FINAL ORDER BY version;

CREATE TABLE IF NOT EXISTS ops_analytics.schema_migrations
(
    version String,
    description String DEFAULT '',
    applied_by String DEFAULT '',
    applied_at DateTime('Asia/Shanghai') DEFAULT now('Asia/Shanghai')
)
ENGINE = ReplacingMergeTree(applied_at)
ORDER BY (version);

-- 首次建表后可按实际已执行情况手工登记（重复 INSERT 同 version 幂等去重）：
-- INSERT INTO ops_analytics.schema_migrations (version, description, applied_by) VALUES
--   ('20261229_server_key_standalone', '区服排序键升级', 'manual'),
--   ('20261229_schema_migrations_standalone', '创建 schema_migrations 版本台账表', 'manual');
