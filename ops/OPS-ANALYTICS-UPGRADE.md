# 正式服不间断升级与 `ops_analytics` 历史迁移手册

> **已在运行运营分析的存量库**：本手册的五阶段无停机说明针对初次接入。升级三级数据范围前先阅读 [SSO 与 MySQL 增量](OPS-ANALYTICS-SSO.md) 和 [ClickHouse 开服/在线迁移](OPS-ANALYTICS-SERVER-KEY.md)。旧排序键必须安排停写窗口迁移，不能只覆盖前后端或重跑全量 DDL。使用新版历史回填工具前也须完成迁移。

> **适用范围**：从正式服基线版本 **`e7a860d2caf2`**（`middle-platform-git-e7a860d2caf2-20261222-103436-linux-amd64.tar.gz`，且 MySQL `config_center` 已执行 `V0041`–`V0043`）不间断升级至 **`9dbe0a70b972` 及以上**版本。
>
> **核心变化**：全量启用事件与 `role_chat` 统一经 NATS `SDK_OPS_ANALYTICS` 由 `analytics-service` 结构化写入 ClickHouse `ops_analytics`（含隐私隔离的 `dwd_chat_message`，不存 `raw_data`）；上线运营分析台 `/analytics/`、Streamable HTTP MCP 与飞书确定性监控引擎；废除 `sdk_event_archive`、`eventArchive` 开关、`defaultArchive` 开关、「事件记录」页及 `sdk-event-worker`。

---

## 0. 升级原则与总览

严格按以下 5 阶段执行，**先增后切、先旁路后主干、先排空再回溯、观察后再清理**。前 4 阶段均纯增量/可逆，随时可无损回滚：

1. **阶段 1**：数据库（MySQL + ClickHouse）与 NATS 增量准备（0 影响线上）。
2. **阶段 2**：旁路部署并启动 `analytics-service` 与 `analytics-web`，平滑 reload Nginx（0 影响线上）。
3. **阶段 3**：修改 `sdk-service` / `sdk-admin` 配置并零停机滚动升级主干服务。
4. **阶段 4**：等待旧流排空后停掉 `sdk-event-worker`，执行幂等历史数据回溯（`orders` / `archive` / `chat`）。
5. **阶段 5**：线上验收；观察 **24–72 小时**无误后清理旧库旧表旧流。

### 组件变更矩阵

| 组件 | 变更摘要 | 升级影响 |
| --- | --- | --- |
| `config-center` / `config-center-access` | 无代码变更 | 自动跳过重启（**0 中断**） |
| `sdk-core` | 订单支持可选 `product_id` / `product_name`（V0045） | 多实例 Nginx 摘流滚动重启（**0 中断**） |
| `sdk-service` | 全量事件与 `role_chat` 统一发往 `SDK_OPS_ANALYTICS`；兼容忽略旧 YAML 中残留的 `eventArchive:` 键 | 多实例 Nginx 摘流滚动重启（**0 中断**） |
| `sdk-admin` | 移除「事件记录」页与保存开关；聊天监控改查 ClickHouse `ops_analytics.dwd_chat_message`（无 `raw_data`） | 单实例重启约 1–2 秒，仅管理后台短暂刷新 |
| `admin`（中台前端） | 移除事件记录页、事件保存开关、聊天原始 JSON | 静态覆盖（自动保留 `admin/config.js`） |
| `analytics-service` + `analytics-backfill` | **新增**独立分析后端（NATS 消费、订单同步、看板 / MCP / 飞书监控） | 独立单实例新服务（**0 影响线上**） |
| `analytics-web` | **新增**独立运营分析前端（`/analytics/`） | 独立静态目录（**0 影响线上**） |
| `sdk-event-worker` | **下线**（职责并入 `analytics-service`） | 待主干切完且旧流排空后再停 |

---

## 1. 发布包构建（Windows 构建机）

> `publish/package.ps1` 在每次运行结束时会清理 `dist/` 下旧的 `middle-platform-*-linux-*.tar.gz`，因此**必须先打 `analytics-service` 包并重命名**，再打主干全量包。

