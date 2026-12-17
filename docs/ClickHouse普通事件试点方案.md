# sdk-event-worker：ClickHouse 普通事件试点方案

**状态：设计稿，未部署、未跑数。** 本轮只判断 ClickHouse 是否值得承接运营分析查询，不切换归档主库。所有时间、批量和性能阈值都是建议起点，不是线上实测值。

## 1. 先做什么，凭什么继续

选 **一个游戏、一个渠道包、`prod` 环境**，只复制 `role_create` 和 `role_login`。从已落库的 MySQL 事件生成一张 ClickHouse 分析明细表，验证创角人数、登录 DAU 和创角次日留存率。优先选开服以来归档完整、近期有持续流量的包。

| 要回答的问题 | 通过依据 |
|---|---|
| 算得对吗？ | 同一截止点下，归档事件、创角及登录账号、次留分母及分子集合逐一相同；另用游戏服流水验证归档覆盖。 |
| 值得多维护一个数据库吗？ | 同样数据、并发和口径下，达成第 6 节查询目标；记录新增资源、同步及运维成本。 |
| 故障会影响游戏吗？ | 停掉试点，现有归档、事件查询和聊天监控不依赖它；恢复后可补齐并重新对账。 |

**本轮不做：** 不改游戏协议、SDK、Worker、NATS、后台接口或线上库表；不迁聊天、支付、下线等数据；不做跨包去重、实时大屏和预聚合。实付流水仍以 `game_order` 为准。试点表不保存完整 JSON，不能替代归档或事件详情服务。

## 2. 数据流与启动条件

现有链路保持不变：`sdk-service → NATS JetStream → sdk-event-worker → MySQL`。新增独立同步任务，只读 `sdk_event_archive`，校验、提取字段后批量写入隔离的 ClickHouse 试点库。分析和对账人员只读试点库。

这样做有两个原因：[Worker](../sdk-service/internal/eventarchive/worker.go) 目前每次最多取 50 条，按事件类型分流，数据库写成功后确认消息；[主 Stream](../sdk-service/internal/eventarchive/nats.go) 使用 `WorkQueuePolicy`，已确认的消息会移除。不能靠再启动一个共享消费者拿到第二份完整数据，也不能依赖队列回放历史。试点失败不应导致生产消息重投或进入死信队列。

启动前填写并留存以下记录，未确认的项目标为阻塞，不用默认值代替实测：

- **运营：** 游戏 ID、渠道包数字 ID、开服时间、业务时区、核对日期、游戏服核对人。用 `sdk_channel_app.id` 核实所属游戏，不用应用 Code 代替数字 ID。
- **研发：** 查验两种事件实际开启归档，抽查同一账号的创角和登录记录。核实原始字段、最早可用日期、有无停报、历史清理或补录。仅有[默认配置](../db/incremental/V0032__event_default_archive.sql)不代表数据齐全。
- **运维：** 确认授权范围、源库只读连接、独立试点库和资源上限。记录数据库版本、机器规格、每日行数与字节数、峰值写入量、归档延迟和业务接口基线。优先读只读副本或离线快照，标明复制延迟；无副本时仅在批准时段限速读取，禁止在生产主库跑对比压测。
- **数据边界：** 源数据保留期必须覆盖回补和验收。试点仅限授权内网，分离写入和查询账号，凭据由部署环境注入。明确到期日和清理责任人；建议验收后最多保留 14 天，按审批清理副本、对账文件和密钥，不清理生产归档。

## 3. 试点表与字段约定

下列 DDL 是隔离试点库的候选设计，不放入 MySQL 迁移目录。执行前确认目标版本并在空库验证。只写不可变事件，任务负责计算 `event_date`，不依赖数据库会话时区。

```sql
CREATE TABLE sdk_event_pilot
(
    channel_app_id Int64,
    env String,
    event_type String,
    event_date Date,
    event_time_ms Int64,
    event_id String,
    account_key String,
    source_created_at DateTime64(3, 'UTC')
)
ENGINE = ReplacingMergeTree
PARTITION BY toYYYYMM(event_date)
ORDER BY (channel_app_id, env, event_type, event_date, event_id);
```

