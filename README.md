# Middle Platform · 研发中台

基于 **Go + MySQL 8.0+ + ClickHouse + Vue 3** 的游戏研发中台。提供配置管理与同步、SDK 配置查询、订单与发货、平台核验/查询/封解禁/事件上报/订阅消息，以及运营分析、MCP Server 与飞书确定性监控。

## 工程组成

| 目录 | 职责 |
| --- | --- |
| `config-center/` | 权威配置中心：游戏、大区、区服组、订阅者及配置同步 |
| `sdk-core/` | SDK 配置查询、订单登记、支付回调、异步发货 |
| `sdk-admin/` | SDK 管理后端：节点配置、渠道包、服务开关、事件目录、订单管理 |
| `sdk-service/` | 平台主动核验/查询/封解禁/激励视频奖励、游戏事件上报与订阅消息转发 |
| `analytics-service/` | 运营分析后端：NATS 事件消费、订单同步、ClickHouse 指标查询、MCP Server 与飞书监控 |
| `analytics-web/` | Vue 3 运营分析工作台（参考看板、监控中心、MCP 与数据中心、系统管理） |
| `admin/` | Vue 3 管理端与静态对外接口文档 |
| `shared/` | Go 公共基础能力：数据库启动、YAML 读取、结构化日志、NATS 发布与签名 |
| `sdk-client/` | 游戏接入客户端（`x-game-java/` Java 8 shaded jar；`x-login-node/` Node.js 单文件客户端） |
| `db/` | MySQL（`config_center`、`ops_analytics`）与 ClickHouse 全量基线及迁移脚本 |
| `ops/` | 服务器运维模板与控制脚本（Supervisor、Nginx、sysctl、systemd），手动部署，不进发布包 |
| `run/nginx/` | Nginx upstream 初始模板，首次部署手动复制，不进发布包 |
| `publish/` | 统一打包、环境清单（`envs/*.json`）、手动部署与滚动发布脚本 |
| `scripts/` / `tests/load/` | CI 冒烟测试与 k6 压测套件 |

配置层级为 `game → region → server_group`，`channel_app` 独立维护。大区 `env_type` 仅支持 `test`、`prod`；渠道包 AppID 全局唯一，分别维护 `prod` / `test` 环境绑定，外部 SDK 兼容 `review`（复用 `test` 绑定与缓存，原始请求路径验签不变）。**Config Center、SDK Core、SDK Service、SDK Admin 共用同一个 `config_center` 库**；运营分析使用独立的 MySQL `ops_analytics` 与 ClickHouse `ops_analytics`。

## 本地运行

依赖 **Go 1.27.3、MySQL 8.0+**（运营分析另需 NATS JetStream + ClickHouse 26.8；前端需 Node.js 22 / npm）。根目录 `go.work` 已将五个后端模块与 `shared` 纳入工作区，同时各模块保留 `replace ../shared` 以支持独立构建。

1. 初始化数据库：按 [db/README.md](db/README.md) 手工执行对应全量 `schema.sql`（已有库禁止重跑全量 SQL）。
2. 复制配置：在各服务目录将 `configs/config.yaml` 复制为 `configs/config-dev.yaml` 并填入 DSN、密钥等配置。各服务只读取**一份完整 YAML**（不叠加其他 YAML），再应用支持的环境变量覆盖；切勿提交真实密钥。
3. 启动后端：在对应模块目录执行 `go run ./cmd/<模块名> -config configs/config-dev.yaml`。
4. 启动前端：在 `admin/` 或 `analytics-web/` 执行 `npm ci && npm run dev`。

本地默认端口：配置中心 `8080`、SDK Core `8082`、SDK Service `8221`、SDK Admin `8231`、运营分析服务 `8241`（生产/内网端口见 [ops/README.md](ops/README.md)）。

## 文档导航

- **对外接口协议（唯一权威）**：[统一接口文档](admin/public/docs/index.html) · [OpenAPI 3.1](admin/public/docs/game-server.openapi.json) · [游戏事件协议](admin/public/docs/game-event-migration.md)
- **数据库与迁移**：[数据库脚本说明](db/README.md)
- **部署与运维**：[打包与发布指南](publish/README.md) · [服务器运维配置](ops/README.md) · [压测说明](tests/load/README.md)
- **服务模块**：[config-center](config-center/README.md) · [sdk-core](sdk-core/README.md) · [sdk-admin](sdk-admin/README.md) · [sdk-service](sdk-service/README.md) · [analytics-service](analytics-service/README.md)
- **接入客户端**：[x-game-java](sdk-client/x-game-java/README.md) · [x-login-node](sdk-client/x-login-node/README.md) · [渠道包动态 features](sdk-client/game-config-features.md)

## 安全与部署边界

- 数据库 DDL 始终由管理员审阅后手工执行，服务启动和发布脚本绝不自动建表或迁移。
- `/api/config/admin/**`、`/api/sdk/admin/**` 强制使用 `adminAuth.secret` HMAC-SHA256 签名；生产仍须配合 TLS 与受控网关访问。
- 配置同步与 Webhook 统一使用订阅者独立的 `config_subscriber.signing_secret` 并绑定 `X-Subscriber-Code`。
- Go 业务路由不含 `/sdk` 前缀，公网前缀转换由 Nginx 负责。
- 订单与发货通知必须幂等；事件上报同步转发渠道且不落 MySQL、不自动重试，同时异步写入 NATS `SDK_OPS_ANALYTICS` 供运营分析消费。