```powershell
# 假设在仓库根目录 middle-platform/ 下执行
$hash  = (git rev-parse --short=12 HEAD).Trim()
$stamp = Get-Date -Format 'yyyyMMdd-HHmmss'

# 1) 构建 analytics-service + analytics-backfill 包并立即重命名
.\publish\package.ps1 -Arch amd64 -Service analytics-service -Version "analytics-git-$hash-$stamp"
Move-Item `
  "dist\middle-platform-analytics-git-$hash-$stamp-linux-amd64.tar.gz" `
  "dist\analytics-service-git-$hash-$stamp-linux-amd64.tar.gz" -Force

# 2) 构建主干四服务 + 中台前端 admin
.\publish\package.ps1 -Arch amd64 -Service all -IncludeAdmin -Fast -Version "git-$hash-$stamp"

# 3) 构建运营分析前端 analytics-web（产出 analytics-web/dist/）
Push-Location analytics-web
npm.cmd ci --no-audit --no-fund
npm.cmd run build
Pop-Location
tar -czf "dist\analytics-web-git-$hash-$stamp.tar.gz" -C analytics-web\dist .
```

> **说明**：ClickHouse 初始化 SQL（`db/clickhouse/ops_analytics_standalone.sql` 与 `db/clickhouse/ops_analytics_replicated.sql`）不在 tar.gz 内，部署时直接从仓库读取执行。

---

## 2. 阶段 1：数据库、ClickHouse 与 NATS 增量准备（纯新增，0 影响）

### 2.1 MySQL `config_center` 补跑 V0044–V0045

先确认 `V0041`–`V0043` 已在正式库生效，再按顺序执行（MySQL 8 在线 DDL，无锁表）：

```bash
mysql -h <mysql-host> -P <mysql-port> -u <admin_user> -p config_center \
  < sql/incremental/V0044__game_order_updated_at_index.sql

mysql -h <mysql-host> -P <mysql-port> -u <admin_user> -p config_center \
  < sql/incremental/V0045__game_order_product.sql
```

- `V0044`：为 `game_order` 增加 `(updated_at, id)` 索引，用于增量订单同步。
- `V0045`：为 `game_order` 增加可空列 `product_id`、`product_name`（旧版 `sdk-core` 无感知）。
- **本阶段切勿删除** `sdk_event_archive` 与 `sdk_chat_message`。

### 2.2 MySQL 新建独立分析库 `ops_analytics`

```sql
CREATE DATABASE IF NOT EXISTS ops_analytics
  CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
```

