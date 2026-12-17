# sdk-event-worker：ClickHouse 事件归档切换与历史数据迁移方案

状态：设计稿，未实施、未跑数。本文是正式替换方案，不以完成[旧版只读试点](ClickHouse普通事件试点方案.md)为前提。以下参数均为压测起点，不是生产实测值。

## 1. 最终架构

**先切新写入，再补历史。** 停止旧 Worker 并确认 MySQL 归档停写后，新 Worker 独占原 NATS 消费者，直接写 ClickHouse。一次性迁移工具并行回补冻结的历史数据。切换后不双写，不建设长期同步服务，不把历史消息重新发布到 NATS。

| 组件 | 职责 |
|---|---|
| sdk-service | 保持游戏协议和归档发布链路不变 |
| NATS JetStream | 继续缓冲未确认消息；现有 WorkQueue 不是两份独立订阅，已 ACK 消息不能靠它恢复 |
| sdk-event-worker | 普通事件写 `sdk_analytics.sdk_event_archive`，`role_chat` 只写 `sdk_analytics.sdk_chat_message` |
| sdk-event-migrate（新增命令） | 预检、历史导入、断点续传、对账和回退补齐；完成后退出 |
| sdk-admin | 从 MySQL 取配置和权限，从 ClickHouse 读归档，保持原接口契约 |
| MySQL | 继续承载游戏、渠道包、事件定义、账号、权限和订单；两张旧归档表暂留只读 |

不新增 Kafka、Redis，不改支付存储，不在本次建设运营汇总表。建议保留旧表及可回退版本 30 天；到期复核后另行审批清理，不自动删表或启用 TTL。

## 2. 目标表与时间约定

两表只保留两个时间列，均为 `DateTime64(3, 'Asia/Shanghai')`。不增加 `event_date`、单独的 `event_time_ms`、`stream_seq`、`schema_version` 或迁移标记列。原始 JSON 内的时间戳不改动。

| 字段 | 含义 | 历史来源 | 新消息规则 |
|---|---|---|---|
| `event_time` | 游戏事件发生时刻，用于业务统计、聊天历史排序和月分区 | 普通事件取 `data.event_time_ms`，聊天取 `event_time_ms` 列 | 从原始 Unix 毫秒解析，按北京时间划分业务日 |
| `created_at` | 归档时间，用于后台列表和刷新 | 原样保留 MySQL `created_at` 所代表的时刻 | 建议使用 JetStream 原消息首次入队时间，重投保持不变；不表示 ClickHouse 写入完成时间 |

实施前确认新归档时间语义与后台兼容。重放或死信恢复必须携带首次时间，不能用重发时间覆盖。实际落库延迟通过 Worker 指标监控。MySQL `DATETIME(3)` 不含时区，先核对历史写入会话、配置和已知样本。若源为 UTC，`10:30:00.123` 在上海显示为 `18:30:00.123`，对应同一时刻。Unix 毫秒不再手动加八小时。对账统一比较 Unix 毫秒。

预检所有事件类型的时间覆盖率。下列候选结构要求合法事件时间；缺失、单位错误或超范围记录按 ID 隔离，不用归档时间或当前时间顶替。若合法事件类型本身没有发生时间，**阻止切换**，先评审可空字段、分区和统计排除规则，不能把正常业务批量送入死信。

### 2.1 普通事件

源表见 [V0031](../db/incremental/V0031__create_sdk_event_archive.sql)。开发环境候选 DDL，未在目标版本执行：

```sql
CREATE TABLE sdk_analytics.sdk_event_archive
(
    id FixedString(32),
    channel_app_id Int64,
    env LowCardinality(String),
    event_type LowCardinality(String),
    open_id String DEFAULT '',
    role_id String DEFAULT '',
    role_name String DEFAULT '',
    server_id String DEFAULT '',
    server_name String DEFAULT '',
    role_level Nullable(Int32),
    vip_level Nullable(Int32),
    data String CODEC(ZSTD(3)),
    event_time DateTime64(3, 'Asia/Shanghai'),
    created_at DateTime64(3, 'Asia/Shanghai')
)
ENGINE = ReplacingMergeTree
PARTITION BY toYYYYMM(event_time)
ORDER BY (channel_app_id, env, event_type, event_time, id);
```

