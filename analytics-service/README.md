# Analytics Service · 运营分析服务

游戏研发中台独立运营分析后端（`analytics-service`）与配套工作台前端（`../analytics-web/`）。

## 核心职责

- **数据接入（`internal/ingest` / `internal/ch`）**：消费 NATS `SDK_OPS_ANALYTICS` 事件流结构化写入 ClickHouse `ops_analytics`；增量同步 `config_center.game_order` 订单数据；提供 `cmd/analytics-backfill` 历史回填工具。
- **指标查询与导出（`internal/query` / `internal/api`）**：提供实时盯盘、核心大盘、分群留存、付费分层、累计 LTV、渠道与商品营收、行为与流失分析，以及汇总 CSV、明细底表 CSV、AI-Ready ZIP 导出。
- **Streamable HTTP MCP（`internal/mcpserver` / `internal/sqlguard`）**：挂载 `/api/analytics/mcp`，面向外部 Agent（OpenCode / Claude Code / Codex 等）提供标准指标查询、受控只读语义视图 SQL（需独立 `readonly=1` ClickHouse 账号）与监控规则管理，具备限流与调用审计。
- **确定性监控与飞书推送（`internal/monitor` / `internal/notify`）**：按周期执行内置模板或只读 SQL 规则，支持 24h 试跑回测、连续命中防抖、冷却/临时静默、恢复通知与飞书群自定义机器人卡片推送。
- **双模式认证与三级授权（`internal/auth`）**：
  - `auth.mode: "hmac"`（内网/默认）：使用共享 `auth.adminSecret` 做请求 HMAC 签名，全权限接入，支持手动生成与管理 MCP API Key。
  - `auth.mode: "sso"`（外网/团队）：接入公司 SSO 单点登录，支持 `viewer` / `operator` / `super_admin` 角色、游戏 → 大区 → 区服组三级数据范围、同号服隔离、按账号控制可查数据天数（默认最近 45 天）及个人 MCP Key。

## 目录结构

| 路径 | 职责 |
| --- | --- |
| `cmd/analytics-service/` | 主服务入口（默认监听 `127.0.0.1:8241`） |
| `cmd/analytics-backfill/` | 历史数据幂等回填工具 |
| `internal/app/` | 依赖装配、启动期 Schema 检查与优雅停机 |
| `internal/api/` | HTTP 路由（`router.go`、`query_routes.go`、`export_routes.go`、`auth_routes.go`、`mcp_monitor_routes.go`） |
| `internal/mcpserver/` | Streamable HTTP MCP 服务（`server.go`、`query_tools.go`、`monitor_tools.go`、`auth.go`、`store.go`） |
| `internal/monitor/` & `internal/notify/` | 确定性巡检引擎、规则评估器与飞书卡片发送 |
| `internal/query/` & `internal/sqlguard/` | ClickHouse 指标查询服务与只读语义 SQL 安全闸门 |
| `internal/ingest/` & `internal/ch/` & `internal/meta/` | NATS 消费、订单增量同步、ClickHouse 读写与配置元数据缓存 |
| `internal/auth/` & `internal/settings/` | HMAC / SSO 鉴权、三级数据范围与严格 YAML/环境变量解析 |

## 数据库初始化与升级

数据库 DDL 均由管理员审核后手工执行，服务启动只做只读检查，不自动建表或迁移：

1. **MySQL 独立分析库 `ops_analytics`**
   - 全新初始化：[db/full/ops_analytics.sql](../db/full/ops_analytics.sql)
   - 存量库增量迁移（按编号依次执行，均可重入）：
     - [V0001__personal_mcp.sql](../db/ops_analytics/migrations/V0001__personal_mcp.sql)
     - [V0002__data_scope.sql](../db/ops_analytics/migrations/V0002__data_scope.sql)
     - [V0003__monitor_scope.sql](../db/ops_analytics/migrations/V0003__monitor_scope.sql)
     - [V0004__query_window.sql](../db/ops_analytics/migrations/V0004__query_window.sql)
2. **ClickHouse `ops_analytics`**
   - 单机全量：[db/clickhouse/ops_analytics_standalone.sql](../db/clickhouse/ops_analytics_standalone.sql)
   - 集群全量：[db/clickhouse/ops_analytics_replicated.sql](../db/clickhouse/ops_analytics_replicated.sql)
   - 存量升级与区服排序键迁移见 [ops/OPS-ANALYTICS-UPGRADE.md](../ops/OPS-ANALYTICS-UPGRADE.md) 与 [ops/OPS-ANALYTICS-SERVER-KEY.md](../ops/OPS-ANALYTICS-SERVER-KEY.md)。

## 本地运行与测试

```bash
# 后端：复制配置模板并填写 MySQL / ClickHouse / auth 配置
cp configs/config.yaml configs/config-dev.yaml
go run ./cmd/analytics-service -config configs/config-dev.yaml
go test ./...

# 前端（../analytics-web）
cd ../analytics-web
npm ci
npm test
npm run dev
```

## 运维与上线文档

- [正式服不间断升级与历史迁移](../ops/OPS-ANALYTICS-UPGRADE.md)
- [运营分析 SSO 上线、权限验收与回滚](../ops/OPS-ANALYTICS-SSO.md)
- [ClickHouse 开服/在线同号服排序键迁移](../ops/OPS-ANALYTICS-SERVER-KEY.md)
