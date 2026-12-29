-- 目标库：ops_analytics（独立运营分析 MySQL 8.0+ 库）。
-- 用途：新增轻量人工迁移版本台账表 schema_migrations。
-- 说明：运行时绝不自动建表、也不强依赖此表阻断启动。

CREATE TABLE IF NOT EXISTS schema_migrations (
    version VARCHAR(64) NOT NULL PRIMARY KEY COMMENT '迁移编号，如 V0005 或 baseline:V0004',
    description VARCHAR(255) NOT NULL DEFAULT '' COMMENT '变更说明',
    applied_by VARCHAR(64) NOT NULL DEFAULT '' COMMENT '手工执行人',
    applied_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP COMMENT '执行时间（建议写入 UTC_TIMESTAMP()）'
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='人工迁移版本台账';

-- 首次建表后建议手工登记已执行过的历史迁移（按实际已执行情况调整）：
-- INSERT INTO schema_migrations (version, description, applied_by, applied_at) VALUES
--   ('baseline:V0004', '历史增量 V0001..V0004 基线', 'manual', UTC_TIMESTAMP()),
--   ('V0005', '创建 schema_migrations 版本台账表', 'manual', UTC_TIMESTAMP())
-- ON DUPLICATE KEY UPDATE version = version;