`id` 保留原 32 位十六进制文本，不重新生成。渠道包、环境和事件类型直接复制。按[游戏事件协议](../sdk-client/game-event-migration.md)从 `data.ext.role` 提取 `open_id`、`role_id`、`role_name`，将 `original_server_id/name` 分别映射为 `server_id/name`。等级和 VIP 按实际协议版本提取并检查范围，缺失为 NULL；可选字符串缺失为空串。必填业务字段异常单列报告，不纳入错误的账号统计。

新消息保留收到的原始 JSON，历史 JSON 保留 MySQL 可导出的完整内容，按语义和数字精度核对，不要求恢复 MySQL 入库前的空格或键顺序。禁止经浮点数中转大整数。

### 2.2 聊天记录

按 [V0037](../db/incremental/V0037__create_sdk_chat_message.sql) 直接复制结构化列，保留 NULL 与空串区别、累充单位分、原始 IP、消息 ID 和完整 `raw_data`。仅转换两个时间字段。开发环境候选 DDL：

```sql
CREATE TABLE sdk_analytics.sdk_chat_message
(
    id FixedString(32),
    channel_app_id Int64,
    env LowCardinality(String),
    event_time DateTime64(3, 'Asia/Shanghai'),
    chat_type LowCardinality(String),
    content String,
    message_id Nullable(String),
    sender_open_id String,
    sender_role_id String,
    sender_role_name String,
    sender_server_id String,
    sender_server_num Nullable(Int64),
    sender_server_name String,
    sender_role_level Int64,
    sender_vip_level Int64,
    sender_recharge_cent Nullable(Int64),
    sender_ip Nullable(String),
    recipient_open_id Nullable(String),
    recipient_role_id Nullable(String),
    recipient_role_name Nullable(String),
    recipient_server_id Nullable(String),
    recipient_server_name Nullable(String),
    family_id Nullable(String),
    family_name Nullable(String),
    raw_data String CODEC(ZSTD(3)),
    created_at DateTime64(3, 'Asia/Shanghai')
)
ENGINE = ReplacingMergeTree
PARTITION BY toYYYYMM(event_time)
ORDER BY (channel_app_id, env, event_time, id);
```

[V0038](../db/incremental/V0038__migrate_role_chat_from_event_archive.sql) 使用 `INSERT IGNORE` 复制聊天，删除旧记录的语句是注释，不能假设两张源表互斥。按 ID 分类：

- 只在聊天表：直接复制。只在普通表的 `role_chat`：复用[聊天解析器](../sdk-service/internal/eventarchive/chat_message.go)转换后仅写聊天表。
- 两边都有：核对渠道、环境、原文和解析字段，一致时以聊天表为准只迁一次；冲突则隔离人工核实。非聊天事件与聊天 ID 意外碰撞也要报告。

## 3. 实时写入与故障处理

改造 [Worker](../sdk-service/internal/eventarchive/worker.go) 的连接、表结构检查、就绪探针、批量写入和退出排空逻辑。保留 [NATS](../sdk-service/internal/eventarchive/nats.go) 的原 Stream、Subject 和 durable，核对已存在消费者配置是否真正生效。新旧 Worker 不得竞争消费。

- 普通事件与聊天独立缓冲。建议每次拉取 500 条；普通事件 5,000 条或 2 秒，聊天 1,000 条或 1 秒；任一批达到 8 MiB 也立即刷出。限总内存和在途批次，满时暂停拉取。
- 同步批量写，成功后只 ACK 对应批次。建议写入超时 15 秒、AckWait 120 秒、MaxAckPending 20,000 起测；按缓冲、排队、写入和整批确认的实际耗时校准，避免末尾消息超时重投。退出时未确认成功的消息留待重投。
- 超时结果未知或 ACK 失败，按原 ID 和原时间重放。数据库不可达、磁盘满、副本不足或结构不符时暂停拉取、退避并报警，不把基础设施故障按固定次数转死信。确定为坏数据才拆批定位，DLQ 发布确认后再 ACK 原消息。
- `ReplacingMergeTree` 按完整排序键最终去重，不是 ID 唯一约束。重试必须保持分区、排序键和内容稳定。精确明细与分页先按逻辑记录去重（例如 `FINAL`）再限制条数。不同排序键的同 ID 需独立检测；合并可能掩盖冲突，写前核对交叉记录并保留外部对账依据。游戏端重新上报生成新 ID 不属于消息重投。

