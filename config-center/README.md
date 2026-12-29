# config-center · 权威配置中心

管理游戏（`game`）、大区（`region`）、区服组（`server_group`）三级基础节点、同步版本（`epoch/revision`）、订阅者与 Webhook 投递，使用权威库 `config_center`。SDK 专属节点配置、渠道包及服务开关归 `sdk-admin` / `sdk-core` 管理。

## 核心规则

- **大区环境**：`region.env_type` 仅支持 `test`、`prod`；外部 SDK 的 `review` 统一映射为 `test`。
- **内部时间**：数据库与内部 API 统一使用 UTC 秒级（`DATETIME(0)` / RFC3339 `Z`）；日志展示输出北京时间（`Asia/Shanghai`）。
- **鉴权与防重放**：
  - `/api/config/admin/**` 使用 `adminAuth.secret`（≥ 32 字节）HMAC-SHA256 签名，与 `sdk-admin` 共用。
  - `/api/config/sync/**`、`/api/config/nodes/**` 及 Webhook 使用订阅者独立的 `config_subscriber.signing_secret`（32–255 字节），请求绑定 `X-Subscriber-Code`。
  - 每进程内存保留最多 `320,000` 个已验签 nonce（约 5 分钟窗口，满时返回 `409`）；多实例间不共享 nonce。
- **连接池**：默认 `database.maxOpenConns: 20`，`maxIdleConns = min(10, maxOpenConns)`，连接生命周期 30 分钟。

## 本地启动与测试

```powershell
# 1. 新建空库先按 ../db/README.md 手工执行 db/config_center/schema.sql
# 2. 复制配置并填写 database.dsn 与 adminAuth.secret（可用 ADMIN_AUTH_SECRET 覆盖）
Copy-Item configs/config.yaml configs/config-dev.yaml
go run ./cmd/config-center -config configs/config-dev.yaml
```

默认监听 `:8080`，健康探针：`GET /health/live`、`GET /health/ready`。

```bash
go test -race ./...
go vet ./...
go build ./cmd/config-center
```

参考：[统一接口文档](../admin/public/docs/index.html) · [数据库说明](../db/README.md) · [服务器运维](../ops/README.md)
