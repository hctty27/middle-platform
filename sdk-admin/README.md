# sdk-admin · SDK 管理服务

独立承载 SDK 管理后台 API（`/api/sdk/admin/**`）：SDK 节点配置、渠道包管理、服务开关、事件目录与预览、订单查询及人工发货/拒绝补偿。

## 核心职责与边界

- 与 `sdk-core` 共享 `config_center` 库，但使用独立连接池；不自动建表，不运行发货 Worker（手动重试/放行仅更新调度时间，由 `sdk-core` 执行通知）。
- 全部接口强制使用 `adminAuth.secret`（≥ 32 字节，与 `config-center` 一致）HMAC-SHA256 签名。
- **渠道包配置（`sdk_channel_app.config`）**：支持 `tsKey`、`appSecret`、`eventReportChannel`（`fangzhou` / `wanxin` 等已登记平台编码）、`amountCheck`（默认 `true`，控制折扣是否自动发货，超额始终待人工）和公开的 `features`（≤ 64 KiB JSON 对象）。历史 `eventArchive` 字段已下线并自动剥离。
- **事件目录**：`GET/PUT /api/sdk/admin/event-catalog` 以乐观锁 `revision` 整体发布事件定义、平台与字段映射；`POST /api/sdk/admin/event-catalog/preview` 支持草稿转换预览（不发 HTTP、不落库）。
- **订单管理**：每实例限 2 个在途查询 / 3s 超时；支持查询列表/统计/详情，以及 `retry`（重试失败订单）、`manual-fulfillment`（放行状态 3 金额异常订单）、`reject-fulfillment`（拒绝为终态 4 禁止发货）。

## 本地启动与测试

```powershell
Copy-Item configs/config.yaml configs/config-dev.yaml
# 填写 database.dsn 与 adminAuth.secret（可用 SDK_ADMIN_DB_DSN / SDK_ADMIN_ADDR 覆盖）
go run ./cmd/sdk-admin -config configs/config-dev.yaml
```

默认监听 `:8231`，健康探针：`GET /health/live`、`GET /health/ready`。

聊天监控由运营分析提供。SDK Admin 不再使用旧的 `archive` 配置段和对应环境变量，升级时可以移除它们。

```bash
go test -race ./...
go vet ./...
go build ./cmd/sdk-admin
```

参考：[统一接口文档](../admin/public/docs/index.html) · [数据库说明](../db/README.md) · [服务器运维](../ops/README.md)
