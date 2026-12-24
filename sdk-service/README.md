# sdk-service · SDK 业务转发服务

> **已废弃（2026-12-23）**：`sdk_event_archive`、`eventArchive` / `defaultArchive` 保存开关及 `sdk-event-worker` 进程已下线。所有已启用的游戏事件、区服事件与 `role_chat` 统一经 `SDK_OPS_ANALYTICS` 由 `analytics-service` 结构化写入 ClickHouse `ops_analytics`（含 `dwd_chat_message`，无 `raw_data`）；历史数据通过 `analytics-backfill -source archive|chat` 幂等迁移。

直接只读访问共享权威库 `config_center`。承担平台 → 游戏的角色查询、区服查询、封禁/解禁、激励视频奖励，以及游戏 → 平台的用户核验、事件上报与订阅消息推送。业务请求不落库、不自动重试。

## 业务入口

| 方法 | 路径 | 方向 |
| --- | --- | --- |
| POST | `/api/service/user/check/{env}` | 游戏 → 平台 |
| POST | `/api/service/role/query/{env}` | 平台 → 游戏 |
| POST | `/api/service/server/query/{env}` | 平台 → 游戏 |
| POST | `/api/service/role/control/{env}` | 平台 → 游戏 |
| POST | `/api/service/ad/reward/{env}` | 平台 → 游戏 |
| POST | `/api/service/events/{env}` | 游戏 → 平台 |
| POST | `/api/service/subscribe/{env}` | 游戏 → 平台 |

升级前先执行 [V0046](../db/incremental/V0046__add_sdk_ad_reward.sql)，启动检查要求存在 `ad_reward` 目录。全局默认关闭，不补开存量渠道；新渠道仍沿用默认绑定。配置大区 `adRewardUrl` 后再按需启用。平台签名暂沿用封解禁规则，正式启用前需发行方确认。`open_id` 和 `ad_unit_id` 必填，`server_id`、`ext` 可选字符串，`log_id` 可选字符串或非负整数。仅游戏 HTTP 200 且 `code=0`、`message` 为字符串、`data=null` 时应答成功；游戏负责发奖幂等。

AppID 来自请求头 `x-app-id`。游戏节点的 `gameSecret`、`serviceAdapters` 和大区的业务回调 URL 位于 `sdk_node_config`，由 SDK Core 管理，不在配置中心基础节点 JSON 中配置；渠道包的平台密钥来自 `sdk_channel_app.config.appSecret`。

角色查询、区服查询、封解禁和激励视频奖励均默认使用内置 `standard` 适配器，无需额外配置。只有特殊游戏需要在对应游戏 SDK 节点配置中显式选择已注册适配器。新建渠道包会为当前目录中的所有服务预置开启测试和正式环境开关；存量渠道包不变，缺少渠道环境开关记录仍按关闭处理。全局开关优先，密钥、区服组和业务回调仍需按服务要求配置。用户核验仅在全局和渠道环境开关均开启时执行平台核验，否则仍校验游戏请求签名，但跳过平台核验并直接返回成功。

游戏与中台之间的用户核验、事件、订阅及游戏业务回调使用 HMAC-SHA-256，绑定方法、编码路径、AppID、时间戳、nonce 和原始请求体；平台方向仍使用其现有协议。游戏回调 URL 不允许查询串。代理不得改写签名路径；时间窗口不等于 nonce 防重放。

事件上报仅同步转发：中台先校验渠道配置和游戏签名，再等待平台返回 HTTP 200 且业务 `code=0`、`data=true`，随后向游戏返回 `200`（`code: 0, message: "success", data: true`）。平台失败或超时按原有错误映射响应，不入库、不入队、不自动重试。`X-Report-Mode` 已不再提供异步模式；为兼容已有调用，仍接受 `X-Report-Mode: sync`，传 `async`、其他值或重复 Header 返回 `400`。订阅消息行为不变。

方舟角色事件仅接受标准游戏事件名：`role_create_effective`（有效创角，`event_time_ms` 为顶层时间，`effective_value` 可选非负整数，省略时默认向方舟发送数字 `1`，显式传值（含 `0`）原样保留，不接受 `null`，不传 `activeValue`）和 `role_active`（活跃，`event_time_ms` 为顶层时间，`active_value` 必须为非负整数，不接受字符串，发送字符串 `activeValue`，可选 `family`）。游戏请求使用标准 `role` 结构，平台事件名、字段及单位保持原样。仅方舟支持这两个事件，其他渠道沿用角色事件的 422 响应。

