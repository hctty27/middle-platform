# ClickHouse 归档：联调与上线门槛

[Worker 入口](../sdk-service/internal/eventarchive/worker.go)默认保留 MySQL，显式选择 ClickHouse 才使用[批量写入模块](../sdk-service/internal/eventarchive/clickhouse_writer.go)。两个模式互斥；连接或表检查失败不会自动回退。完成隔离联调、对账和恢复演练后才可切生产。完整设计见[切换方案](../docs/ClickHouse事件归档切换与历史数据迁移方案.md)。

## Worker 配置

以[配置样例](../sdk-service/configs/event-worker.yaml)为基础。`enabled: true` 才消费，`eventArchive` 沿用原集群、Stream 和 Subject。环境变量优先于 YAML。不要在仓库中保存凭据。

| YAML | 环境变量 | 含义 |
|---|---|---|
| `storage` | `SDK_EVENT_WORKER_STORAGE` | `mysql`（默认）或 `clickhouse`，拼写错误会阻止启动 |
| `clickhouseDSN` | `SDK_EVENT_WORKER_CLICKHOUSE_DSN` | 指向已建两表的 Native DSN，ClickHouse 模式必填 |
| `cutoverSequence` | 仅 YAML | 停止旧 Worker 并确认提交结束后记录的原主 Stream 最后序号 S；不使用消费者序号或时间替代 |
| `databaseDSN` | `SDK_EVENT_WORKER_DSN` | MySQL 模式的可写归档库；ClickHouse 模式且 S > 0 时必须换为冻结源只读账号 |
| `manifest` | `SDK_EVENT_WORKER_MANIFEST` | 可选，与 S 无关。省略或留空不生成清单；启用时配置每实例独立的 JSONL 文件绝对路径，父目录预先建好并限制权限 |

切换前停止旧实例，核对未确认和迟提交，冻结两张旧表。S > 0 时序号不大于 S 的消息先按 ID 核对旧库，存在则复用已核对的历史归档时间；序号超过 S 的新消息不查旧库。只有确认没有待核销交叉消息才能把 S 改回 0。S 为 0 时不依赖 MySQL，但验收和回退期间仍需保持清单开启，否则不能证明全部新增记录。保留所有实例的清单，禁止并发写同一文件。重放死信时应保留 `Archive-Original-Time` 头和原 ID，切换期死信要先人工核对旧库。

每次最多拉取 500 条或 8 MiB。普通事件按 5,000 条或 2 秒、聊天按 1,000 条或 1 秒触发刷写，两类缓冲各限 8 MiB。新建 durable 使用 120 秒 AckWait 和 20,000 MaxAckPending；现有 durable 不自动修改，核对启动日志中的实际值。达到实际在途上限也会提前刷写。同步写成功、已配置的清单写入并同步落盘后才发送 ACK。故障暂停拉取、原地重试，就绪返回 503；停机时未确认记录由原消费者重投。清单损坏或同 ID 冲突必须核查，不能当作已验收。

## 隔离联调

- 开发环境使用[单节点 SQL](../db/clickhouse/standalone.sql)。[复制表 SQL](../db/clickhouse/replicated.sql)是自建集群模板，每副本分别部署，提前验证 Keeper、宏 `{shard}`、`{replica}`、表路径及副本唯一性。两套脚本二选一，不要在现有表上盲目重跑。生产写入账号应显式设置 `insert_quorum=2` 并验证两副本确认；脚本不创建账号或授予权限。
- 使用 Native `clickhouse://` DSN，显式指定数据库。凭据通过受限环境注入，远程连接使用验证证书的 TLS。禁止 debug 和跳过证书校验。读、写、迁移和回退账号分开。Writer 启动检查需能读两张表，写入需 INSERT。
- 原生往返测试：在一次性隔离实例中将单节点 SQL 的库名统一替换为 `test_archive_` 开头的专用库名再建表，仅在测试进程设置 `SDK_ARCHIVE_DISPOSABLE_CLICKHOUSE_TEST_DSN`。运行 `TestCHNativeRoundTrip` 会写入两组固定虚构数据并通过 FINAL 核对，不清表。未设置时跳过。
- [迁移工具](../sdk-service/cmd/sdk-event-migrate/README.md)按渠道包、环境和归档时间范围运行。先用隔离快照预检，确认源 `created_at` 为 UTC，事件毫秒范围为 `[1000000000000,10413792000000)`，再核查异常和投影字段。回补失败先查明原因，用同一范围及状态目录续跑。对账清单在内存索引，须控制单次窗口规模；跨两张目标表按 ID 查重需实测扫描量。核验和回退需要冻结的真实清单，不能靠全表行数代替。

## 后台只读配置

在 [sdk-admin 配置文件](../sdk-admin/configs/config.yaml) 顶层加入 `archive`，与 `database` 平级。Worker 保持顶层字段，不加 `archive`。两个服务均在启动时读取配置，同名环境变量（包括空值）优先；仅使用 YAML 时请移除对应环境变量。不要提交真实凭据。

```yaml
archive:
  storage: clickhouse
  clickhouseDSN: "clickhouse://user:password@host:19000/sdk_analytics"
  chatSyncEpoch: ""
  backfillNotice: ""
```

| YAML | 环境变量 | 用途 |
|---|---|---|
| `archive.storage` | `SDK_ADMIN_ARCHIVE_STORAGE` | 默认 `mysql`；仅联调环境明确切为 `clickhouse` |
| `archive.clickhouseDSN` | `SDK_ADMIN_CLICKHOUSE_DSN` | 只读账号，指向目标库；配置、渠道包和权限仍用原 MySQL |
| `archive.backfillNotice` | `SDK_ADMIN_ARCHIVE_BACKFILL_NOTICE` | 回补期间填写公开提示和已核验范围，事件及聊天页面在列表查询成功后显示；人工维护，不自动计算进度。严禁填写内部地址或凭据 |
| `archive.chatSyncEpoch` | `SDK_ADMIN_CHAT_SYNC_EPOCH` | 多实例一致的无符号整数。聊天刷新重读最近 10 秒；超过窗口的迟到、回补或副本恢复后统一递增并重新加载配置，旧游标返回 409，需要重新查询相关历史 |

ClickHouse 查询失败不能悄悄回读旧库。切回 MySQL 查询前，先确认新写入数据已反向补齐。仅切换后台开关不会移动任何数据。

## 生产前必须完成

1. 在隔离环境核对 Worker 就绪检查、原 durable、实际 AckWait 和 MaxAckPending；切换序号 S > 0 时必须配置冻结只读源。需要严格验收或反向补齐时，从切换前就为每实例开启独立持久清单。验证清单落盘失败时不 ACK，长时间失败时不误转死信。
2. 在目标版本和真实协议样本上验证两种表的批量写入、同 ID 重放、旧库已提交但 ACK 丢失、聊天历史重叠、异常字段、跨月、按权限查询与 CSV 导出。
3. 验证回补限速、同毫秒分页、进度崩溃恢复、备份恢复及反向补齐。量测峰值队列剩余时间、查询延迟、存储和合并压力。未完成核验不得删除旧表。
