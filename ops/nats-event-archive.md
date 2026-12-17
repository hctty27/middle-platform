# NATS JetStream 事件归档

下文的落库、批量和数据库重试参数适用于默认 MySQL 模式。选择 ClickHouse 时请按 [ClickHouse 归档联调与切换](clickhouse-event-archive.md) 配置 Worker、后台和历史迁移。两种模式共享原 durable，不能同时启动竞争消费。

## 渠道包配置

SDK 管理端按渠道包设置 eventArchive（测试/正式共享保存策略，记录 env 区分环境）：

~~~json
{"eventArchive":{"enabled":true,"mode":"selected","eventTypes":["role_login","pay","server_open"]}}
~~~

缺少配置或 enabled=false 不保存。mode=all 保存全部已定义事件，包括未来新增事件；selected 只保存指定编码，空列表不保存。区服事件按关联的启用渠道包分别归档。归档独立于平台上报开关；生产端必须完成游戏签名及事件定义校验。普通游戏事件与区服事件均在验签、参数校验后尝试非阻塞入队；游戏请求不等待 JetStream PubAck 或 MySQL，归档失败不改变平台分发与游戏返回。仅归档的合法事件返回成功也不代表持久化完成。

消息严格只有 id、channel_app_id、event_type、env、data。id 为 32 位随机十六进制记录 ID，channel_app_id 为 sdk_channel_app 主键，data 为原始游戏 JSON，不额外保存 gameCode 等元数据。

## Stream 与失败语义

所有 sdk-service 与 Worker 使用相同 eventArchive 配置。默认关闭；启用服务端全局 NATS 连接后再启用各渠道包。默认 WorkQueue + File + DiscardNew，MaxBytes 5 GiB，MaxMessages 1000 万，MaxAge 0s（不自动过期），单条上限 256 KiB；生产建议三个副本。容量满时拒绝发布，不删除旧的未消费事件。旧版 Limits Stream 不兼容，若已经启用，先保留并迁移其消息，不可直接删除。启用归档时，sdk-service 在启动 HTTP 服务前必须完成 NATS 认证和 JetStream 主 Stream 创建或配置校验；失败则返回错误并退出，交由 Supervisor 重试。关闭归档时不连接 NATS。运行期间 NATS 故障仍采用异步重试，不主动退出或改变 HTTP Ready。

Worker 使用共享 durable pull consumer，50 条一批，MySQL 单条多行 INSERT 提交后 ACK；主键防止同一个消息的重投重复入库，不保证游戏重复 HTTP 请求的业务级去重。数据库失败延迟 5 秒重投，10 次后转独立 DLQ；只有 DLQ 持久化确认后才 ACK 原消息。死信队列不自动过期，满时保留原消息继续重试，需监控容量、积压及死信。

## SDK Service 异步发布

每实例使用有界内存队列（1024 条，单条原始数据最多 64 KiB）和 4 个固定后台发布协程，启动时验证的连接交给一个发布协程复用，其余协程按需建立 NATS 连接。满队列立即拒绝新任务，不阻塞游戏请求；累计拒绝、最终发布失败及关闭未确认数量通过采样告警/关闭汇总记录，不打印事件数据或连接密钥。后台每条最多尝试 3 次（重试间隔 1 秒、2 秒），同一条任务重试复用相同 id/Nats-Msg-Id。HTTP 请求取消不取消归档；服务停止接收请求后最多再等待 5 秒排空内存队列。未收到 PubAck 的数据在进程崩溃、队列满、持续故障或关闭超时情况下可能丢失；不提供本地磁盘缓冲或零丢失承诺。已获 PubAck 的消息仍使用原 JetStream 持久化、Worker 幂等入库和 DLQ 机制。

## 数据库

归档表位于权威库 config_center（通用事件写入 `sdk_event_archive`，聊天事件 `role_chat` 分流直写专用表 `sdk_chat_message`，不双写 `sdk_event_archive`），Worker 使用独立 DSN 和连接池（最多 5 个连接，空闲最多 2 个），不在 SDK 请求线程中直接写 MySQL。归档数据不进入配置同步快照。建议为 Worker 使用独立数据库账号，仅授予 `sdk_event_archive` 和 `sdk_chat_message` 表所需的 SELECT、INSERT、UPDATE 权限。共用 MySQL 实例仍共享 CPU、磁盘 I/O、redo/binlog 与备份资源，应监控写入延迟、磁盘容量和配置接口延迟。没有自动清理机制。

## 部署