自建生产候选为单分片三副本、三节点 Keeper，表改用 `ReplicatedReplacingMergeTree`，显式 `insert_quorum=2`，验证副本落后时的读取策略。上线前完成独立备份和恢复演练；副本不能替代备份。开发 DDL 不可直接当作生产集群脚本。

## 4. 切换操作单

| 顺序 | 操作 | 放行条件 |
|---|---|---|
| 1. 预检 | 盘点两表行数、渠道包、环境、时间范围、异常和聊天重叠；验证正反向转换、权限与恢复 | 覆盖历史所有渠道包（含停用包）；无未定义时间规则或不可回写字段 |
| 2. 核算容量 | 按峰值消息速率和字节速率分别核算 NATS 剩余条数与空间，计入现有积压、开销及恢复余量 | 可覆盖切换和故障窗口；建议按 2～4 小时起算，不满足则推迟 |
| 3. 冻结旧写入 | 停止全部旧 Worker 拉取，排空在途写入，记录未确认消息、源库快照及原 Stream 序号上界 S；禁止其他程序改写或清理旧表 | 确认无在途 MySQL 提交，旧表稳定可读，原消费者状态保留 |
| 4. 切新写入 | 新 Worker 接管原消费者，验证两类事件落库、ACK、积压和 DLQ | 新消息可查，队列能追平，无异常拒收 |
| 5. 切后台 | 切到 ClickHouse 单源查询，页面显示历史补齐状态和已核验范围 | 允许短时历史不完整；否则发布前另定查询过渡方案 |
| 6. 回补历史 | 先近期再远期，按窗口迁移并核对 | 实时写入优先，异常时暂停迁移 |
| 7. 验收 | 完成全量差集、内容、查询和故障演练 | 全部通过后取消历史提示，进入旧表保留期 |

**交叉消息处理：** 旧 Worker 可能已提交 MySQL 但 ACK 失败。切换期间对原 Stream 序号不大于 S 的消息，在写入前按 ID 查询冻结源表（聊天查两表）。已存在且内容一致，使用历史转换结果和旧 `created_at` 写入并确认后 ACK；不存在则按新消息写；冲突不覆盖，登记并隔离。查询失败不能当作不存在。直到旧在途和重投全部核销前保留此校验；重新发布的死信另按原 ID 核查。S 只存于外部切换记录，不是业务表列，也不作为历史完整性的证明。

## 5. 历史回补工具

拟新增 `sdk-service/cmd/sdk-event-migrate/`，与 Worker 复用字段转换和批量写入实现。支持按表、渠道包、环境、归档时间范围执行预检、迁移、校验和反向补齐。源库只读，优先使用已追平冻结点的副本或快照。不开启自动删除。

按表、渠道包、环境和 `created_at` 划分左闭右开日窗口，窗口从新到旧，窗口内部正序翻页。普通表读取模板如下，首批移除游标条件；聊天表按同样规则读取 V0037 全部所需列。先对两表验证执行计划和源库负载。

```sql
SELECT id, channel_app_id, event_type, env, data, created_at
FROM sdk_event_archive
WHERE channel_app_id = ? AND env = ?
  AND created_at >= ? AND created_at < ?
  AND (created_at > ? OR (created_at = ? AND id > ?))
ORDER BY created_at, id
LIMIT 2000;
```

- 每页 2,000 条，累计 10,000 条或 16 MiB 刷出，窗口结束刷新余量。先用 1 个任务，资源允许再增至 2 个。实时延迟、源库负载或合并积压超阈值时先限速或暂停迁移。
- 独立持久化目录保存源快照标识、目标、转换规则版本、窗口、最后成功的 `(created_at,id)`、计数、异常和核验状态。按窗口独占执行，原子替换进度文件。源或规则变化不能直接续跑。
- 只有连续记录已确认写入或异常已持久登记，才移动游标；异常未清零不能验收。写入结果未知或写完未记进度就崩溃，重放未确认范围。连续失败建议 5 次后暂停告警。空窗口也登记完成。
- 进度、历史 ID 清单、转换摘要和失败清单受限保存。日志只记录批次、窗口、必要的归档 ID、错误类型和数字码，不输出原始 JSON、账号、IP、聊天内容、SQL 参数、DSN 或密钥。迁移、Worker、后台分别授权；回退写权限仅在批准后临时启用。

