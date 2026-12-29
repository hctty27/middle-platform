-- 目标库：config_center（权威 MySQL 8.0+ 库）。
-- 用途：新增轻量人工迁移版本台账表 schema_migrations。
-- 说明：运行时绝不自动建表、也不强依赖此表阻断启动；与已废弃的历史 config_schema_migrations 无关。

CREATE TABLE IF NOT EXISTS schema_migrations (
    version VARCHAR(64) NOT NULL PRIMARY KEY COMMENT '迁移编号，如 V0048 或 baseline:V0047',
    description VARCHAR(255) NOT NULL DEFAULT '' COMMENT '变更说明',
    applied_by VARCHAR(64) NOT NULL DEFAULT '' COMMENT '手工执行人',
    applied_at DATETIME(0) NOT NULL DEFAULT CURRENT_TIMESTAMP COMMENT '执行时间（建议写入 UTC_TIMESTAMP()）'
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='人工迁移版本台账';

-- 首次建表后建议手工登记归档基线与当前版本（按实际已执行情况调整）：
-- INSERT INTO schema_migrations (version, description, applied_by, applied_at) VALUES
--   ('baseline:V0047', '历史增量 V0001..V0047 归档基线', 'manual', UTC_TIMESTAMP()),
--   ('V0048', '创建 schema_migrations 版本台账表', 'manual', UTC_TIMESTAMP())
-- ON DUPLICATE KEY UPDATE version = version;