1. 部署启用 JetStream 的 NATS，配置持久磁盘、认证、内网访问及 TLS。
2. 存量权威库 config_center 备份后手工执行 `db/incremental/V0031__create_sdk_event_archive.sql` 与 `db/incremental/V0037__create_sdk_chat_message.sql`；新库的 `db/full/config_center.sql` 已包含两张归档表，不需要重复执行。不要在只读 config_access 库执行。
3. 单独构建 Worker：`publish/package.ps1 -Service sdk-event-worker`。包中包含 Worker 二进制及 `V0031`、`V0037`、`V0038` SQL，不自动执行。默认 all 仍保持现有四后端拓扑，Worker 独立发布避免首次部署破坏现有滚动发布。
4. 存量环境启用聊天专表切换顺序：先执行 `V0037__create_sdk_chat_message.sql` 建表（并确认 Worker 账号已授权 `sdk_chat_message` 的 SELECT/INSERT/UPDATE），再升级并重启新版 `sdk-event-worker`（新产生的 `role_chat` 仅写入 `sdk_chat_message`），最后执行 `V0038__migrate_role_chat_from_event_archive.sql` 幂等迁移历史聊天数据；核对迁移无遗漏后，可按 `V0038` 注释中的分批 `DELETE ... LIMIT 5000` 手工清理 `sdk_event_archive` 中的旧 `role_chat` 行。
5. 首次安装使用 deploy-local.sh --service sdk-event-worker --skip-restart（同时传入归档文件绝对路径），复制 sdk-service/configs/event-worker.yaml 至 /data/middle-platform/config/sdk-event-worker.yaml，填写 NATS 地址及指向可写 config_center 的 DSN（推荐 SDK_EVENT_ARCHIVE_URL 与 SDK_EVENT_WORKER_DSN 环境变量注入）。
6. 人工应用 ops/supervisor/sdk-event-worker.conf.example，执行 supervisorctl reread/update 启动。健康端口 127.0.0.1:8232；禁用时 Ready 表示正常禁用。启用 Worker 后检查 Ready、数据库入库和 NATS 积压，再打开渠道包开关。
7. 后续单独滚动发布可选择 sdk-event-worker。不加入 Nginx upstream。

所有真实地址、账号、密钥由部署者提供，不提交至仓库。当前没有执行真实基础设施部署。

## Worker 日志与运行统计

使用项目统一 JSON 日志模块（北京时间、service=sdk-event-worker、instance=INSTANCE_ID 或主机名），通过 stdout 交给 Supervisor。旧 YAML 无 log 段默认 info；可在 sdk-event-worker.yaml 增加：

~~~yaml
log:
  level: info
~~~

支持 debug/info/warn/error；LOG_LEVEL 可覆盖，重启生效。JSON 格式与 stdout 固定，勿设置已废弃的 LOG_FORMAT/LOG_OUTPUT。Worker 健康检查不输出访问日志。启动记录启用状态、MySQL 表检查、NATS Stream 检查、消费者初始化；正常停机记录关闭。禁用时记录提示，仅提供健康检查，不消费、不输出周期消费统计。启用后独立定时器每 60 秒输出一次统计（无流量也输出），关闭时输出最后一段。

统计为单实例、区间内各处理阶段的消息尝试数，不是去重后的新增行数，也不是 JetStream 全局积压。received=拉取消息数，batches=非空批次，persisted=数据库成功持久化（含幂等重复），acked=入库消息 ACK 确认成功，failed=最终未写入的本次尝试，invalid=无效消息，retried=NAK 重投调度成功，dead_letter=DLQ 发布确认成功；另有 batch_write_failed/fetch_failed/ack_failed/nak_failed/dead_letter_failed/dead_letter_ack_failed 异常计数。统计按实际阶段发生时间计数，跨区间、重投或失败时不保证 received/persisted/acked 相等。DLQ 原消息 ACK 失败单独计数；统计不改变入库/ACK/重投语义。

DEBUG 记录批次写入数量和耗时、有效事件 ID、渠道包 ID、事件类型、环境、ACK 成功；不记录原始 data、DSN、连接密钥。WARN 记录拉取、入库、ACK、重投、死信及连接异常，MySQL 写入错误只记录错误类型/数字错误码，不输出可能含业务数据的原始 SQL 错误消息。正式服建议 info，仅排查时短期开启 debug。

~~~bash
tail -f /data/middle-platform/logs/sdk-event-worker.log
supervisorctl tail -f sdk-event-worker
~~~

本次日志升级只需更新 Worker 二进制，无新增 SQL；不要求更新 SDK Service。保留线上 YAML 现有 NATS/数据库配置，不要用模板覆盖。

## 单节点向三节点集群滚动迁移（新旧 broker 独立运行）

不停止原 NATS，不搬运 JetStream 数据目录，不手工创建 Stream/Consumer。新集群与旧 broker 不属于同一连接池；同一进程的 `eventArchive.url` / `SDK_EVENT_ARCHIVE_URL` 只能配置同一集群的种子地址。支持原单地址，也支持逗号分隔的多地址（无空项或空格），每个地址都需使用 nats:// 或 tls://。认证信息须按 URL 规则编码，尤其逗号需编码为 %2C；凭据仅在部署环境填写。

