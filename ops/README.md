# 生产运维配置

生产目录统一为 `/data/middle-platform`。本目录提供 Supervisor、Monit 和 Nginx 配置模板及运维脚本。整个 `ops/` 不进入发布包，管理员首次部署时手动复制所需文件，后续独立维护；应用发布不会上传或覆盖这些文件。

本阶段不包含 MySQL 备份、Binlog 归档或数据库恢复脚本。

SDK Service 所有已启用的游戏事件、区服事件与 `role_chat` 统一经 `SDK_OPS_ANALYTICS` 由 `analytics-service` 结构化写入 ClickHouse `ops_analytics`（聊天明细表为 `dwd_chat_message`，无 `raw_data`）。旧 `sdk_event_archive`、`eventArchive` 开关与 `sdk-event-worker` 已移除。正式服不间断升级与历史数据迁移步骤见 [OPS-ANALYTICS-UPGRADE.md](OPS-ANALYTICS-UPGRADE.md)。

## 进程与实例拓扑

| 服务组 | Supervisor program | 实例 | 本机监听端口 |
|---|---|---:|---|
| 配置中心 | `config-center:config-center-1..2` | 2 | 8201–8202 |
| SDK Core | `sdk-core:sdk-core-1..2` | 2 | 8211–8212 |
| SDK Service | `sdk-service:sdk-service-1..4` | 4 | 8221–8224 |
| SDK Admin | `sdk-admin:sdk-admin-1` | 1 | 8231 |

四个服务组均只监听 `127.0.0.1`，由本机 Nginx 接收外部流量。多个 Config Center 和 SDK Core 实例通过共享 MySQL 协调：Webhook 投递使用数据库租约，SDK Core 订单发货使用行锁、`SKIP LOCKED` 和租约。SDK Core 的 `orderNotify.workers` 是每进程配置，2 个实例会把总 Worker 数放大为单实例值的 2 倍，请按 MySQL 与游戏回调承载能力配置。

`config-center-access` 不属于当前 2/2/4/1 拓扑，保持可选且默认不启用。

### MySQL 连接池容量

示例配置的每实例连接池上限为 Config Center 20、SDK Core 30、SDK Service 10、SDK Admin 10。按 2/2/4/1 计算，理论最大连接数为：

`2 × 20 + 2 × 30 + 4 × 10 + 1 × 10 = 150`

这是连接池上限之和，不代表启动后立即建立 150 条连接。MySQL `max_connections` 还要为管理连接、迁移工具、监控和其他应用预留余量。上线前请按实际 DSN、并发和 MySQL 规格核对；不要只按单实例配置估算。

SDK Core 的 `orderNotify.workers: 4` 是每进程配置，2 个实例最多同时运行 8 个发货 Worker；Config Center 每实例 Webhook 并发为 4，2 个实例合计最多 8 个投递并发。

## Supervisor

模板：`supervisor/middle-platform.conf`。

本部署按要求让 Go 实例以 `root` 运行：Supervisor 的 systemd unit 必须由 root 启动，模板中的每个 program 显式设置 `user=root`。SSH 发布账号仍建议使用独立的 `deploy` 用户，不要为了运行 Go 程序而开放 root SSH 登录。root 运行会扩大应用漏洞的影响范围，请确保二进制、YAML、日志目录和发布权限只允许可信管理员修改。

9 个 Go 实例的 Supervisor 环境变量都设置 `GOMEMLIMIT=128MiB`，软限制预算合计 1152 MiB。它不是 RSS/cgroup 硬上限；Go Runtime 管理的内存会更积极触发 GC，但二进制映射、内核代管内存和部分外部内存不在该限制内。若要硬性隔离，后续仍需单独配置 cgroup v2。

Supervisor 使用四个异构分组：`config-center`、`sdk-core`、`sdk-service`、`sdk-admin`。组内进程名在 Supervisor 中带组前缀，例如 `config-center:config-center-1`。可以使用 `supervisorctl status config-center:*`、`supervisorctl restart sdk-core:*` 等命令按组管理。