导入 12 张 `analytics_*` 表（含 5 张 MCP/监控核心表、2 张历史兼容表及 5 张 SSO 表）。全量脚本只创建缺失的表。已有库还需按 [SSO 升级说明](OPS-ANALYTICS-SSO.md#2-数据库和服务) 按顺序执行 `sql/ops_analytics/migrations/V0001`–`V0004`。使用旧 HMAC 模式的监控也需执行 `sql/ops_analytics/migrations/V0003__monitor_scope.sql` 与 `V0004__query_window.sql`。切换单点登录请见 [运营分析 SSO 接入](OPS-ANALYTICS-SSO.md)。

```bash
mysql -h <mysql-host> -P <mysql-port> -u <admin_user> -p ops_analytics \
  < sql/full/ops_analytics.sql
```

直接复用现有 MySQL 账号即可快速上线：`database.dsn` 指向 `/config_center`，`analyticsDb.dsn` 复用同一账号并把库名改为 `/ops_analytics`。若现有账号仅授权了 `config_center`，补一条授权：

```sql
GRANT ALL PRIVILEGES ON ops_analytics.* TO '<existing_mysql_user>'@'%';
FLUSH PRIVILEGES;
```

> **可选（后续权限收敛时再执行）**：新建 `analytics-service` 专用最小权限账号：
>
> ```sql
> CREATE USER IF NOT EXISTS '<analytics_mysql_user>'@'%' IDENTIFIED BY '<STRONG_PASSWORD>';
> GRANT SELECT ON config_center.* TO '<analytics_mysql_user>'@'%';
> GRANT SELECT, INSERT, UPDATE, DELETE ON ops_analytics.* TO '<analytics_mysql_user>'@'%';
> FLUSH PRIVILEGES;
> ```

### 2.3 ClickHouse 初始化 `ops_analytics`（Docker Compose）

单机实例执行 `db/clickhouse/ops_analytics_standalone.sql`；集群执行 `db/clickhouse/ops_analytics_replicated.sql`（已包含 `dwd_chat_message`、`product_id/product_name` 及全部 5 张 `SQL SECURITY DEFINER` 视图，**无需**再单独执行 `db/clickhouse/migrations/`）。

使用 `docker compose exec -T` 直接调用容器内的 `clickhouse-client`（宿主机无需安装客户端，容器内也无需指定 `--host` / `--port`；若不进 compose 目录，也可改为 `docker exec -i <ch_container> clickhouse-client ...`）：

```bash
cd <clickhouse-compose-dir>
read -rs -p 'ClickHouse admin password: ' CH_PASS; echo

# 初始化库、表、物化视图与 5 张 SQL SECURITY DEFINER 语义视图
docker compose exec -T <ch_service> clickhouse-client \
  --user <ch_admin_user> --password "$CH_PASS" --multiquery \
  < /path/to/ops_analytics_standalone.sql

unset CH_PASS
```

**账号快速上线策略**：
- `analytics-service` 的 `clickhouse.dsn`、`sdk-admin` 的 `archive.clickhouseDSN` 以及 `analytics-backfill` 直接复用现有 ClickHouse 读写账号即可（DSN 末尾库名改为 `/ops_analytics`），**无需先建 `analytics_rw`**。
- **`clickhouse.readOnlyDsn` 务必先留空 `""`**：**不要**填入现有读写账号（`analytics-service` 启动时会强校验 `readonly=1` 且不得拥有底表权限，填读写账号会导致启动直接失败）。留空时，NATS 实时采集、订单同步、历史回溯、中台聊天监控、全部参考看板与导出、全部标准 MCP 工具、全部内置飞书监控模板均**正常运行**；仅暂不开启「自定义只读语义 SQL」。

> **可选（后续开启「自定义只读语义 SQL」/ 权限收敛时再执行）**：
>
> ```bash
> cd <clickhouse-compose-dir>
> read -rs -p 'ClickHouse admin password: ' CH_PASS; echo
>
> docker compose exec -T <ch_service> clickhouse-client \
>   --user <ch_admin_user> --password "$CH_PASS" --multiquery <<'SQL'
> -- 读写账号（供 analytics-service 与 sdk-admin 使用）
> CREATE USER IF NOT EXISTS analytics_rw IDENTIFIED BY '<STRONG_RW_PASSWORD>'
>   DEFAULT DATABASE ops_analytics;
> GRANT SELECT, INSERT, ALTER, CREATE, DROP ON ops_analytics.* TO analytics_rw;
>
> -- 只读隔离账号（供 MCP / 监控语义 SQL 使用，严格仅限 5 张语义视图）
> CREATE USER IF NOT EXISTS analytics_ro IDENTIFIED BY '<STRONG_RO_PASSWORD>'
>   DEFAULT DATABASE ops_analytics
>   SETTINGS readonly = 1;
>
> GRANT SELECT ON ops_analytics.v_roles TO analytics_ro;
> GRANT SELECT ON ops_analytics.v_orders TO analytics_ro;
> GRANT SELECT ON ops_analytics.v_daily_activity TO analytics_ro;
> GRANT SELECT ON ops_analytics.v_server_open TO analytics_ro;
> GRANT SELECT ON ops_analytics.v_server_online TO analytics_ro;
> SQL
>
> unset CH_PASS
> ```
>
> - 若执行 `CREATE USER` / `GRANT` 报权限不足（`access_management` 未开启），请在 Compose 中为管理员账号开启 `CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT=1`（或在挂载的 `users.d/*.xml` 中配置 `<access_management>1</access_management>`）。
> - 严禁授予 `analytics_ro` 对 `ops_analytics.dwd_chat_message` 或任何 `dwd_*` 明细底表的查询权限。
> - 建好 `analytics_ro` 后，将 `ANALYTICS_CLICKHOUSE_RO_DSN` 填入配置并重启 `analytics-service` 即可立即启用自定义语义 SQL。

> **连接说明**：`docker compose exec -T` 仅用于人工运维命令；`analytics-service`、`sdk-admin` 和 `analytics-backfill` 仍通过宿主机映射的 ClickHouse **Native 端口**（常见为 `9000` 或 `19000`）连接。

### 2.4 NATS JetStream

直接复用正式服现有 NATS 集群。新流 `SDK_OPS_ANALYTICS` 与 `SDK_OPS_ANALYTICS_DLQ` 会在服务启动时自动声明：

- 单节点 NATS：`replicas: 1`
- 3 节点 NATS 集群：`replicas: 3`
- 旧流 `SDK_EVENT_ARCHIVE` / `SDK_EVENT_ARCHIVE_DLQ` 保持不动，留给旧 `sdk-event-worker` 排空。

---

## 3. 阶段 2：旁路部署 `analytics-service` 与 `analytics-web`

> **顺序要求**：必须先启动 `analytics-service`，再滚动升级 `sdk-service`，确保新流消息实时被消费不堆积。

### 3.1 部署并启动 `analytics-service`（严格单实例）

1. 解压 `analytics-service-git-*.tar.gz` 中的 `bin/analytics-service` 与 `bin/analytics-backfill` 到 `/data/middle-platform/bin/`（权限 `0755`）。
2. 参考 `analytics-service/configs/config.yaml` 准备 `/data/middle-platform/config/analytics-service.yaml`（敏感凭据建议通过 Supervisor 受限环境变量注入）：
   - `ANALYTICS_MYSQL_DSN`：`config_center` MySQL DSN（可直接复用现有账号）
   - `ANALYTICS_DB_DSN`：独立 `ops_analytics` MySQL DSN（可直接复用现有账号，库名改为 `/ops_analytics`）
   - `ANALYTICS_CLICKHOUSE_DSN`：ClickHouse 读写 Native DSN（可直接复用现有账号，库名改为 `/ops_analytics`）
   - `ANALYTICS_CLICKHOUSE_RO_DSN`：**可选**；首次上线建议**留空 `""`**（严禁填读写账号）。待后续建好 `analytics_ro` 后再填入以开启自定义只读语义 SQL
   - `ANALYTICS_NATS_URL`：`nats://<nats-host>:4222`
   - `ADMIN_AUTH_SECRET`：仅 HMAC 模式需要（至少 32 字节）；SSO 模式改用 [SSO 上线手册](OPS-ANALYTICS-SSO.md) 的专用环境变量
   - `ANALYTICS_MONITOR_DASHBOARD_URL`：分析台外网地址（如 `https://mp.example.com/analytics/`）
   - 确认 YAML 中 `nats.enabled: true`（`replicas` 与 NATS 节点匹配）、`orderSync.enabled: true`、`mcp.enabled: true`、`monitor.enabled: true`。
3. 安装 Supervisor 配置（参考 [supervisor/analytics-service.conf.example](supervisor/analytics-service.conf.example)，**全集群只启动 1 个实例**，避免监控巡检与订单同步重复执行）：

```bash
sudo supervisorctl reread
sudo supervisorctl update
sudo supervisorctl status analytics-service
curl -fsS http://127.0.0.1:8241/health/ready
```

### 3.2 部署 `analytics-web` 并平滑 reload Nginx

1. 解压 `analytics-web-git-*.tar.gz` 到 `/data/middle-platform/analytics-web/`（若已有线上 `config.js`，注意保留）。
2. 确认 `/data/middle-platform/analytics-web/config.js` 内容：

```js
window.__ANALYTICS_CONFIG__ = {
  apiBase: '',
  authMode: 'hmac' // SSO 模式需与后端同时切换为 'sso'
}
```

3. 在 Nginx 站点配置（参考 [nginx/middle-platform.conf](nginx/middle-platform.conf)）中补充：

```nginx
upstream analytics_service {
    server 127.0.0.1:8241;
    keepalive 16;
}

# 在 HTTPS server 内新增，继承 server 级 proxy_set_header Host $host。
location = /api/analytics/auth/sso/callback {
    access_log off;
    proxy_next_upstream off;
    proxy_pass http://analytics_service;
}

location ^~ /api/analytics/ {
    proxy_pass http://analytics_service;
    proxy_buffering off;
    proxy_read_timeout 120s;
}

location = /analytics {
    return 301 /analytics/;
}

location ^~ /analytics/ {
    alias /data/middle-platform/analytics-web/;
    index index.html;
    try_files $uri $uri/ /analytics/index.html;
}
```

> `proxy_buffering off` 与 `proxy_read_timeout 120s` 用于兼容 Streamable HTTP MCP 与大报表 CSV 导出。

```bash
sudo nginx -t && sudo nginx -s reload
```

---

## 4. 阶段 3：主干服务零停机滚动升级

### 4.1 提前修改配置（旧进程仍在运行，无中断）

1. **`/data/middle-platform/config/sdk-service.yaml`** 新增 `analytics:` 块（或通过环境变量 `SDK_ANALYTICS_ENABLED=true`、`SDK_ANALYTICS_URL=nats://...` 注入）：

```yaml
analytics:
  enabled: true
  url: "nats://<nats-host>:4222"
  replicas: 1   # 3 节点 NATS 集群填 3
```

> **先保留旧的 `eventArchive:` 块不要删**：新版 `sdk-service` 已兼容忽略该字段（仅打一条弃用提示日志），保留它可确保随时无损回滚旧版二进制。

2. **可选（聊天监控无缝衔接）**：在重启 `sdk-admin` 前，先预跑一遍阶段 4 的 `analytics-backfill -source chat`，这样切换瞬间历史聊天已在 `ops_analytics.dwd_chat_message` 中可查。

3. **`/data/middle-platform/config/sdk-admin.yaml`**（或环境变量 `SDK_ADMIN_ARCHIVE_STORAGE`、`SDK_ADMIN_CLICKHOUSE_DSN`）：

```yaml
archive:
  storage: clickhouse
  clickhouseDSN: "clickhouse://<ch_user>:<CH_PASSWORD>@<ch-host>:<ch-native-port>/ops_analytics"
```

### 4.2 执行零停机滚动发布

```powershell
# 多节点正式服（顺序逐台滚动，不改 CLB）
.\publish\rolling.ps1 -Version "git-<hash>-<stamp>" -SkipBuild

# 单节点正式服
.\publish\publish.ps1 -Version "git-<hash>-<stamp>" -SkipBuild
```

`publish-remote.sh` 会自动完成：
- 原子替换二进制并保留线上 `/data/middle-platform/admin/config.js`；
- `config-center` 二进制与运行中进程哈希一致，自动跳过重启；
- `sdk-core`（2 实例）与 `sdk-service`（4 实例）逐个 Nginx 摘流 → Supervisor 重启 → 连续 3 次 `/health/ready` 200 → 恢复流量；
- `sdk-admin` 单实例重启约 1–2 秒（仅影响管理后台，游戏服与玩家流量 0 中断）。

---

## 5. 阶段 4：排空旧 `sdk-event-worker` 与幂等历史回溯

### 5.1 停掉旧 `sdk-event-worker`

全部节点的 `sdk-service` 滚动完毕后，旧流 `SDK_EVENT_ARCHIVE` 不再有新消息写入。等待 1–3 分钟确认其 pending 归零后停止：

```bash
# 如已安装 nats CLI，先确认 Pending 为 0
nats stream info SDK_EVENT_ARCHIVE

sudo supervisorctl stop sdk-event-worker
```

### 5.2 执行历史数据回溯（全幂等，可重复执行）

> 大数据量（百万级以上）可加 `-from 2026-10-01 -to 2026-11-01` 按时间窗口分段错峰执行，避免打满 ClickHouse IO。

1. **回溯历史订单**（MySQL `config_center.game_order` → `ops_analytics.dwd_game_order`）：

```bash
/data/middle-platform/bin/analytics-backfill \
  -config /data/middle-platform/config/analytics-service.yaml \
  -source orders -batch-size 1000
```

2. **回溯历史事件**（旧 `sdk_event_archive` → `dwd_role_event` / `dwd_server_open` / `dwd_server_online`，自动跳过 `role_chat`）：

```bash
# 若旧归档在 ClickHouse（如 sdk_analytics）
/data/middle-platform/bin/analytics-backfill \
  -config /data/middle-platform/config/analytics-service.yaml \
  -source archive -archive-storage clickhouse \
  -archive-dsn "clickhouse://<user>:<STRONG_PASSWORD>@<ch-host>:<ch-native-port>/sdk_analytics" \
  -batch-size 1000

# 若旧归档在 MySQL（config_center）
/data/middle-platform/bin/analytics-backfill \
  -config /data/middle-platform/config/analytics-service.yaml \
  -source archive -archive-storage mysql -batch-size 1000
```

3. **回溯历史聊天**（旧 `sdk_chat_message` → `ops_analytics.dwd_chat_message`，仅迁移结构化字段，不含 `raw_data`）：

```bash
# 若旧聊天在 ClickHouse（如 sdk_analytics）
/data/middle-platform/bin/analytics-backfill \
  -config /data/middle-platform/config/analytics-service.yaml \
  -source chat -archive-storage clickhouse \
  -archive-dsn "clickhouse://<user>:<STRONG_PASSWORD>@<ch-host>:<ch-native-port>/sdk_analytics" \
  -batch-size 1000

# 若旧聊天在 MySQL（config_center）
/data/middle-platform/bin/analytics-backfill \
  -config /data/middle-platform/config/analytics-service.yaml \
  -source chat -archive-storage mysql -batch-size 1000
```

---

## 6. 阶段 5：上线验收与延迟清理

### 6.1 上线即时验收清单

- [ ] **健康探针**：所有实例（`config-center` / `sdk-core` / `sdk-service` / `sdk-admin` / `analytics-service`）`/health/ready` 均返回 `200`。
- [ ] **消费与同步**：`analytics-service` 日志显示 NATS 实时消费（`role_event` / `server_online` / `server_open` / `chat`）与 `orderSync` 正常推进且无持续错误。
- [ ] **ClickHouse 隐私隔离**（**仅启用 `analytics_ro` / `readOnlyDsn` 时执行**；留空 `readOnlyDsn` 快速上线时跳过）：
  ```bash
  cd <clickhouse-compose-dir>
  read -rs -p 'analytics_ro password: ' CH_RO_PASS; echo

  # 必须失败并返回权限拒绝（ACCESS_DENIED）
  docker compose exec -T <ch_service> clickhouse-client \
    --user analytics_ro --password "$CH_RO_PASS" \
    --query "SELECT count() FROM ops_analytics.dwd_chat_message"

  # 必须成功返回正常行数
  docker compose exec -T <ch_service> clickhouse-client \
    --user analytics_ro --password "$CH_RO_PASS" \
    --query "SELECT count() FROM ops_analytics.v_orders"

  unset CH_RO_PASS
  ```
- [ ] **中台管理端 `/admin/`**：已移除「事件记录」菜单与事件保存开关；聊天监控可查询历史+实时消息且无原始 JSON；请求 `/api/sdk/admin/event-records` 返回 `404`。
- [ ] **运营分析台 `/analytics/`**：参考看板、监控中心、MCP 与数据中心均可正常加载与鉴权。

### 6.2 观察 24–72 小时后的清理操作

确认线上稳定且无需回滚后再执行：

1. 删除 `sdk-event-worker` 的 Supervisor 配置与旧二进制，清理 `sdk-service.yaml` 中废弃的 `eventArchive:` 块。
2. 做好备份后删除旧 ClickHouse 库 `sdk_analytics`（如有）及旧 MySQL 表 `config_center.sdk_event_archive`、`config_center.sdk_chat_message`。
3. 清理渠道包 JSON 中残留的 `$.eventArchive` 键：

```sql
UPDATE config_center.sdk_channel_app
SET config = JSON_REMOVE(config, '$.eventArchive')
WHERE JSON_CONTAINS_PATH(config, 'one', '$.eventArchive');
```

4. 在 NATS 删除已排空的旧流 `SDK_EVENT_ARCHIVE` 与 `SDK_EVENT_ARCHIVE_DLQ`（**保留** `SDK_OPS_ANALYTICS` / `SDK_OPS_ANALYTICS_DLQ`）。
5. 可选：确认无需回滚后，执行 `sql/incremental/V0047__drop_default_archive.sql` 移除 `config_center.sdk_event_definition.default_archive` 列及其 `CHECK` 约束（历史增量 `V0032`/`V0034`/`V0039`/`V0040`/`V0042` 保持不变）。

---

## 7. 回滚预案（阶段 5 清理前随时可用）

1. 将 `sdk-admin.yaml` 的 `archive.storage` / `archive.clickhouseDSN` 改回旧配置。
2. 使用旧发布包 `middle-platform-git-e7a860d2caf2-20261222-103436-linux-amd64.tar.gz` 执行滚动回滚（`sdk-service.yaml` 中保留的 `eventArchive:` 块会立即重新生效）。
3. 重新启动 `supervisorctl start sdk-event-worker` 消费旧流。
4. `V0044`、`V0045` 与新增的 `ops_analytics` 库对旧版完全无感知，**无需回滚数据库结构**。