| 目标字段 | 来源和约束 |
|---|---|
| `channel_app_id`、`env`、`event_type` | 取[归档表](../db/incremental/V0031__create_sdk_event_archive.sql)同名列。仅允许试点包、`prod`、两种事件；核对 `data.event` 与列值一致。 |
| `event_id` | 原样保留 `id` 的 32 位十六进制字符串。禁止重新生成，也不能用账号和时间拼接替代。 |
| `event_time_ms`、`event_date` | 取 `data.event_time_ms` 正整数毫秒，按北京时间（UTC+8）取自然日，左闭右开。越界、单位异常或不符合核准业务时间范围的记录隔离核查。 |
| `account_key` | 按[事件协议](../sdk-client/game-event-migration.md)取 `data.ext.role.open_id`，须非空白。对渠道包数字 ID 和原始账号的无歧义长度前缀编码做 HMAC-SHA-256，保存十六进制结果。两侧同一密钥版本，不改大小写、不转数字。仅作假名化，仍按敏感数据管理。 |
| `source_created_at` | MySQL `created_at` 原值按 UTC 保留毫秒，用于同步、对账截止点和延迟测量，不参与业务日计算。 |

原始 JSON、明文账号、角色名、IP 不进入试点表或日志。对账差异仅在受限位置保存事件 ID、原因、窗口、任务批号；需要原文时按授权回查 MySQL。密钥或映射规则变化时新建版本并全量重跑，不能混用两套账号键。

**去重有两层。** 同一归档 ID 重跑必须映射到相同分区和完整排序键；后台合并不是即时唯一约束，核对明细时使用 `FINAL` 并独立检查 ID 和字段一致性。相同 ID 出现不同内容时停止该窗口，回查源记录并重建受影响数据，不能靠保留任意一条解决。游戏重复上报可能产生不同 ID，保留原事件；三个指标按账号集合统计，不按事件数累加。

## 4. 历史回补与增量同步

### 4.1 固定范围

1. 记录源端 UTC 截止点 `T0`，建议取源库当前时间减 2 分钟，使用毫秒精度。历史用 `created_at < T0`，首轮增量从 `T0` 前 10 分钟开始重读。先在离线样本验证，再放开授权范围。
2. 按**入库时间**切成小时或天窗口 `[L, U)`。创角从开服覆盖到截止点；登录至少覆盖核对业务日和次日，试点规模允许时两类均从开服回补。不要用最近 30 天的创角记录推断历史首次。历史不全时换包或补齐权威首创历史，未补齐前只验证创角人数和 DAU，次留标记为“历史不足”。
3. 单任务、单读连接起步。按 `(created_at, id)` 升序分页，第一页不加游标条件，后续页用下列模板。先检查执行计划及单页耗时，缩小窗口或限速，不为试点直接给生产表加索引。

```sql
SELECT id, channel_app_id, env, event_type, created_at, data
FROM sdk_event_archive
WHERE channel_app_id = ? AND env = 'prod'
  AND event_type IN ('role_create', 'role_login')
  AND created_at >= ? AND created_at < ?
  AND (created_at > ? OR (created_at = ? AND id > ?))
ORDER BY created_at, id
LIMIT 1000;
```

参数顺序为渠道包 ID、`L`、`U`、上页末行时间两次、末行 ID。时间相同也要按 ID 继续；不得使用 `MAX(id)` 或只记时间。读取原文仅用于内存解析，按实际负载调整页大小。

### 4.2 写入与恢复

- 同步任务每分钟运行一轮，不并发推进同一窗口。回补和增量分开记进度，增量优先。每轮固定新上界 `U`，从上次**完整扫描上界**前 10 分钟重读；空窗口也记录上界。中断后先恢复未完成窗口，不能跳到当前时间。
- 在独立持久化任务目录原子保存：范围、映射和密钥版本、窗口上下界、最后已提交的 `(created_at, id)`、累计读写和隔离数、扫描与对账状态。历史回补建议每批 5,000 行或 8 MiB 先到即写，窗口结束刷余量；增量小批量在轮次结束刷出。限制缓存总字节数。
- 只在 ClickHouse 同步写入成功、异常记录已持久登记后推进对应的连续游标。写超时或进程在写入后崩溃，保留原游标并重放；失败退避重试，持续失败暂停并告警。禁止因超时直接跳过整批。重读区间可先比对已写 ID 和字段，减少重复写入。
- 缺失账号、非法时间、类型不符等记录按 ID 隔离，允许继续扫描，但该窗口不得标记“对账通过”。修正后按 ID 补录或重跑窗口。连接错误和目标容量不足属于任务故障，不归类为坏数据。
- **重叠窗口不能保证不漏。** 事务提交顺序、复制延迟或补录可能使旧游标之前出现新记录。每天复核最近两天入库窗口，验收前对全部试点历史按窗口做完整 ID 差集和字段核对；缺失按 ID 补齐，多余或冲突停查。若无法在资源预算内完成全量复核，不能把轮询认定为主存储迁移方案。

