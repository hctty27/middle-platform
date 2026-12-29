# ClickHouse 开服、在线同号服隔离（26.8）

**先迁库、验收，再启动新版服务和历史回填工具。** 两者启动都会严格检查 `system.tables.sorting_key`，列及顺序必须如下：

| `ops_analytics` 表 | 排序键 |
| --- | --- |
| `dwd_server_open` | `game_id, env, region_id, server_group_id, server_id` |
| `dwd_server_online` | `game_id, env, region_id, server_group_id, server_id, stat_time_5m` |

全新单机用 `db/clickhouse/ops_analytics_standalone.sql`，新复制集用 `db/clickhouse/ops_analytics_replicated.sql`。两表仍按 `ingested_at` 取最新版本，在线仍按月分区。**已有表不会被 IF NOT EXISTS 升级**。两张 `v_server_*` 普通视图已包含大区和服组，对正式表按 `FINAL` 读取，无需改定义；`ops_analytics_replay_safe.sql` 仅更新日活视图，不能替代迁移。

## 1. 判定、停写和备份

使用无行策略、可看完整系统元数据的维护账号，确认实例和库名。保存下列输出、两表和两视图的 `SHOW CREATE TABLE`、授权、当前应用版本及可恢复的写入水位。

```sql
SELECT name, engine FROM system.databases WHERE name = 'ops_analytics';
SELECT name, uuid, engine, sorting_key FROM system.tables
WHERE database = 'ops_analytics' AND name IN
('dwd_server_open','dwd_server_online','dwd_server_open__server_key_swap','dwd_server_online__server_key_swap');
```

- 两表都已是新键：跳过迁移。单机脚本只支持标准 `Atomic` 库、两张 `ReplacingMergeTree(ingested_at)` 旧表，旧键为 `game_id, env, server_id`（在线再加 `stat_time_5m`），原列及分区须与全量模板一致。若仅一表已切、存在交换表、定制 TTL/索引/依赖或不同库名，先查明状态，不能直接运行。副本见第 4 节。
- 预留新表、独立备份和核对内存（`uniqExact` 与不同键数相关）。停采集、回填、补偿及所有直写，排空在途写入，暂停查询、定时任务、DDL 和自动重启。保留可重放的上游消息；若消息不能积压，先停生产端。确认无未完成 mutation。
- **尽早停止旧表后台合并**，等待下列查询无行，再按本地备份规程对两表做独立、可验证恢复的物理备份，保留到回滚窗口结束。记录下方两组基线。停合并不阻止写入，重启或重新挂载会失效；维护中断须重新核实备份和基线。

```sql
SYSTEM STOP MERGES ops_analytics.dwd_server_open;
SYSTEM STOP MERGES ops_analytics.dwd_server_online;
SELECT table, elapsed, progress FROM system.merges WHERE database = 'ops_analytics'
  AND table IN ('dwd_server_open','dwd_server_online');
```

```sql
SET final = 0;
SELECT count() AS raw_rows, uniqExact(tuple(game_id, env, region_id, server_group_id, server_id)) AS keys
FROM ops_analytics.dwd_server_open;
SELECT count() AS raw_rows, uniqExact(tuple(game_id, env, region_id, server_group_id, server_id, stat_time_5m)) AS keys
FROM ops_analytics.dwd_server_online;
```

旧表不能用 `FINAL`、旧视图或强制合并做备份或回填，否则同号服会再次丢失。**已被旧键合并掉的行无法通过换键恢复**；从可信归档、早期物理备份或原始上报核对补录，保留原版本时间，避免旧快照覆盖更新值。完整键和版本相同但载荷不同的记录需先查证，不能依赖复制顺序裁决。缺失的大区、服组也不会自动补出。

## 2. 单机迁移与验收

在维护窗口内使用有建表、交换、读写和管理合并权限的账号。脚本位于仓库 `db/clickhouse/migrations/20261229_server_key_standalone.sql`；在发布包内找到同名文件，从其所在目录执行（客户端预先配好目标实例与凭据）：

```bash
clickhouse-client --multiquery < 20261229_server_key_standalone.sql
```