其余协议参数、签名算法、请求示例及响应结构统一见 [游戏接口](../admin/public/docs/index.html#g-start)、[平台接口](../admin/public/docs/index.html#p-start)、[签名规范](../admin/public/docs/index.html#sig-overview)。

## 本地启动

```powershell
Copy-Item configs/config.yaml configs/config-dev.yaml
# 配置 database.dsn 指向 config_center（只读账号）
go run ./cmd/sdk-service -config configs/config-dev.yaml
```

默认端口 `:8221`。首次部署或升级前按 [数据库文档](../admin/public/docs/guide.html#database) 核对功能服务表与增量 SQL；平台事件/订阅目标 URL 在 `platform.eventReportURL`、`platform.subscribeMessageURL` 和 `platform.userCheckURL` 配置；核验平台路径为 `/cp/user/check`。旧的 `/api/core/events/{env}` 不再存在。

## 并发保护与缓存一致性

- 不设置六类业务接口的在途额度，不因并发数量主动拒绝请求。HTTP 预算固定按 `max(game.timeout, 平台固定 5s) + 3s` 自动计算（默认 `8s`），不再接受 `server.requestTimeout` 显式覆盖；下游单次超时保留原值。context 取消不是强制结束 handler，数据库或下游超时仍可能返回错误。
- `configCache.ttl` 默认 `5s`，即默认缓存路由配置；路由含上下游密钥、启停和用户核验开关，**旧密钥撤销、服务停用和核验开关变更存在延迟生效窗口**。如要求实时校验应显式设为 `0s`。TTL 上限 `5s`，实际可见延迟还包含在途读取时间，不保证即时撤销。
- 开启后最多缓存 `4096` 条，各服务命名空间合计；最多 `8` 个不同键回源、单次预算 `5s`，同键合并，回源槽满时等待空位，等待受请求取消与超时约束。仅缓存成功值，过期回源失败不使用旧值兜底；TTL 不滑动延长。键隔离 AppID、环境、服务类型，用户核验保留原缺省开关语义。
- 三级节点 revision 不覆盖渠道、SDK 配置和服务开关的全部修改，不能依赖它保证缓存即时失效。`ttl: 0s` 可回退；不会改变同步接口成功含义，不增加消息队列、落库或自动重试。

可调整参数见 [示例配置](configs/config.yaml)：数据库最大/空闲连接数、游戏超时、缓存 TTL/容量/回源并发、平台 URL、`platform.maxIdlePerHost` 与 `platform.eventMaxConns`、日志级别和访问日志开关。连接池隔离模式固定开启，HTTP 总超时自动计算，缓存回源预算固定 5s；日志环境变量仅支持 `LOG_LEVEL` 和 `LOG_ACCESS_ENABLED`，修改后需重启。部署新版本前须按 [配置迁移说明](../ops/CONFIGURATION-MIGRATION.md) 清理线上旧字段。应按 DB 连接等待、缓存回源等待、下游延迟和 P99 测量调节资源；移除主动拒绝不代表无限处理能力，高峰时可能排队或超时，不能外推为百万级容量。具体灰度与回退边界见 [并发保护运维说明](../admin/public/docs/guide.html#production-capacity)。

```bash
go test -race ./...
go vet ./...
go build ./cmd/sdk-service
```

[架构与内部路由](../admin/public/docs/guide.html#architecture) · [本地开发](../admin/public/docs/guide.html#development) · [生产部署与迁移](../admin/public/docs/guide.html#production)

## 平台连接池与事件日志

用户核验使用独立 HTTP transport，事件/订阅共用另一 transport。默认每目标最大空闲连接数 32（`platform.maxIdlePerHost` 可调 1～256），事件每目标连接数上限 0（`platform.eventMaxConns` 可调 0～4096，0 表示不额外限制）；不主动拒绝、不新增重试。两池仍共享进程 CPU、数据库和网络，不是完整隔离。

`log.accessEnabled: false` 默认关闭正常的 HTTP 入站成功访问日志，以及平台出站事件上报、用户核验和订阅消息的快速成功日志；HTTP 异常、平台失败和超过 `slowThreshold` 的慢调用照常记录。`accessEnabled: true` 则开启正常请求日志全量输出。订单、支付、发货、配置同步等独立业务日志不受此开关控制。原有全部 `*SampleEvery` 参数已删除，生产私有 YAML 必须移除旧字段，并清理旧的 `LOG_*_SAMPLE_EVERY`、`LOG_FORMAT`、`LOG_OUTPUT`、`LOG_SLOW_THRESHOLD` 环境变量（残留时会在配置校验阶段报错）。DEBUG 请求/响应内容维持现有行为，配置缓存默认 5s；更新线上密钥或开关时要注意缓存可见性延迟。

## 环境兼容

外部 SDK Service 路径支持 `prod/test/review`，其中 review 是 test 的兼容别名。测试与提审请求共用测试区服组、SDK 服务开关及缓存，原始请求路径用于验签；正式环境独立。

## 事件配置引擎

部署新版前先按顺序执行 `db/incremental/V0028__event_mapping_engine.sql` 和 `db/incremental/V0029__remove_legacy_game_event_protocol.sql`；新库使用完整初始化脚本，V0028 已直接采用标准事件名。事件配置与路由缓存共用 TTL 设置；每进程一次加载整份事件配置快照，默认 5 秒，读取失败不继续使用过期快照。登录、创角、离线、有效创角、活跃、聊天及玩心开服均通过数据库事件映射。游戏接口只接受标准事件名和标准请求结构：顶层 `event_time_ms` 必填，`family` 仅接受 `family_id/family_name`，`active_value` 仅接受整数；旧事件名别名、旧时间字段、旧家族字段、字符串活跃值和未登记事件透传全部删除。V0029 会清理已部署数据库中的旧事件别名。内部 `legacy_role/legacy_chat/legacy_server` 仅代表内置业务校验器，不表示接受旧游戏协议。所有发送仍走原 Publisher（legacy_openapi_v1），不改变签名、地址或同步结果。

新标准事件可通过管理后台配置 definition（validation_mode=schema，event_time_ms 为正整数，ext_schema 为受限 JSON Schema）、平台和 mapping（数组，每项 from/to 为对象 JSON Pointer，transform 支持 unix_ms_to_sec / int64_to_string，default 仅缺失时应用，omitEmpty 仅省略空字符串）。当前 schema 子集支持 object（必须 additionalProperties:false）、integer、string、boolean、required、properties、minimum/maximum、minLength/maxLength、enum；不支持数组路径、任意脚本、远程引用或完整 JSON Schema 2020-12。现阶段配置平台仍须通过现有渠道管理支持的渠道编码；不承诺新增签名协议或地址无需代码。管理端编辑和草稿模拟已接入；不实现历史版本与一键回滚。

聊天映射支持 `enum_mapping`（values 为字符串键到 JSON 标量值）、`when`（path、equals 标量，条件不匹配时不输出）、`cents_to_yuan_string`（非负整数分精确转元字符串）。新事件 schema 支持自定义 `x-conditions`，在当前对象内根据单字段值执行 required/forbidden 校验；不是完整标准 JSON Schema if/then/else。方舟家族、私聊、本服、跨服及玩心私聊、本服、跨服沿用原平台契约；玩心家族聊天仍不支持。

### V0030 标准事件 Schema

七类内置标准事件与自定义事件共享 ext_schema；V0034 新增默认区服在线事件 server_online（方舟 online），已升级到 V0033 的库直接执行 V0034 即可，默认不归档，后台事件定义可编辑字段。V0040 新增角色升级事件 role_level_up，V0042 新增角色关卡通过事件 role_stage_pass（均默认开启归档并自动为存量渠道包补齐 eventArchive.eventTypes，暂不配置渠道转发映射；后续需要转发可在管理后台添加映射）。标准事件编码不可删除。通用扩展 x-non-blank（Unicode 非空白）、x-trimmed（首尾无空白）、x-max-event-time（整数不晚于顶层事件时间）保留原约束。平台映射直接读取标准请求，默认值仍在映射规则中。新服务暂保留旧目录模式以支持升级：先滚动更新全部 sdk-service 和 sdk-admin 实例，再停止事件配置写入、备份数据库并执行 V0030；不要在旧实例仍运行时应用迁移。V0030 对已有自定义标准事件映射中止并要求人工复核，不覆盖它们；不新增持久表。新库完整初始化已包含 V0030，不重复执行 V0028。静态接口文档仅代表默认 Schema。

## sdk-event-worker 归档日志

独立 Worker 使用统一 JSON 日志，默认 info，支持 YAML `log.level` 或 `LOG_LEVEL`。启用后每分钟汇总消费、入库、ACK、重试及死信统计；DEBUG 可查看事件元数据和批量写入耗时，不输出原始 data。不改变 SDK Service 请求日志或归档协议。

## SDK Service 事件归档启动检查

`eventArchive.enabled: true` 时必须先完成 NATS 认证、JetStream 主 Stream 初始化及配置校验才能启动 HTTP；失败返回非零退出码。关闭归档时不连接 NATS。运行阶段仍使用非阻塞异步发布与有限重试，不因 NATS 短暂故障退出服务。启动和归档发布失败日志使用脱敏错误类别。
