# sdk-admin · SDK 管理服务

> **已废弃（2026-12-23）**：`sdk_event_archive`、`eventArchive` / `defaultArchive` 保存开关及 `sdk-event-worker` 进程已下线。所有已启用的游戏事件、区服事件与 `role_chat` 统一经 `SDK_OPS_ANALYTICS` 由 `analytics-service` 结构化写入 ClickHouse `ops_analytics`（含 `dwd_chat_message`，无 `raw_data`）；历史数据通过 `analytics-backfill -source archive|chat` 幂等迁移。

独立承载 SDK 节点配置、渠道包、服务开关及订单管理接口。原 `/api/core/admin/**` 已迁移为 `/api/sdk/admin/**`。SDK Core 继续处理业务配置、订单、支付及发货 Worker。

- 与 SDK Core 共享 MySQL `config_center`，但使用独立连接池；不建表，不启动发货 Worker。
- 全部 `/api/sdk/admin/**` 使用现有 HMAC-SHA256 管理签名，并绑定新路径；与配置中心配置相同的 `adminAuth.secret`。
- 默认监听 `:8231`，生产由 Supervisor 指定 `SDK_ADMIN_ADDR=127.0.0.1:8231`；可用 `SDK_ADMIN_DB_DSN` 覆盖 DSN。
- 订单管理仍为每实例最多 2 个在途、3 秒预算；手动补偿只修改调度时间，发货由 SDK Core Worker 执行。
- 订单详情返回规范化后的 `roleId`、`originalServerId`、`currentServerId` 与 `openId`（均为字符串或 null），列表不返回这些字段。旧库升级按两步零中断执行：先执行 [V0041](../db/config_center/archive/V0041__game_order_identity_expand.sql)（扩列并回填），滚动发布新版 `sdk-core` / `sdk-admin`，确认无旧进程后再执行 [V0043](../db/config_center/archive/V0043__game_order_identity_drop_legacy.sql)（兜底回填并删除旧列 `user_id`、`area_id`）。
- 支持 `/health/live` 与 `/health/ready`；管理接口通过受控网关访问。

使用 `go run ./cmd/sdk-admin -config configs/config.yaml` 本地启动，运行前填入数据库 DSN 和至少 32 字节管理密钥。接口详情见 `../admin/public/docs/index.html`。

## 渠道应用上报渠道

在管理后台的「渠道应用」中编辑对应 AppID，在「事件上报」中选择「上报渠道」`fangzhou` 或 `wanxin`。聊天、登录、创角和离线共用此值，正式服和测试服（包括 review 兼容请求）也共用。清空或不配置时，这四类事件均不转发；各环境仍需要 `event_report` 服务开关和环境绑定。方舟支持家族聊天、私聊、本服聊天、跨服聊天及三类角色事件；玩心支持私聊、本服聊天和跨服聊天，不支持家族聊天及三类角色事件。配置只选择协议，不包含密钥。高级 JSON 等价示例：

```json
{"eventReportChannel":"fangzhou"}
```

`eventReportChannel` 支持事件目录中已登记的平台编码或空字符串；缺失字段也表示禁用。停用的平台可保留渠道绑定，但不发送。管理接口的 config 为完整对象，调用方更新时应保留其他字段。

已有 `chatAdapter` 配置的库，先备份，在暂停旧版渠道配置写入的协调切换窗口执行 [V0024](../db/config_center/archive/V0024__rename_event_report_channel.sql) 并切换新版服务。脚本迁移旧键的合法值，不覆盖已存在的新键，并删除旧键；迁移后应用只读写新键。没有旧配置的新库不需要迁移数据。

## 事件配置管理（V0028）

- GET `/api/sdk/admin/event-catalog`：读取完整事件目录，返回 revision、definitions、platforms、mappings。
- PUT 同路径：提交完整目录及 GET 的 revision，在事务中校验并发布；并发修改返回 409。通过 natural key 保持已有记录 ID，存量事件和平台只允许禁用，不允许删除；普通新增事件可删除。单条映射修改时 version 递增。
- POST `/api/sdk/admin/event-catalog/preview`：输入 {scope,platformCode,body}，使用已发布配置或可选 catalog 草稿和实际 SDK Service 事件引擎生成 JSON；不发送 HTTP、不保存游戏事件。

当前 PUT 即发布；管理页面保留本地草稿，预览可传入完整 catalog（含 revision），在回滚事务中校验及转换，不提交配置。尚无持久化草稿与历史版本回滚。新增平台仅可使用现有协议及共用上报地址；发布后渠道应用动态加载平台选项。管理页面已接入；后续协议扩展不在本期范围。部署前执行 V0028。

本期不实现持久化历史版本与一键回滚，不新增历史记录表；通过草稿模拟及事务发布保护配置。

管理后台「事件映射」支持逐字段配置来源、目标、转换器、默认值、必填、空值省略、枚举与条件，也可切换高级 JSON。公共字段通过从已有映射选择并复制复用（独立副本，不是运行时引用），因此无跨事件联动变更或新增规则表。Schema 仍使用 JSON 编辑。模拟校验后统一发布。


## 事件归档查询

SDK Admin 提供只读事件归档查询接口：