**从现有单机 2/4/10 缩容到 2/2/4/1 时注意：** 修改 Supervisor 分组的 `programs` 会让受影响分组在 `supervisorctl update` 时重新部署，不能按无损逐实例滚动发布处理。请先备份配置并安排维护窗口，确认全部 9 个进程 RUNNING 和 Ready，再启用新的 Nginx upstream 和后续滚动发布。

如果服务器已有同名 program，先备份并合并配置，不要重复定义。SSH 发布用户也必须能够通过 Supervisor control socket 执行 `supervisorctl status/restart`；按实际发行版配置 socket 所属组和权限，不要把管理 socket 暴露给普通业务用户。完成配置后：

```bash
sudo supervisorctl reread
sudo supervisorctl update
sudo supervisorctl status
```

Supervisor 自身由 systemd 管理并设置开机启动。Debian/Ubuntu 常见 unit 名称为 `supervisor`，RHEL/CentOS 常见为 `supervisord`；先用 `systemctl list-unit-files | grep -E 'supervisor|supervisord'` 确认实际名称，再执行 `sudo systemctl enable --now <unit>`。

模板采用 `autorestart=unexpected`、`startsecs=3`、`startretries=5`、`stopsignal=TERM`、`stopwaitsecs=40` 和 `stopasgroup=true`。正常 SIGTERM 退出不会被当成异常退出重新拉起。`startsecs=3` 仅缩短 Supervisor 的进程存活确认时间，不代表业务已就绪；发布脚本仍会要求 `/health/ready` 连续 3 次成功。Go HTTP 优雅关闭超时为 30 秒，Supervisor 最多等待 40 秒后才会强制终止。

**应用此配置前请注意：** `ops/` 不随发布包上传，提交到仓库不会自动更改服务器的 Supervisor 配置。需人工将模板更新到服务器实际加载的配置文件，并在维护窗口执行 `supervisorctl reread`、`supervisorctl update`；`update` 会重启受影响的进程组。本次四个服务组的实例数量与分组成员发生变化，不能当作逐实例无损滚动更新。应用后用 `supervisorctl status` 和各实例 `/health/ready` 验证状态。

## Monit

Monit 由 systemd 独立管理，不交给 Supervisor 管理。它只负责检测已经进入 Supervisor RUNNING 状态但 HTTP 不再响应的进程，并通过 `monit/restart-supervisor-program.sh` 将逻辑实例名映射为 `group:program` 后请求 Supervisor 重启。进程退出、启动失败仍由 Supervisor 自己处理。 Monit 检查和重启脚本共享 `/data/middle-platform/.publish.lock`（需要系统提供 `flock`，通常由 util-linux 提供）；部署持有锁时 Monit 会跳过本轮操作，Monit 正在重启时发布会在改文件前退出，避免并发重启。

主配置 `/etc/monit/monitrc` 需包含：

```
set daemon 10
```

将 `monit/middle-platform.conf` 安装到主配置实际 include 的目录（常见为 `/etc/monit/conf-enabled/` 或 `/etc/monit/conf.d/`），然后：

```bash
sudo chmod 0755 /data/middle-platform/ops/monit/check-http-live.sh
sudo chmod 0755 /data/middle-platform/ops/monit/restart-supervisor-program.sh
sudo monit -t
sudo systemctl enable --now monit
sudo monit reload
sudo monit status
```

Monit 每 10 秒检查一次，连续 3 个周期 Liveness 失败后才重启实例。它不使用 Readiness 作为重启条件：MySQL 暂时不可用时，`/health/ready` 返回 503，但 `/health/live` 保持 200，避免数据库故障触发应用重启风暴。

确保 Monit 运行用户可以调用 `supervisorctl status/restart`，并能打开共享的 `/data/middle-platform/.publish.lock`（默认 systemd Monit 以 root 运行）。Supervisor 与 Monit 的 unit 均应设置开机自启；检查状态可用 `systemctl status <unit>`、`monit status` 和 `supervisorctl status`。

## Nginx 与安全滚动发布