新集群配置示例（与旧配置相比只修改 URL 和 replicas，其余参数不变）：

~~~yaml
eventArchive:
  enabled: true
  url: "nats://USER:PASSWORD@10.99.0.6:24222,nats://USER:PASSWORD@10.99.0.6:24223,nats://USER:PASSWORD@10.99.0.6:24224"
  replicas: 3
~~~

1. 验证三个新节点健康、同一集群、磁盘有余量。旧 SDK 与旧 Worker 保持运行、旧 URL 和 replicas=1 不变。
2. 先构建并发布新版 Worker 二进制（不覆盖线上配置、不重启旧 Worker）。从现有 Worker YAML 复制出 `/data/middle-platform/config/sdk-event-worker-cluster.yaml`；保留原数据库 DSN，设置 enabled=true、eventArchive.enabled=true、healthAddress=127.0.0.1:8233，并配置新集群 URL 与 replicas=3。确认环境变量 SDK_EVENT_ARCHIVE_URL 不会覆盖为旧地址；若使用环境变量注入，两个进程分别设置自己的值。
3. 从 ops/supervisor/sdk-event-worker.conf.example 复制独立 Supervisor program，名称改为 sdk-event-worker-cluster，command 指向新 YAML，日志路径改为 sdk-event-worker-cluster.log，健康端口不得与旧 Worker 冲突。旧 Worker 使用原配置、原二进制继续消费。执行 supervisorctl reread、supervisorctl update sdk-event-worker-cluster；检查 127.0.0.1:8233/health/ready 返回 HTTP 200，并检查新集群 /jsz 中主 Stream、DLQ 均为 R3、Consumer 继承 R3、各副本已同步。Worker 会自动创建这三项，不需要 NATS CLI。
4. 保留两个 Worker，逐个摘除 SDK 实例的业务流量，等待在途 HTTP 请求和异步发布队列排空，再以新版 SDK 二进制、上述新 URL、replicas=3 滚动启动。不要混合旧 broker 与新集群的 URL，不进行双写。每次切换确认新实例真实事件落库、主 Stream 序号前进、消费者 ACK 正常、发布失败/拒绝计数无异常；旧实例仍可向旧 broker 写入。SDK 初次 Ready 前已完成归档初始化；运行期 Ready 不代表归档始终连通，仍需观察实际 PubAck 与落库。若关闭日志 failed/rejected/unconfirmed 非零，停止后续迁移并调查。
5. 全部 SDK 实例切换后，确认旧连接没有生产者、旧主 Stream messages=0、Consumer num_pending=0 和 num_ack_pending=0，并连续观察旧 last_seq 不再增长；同时检查旧 DLQ。若 DLQ 有数据，应备份并处理，不能因主队列为空而直接丢弃死信。再停止旧 Worker，保留旧 NATS 和数据作为回滚窗口。
6. 回滚：保持新旧 Worker 都运行，将 SDK 逐个滚动切回旧 URL 与 replicas=1；新集群已确认的消息仍由新 Worker 消费，不能删除任何 Stream。观察结束且两端已确认的消息全部处理后再退役不再使用的 broker。

两个 Worker 可并行写同一张归档表，原有记录 ID 主键保证同一事件重投幂等。主 Stream 和 DLQ 的副本数由 replicas 控制，已有 Stream 副本不匹配时启动/初始化会报错，不会自动降级或删除。Consumer 默认继承 Stream 副本数。整个方案不改变游戏协议、不需要 SQL 迁移，也不要求新增常驻服务：迁移完成可保留新 Worker、下线旧 Worker。

注意：本次保持现有非阻塞旁路语义。1024 条内存队列、最多 3 次发布尝试和 5 秒关闭排空不是持久化 Outbox。未获 PubAck 的事件仍可能在队列满、进程崩溃、重试耗尽或停机超时时丢失；三副本不能解决这个问题。需要严格零丢失时应另行设计持久化接收确认/补偿机制，而不是把 R3 或滚动发布当成零丢失保证。同机三节点只能抵御单进程故障，不能抵御整机/共享磁盘故障。

### SDK 启动依赖与排障

`eventArchive.enabled=true` 时启动阶段使用独立的 15 秒初始化上下文，NATS 各种子连接仍受 `connectTimeout` 限制（连接尝试逐地址进行，不是严格的 15 秒进程总超时）。连接、JetStream API 或主 Stream 创建/配置校验失败则退出；不要求所有种子在线，也不会发送探测业务消息、创建 Consumer 或修改已有 Stream。启动成功输出 `事件归档初始化成功`，含 stream、subject、replicas；启动错误和后台发布失败输出脱敏的阶段、已知错误类别或 JetStream 数字错误码，不记录原始 URL、密码、消息正文或未经审核的服务端错误描述。运行中故障继续走原有有限重试与队列策略。启动校验不是实际 PubAck 探针，不能保证之后每次发布成功。