- GET \`/api/sdk/admin/event-records\`：按 \`gameId\`、\`channelAppId\`、\`env\`、\`startTime\`、\`endTime\` 查询事件记录；可选 \`eventType\` 和 \`cursor\`，固定每页 50 条。
- GET \`/api/sdk/admin/event-records/{id}\`：在指定游戏、渠道应用和环境范围内查询单条记录及原始 JSON。
- 两个接口均使用现有 \`/api/sdk/admin\` HMAC-SHA256 管理签名，设置最多 2 个并发查询和 3 秒处理超时。
- 不新增数据库表或 SQL；复用现有 \`sdk_event_archive\`。数据库中的 \`channel_app_id\` 继续保存数值 ID，响应同时提供 \`channelAppCode\`。
- 完整请求参数、分页游标、响应示例及错误码见 [管理接口文档](../admin/public/docs/index.html#a-sdk-event-records)。

## 渠道包动态功能配置

渠道应用的 `config.features` 是公开给游戏端的动态 JSON 对象。根节点必须是对象，内部键名和值类型不设白名单，可使用字符串、数字、布尔值、对象、数组和 null；最大 64 KiB。后台使用独立 JSON 编辑器，保存时校验根节点和大小。缺少该字段时公开配置接口返回 `features: {}`。该对象会直接返回给游戏端，严禁放入密钥、Token 或其他敏感数据；正式服、测试服和 review 兼容请求共用渠道包这份配置。

### V0030 标准事件 Schema

七类标准事件与自定义事件共享 ext_schema，后台事件定义可编辑字段。标准事件编码不可删除。通用扩展 x-non-blank（Unicode 非空白）、x-trimmed（首尾无空白）、x-max-event-time（整数不晚于顶层事件时间）保留原约束。平台映射直接读取标准请求，默认值仍在映射规则中。新服务暂保留旧目录模式以支持升级：先滚动更新全部 sdk-service 和 sdk-admin 实例，再停止事件配置写入、备份数据库并执行 V0030；不要在旧实例仍运行时应用迁移。V0030 对已有自定义标准事件映射中止并要求人工复核，不覆盖它们；不新增持久表。新库完整初始化已包含 V0030，不重复执行 V0028。静态接口文档仅代表默认 Schema。

### 新建渠道包默认保存事件（V0032/V0033）

事件目录 GET/PUT 的 definitions 新增布尔字段 `defaultArchive`；旧 PUT 请求省略该字段时保留已有值，新事件缺省为 false。管理页面发布后，新建渠道包预选启用且 defaultArchive 为 true 的事件，使用 selected 模式，空列表时关闭归档；编辑已有包不应用默认值。直接调用创建渠道包接口仍以提交的 config 为准。V0032 初始化创角、登录、离线为默认保存；V0033 一次性启用存量包的这三类事件，保留其他已选事件和已启用的 all 模式。先备份数据库再按序执行增量 SQL；仅影响之后收到的事件，不回填历史记录。

## 渠道包金额校验与支付金额（V0035）

渠道包管理 GET/POST/PUT 接口的 config（JSON 对象字符串）支持顶层布尔字段 `amountCheck`，测试服、正式服共用，缺省或新建默认 true。关闭后允许实际支付金额大于 0 且不超过原下单金额的订单自动发货（超额仍待人工）；验签、订单归属和 attach 校验仍保留。该字段不属于公开 features，不返回给游戏。V1 签名保持不变，未覆盖 amount，因此仅对可信且支持折扣的平台渠道包关闭此开关。

订单列表和详情的 `amount` 保持为下单金额（人民币分），新增 `paidAmount`（整数或 null，人民币分）；未支付为 null。订单统计的 `paidAmount` 为实付金额之和（字符串）。游戏发货通知仍使用原下单金额。升级前先备份并执行 [V0035](../db/config_center/archive/V0035__channel_amount_check.sql)：历史渠道包全部初始化为 true，已支付历史订单以原 amount 回填，未支付订单保持 null。

## 金额异常人工发货（V0036）

`notifyStatus=3` 表示已接收支付回调、待人工发货。订单列表支持筛选该状态；统计新增 `manualPending`（历史待人工发货数量）。

`POST /api/sdk/admin/orders/{id}/manual-fulfillment?gameId={gameId}`：管理员核实平台交易后调用，无请求体。仅允许所属游戏已支付且 notifyStatus=3 的订单；成功返回 code=0，原子转换为待通知并进入现有 Worker，重复或错误状态返回 HTTP 409。原 retry 接口仍仅处理通知失败状态。操作沿用管理接口认证，记录订单 ID、游戏 ID、请求来源及是否成功的审计日志。

金额校验开启时，所有合法正数金额不一致的回调进入人工状态；关闭时折扣自动发货、超额仍待人工。零/负数、非法金额、验签或 attach 校验失败仍拒绝。重复回调不释放人工状态，变更开关也不释放。人工确认后按原下单金额发货，失败走现有补偿。部署前执行 V0036；签名及游戏接口不变。

### 禁止发货

`notifyStatus=4` 为禁止发货终态，可在订单列表筛选；详情的 `lastNotifyError` 返回禁止原因。仅允许状态 3 的已支付订单执行 `POST /api/sdk/admin/orders/{id}/reject-fulfillment?gameId={gameId}`，JSON 请求体为 `{"reason":"平台核实为异常订单"}`。原因去除首尾空白后必填，最多 200 字且不允许控制字符。成功返回 code=0；状态、游戏或订单不匹配返回 HTTP 409，非法原因返回 HTTP 400。与手动发货竞争时仅一个状态转换成功。禁止发货不退款，不改变支付金额及支付状态；重复回调不得释放；禁止手动发货及重试，不提供解除禁止入口。手动发货、禁止发货、重试均需页面确认，取消不发送请求。操作日志记录订单、游戏及来源。
