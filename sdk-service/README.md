# sdk-service · SDK 业务转发服务

只读访问共享权威库 `config_center`，负责平台与游戏之间的双向业务转发，不落 MySQL 业务表、不自动重试；所有已启用的游戏事件、区服事件与聊天事件同时异步发布到 NATS `SDK_OPS_ANALYTICS`，由 `analytics-service` 写入 ClickHouse `ops_analytics`。

## 业务入口

| 方法 | 路径 | 方向 | 说明 |
| --- | --- | --- | --- |
| POST | `/api/service/user/check/{env}` | 游戏 → 平台 | 用户核验（开关关闭时验签后直接放行） |
| POST | `/api/service/role/query/{env}` | 平台 → 游戏 | 角色查询 |
| POST | `/api/service/server/query/{env}` | 平台 → 游戏 | 区服查询 |
| POST | `/api/service/role/control/{env}` | 平台 → 游戏 | 角色封禁 / 解禁 |
| POST | `/api/service/ad/reward/{env}` | 平台 → 游戏 | 激励视频奖励（需配置大区 `adRewardUrl`） |
| POST | `/api/service/events/{env}` | 游戏 → 平台 | 游戏角色/聊天事件同步转发 |
| POST | `/api/service/events/server` | 游戏 → 平台 | 区服级事件（`server_open`、`server_online`） |
| POST | `/api/service/subscribe/{env}` | 游戏 → 平台 | 订阅消息推送 |

- `env` 支持 `prod`、`test` 及兼容别名 `review`（复用 `test` 绑定与缓存，原始路径验签）；游戏 ↔ 中台统一使用 HMAC-SHA256 签名。
- 事件上报采用数据库驱动的 **事件配置引擎**（由 `sdk-admin` 发布 Schema 与平台映射），仅支持同步转发与标准事件协议；完整字段与签名规范见 [统一接口文档](../admin/public/docs/index.html) 与 [游戏事件协议](../admin/public/docs/game-event-migration.md)。

## 关键配置（`configs/config.yaml`）

- **路由与事件目录缓存**：`configCache.ttl`（默认 `5s`，上限 `5s`，`0s` 为实时读库）、`maxEntries`（4096）、`maxInflight`（8）。更新密钥或开关后存在最多一个 TTL 的可见延迟。
- **平台连接池**：用户核验与事件/订阅使用隔离的 HTTP transport，支持配置 `platform.maxIdlePerHost`（默认 32）与 `platform.eventMaxConns`（默认 0，不限）；HTTP 请求总超时按 `max(game.timeout, 5s) + 3s` 自动计算。
- **运营分析事件流**：启用 `opsAnalytics` 后，服务启动会校验 NATS 认证与 `SDK_OPS_ANALYTICS` Stream；运行期异步非阻塞发布。
- **日志**：支持 `LOG_LEVEL`、`LOG_ACCESS_ENABLED`（生产默认 `false`，异常与慢调用始终记录）。

## 本地启动与测试

```powershell
Copy-Item configs/config.yaml configs/config-dev.yaml
# 填写只读 database.dsn 与 platform.* URL
go run ./cmd/sdk-service -config configs/config-dev.yaml
```

默认监听 `:8221`，健康探针：`GET /health/live`、`GET /health/ready`。

```bash
go test -race ./...
go vet ./...
go build ./cmd/sdk-service
```

参考：[统一接口文档](../admin/public/docs/index.html) · [数据库说明](../db/README.md) · [服务器运维](../ops/README.md)