## 6. 后台兼容与验收

[事件接口](../sdk-admin/internal/api/admin_event_records.go)和[聊天接口](../sdk-admin/internal/api/admin_chat_records.go)先在 MySQL 校验游戏、渠道包、环境和用户权限，再用授权范围查询 ClickHouse，Go 层补齐渠道信息。详情、导出也要独立校验，不能只凭 ID 放行。

- 普通事件按 `(created_at,id)` 倒序，聊天历史按 `(event_time,id)` 倒序；对外仍按原接口返回毫秒时间和兼容游标。实测归档时间过滤、ID 详情、跨包筛选、中文关键词、IP、区服范围、接收者和导出。保留原有查询上限与超时，性能不足再评估额外查询路径。
- 聊天刷新按 `(created_at,id)` 正序，短窗口补读并按 ID 去重。积压恢复、跨副本延迟或回补超过窗口时强制重新同步受影响范围，不能只依靠递增游标。未覆盖的历史不显示为零，留存等需要完整历史的指标暂不结算。
- 按冻结源生成归一化历史清单 H（先处理聊天重叠），按目标表和 ID 比较历史范围内的缺失、重复、字段差异、原文和毫秒值。实时新增另记受限的批次 ID 清单 N，交叉 ID 归入 H。固定核验边界，结清在途及未知写入后，比对目标逻辑 ID 集合与 H、N 并集的双向差集。不能直接比较两库全表行数，不能只看 `FINAL` 后总数。清单缺口需复核，不能判通过。
- 放行标准：缺失、无法解释的额外记录、逻辑重复、字段冲突、未解决隔离和越权均为零。另核对上游入队失败、死信与业务独立流水；复制一致不代表上游无漏报。
- 必测：同毫秒超过一页、上海午夜跨月、历史聊天双表重叠、写成功未 ACK、进度未落盘崩溃、乱序刷新、单副本故障、目标停机 30 分钟后追平、反向补齐和备份恢复。记录吞吐、查询 P95/P99、积压峰值、追平时间和磁盘余量。上线前确定可接受的数据损失和恢复时间，并以演练结果放行。

## 7. 暂停与回退

仅历史回补拖慢实时业务时，先停迁移，不切回数据库。出现持续写入失败、确认后数据缺失、越权或关键查询不可用时，停止受影响操作，保留进度并启动回退评估。

1. 停迁移和新 Worker 拉取，核实已写未 ACK、超时未知和死信记录；保持 NATS 接收并监控剩余容量。冻结 ClickHouse 核验范围。
2. 对照冻结 MySQL 与 ClickHouse 全部逻辑 ID，结合批次记录找出新写入，不能仅凭时间分界或只依赖进度文件。历史回补即使未完成，也不能删除 MySQL 独有的旧记录。
3. 普通事件恢复原五个业务字段及 `created_at`；聊天按 V0037 还原，`event_time` 转回 Unix 毫秒。保留原 ID、NULL、原文及时间精度。已有相同记录跳过，冲突停下核查，不覆盖。逐窗口复核新增差集及字段。
4. 对账通过后恢复旧 Worker 和后台 MySQL 查询，检查重投、队列、两类事件及权限。切换期间拒收或已进死信的消息另行核销。

**整集群不可读时不能承诺立即无损回退。** 已 ACK 的消息不会留在原工作队列。此时必须先恢复可读副本或备份，核实备份之后的缺口。若业务要求整集群丢失时仍可立即零丢失回切，当前单写方案不满足要求，上线前必须增加独立、可验证的持久重放副本或重新评审写入策略。

参考：[现有 NATS 运维说明](../ops/nats-event-archive.md) · [ReplacingMergeTree](https://clickhouse.com/docs/guides/replacing-merge-tree) · [DateTime64](https://clickhouse.com/docs/sql-reference/data-types/datetime64) · [副本写入确认](https://clickhouse.com/docs/operations/settings/settings#insert_quorum)
