# NATS JetStream 事件归档

## 渠道包配置

SDK 管理端按渠道包设置 eventArchive（测试/正式共享保存策略，记录 env 区分环境）：

~~~json
{"eventArchive":{"enabled":true,"mode":"selected","eventTypes":["role_login","pay","server_open"]}}
~~~

缺少配置或 enabled=false 不保存。mode=all 保存全部已定义事件，包括未来新增事件；selected 只保存指定编码，空列表不保存。区服事件按关联的启用渠道包分别归档。归档独立于平台上报开关；生产端必须完成游戏签名及事件定义校验。普通游戏事件先等待 JetStream PubAck，再执行平台映射和分发；发布失败返回 503。区服事件按包并发归档，失败包不继续平台发送，其他包继续处理。

消息严格只有 id、channel_app_id、event_type、env、data。id 为 32 位随机十六进制记录 ID，channel_app_id 为 sdk_channel_app 主键，data 为原始游戏 JSON，不额外保存 gameCode 等元数据。

## Stream 与失败语义

所有 sdk-service 与 Worker 使用相同 eventArchive 配置。默认关闭；启用服务端全局 NATS 连接后再启用各渠道包。默认 WorkQueue + File + DiscardNew，MaxBytes 5 GiB，MaxMessages 1000 万，MaxAge 0s（不自动过期），单条上限 256 KiB；生产建议三个副本。容量满时拒绝发布，不删除旧的未消费事件。旧版 Limits Stream 不兼容，若已经启用，先保留并迁移其消息，不可直接删除。服务重启时校验 Stream 配置。

Worker 使用共享 durable pull consumer，50 条一批，MySQL 单条多行 INSERT 提交后 ACK；主键防止同一个消息的重投重复入库，不保证游戏重复 HTTP 请求的业务级去重。数据库失败延迟 5 秒重投，10 次后转独立 DLQ；只有 DLQ 持久化确认后才 ACK 原消息。死信队列不自动过期，满时保留原消息继续重试，需监控容量、积压及死信。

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
