# 服务器运维配置

所有环境的运行根目录统一为 `/data/middle-platform`。整个 `ops/` **不进入发布包**，由管理员首次部署时手动复制并独立维护，日常应用发布不会上传或覆盖这些文件。

> 打包、环境清单（`publish/envs/*.json`）与日常发布命令见 [publish/README.md](../publish/README.md)；数据库基线与迁移见 [db/README.md](../db/README.md)。

## 目录结构

| 路径 | 用途 |
| --- | --- |
| `supervisor/middle-platform.conf` | 生产核心四服务 Supervisor 模板（2/2/4/1） |
| `supervisor/analytics-service.conf.example` | 运营分析服务 Supervisor 模板（`analytics-service`） |
| `nginx/middle-platform.conf` | 生产单文件 Nginx 站点配置（含四组 upstream、API 路由与管理后台） |
| `nginx/middle-platform-main.conf.example` | `/etc/nginx/nginx.conf` 顶层 `worker_shutdown_timeout 75s` 示例 |
| `nginx/upstream-control.sh` | 生产滚动发布 Nginx upstream 摘流/恢复脚本（支持 `batch-v1`） |
| `nginx/upstreams/*.conf` | 首次装机用的四组 Nginx upstream 初始模板（复制到服务器 `/data/middle-platform/run/nginx/`） |
| `sysctl.d/99-listen-backlog.conf` | 内核 `net.core.somaxconn = 8192` 调优模板 |
| `systemd/nginx.service.d/10-timezone.conf` | 仅针对 Nginx 进程的 `TZ=Asia/Shanghai` drop-in |

## 生产拓扑与端口

所有 Go 进程仅监听 `127.0.0.1`，由本机 Nginx 承接外部流量。

| 服务 | Supervisor program（正式服） | 实例数 | 本机端口 | 说明 |
| --- | --- | ---: | --- | --- |
| 配置中心 | `config-center:config-center-1..2` | 2 | `8201–8202` | 通过共享 MySQL 租约协调 Webhook |
| SDK Core | `sdk-core:sdk-core-1..2` | 2 | `8211–8212` | 通过行锁 + `SKIP LOCKED` 协调发货 |
| SDK Service | `sdk-service:sdk-service-1..4` | 4 | `8221–8224` | 无状态转发 + 异步发 NATS `SDK_OPS_ANALYTICS` |
| SDK Admin | `sdk-admin:sdk-admin-1` | 1 | `8231` | 单实例；重启时管理 API 短暂中断 |
| 运营分析 | `analytics-service` | 1 | `8251` | 仅部署在分析节点（`prod-02`）及内网测试服 |

- **内网单机环境**（`intranet`）使用单分组 `middle-platform:<service>-1`，各服务 1 实例（端口 `8201/8211/8221/8231/8251`），不做 Nginx 摘流，直接重启验活。
- **MySQL 连接池参考（正式服单机 2/2/4/1）**：默认上限 `2×20 + 2×30 + 4×10 + 1×10 = 150`；双机共享 MySQL 时需按 `2 × 150` 再为分析服务、管理连接与迁移预留余量。
- **内存与并发**：Go 实例模板默认设置 `GOMEMLIMIT=128MiB`（Go Runtime 软目标，非 cgroup 硬上限）；`sdk-core` 的 `orderNotify.workers` 与 `config-center` Webhook 并发均为每进程值。

## 首次初始化（正式服）

### 1. Supervisor

1. 将 `supervisor/middle-platform.conf`（以及分析节点的 `analytics-service.conf.example`）按服务器配置路径手动安装，确认配置文件、DSN、密钥与日志目录已就绪。
2. 模板使用 `autorestart=unexpected`、`startsecs=3`、`stopsignal=TERM`、`stopwaitsecs=40`、`stopasgroup=true`（匹配 Go 30s 优雅停机）。
3. 加载并确认 systemd 开机自启：
   ```bash
   sudo supervisorctl reread
   sudo supervisorctl update
   sudo supervisorctl status
   sudo systemctl enable --now supervisord   # Debian/Ubuntu 通常为 supervisor
   ```

### 2. Nginx、动态 upstream 与控制脚本

1. 复制站点配置与控制脚本（Windows 上传需确保 `.sh` 为 LF）：
   ```bash
   sudo cp /data/middle-platform/ops/nginx/middle-platform.conf /etc/nginx/conf.d/middle-platform.conf
   sudo chmod 0755 /data/middle-platform/ops/nginx/upstream-control.sh
   ```
2. 在 `/etc/nginx/nginx.conf` 顶层 main context（`events {}` / `http {}` 外）设置：
   ```nginx
   worker_shutdown_timeout 75s;
   ```
3. 首次手动复制 [`nginx/upstreams/*.conf`](nginx/upstreams/) 到服务器 `/data/middle-platform/run/nginx/`（切勿覆盖已有运行文件），并创建发布锁文件 `/data/middle-platform/.publish.lock`，归属部署用户（如 `deploy`）。
4. 为部署用户配置受限免密 sudo（仅允许实际路径的这 3 条命令，用 `visudo -cf` 校验）：
   ```text
   deploy ALL=(root) NOPASSWD: /usr/sbin/nginx -t, /usr/sbin/nginx -T, /usr/bin/systemctl reload nginx
   ```
5. 校验并重载：`sudo nginx -t && sudo systemctl reload nginx`。

### 3. 内核监听队列与日志时区

站点 `listen 80/443 backlog=8192` 受 `net.core.somaxconn` 限制；Nginx `$time_iso8601` 时区由 systemd drop-in 控制（不改系统全局时区，Go 服务统一输出北京时间 `+08:00`，数据库内部仍存 UTC）：

```bash
sudo install -D -m 0644 /data/middle-platform/ops/sysctl.d/99-listen-backlog.conf /etc/sysctl.d/99-listen-backlog.conf
sudo sysctl --system
sudo install -D -m 0644 /data/middle-platform/ops/systemd/nginx.service.d/10-timezone.conf /etc/systemd/system/nginx.service.d/10-timezone.conf
sudo systemctl daemon-reload
sudo nginx -t
sudo systemctl restart nginx   # listen backlog 与 TZ 均需 restart（维护窗口执行）
```

## 健康检查与手动摘流

- 所有 Go 服务提供本机探针：`GET /health/live`、`GET /health/ready`。
- Nginx 采用被动健康检查（`max_fails=1 fail_timeout=10s`），不启用 `non_idempotent` 重试，避免重复提交订单/支付 POST；HTTP 503 不触发摘除。
- 手动操作 upstream（需使用部署用户执行）：
  ```bash
  /data/middle-platform/ops/nginx/upstream-control.sh validate sdk-core 8211
  /data/middle-platform/ops/nginx/upstream-control.sh drain sdk-core 8211
  /data/middle-platform/ops/nginx/upstream-control.sh enable sdk-core 8211
  ```
- 运维脚本自测：`bash ops/nginx/test-upstream-control.sh`。