Nginx 站点配置统一为 [`nginx/middle-platform.conf`](nginx/middle-platform.conf)，同一个文件内包含四组 upstream、HTTP/HTTPS、SSL、API location、公共代理参数和 Vue 管理后台。四个 upstream 初始配置保存在 Git 仓库根目录 [`run/nginx/`](../run/nginx/)，仅供首次部署手动复制或参考，不随发布包交付；服务器实际运行状态保存在 `/data/middle-platform/run/nginx/`，由滚动发布控制脚本维护。首次创建方式见 [Nginx 运维说明](nginx/README.md)。

项目不提供 Nginx 或 Supervisor 的安装脚本，也不会自动覆盖系统配置。管理员手动将站点配置复制到 `/etc/nginx/conf.d/middle-platform.conf`，按 Nginx 运维说明创建三个动态 upstream 状态文件，并在 `/etc/nginx/nginx.conf` 的 main context 设置 `worker_shutdown_timeout 75s`。Supervisor 继续使用本目录的单文件模板 `supervisor/middle-platform.conf`，由管理员按服务器现有 Supervisor 配置方式加载。

站点配置的 80/443 监听使用 `backlog=8192`，其有效值受内核 `net.core.somaxconn` 约束。仓库提供 [`sysctl.d/99-listen-backlog.conf`](sysctl.d/99-listen-backlog.conf)，需手动安装到 `/etc/sysctl.d/` 并执行 `sysctl --system`；修改后必须重启 Nginx 而非仅 reload。安装和校验步骤见 [Nginx 运维说明](nginx/README.md#监听队列与突发建连)。

当前采用 Nginx Open Source 被动健康检查（`max_fails=1 fail_timeout=10s`），观察真实请求的连接/超时失败；它不会主动轮询 `/health/ready`。故障实例暂时避开，超过失败窗口后通过后续真实请求重新尝试。滚动发布时则由发布脚本将单个实例标记为 `down`、reload Nginx、等待旧 worker 排空，再重启该实例并验证 3 次连续 Ready，最后重新加入 upstream。

首次部署须从仓库手动复制 `ops/nginx/upstream-control.sh` 到服务器 `/data/middle-platform/ops/nginx/upstream-control.sh` 并设置 0755 执行权限。使用 Monit 时也须手动复制 `ops/monit/check-http-live.sh`、`ops/monit/restart-supervisor-program.sh` 到服务器对应目录，并设置 0755 权限。日常发布不会更新这些脚本；如有变更，须由管理员在非发布期间手动同步。

SSH 发布用户必须拥有动态 upstream 状态目录和共享发布锁的写权限，并拥有受限的免密 sudo 权限，只允许执行实际路径下的 `nginx -t`、`nginx -T` 和 `systemctl reload nginx`。不要授予部署用户不受限制的 sudo。

发布前在本地 `publish/publish.config.json` 配置 SSH 连接信息，`remoteDirectory` 使用 `/data/middle-platform`。固定的 2/2/4/1 实例清单由发布脚本定义，无需重复配置；可选的 `config-center-access` 可通过 `services` 配置。默认发布会按实例逐个滚动，不执行 `supervisorctl restart all`。发布前可自动恢复选中范围内已标记 down 且 Supervisor RUNNING、连续 3 次 Ready 返回 HTTP 200 的实例，并确认 Nginx worker 换代；健康、配置或恢复检查失败则在替换应用文件前停止。维护期间不要发布仍需人为摘除的服务。若实例重启或 Ready 失败，发布停止并保持该实例从 Nginx 摘除；不会自动回滚二进制。请手动同步新版 `ops/nginx/upstream-control.sh` 以启用恢复功能。

## 测试提审大区类型升级

本次新增的大区类型为 `test_review`。它允许该大区下的区服组同时被渠道包的 `test` 和 `review` 两个独立绑定字段选用；SDK 对外请求环境及 `sdk_service_channel.env` 仍只有 `prod`、`test`、`review`。

已有数据库升级时，先备份并核对目标库，再在部署新版服务前手工执行对应脚本：

```bash
# 权威配置库：必须执行一次
mysql -u your_admin_user -p config_center < /data/middle-platform/sql/incremental/V0022__config_center_test_review_region_type.sql

# 只有部署了可选 config-center-access 时，才在副本库执行一次
mysql -u your_admin_user -p config_access < /data/middle-platform/sql/incremental/V0023__config_access_test_review_region_type.sql
```

V0022 只修改 `config_center.config_node` 的 `chk_config_node_env_type` CHECK 约束；V0023 只修改 `config_access.config_node` 的 `chk_replica_node_env_type` 约束，不迁移或改写节点数据。执行前确认目标表存在对应约束。两个脚本分别只执行一次，不要交叉库执行，也不要按版本号把所有增量 SQL 盲目连续执行。新建空库使用 `sql/full/config_center.sql` / `sql/full/config_access.sql`，全量结构已包含 `test_review`，无需再执行对应增量。新版服务启动会校验约束，DDL 不会由应用自动执行。

## 上报渠道配置键升级

已有 `chatAdapter` 配置的 `config_center` 库：先备份 `sdk_channel_app` 的配置，再在协调切换窗口暂停渠道配置写入，手工执行 [V0024](../db/incremental/V0024__rename_event_report_channel.sql) 并切换新版 SDK Service 和 SDK Admin。新旧 SDK Service 分别只读自己的键，不要跨越此迁移做无缝滚动，避免上报被拒绝；游戏的旧角色事件格式也需协调切换。若回滚到旧服务，须一并恢复旧键。新库没有旧配置时无需迁移数据。

## 日志时间规范

五个 Go 服务（Config Center、可选 Config Center Access、SDK Core、SDK Service）共用 `shared/logging`：日志记录自身的时间统一输出为北京时间（`Asia/Shanghai`，`+08:00`），精确到毫秒。Supervisor 收集的应用 stdout 日志保留该时间文本。Nginx access log 使用 `$time_iso8601`，并通过 `ops/systemd/nginx.service.d/10-timezone.conf` 将 `TZ=Asia/Shanghai` 仅设置给 Nginx 进程；安装步骤见 [Nginx 运维说明](nginx/README.md)。这不会修改服务器全局时区。

systemd journal 的时间显示遵循主机本地时区；如果主机时区不是北京时间，可在查看时临时指定，不必修改系统设置：

```bash
TZ=Asia/Shanghai journalctl -u nginx -u supervisor -u supervisord -u monit -n 100 --no-pager
```

数据库存储、MySQL 会话和内部 API 仍保持 UTC。日志展示时区转换不改变时间瞬间，不执行数据库数据迁移或业务时间加减 8 小时。

## 健康检查与数据库边界

五个 Go 服务都提供 `/health/live` 和 `/health/ready`。当前 2/2/4/1 对外流量由 Nginx 路由：

- `/api/config/` → Config Center
- `/api/core/` → SDK Core
- `/api/service/` → SDK Service
- `/api/sdk/admin/` → SDK Admin

健康探针直接访问各实例本机端口，例如：

```bash
curl -i http://127.0.0.1:8211/health/live
curl -i http://127.0.0.1:8211/health/ready
```

数据库连接池会在后续操作中尝试重建失效连接，但单条失败 SQL 不保证自动重放。不要对订单登记、支付确认等有副作用的写操作做无条件重试；应依靠现有幂等键、事务和数据库租约。

在预发布环境演练进程崩溃、HTTP 假死、MySQL 短暂断连、SIGTERM 和 Worker 任务恢复。不要在生产环境用真实订单做故障注入。

本阶段是单机多进程滚动部署，不提供跨机器故障切换、MySQL 高可用、自动二进制回滚或严格零错误保证。


SDK Admin 单实例 `8231` 在重启时管理 API 会短暂不可用；发布脚本不会强行摘除唯一 upstream 节点。首次部署必须先手工准备 `config/sdk-admin.yaml`（与配置中心相同的管理密钥）、`run/nginx/sdk-admin-upstream.conf` 和 Supervisor/Monit/Nginx 运行配置；因为 `ops/` 不随发布包上传，更新仓库不会修改线上系统配置。