必须用同一会话、遇错即停，不能忽略错误。脚本禁用隐式 `FINAL` 和插入时合并，建空交换表后暂停其合并，按原始行复制。两表分别输出 `source_rows = copied_rows = raw_rows`、`expected_keys = actual_keys = keys`；内部两对计数均相等才会**自动切换**。如需人工复核，先执行至第一条 `EXCHANGE TABLES` 之前，核实上述输出和备份基线一致，保持冻结后仅执行余下部分。严禁有人同时写入或重复执行。

切换后，原 UUID 应在对应 `__server_key_swap` 名下，正式表应为新 UUID、新排序键。正常表已恢复合并，旧表保持暂停（非持久备份）。复查第 1 节元数据，并执行：

```sql
SELECT count() FROM ops_analytics.dwd_server_open FINAL;
SELECT count() FROM ops_analytics.v_server_open;
SELECT count() FROM ops_analytics.dwd_server_online FINAL;
SELECT count() FROM ops_analytics.v_server_online;
```

每一对都须等于对应基线 `keys`；新表合并后物理行数可下降。抽查同游戏、环境、服号下不同大区和服组（在线取相同时间桶）的最新服名、开服时间和在线人数；用实际只读账号确认视图可读。视图缺失或不符时用原定义账号单独执行全量模板中对应的 `CREATE OR REPLACE VIEW` 段并核对授权。全部通过后才启动新版、恢复读写并监测积压。保留旧表，不自动清理。

## 3. 中断或回滚

单对交换原子，**两对不构成事务**。报错或超时保持停读写，先按 UUID、排序键确认真实状态，不要重跑。若尚未交换，正式表仍是旧表，保留交换表查因。若要回退，只对**已交换**的表分别执行对应行，未交换的绝不能执行：

```sql
EXCHANGE TABLES ops_analytics.dwd_server_open AND ops_analytics.dwd_server_open__server_key_swap;
EXCHANGE TABLES ops_analytics.dwd_server_online AND ops_analytics.dwd_server_online__server_key_swap;
```

确认两张正式表均回到原 UUID；复核原始行数、视图、备份。决定恢复旧版时才执行下列语句并恢复旧版程序（旧键继续有丢数风险）：

```sql
SYSTEM START MERGES ops_analytics.dwd_server_open;
SYSTEM START MERGES ops_analytics.dwd_server_online;
```

若切换后已产生写入，**不要直接交换回去**。再次停写、备份两侧及切换后的增量；优先修复新表。旧键不能无损表达同号数据，需另行制定重放、对账与业务降级方案后再决定是否回退。

## 4. 复制集：独立蓝绿切换，不运行单机脚本

模板的 Keeper 路径包含 `{table}`。重命名或交换会改变宏展开，可能让表只读或指向错误路径。**不要在原集群改名、交换、复用旧 Keeper 路径或逐副本重复灌数**。

1. 准备同分片拓扑的隔离目标集群，使用独立 Keeper 命名空间（或将全量模板中所有路径改为未使用的新前缀），每分片内路径一致、副本名唯一。按复制模板逐节点建库表和视图，核实路径、权限和复制健康；保持客户端不指向新集群。
2. 全集群停读写，冻结所有源副本合并，确认在途写入、复制队列、合并和 mutation 已处理且各副本数据一致，逐分片备份并核对上述基线。如有落后或不同副本保留的原始版本不同，先保全各副本、离线核对差异，不能强制合并或任选副本继续。
3. 在目标所有副本暂停两表合并。每分片选一个完整源副本，按 `final=0` 的原始列顺序导出，两表各向对应目标分片**一个**副本导入一次（`optimize_on_insert=0`），交由复制分发。其余应用表、物化视图和上下游也须按既有整集群迁移方案同步、避免重复聚合；只迁这两张表不可切整库。确认同一完整键始终路由至同一分片。
4. 等目标全部副本追平，逐分片、逐副本核对物理行数、完整键数、视图、排序键及权限，不把多副本相加。恢复目标正式表合并，统一切换所有读写端，再按第 2 节验收。未恢复写入前可切回旧端点及旧版程序，恢复原端合并；已写入按第 3 节处理。保留原集群和备份。没有隔离环境或无法保证一致性时，停止升级，由集群 DBA 制定专用方案。

仓库离线检查：`python -I db/clickhouse/tests/test_server_key.py`；已缓存 `clickhouse/clickhouse-server:26.8` 镜像时加 `--docker`，在无网络、无宿主挂载的临时容器中分别验证新装和旧表升级。
