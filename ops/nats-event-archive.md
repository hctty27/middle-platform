# NATS JetStream 事件归档

## 渠道包配置

SDK 管理端按渠道包设置 eventArchive（测试/正式共享保存策略，记录 env 区分环境）：

~~~json
{"eventArchive":{"enabled":true,"mode":"selected","eventTypes":["role_login","pay","server_open"]}}
~~~

缺少配置或 enabled=false 不保存。mode=all 保存全部已定义事件，包括未来新增事件；selected 只保存指定编码，空列表不保存。区服事件按关联的启用渠道包分别归档。归档独立于平台上报开关；生产端必须完成游戏签名及事件定义校验。普通游戏事件与区服事件均在验签、参数校验后尝试非阻塞入队；游戏请求不等待 JetStream PubAck 或 MySQL，归档失败不改变平台分发与游戏返回。仅归档的合法事件返回成功也不代表持久化完成。

消息严格只有 id、channel_app_id、event_type、env、data。id 为 32 位随机十六进制记录 ID，channel_app_id 为 sdk_channel_app 主键，data 为原始游戏 JSON，不额外保存 gameCode 等元数据。

## Stream 与失败语义

所有 sdk-service 与 Worker 使用相同 eventArchive 配置。默认关闭；启用服务端全局 NATS 连接后再启用各渠道包。默认 WorkQueue + File + DiscardNew，MaxBytes 5 GiB，MaxMessages 1000 万，MaxAge 0s（不自动过期），单条上限 256 KiB；生产建议三个副本。容量满时拒绝发布，不删除旧的未消费事件。旧版 Limits Stream 不兼容，若已经启用，先保留并迁移其消息，不可直接删除。后台连接时校验 Stream 配置；NATS 不可用不阻止 sdk-service 启动或 Ready。

Worker 使用共享 durable pull consumer，50 条一批，MySQL 单条多行 INSERT 提交后 ACK；主键防止同一个消息的重投重复入库，不保证游戏重复 HTTP 请求的业务级去重。数据库失败延迟 5 秒重投，10 次后转独立 DLQ；只有 DLQ 持久化确认后才 ACK 原消息。死信队列不自动过期，满时保留原消息继续重试，需监控容量、积压及死信。

## SDK Service 异步发布

每实例使用有界内存队列（1024 条，单条原始数据最多 64 KiB）和 4 个固定后台发布协程，每个协程按需建立 NATS 连接。满队列立即拒绝新任务，不阻塞游戏请求；累计拒绝、最终发布失败及关闭未确认数量通过采样告警/关闭汇总记录，不打印事件数据或连接密钥。后台每条最多尝试 3 次（重试间隔 1 秒、2 秒），同一条任务重试复用相同 id/Nats-Msg-Id。HTTP 请求取消不取消归档；服务停止接收请求后最多再等待 5 秒排空内存队列。未收到 PubAck 的数据在进程崩溃、队列满、持续故障或关闭超时情况下可能丢失；不提供本地磁盘缓冲或零丢失承诺。已获 PubAck 的消息仍使用原 JetStream 持久化、Worker 幂等入库和 DLQ 机制。

## 数据库

归档表位于权威库 config_center，Worker 使用独立 DSN 和连接池（最多 5 个连接，空闲最多 2 个），不在 SDK 请求线程中直接写 MySQL。归档数据不进入配置同步快照。建议为 Worker 使用独立数据库账号，仅授予 sdk_event_archive 表所需的 SELECT、INSERT、UPDATE 权限。共用 MySQL 实例仍共享 CPU、磁盘 I/O、redo/binlog 与备份资源，应监控写入延迟、磁盘容量和配置接口延迟。没有自动清理机制。

## 部署

1. 部署启用 JetStream 的 NATS，配置持久磁盘、认证、内网访问及 TLS。
2. 存量权威库 config_center 备份后手工执行 db/incremental/V0031__create_sdk_event_archive.sql；新库的 db/full/config_center.sql 已包含归档表，不需要重复执行。不要在只读 config_access 库执行。
3. 单独构建 Worker：publish/package.ps1 -Service sdk-event-worker。包中包含 Worker 二进制及 sql/incremental/V0031__create_sdk_event_archive.sql，不自动执行。默认 all 仍保持现有四后端拓扑，Worker 独立发布避免首次部署破坏现有滚动发布。
4. 首次安装使用 deploy-local.sh --service sdk-event-worker --skip-restart（同时传入归档文件绝对路径），复制 sdk-service/configs/event-worker.yaml 至 /data/middle-platform/config/sdk-event-worker.yaml，填写 NATS 地址及指向可写 config_center 的 DSN（推荐 SDK_EVENT_ARCHIVE_URL 与 SDK_EVENT_WORKER_DSN 环境变量注入）。
5. 人工应用 ops/supervisor/sdk-event-worker.conf.example，执行 supervisorctl reread/update 启动。健康端口 127.0.0.1:8232；禁用时 Ready 表示正常禁用。启用 Worker 后检查 Ready、数据库入库和 NATS 积压，再打开渠道包开关。
6. 后续单独滚动发布可选择 sdk-event-worker。不加入 Nginx upstream。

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
