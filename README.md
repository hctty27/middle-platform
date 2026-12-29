# Middle Platform · 研发中台

基于 **Go + MySQL 8.0+ + Vue 3** 的游戏研发中台。提供配置管理与同步、SDK 配置查询、订单与发货，以及核验、查询、封解禁、事件上报和订阅消息。

## 工程组成

| 目录 | 职责 |
| --- | --- |
| `config-center/` | 权威配置中心：游戏、大区、区服组、订阅者及配置同步 |
| `config-center-access/` | 可选接入端：三级节点副本、Webhook 回调与快照/增量同步 |
| `sdk-core/` | SDK 配置查询、订单登记、支付回调、异步发货 |
| `sdk-admin/` | SDK 管理后端：节点配置、渠道包、服务开关、订单管理 |
| `sdk-service/` | 平台主动核验/查询/封解禁、游戏事件上报与订阅消息转发 |
| `analytics-service/` | 运营分析后端：NATS 事件消费、订单同步、ClickHouse 指标查询、MCP Server 与飞书确定性监控 |
| `analytics-web/` | Vue 3 运营分析工作台（参考看板、监控中心、MCP 与数据中心、系统管理） |
| `admin/` | Vue 3 管理端与静态接口/运维文档 |
| `shared/` | Go 公共基础能力：数据库启动、YAML 读取、结构化日志和签名 |
| `sdk-client/` | SDK 客户端集合（`x-game-java/` Java 8 shaded jar；`x-login-node/` Node.js 零依赖单文件客户端） |
| `scripts/` | CI 测试辅助脚本 |
| `ops/` | 运维配置和控制脚本，手动部署，不进入发布包 |
| `run/nginx/` | upstream 初始配置，手动复制，不进入发布包 |
| `publish/` | 应用打包、上传及滚动发布工具 |

配置结构为 `game → region → server_group`，`channel_app` 独立维护。大区 `env_type` 只支持 `test`、`prod`。渠道包 AppID 全局唯一，分别维护 `prod/test` 两个运行环境绑定，每个环境最多绑定一个区服组。对外 SDK 仍接受 `review`，统一使用测试绑定、服务开关和缓存，原始请求路径验签规则不变。存量库升级见 [提审环境迁移](ops/REVIEW-ENVIRONMENT-MIGRATION.md)。**SDK Core、SDK Service、SDK Admin 与配置中心使用同一个 `config_center` 权威库**；只有可选的接入端使用独立 `config_access` 副本库。

## 本地运行

依赖 **Go 1.27.3、MySQL 8.0+**，管理端另需 Node.js 22/npm。

根目录的 `go.work` 将六个服务模块与 `shared` 纳入本地开发工作区。进入各模块目录后，仍按原命令执行 `go test`、`go vet` 和 `go build`；各服务的 `go.mod` 保留本地 `replace ../shared`，确保关闭 Workspace 后也能独立构建。

1. 创建空 `config_center`，手工执行 `db/full/config_center.sql`；已有库禁止重新执行初始化 SQL。
2. 在各服务目录复制 `configs/config.yaml` 为 `configs/config-dev.yaml`，填写数据库 DSN 等必要配置。五个 Go 服务启动时均只读取**一份完整 YAML**（不传 `-config` 时读取当前工作目录下的 `configs/config.yaml`，指定时只读取该文件，不叠加其他 YAML），随后应用各自支持的环境变量覆盖；切勿提交真实密码。
3. 在各模块目录执行 `go run ./cmd/<模块名> -config configs/config-dev.yaml`。
4. 在 `admin/` 执行 `npm ci`、`npm run dev`。

本地默认监听：配置中心 `8080`、可选接入端 `8081`、SDK Core `8082`、SDK Service `8221`、SDK Admin `8231`、运营分析服务 `8241`。完整步骤见 [本地开发与测试](admin/public/docs/guide.html#development)。

## 文档导航

**接口协议（唯一权威文档）**：[统一接口文档](admin/public/docs/index.html)（游戏 / 平台 / 配置同步 / 管理接口 / 签名规则）

**开发与运维**：[开发与运维手册](admin/public/docs/guide.html)（架构 / 数据库 / 本地开发 / 生产运维）

**模块**：[配置中心](config-center/README.md) · [配置接入端](config-center-access/README.md) · [SDK Core](sdk-core/README.md) · [SDK Admin](sdk-admin/README.md) · [SDK Service](sdk-service/README.md) · [运营分析服务](analytics-service/README.md) · [SDK Client (x-game-java)](sdk-client/x-game-java/README.md) · [SDK Client (x-login-node)](sdk-client/x-login-node/README.md)

## 安全与部署边界

- 数据库 DDL 由管理员审核后手动执行，服务启动不建表、不自动迁移。
- `/api/config/admin/**`、`/api/sdk/admin/**` 始终使用 `adminAuth.secret` 请求签名；生产仍须使用 TLS 和受保护的管理网关，不能只依赖签名或隐藏页面。可能包含密钥的原始配置/同步接口也必须限制访问。
- 配置同步、接入端本地只读接口与 Webhook 统一使用每个接入端唯一的 `config_subscriber.signing_secret`；请求必须携带并签署 `X-Subscriber-Code`。接入端配置为 `subscriber.code` / `subscriber.secret`，不再使用全局 `configSync.secret` 或单独的 `webhook.secret`。
- Go 业务路由不包含 `/sdk` 前缀，公网如使用 `/sdk/` 应由 Nginx 负责前缀转换。
- 订单与发货通知必须幂等；事件上报当前不落库、不自动重试。对外请求与签名规范统一在 `admin/public/docs/index.html` 中维护。
