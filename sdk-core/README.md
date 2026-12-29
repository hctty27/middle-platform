# sdk-core · SDK 核心服务

直连共享权威库 `config_center`，负责 SDK 公开配置查询、游戏订单登记、平台支付回调与异步游戏发货（管理接口位于独立的 `sdk-admin`；事件转发位于 `sdk-service`）。

## 主要入口

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| GET | `/api/core/config/{env}/{appid}` | 获取公开 SDK 配置（`snKey`、`zoneKey`、可选 `tsKey`、`features`） |
| POST | `/api/core/orders/{env}/{appid}` | 登记游戏订单 |
| POST | `/api/core/pay/notify/{appid}` | 平台支付回调 |

- `env` 支持 `prod`、`test` 及兼容别名 `review`（按 `test` 绑定与缓存处理，原始路径参与验签）。
- `features` 对游戏端公开（最大 64 KiB），严禁存放密钥或敏感字段；接入约定见 [渠道包动态功能配置](../sdk-client/game-config-features.md)。
- 订单与发货通知必须幂等；金额异常或超额回调进入 `notify_status=3`（待人工发货），经 `sdk-admin` 人工放行后按原下单金额发货，或拒绝为终态 `4`（禁止发货）。
- 完整字段、签名规范与错误码见 [统一接口文档](../admin/public/docs/index.html)。

## 关键配置（`configs/config.yaml`）

- **数据库**：`database.maxOpenConns`（默认 30）、`database.maxIdleConns`（默认 10）。
- **配置缓存**：`configCache.ttl`（默认 `5s`，设为 `0s` 关闭缓存实时读库）、`maxEntries`（4096）、`maxInflight`（8）。公开配置与订单密钥缓存相互隔离；修改密钥或停用渠道时存在最多一个 TTL 的可见延迟。
- **异步发货**：`orderNotify.workers`（每进程并发，默认 4，范围 1–32）、`orderNotify.hostConcurrency`（单目标主机并发上限，默认 1，0 为不限）。多实例通过行锁、`SKIP LOCKED` 与 60s 租约协调。
- **日志**：`log.level`、`log.accessEnabled`（生产默认 `false`，异常/panic/慢请求始终记录）。

## 本地启动与测试

```powershell
Copy-Item configs/config.yaml configs/config-dev.yaml
# 填写 database.dsn 指向 config_center
go run ./cmd/sdk-core -config configs/config-dev.yaml
```

默认监听 `:8082`，本地发货联调可使用 [模拟充值通知服务](tools/mock-notify/README.md)。

```bash
go test -race ./...
go vet ./...
go build ./cmd/sdk-core
```

参考：[统一接口文档](../admin/public/docs/index.html) · [数据库说明](../db/README.md) · [服务器运维](../ops/README.md)