### 4.3 区分同步延迟和业务迟到

`source_created_at` 到试点首次可查的时间差衡量同步延迟，按首次成功批次记录，重跑不重置。`event_time_ms` 到归档入库的时间差衡量业务迟到，时钟异常单列。依据实测分布与运营约定结算等待期 `W`。D 日次留最早在北京时间 D+2 零点加 `W`、相关窗口对账完成后结算。更早的创角迟到时重算原首创日和新首创日；迟到登录重算当天 DAU 和前一天次留。已结算结果有变化须记录更正。

## 5. 指标计算与对账

遵循[首批运营指标对照表](首批运营指标对照表.md)。示例中的 `101`、日期和截止点均为虚构值，执行时绑定同一批次的授权包与 UTC 截止点 `C`。只比较 `source_created_at < C` 且两端均已核对的记录。以下是候选查询，不是线上执行结果。

**创角人数和 DAU：** 同一账号同日多角色、多次上报均只算一次。老账号当天再次创角也算创角人数。按账号先分组，再统计两个标记。

```sql
SELECT event_date, countIf(created > 0) AS creators, countIf(logged_in > 0) AS dau
FROM
(
    SELECT event_date, account_key,
           countIf(event_type = 'role_create') AS created,
           countIf(event_type = 'role_login') AS logged_in
    FROM sdk_event_pilot FINAL
    WHERE channel_app_id = 101 AND env = 'prod'
      AND event_date >= '2026-11-01' AND event_date < '2026-12-01'
      AND source_created_at < toDateTime64('2026-12-05 00:00:00', 3, 'UTC')
    GROUP BY event_date, account_key
)
GROUP BY event_date
ORDER BY event_date;
```

**创角次留：** 示例 D 为 11 月 20 日。分母取完整历史首创日在 D 的账号，分子取其中 D+1 有登录的账号。内层没有创角日期下界，不能将首创限制在报表区间。

```sql
SELECT count() AS cohort_size, countIf(next_day_logins > 0) AS retained
FROM
(
    SELECT account_key,
           minIf(event_date, event_type = 'role_create') AS first_create_day,
           countIf(event_type = 'role_login' AND event_date = '2026-11-21') AS next_day_logins
    FROM sdk_event_pilot FINAL
    WHERE channel_app_id = 101 AND env = 'prod'
      AND source_created_at < toDateTime64('2026-12-05 00:00:00', 3, 'UTC')
      AND ((event_type = 'role_create' AND event_date <= '2026-11-20')
        OR (event_type = 'role_login' AND event_date = '2026-11-21'))
    GROUP BY account_key
    HAVING countIf(event_type = 'role_create') > 0
       AND first_create_day = '2026-11-20'
);
```

通过结算检查后才算 `retained / cohort_size`。分母为零显示“—”，次日未收齐显示“待结算”。日查询没有返回行时，先查归档覆盖和同步状态，确认完整才可填零。

**对账顺序：** ① 固定 `C`，在同一份只读源快照和追平到 `C` 的目标上，按入库窗口比较双向事件 ID 差集、每个 ID 的字段及逻辑行数；② 独立从 MySQL 原文解析并按账号计算，逐业务日对比创角、登录、首创和回访四个集合，不只比较总数；③ 与游戏服核对成功创角和登录流水。两库一致只能证明复制一致，不能证明上游没有漏报。源快照之后发现早于 `C` 的迟提交数据时，重新固定快照并重验。

