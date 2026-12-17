# sdk-event-migrate

一次性迁移工具，不连 NATS、不删表、不更新已有记录。先在隔离环境用真实版本演练；支持 `-all` 自动发现两张表全部范围，也可指定渠道包、环境、逻辑表和归档时间段。回补完成不等于整个切换验收。先确认历史 MySQL `DATETIME(3)` 写入的是 UTC，否则不要运行。确认两端权限、建表、容量、执行计划、备份与恢复能力，保留独立切换记录和冻结点。

## 全量迁移（Linux Bash）

先停止旧 MySQL 归档写入，确认两张源表保持冻结、历史时间为 UTC，备份并核实目标库。新版 ClickHouse Worker 可以继续运行。使用下文的两个 DSN 环境变量；在同一受限工作目录分别执行：

```bash
./sdk-event-migrate -mode preflight -all
```

核对退出码为 0、末尾 `total` 的渠道环境组数和源表行数符合预期、`exceptions=0`，再单独执行：

```bash
./sdk-event-migrate -mode history -all
```

- 覆盖两张 MySQL 表所有渠道包（含停用包）、test/prod 和全部归档时间。按渠道包、环境串行处理，组内从新到旧，包含最后一毫秒。空库打印 `groups=0`，请核对源库。无效渠道、环境或无法解析的时间会阻止执行。不会自动冻结源库，也不强制先跑预检。
- `source_events` 和 `source_chats` 是物理源表行数；`accepted` 包括目标已存在且一致的记录，不是本次新增数。`overlap` 是源表交叉 ID 数。异常或扫描行数不符会非零退出，已成功的批次不会撤销。`history` 不代表严格双向验收。
- 仅可附加 `-page-pause`（默认 100ms）和 `-state-dir`（默认 `./migration-state/all`）。按模式、渠道及环境分目录，原命令重跑 `history` 可续传。需要 MySQL 的 `@@server_uuid`，历史导入还需可读 `system.tables` 和两个不同的目标表 UUID。源库标识、分组行数与边界或目标表身份改变时拒绝复用旧进度；这些检查不能检测所有原地修改。源数据修复、切换快照或目标被清空后，重新预检并指定全新状态目录。不要并行跑重叠范围。
- `-all` 不支持 `verify` 和 `reverse`。全量导入不需要 Worker 清单，严格对账和回退仍按下文逐范围执行。

## 指定范围的配置与运行

在 `sdk-service` 下执行 `go build -o sdk-event-migrate ./cmd/sdk-event-migrate`。仅通过受限环境注入连接串，不写命令行或进度文件：

- `SDK_EVENT_MIGRATE_MYSQL_DSN`：冻结源或追平的只读副本，使用 UTC 会话。
- `SDK_EVENT_MIGRATE_CLICKHOUSE_DSN`：指向目标库的 Native `clickhouse://` DSN。历史迁移需要 SELECT 和 INSERT，核验和反向补齐只需 SELECT。关闭调试、异步写入，确保读副本已追平。
- `SDK_EVENT_MIGRATE_REVERSE_MYSQL_DSN`：仅回退时临时提供，指向已冻结旧写入的可写 MySQL，需 SELECT、INSERT，不复用只读 DSN。完成后撤销权限。

示例（Bash；各步骤独立运行，人工确认上一步结果才继续）：

```bash
scope=(-channel-app-id 123 -env prod -table all \
  -from 2026-03-01T00:00:00+08:00 -until 2026-04-01T00:00:00+08:00 \
  -snapshot mysql-frozen-01 -target ch-analytics-01)
./sdk-event-migrate -mode preflight "${scope[@]}" -state-dir /private/preflight
./sdk-event-migrate -mode history "${scope[@]}" -state-dir /private/history -page-pause 100ms
./sdk-event-migrate -mode verify "${scope[@]}" -state-dir /private/verify -manifest /private/N.jsonl
```

