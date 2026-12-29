# 数据库脚本说明

本仓库**绝不在应用启动或发布脚本中自动执行 DDL**，所有初始化与增量脚本均需人工备份、审阅后手工执行。

## 目录结构

```text
db/
├── README.md
├── config_center/                 # MySQL 8.0+ 配置中心权威库
│   ├── schema.sql                 # 新建空库全量基线（禁止对已有库执行）
│   ├── migrations/                # 基线之后的活跃增量（从 V0048 起连续编号）
│   └── archive/                   # 历史增量归档 V0001..V0047（仅追溯与 CI/单测验证，不进发布包）
├── ops_analytics/                 # MySQL 8.0+ 独立运营分析库
│   ├── schema.sql                 # 新建空库全量基线（禁止对已有库执行）
│   └── migrations/                # 增量迁移（V0001 起连续编号）
└── clickhouse/                    # ClickHouse 26.8 运营分析库（ops_analytics）
    ├── schema_standalone.sql      # 单机全量基线
    ├── schema_replicated.sql      # 集群全量基线（需 Keeper 及 {shard}/{replica} 宏）
    ├── migrations/                # 日期命名迁移脚本（YYYYMMDD_desc.sql）
    ├── checks/                    # 人工核对/排查 SQL
    └── tests/                     # CI 校验脚本
```

## 当前脚本状态与基线

| 库 | 全量基线 | 历史归档 | 活跃增量 |
|---|---|---|---|
| MySQL `config_center` | `config_center/schema.sql` | `V0001..V0047`（`archive/`，含已移除 `config_access` 的 5 个旧脚本） | `V0048__schema_migrations.sql` |
| MySQL `ops_analytics` | `ops_analytics/schema.sql` | — | `V0001..V0005`（含 `V0005__schema_migrations.sql`） |
| ClickHouse `ops_analytics` | `schema_standalone.sql` / `schema_replicated.sql` | — | `20261222` ~ `20261229`（含 `schema_migrations` 建表） |

## 轻量版本记录表（`schema_migrations`）

三个库统一使用同名表 `schema_migrations` 作为**人工迁移台账**（运行时不强依赖、不自动建表、不阻断旧库启动）：

- **MySQL**（`config_center` / `ops_analytics`）：字段为 `version`（主键）、`description`、`applied_by`、`applied_at`。
  - 与 `config_center` 历史遗留表 `config_schema_migrations` 无关，旧表不再检查或更新。
  - 查看当前已登记版本：
    ```sql
    SELECT version, description, applied_by, applied_at
    FROM schema_migrations
    ORDER BY applied_at, version;
    ```
  - 执行完一次迁移后手工登记（建议显式使用 `UTC_TIMESTAMP()`）：
    ```sql
    INSERT INTO schema_migrations (version, description, applied_by, applied_at)
    VALUES ('V0048', '创建 schema_migrations 版本台账表', 'your_name', UTC_TIMESTAMP())
    ON DUPLICATE KEY UPDATE version = version;
    ```
- **ClickHouse**（`ops_analytics`）：引擎为 `ReplacingMergeTree(applied_at)`（集群为 `ReplicatedReplacingMergeTree`），`ORDER BY (version)`。
  - 查看当前已登记版本：
    ```sql
    SELECT version, description, applied_by, applied_at
    FROM ops_analytics.schema_migrations FINAL
    ORDER BY version;
    ```
  - 执行完一次迁移后手工登记：
    ```sql
    INSERT INTO ops_analytics.schema_migrations (version, description, applied_by)
    VALUES ('20261229_schema_migrations_standalone', '创建 schema_migrations 版本台账表', 'your_name');
    ```

## 新增迁移规范

1. **MySQL**：在对应库 `migrations/` 下按 `VXXXX__lower_snake_case.sql` 顺序连续编号（`config_center` 接续 `V0048`，`ops_analytics` 接续 `V0005`），并同步更新对应 `schema.sql`。
2. **ClickHouse**：在 `clickhouse/migrations/` 下按 `YYYYMMDD_lower_snake_case.sql` 命名；若单机/集群 DDL 不同，分别使用 `_standalone.sql` 与 `_replicated.sql` 后缀，并同步更新 `schema_standalone.sql` 与 `schema_replicated.sql`。
3. **发布包约定**：
   - 组合包（`publish/package.ps1 -Service all`）只含 `bin/`、`admin/`、`analytics-web/`，**不包含 SQL**。
   - 单服务包（如 `-Service config-center`、`-Service analytics-service`）随附对应 `schema.sql` 与活跃 `migrations/` 供人工审阅，不包含 `archive/`。
4. **回滚与幂等**：迁移脚本顶部注明目标库与执行时机（切前/切后）；完成后在 `schema_migrations` 登记版本号。