| 必测场景 | 预期 |
|---|---|
| D 日 A 首创两角、B 首创、老账号 C 再创；A 登录两次、C 登录一次；D+1 A 和 C 登录 | 创角 3，DAU 2；分母 A、B，分子 A，次留 1/2。 |
| 上例再补入 B 在 D−2 的创角 | D 日创角仍为 3，D 日次留变为 1/1；D−2 的分母及回访重新核对。 |
| 同一毫秒超过一页、跨月、北京时间 23:59:59.999 与次日 00:00:00.000 | 不漏页，边界分别归属两个业务日；重放不改变分区。 |
| 同批重放、拆批重放、写成功但进度未落盘即重启 | 去重后 ID 集合、各指标及首创日期不变。 |
| 未授权包、`test`、缺账号、错误时间、同 ID 字段冲突 | 越界数据不入库，异常可定位且不能通过验收。 |
| 目标停机 30 分钟、超出重叠区间的迟提交 | 生产链路不依赖试点；恢复后追平，历史差集能检出并修复遗漏。 |

## 6. 验收、停止与决策

先用虚构样例验证，再回补历史，追平后连续观察 **7 个完整自然日**，覆盖至少一次业务高峰。用至少 7 个已结算的连续首创日及对应次日做对账；查询基准另取 30 个完整业务日，样本不足标记“证据不足”，不外推到全游戏。

| 验收项 | 建议门槛与测法 |
|---|---|
| 正确性（硬条件） | 同一范围内事件 ID 双向差集、字段冲突、未解决隔离数、四个账号集合差集均为 0。上游差异有结论并补齐后复验。 |
| 隔离与恢复（硬条件） | 无越权数据、无明文账号泄漏，生产归档和现有页面不因试点失败而中断。停机演练恢复后 60 分钟内追平并对账通过。 |
| 新鲜度 | 稳态新增事件从源库入库到试点可查，P95 ≤ 5 分钟、P99 ≤ 10 分钟；回补和故障演练单列。 |
| 查询收益 | 在隔离环境用相同数据和等价口径，分别以 1、4 并发测试 30 天逐日创角/DAU、单日次留。各组合预热后至少 30 次，另报冷启动。建议 4 并发下 P95 分别 ≤ 2 秒、≤ 5 秒，且至少一类比 MySQL 基线快 2 倍。基线包含必要的 JSON 解析和精确去重。 |
| 资源与成本 | 记录源端读负载、目标 CPU/峰值内存、磁盘、每日新增量、同步耗时和运维投入。按实测估算 90 天预算并由运维确认。窄表不含原文，不能把两表体积差直接称为压缩收益。 |

**立即暂停：** 出现越权、明文泄漏、源库告警、生产归档积压异常，或可比流量下业务接口 P95 较基线升高超过 10% 持续 5 分钟。停止调度并取消试点读请求，保留受限进度和审计记录，核实生产恢复；不重启 Worker、不改 NATS、不删源数据。恢复前确认原因和资源预算，从最后可靠进度重放并复核差集。若决定放弃，撤销试点授权，按批准期限清理试点资源。

**验收记录模板：** 渠道包与游戏 / 数据起止与截止点 `C` / 首创历史依据 / `W` / 样本量与版本 / 双向差集和隔离数 / 三项指标与次留分子分母 / 延迟分位数 / 两库基准与资源 / 故障恢复耗时 / 预算 / 运营、研发、运维结论。

- **通过：** 正确性、隔离和恢复满足硬条件，性能、新鲜度、预算达标。可进入只读运营报表接入评审，继续保留 MySQL 权威归档。
- **调整或停止：** 数据不全先补证；收益不足则保持原链路，不扩大范围。硬条件未满足时不得切换读取来源。
- **Worker 直写另行评审：** 本试点没有验证全事件原文保真、现有后台详情及游标兼容、写入后 ACK 与重投、死信恢复、集群高可用、备份恢复以及切回 MySQL 时的增量补齐。上述项目必须另做演练，不能依据三项指标通过就停写 MySQL。聊天监控独立评估。

## 参考

- 仓库：[归档运维手册](../ops/nats-event-archive.md) · [后台事件查询](../sdk-admin/internal/api/admin_event_records.go) · [运营分析全量指标对照表](运营分析全量指标对照表.md)
- 官方：[JetStream 保留策略](https://docs.nats.io/nats-concepts/jetstream/streams) · [ClickHouse 插入策略](https://clickhouse.com/docs/best-practices/selecting-an-insert-strategy) · [ReplacingMergeTree 与 FINAL](https://clickhouse.com/docs/guides/replacing-merge-tree) · [重试去重的边界](https://clickhouse.com/docs/guides/developer/deduplicating-inserts-on-retries)