- `-env prod|test`，`-table all|event|chat`（默认 all）。`chat` 包括仅存在于旧普通事件表的 `role_chat`；重叠时核对原文和结构化字段，采用聊天表时间与数据，冲突隔离。普通事件与聊天 ID 碰撞也隔离。范围为 RFC3339 毫秒精度的 `[from, until)`，按上海自然日从新到旧，窗口内 `(created_at,id)` 正序，每页 2,000 条，累计 10,000 条或约 16 MiB、窗口结束时刷写。一次一个任务；实时积压、源库负载、合并压力过高时增加 `-page-pause` 或停迁移。
- `preflight` 仅读 MySQL。每窗口进度的 `Types` 记录每种源事件的行数、无效数、归档/事件时间范围（Unix 毫秒）和普通事件缺少角色投影的数量。按协议人工复核 `MissingRole`，不把空字段纳入账号统计。正式迁移前解决时间规则及所有未解释异常。预检不代替目标库权限测试和回退演练。
- `history` 只写 ClickHouse。按 ID 跨两表查询已有记录，内容一致跳过，不同隔离。保留完整原文，比较时忽略 JSON 空白与键顺序，按精确数字文本保守比对（`1` 与 `1.0` 等差异需复核）。`Done` 表示窗口扫描结束，不代表无异常或已验收。
- `verify` 重新读取冻结 MySQL 生成 H，按 ID 核对目标；反向以 `FINAL` 翻页，对原始多版本逐字段比对，只允许完全一致的重试。目标必须与 H 和 Worker 清单 N 的并集一致。任何缺失、额外、冲突、隔离均返回非零。需检查整个命令退出码和全部窗口，单个 `Verified` 不代表全局通过。已经合并消失的冲突只能结合外部记录核对。

## 清单和恢复

Worker 默认不生成实时清单，`preflight` 和 `history` 不依赖它。若要执行 `verify` 或 `reverse`，切换前就要配置 Worker 的 `manifest` 或 `SDK_EVENT_WORKER_MANIFEST`；事后开启无法补齐先前的实时记录。结清在途、未知写入和重投后固定核验边界，汇集所有实例受限 JSONL 文件的完整冻结副本作为 `-manifest`；每行包含 `id, chat, sha256, channel_app_id, env, created_ms`。允许完全一致的重复，按本次范围在内存索引。只有确认无任何实时新增时才可提供空文件；无法证明清单完整时不得验收。另行核对上游业务流水、死信、权限和查询，不以复制一致证明业务无漏报。

每个模式和范围单独指定私有 `-state-dir`（本地持久盘，限制目录权限/ACL，支持原子重命名）。`-snapshot` 和 `-target` 是操作员核实的不可变标识，不是连接串。必须将它们与实际端点和快照绑定；程序不探测数据库身份。禁止不同目录并发处理重叠范围。`scope.json` 绑定模式、范围、源、目标和转换规则版本。转换逻辑变更须升级 `migrationVersion`。窗口 `.json` 记录游标、计数和 `.jsonl` 已提交字节数；后者保存 ID、摘要或异常类型，不保存业务原文。不要手改游标或单独删除状态文件。

遇到基础设施、写入或检查点错误立即停止，排查后用相同参数重跑。异常退出残留 `running` 目录时，先确认旧进程已退出并保存现场，再手工移除空锁目录。仅 `history` 续跑已提交前缀；未记进度的批次重新比对，写入结果未知时先确保目标可一致读取。其他模式全量重扫。异常隔离后进度可能前进，但退出非零；修复后按新快照、独立目录重新执行。保留旧目录作为审计依据。

## 已批准的反向补齐

先停迁移和新 Worker、冻结 ClickHouse 范围、核销在途和死信；确保旧库无并发写。以**全部**逻辑 ID 覆盖范围分批运行，不从切换时间或迁移断点推断新增。单独指定回退方向的快照和目标标识。例如：

```bash
./sdk-event-migrate -mode reverse -approve-reverse -manifest /private/N.jsonl \
  -snapshot ch-frozen-02 -target mysql-original-01 -state-dir /private/reverse \
  -channel-app-id 123 -env prod -table all \
  -from 2026-03-01T00:00:00+08:00 -until 2026-04-01T00:00:00+08:00
```

只补 N 中有据且 MySQL 两表都没有的目标记录；已存在且一致则跳过，冲突停止。使用普通 INSERT，提交前在事务内回读核对，保留旧库独有行。操作按批提交，不是整个范围一个事务。修复问题后重跑全范围，复核全部差集、重投和权限后才恢复旧 Worker 和后台。ClickHouse 不可读时先恢复可读副本或备份，不承诺立即无损回退。
