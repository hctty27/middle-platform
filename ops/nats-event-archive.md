# NATS JetStream 事件归档

## 范围

SDK Service 可选归档以下已通过游戏验签和事件定义校验的事件：

- 游戏事件：`POST /api/service/events/{env}`
- 区服事件：`POST /api/service/events/server`

订阅消息、用户核验、角色查询等接口不进入事件归档。

每条归档记录对应一个渠道包。区服事件按区服组关联的渠道包分别归档，没有关联渠道包则不生成消息。当前生产端按服务全局开关控制归档，按包选择事件及研发数据库消费者尚未实现。

消息体严格限制为五个字段：

~~~json
{
  "id": "cbb21a6785374a34ba77f6e5fd4acead",
  "channel_app_id": 42,
  "event_type": "role_login",
  "env": "prod",
  "data": {"event":"role_login","ext":{}}
}
~~~

channel_app_id 使用 sdk_channel_app.id，而不是平台 AppID 或包编码；id 为发布前生成的唯一记录 ID 字符串。data 是游戏原始请求 JSON，不包含额外的平台转换结果、状态或耗时。区服请求原有字段仍保留在 data 中。

归档不会保存游戏签名、平台签名、GameSecret 或 AppSecret。原始事件 JSON 可能包含玩家标识等业务数据，请限制 NATS 网络访问和账号权限，并按业务数据保留要求设置保留期限。

## 启用

默认关闭，不会改变现有服务依赖或请求行为。先准备启用 JetStream 的 NATS Server，并为 SDK Service 提供可发布、查询和创建 Stream 的账号权限。

推荐在服务配置文件中设置：

```yaml
eventArchive:
  enabled: true
  url: ""
  stream: SDK_EVENT_ARCHIVE
  subject: sdk.event.archive
  maxAge: 168h
  maxBytes: 5368709120
  maxMessages: 10000000
  replicas: 1
  connectTimeout: 2s
  publishTimeout: 500ms
```

生产环境建议通过 Supervisor 环境变量注入连接地址，不要把密码提交到仓库：

```ini
environment=GOMEMLIMIT="128MiB",SDK_SERVICE_ADDR="127.0.0.1:8221",SDK_EVENT_ARCHIVE_ENABLED="true",SDK_EVENT_ARCHIVE_URL="nats://archive-user:change-me@nats.internal:4222",INSTANCE_ID="sdk-service-1"
```

支持的地址协议为 `nats://` 和 `tls://`。所有 SDK Service 实例应使用同一 Stream/Subject 配置。第一次启动时服务会自动创建 Stream；多实例同时首次启动时会检查并复用先创建成功的 Stream。若 Stream 已存在，必须使用 file storage、limits retention、绑定配置的 subject，并具有有效的容量或时间上限，否则 SDK Service 启动失败。

## Stream 策略

| 项目 | 默认值 |
|---|---|
| Stream | `SDK_EVENT_ARCHIVE` |
| Subject | `sdk.event.archive` |
| Storage | File |
| Retention | Limits |
| Max age | 168 小时 |
| Max bytes | 5 GiB |
| Max messages | 10,000,000 |
| Replicas | 1 |
| Discard | Old |
| Duplicate window | 2 分钟 |

达到容量上限时丢弃最旧记录，优先保留最新事件。单条归档消息上限为 256 KiB。单机 NATS 使用 1 个副本；只有在 NATS 集群具备足够节点时才将副本数改为 3 或 5。

NATS Server 必须启用 JetStream 并配置持久化目录，例如：

```bash
nats-server -js -sd /data/nats/jetstream
```

生产环境还应为 JetStream 数据目录配置独立磁盘容量、备份和监控；不要将 JetStream 文件放在临时目录。

## 请求影响与失败处理

事件归档在平台投递完成后执行 JetStream 发布，并等待服务端确认，单次发布默认最多等待 500ms。NATS 运行期间断连会由客户端自动重连。归档失败只记录结构化告警，不改变已经得到的平台投递结果，也不会把成功的平台请求改成失败。

启用后，NATS 在 SDK Service 启动时是必需依赖；启动时无法连接、无法访问 JetStream 或 Stream 配置不符合要求，服务会启动失败。运行中 NATS 暂时不可用时，业务上报仍按原有流程执行，但对应归档记录可能缺失。

## 消费与检索

JetStream 提供持久化、重放和消费者确认，不是按 Request ID/玩家 ID 做全文检索的数据库。当前改动只负责归档生产端，不新增管理后台查询页面或消费落库服务。后续如果需要按 Request ID、游戏、渠道包或事件名快速检索，应增加独立消费者，将记录索引到 ClickHouse 等查询存储。

可使用 NATS CLI 验证 Stream 状态：

```bash
nats stream info SDK_EVENT_ARCHIVE
nats consumer add SDK_EVENT_ARCHIVE archive-inspect --pull --deliver all --ack explicit
nats consumer next SDK_EVENT_ARCHIVE archive-inspect --count 10
```

此功能不新增 MySQL 表或 SQL 迁移。
