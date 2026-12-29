# 打包与发布指南

内网单机和正式服双机共用同一套发布体系：**本地 `package.ps1` 打包 → 远端 `publish-remote.sh` 按环境清单 `publish/envs/<env>.json` 执行替换、重启与 `/health/ready` 验活**。

> 服务器 Supervisor、Nginx、sudo 权限与 `upstream-control.sh` 首次初始化见 [ops/README.md](../ops/README.md)；数据库迁移永远手工执行，见 [db/README.md](../db/README.md)。

## 环境清单（`publish/envs/`）

| 环境 | 文件 | 模式 | 托管组件 | 重启方式 |
| --- | --- | --- | --- | --- |
| 内网服 | `envs/intranet.json` | `simple` | 6 个二进制 + `admin` + `analytics-web` | 直接 `supervisorctl restart` + 连续 3 次 Ready |
| 正式服 01 | `envs/prod-01.json` | `rolling` | 核心 4 二进制 + `admin` + `analytics-web` | 多实例走 Nginx 摘流滚动，`sdk-admin-1` 直接重启 |
| 正式服 02 | `envs/prod-02.json` | `rolling` | 6 个二进制 + `admin` + `analytics-web` | 同 `prod-01`，另单独重启 `analytics-service` |

远端脚本只安装当前环境清单中声明的 `components`（例如 `prod-01` 会跳过全量包中的 `analytics-service`），并通过 `/proc/<pid>/exe` 的 SHA-256 对比跳过未变化的实例重启。

## 1. 本地打包（Windows PowerShell）

产物输出到 `dist/middle-platform-<version>-linux-<arch>.tar.gz`（单服务包为 `<service>-<version>-linux-<arch>.tar.gz`）。

```powershell
# 全量后端（6 个 Linux ELF 二进制，不含前端与 SQL）
.\publish\package.ps1 -Version v1.0.0

# 全量后端 + 两个前端（admin + analytics-web，不含 SQL）
.\publish\package.ps1 -IncludeAdmin -Version v1.0.0

# 单服务打包（支持 config-center | sdk-core | sdk-service | sdk-admin | analytics-service | analytics-web | admin）
.\publish\package.ps1 -Service sdk-service -Version v1.0.1
.\publish\package.ps1 -Service analytics-service -Version v1.0.1
.\publish\package.ps1 -Service admin -Version v1.0.1
```

- 组合包（`-Service all` / `-IncludeAdmin`）**不包含 SQL**；单服务包（如 `config-center`、`analytics-service`）会附带对应 `schema.sql` 与活跃 `migrations/` 供人工审阅（不含 `archive/`），但发布脚本绝不自动执行 SQL。
- 可选参数：`-Arch amd64|arm64`（默认 `amd64`）、`-Fast`（前端依赖指纹匹配时复用 `node_modules`）。

## 2. 方式 A：手动上传并在服务器部署（推荐，内网与正式服通用）

首次使用将发布脚本与环境清单同步到服务器（脚本变化时再同步）：

```bash
mkdir -p /data/middle-platform/publish/envs /data/middle-platform/uploads
# 上传 publish/deploy-local.sh、publish/publish-remote.sh 与 publish/envs/*.json
chmod 755 /data/middle-platform/publish/*.sh
```

上传归档到 `/data/middle-platform/uploads/` 后在目标服务器执行：

```bash
# 内网全量更新（simple 模式）
bash /data/middle-platform/publish/deploy-local.sh \
  /data/middle-platform/uploads/middle-platform-v1.0.0-linux-amd64.tar.gz \
  --env intranet

# 正式服逐台滚动更新（rolling 模式）
bash /data/middle-platform/publish/deploy-local.sh \
  /data/middle-platform/uploads/middle-platform-v1.0.0-linux-amd64.tar.gz \
  --env prod-01

# 仅更新单个服务（须上传对应的单服务包）
bash /data/middle-platform/publish/deploy-local.sh \
  /data/middle-platform/uploads/sdk-service-v1.0.1-linux-amd64.tar.gz \
  --env prod-01 --service sdk-service

# 仅替换文件，不重启进程、不摘流
bash /data/middle-platform/publish/deploy-local.sh \
  /data/middle-platform/uploads/middle-platform-v1.0.0-linux-amd64.tar.gz \
  --env prod-01 --skip-restart
```

## 3. 方式 B：从本机通过 SSH 一键发布

先复制未跟踪配置模板并填写 SSH 连接信息（已加入 `.gitignore`，切勿提交）：

```powershell
Copy-Item .\publish\publish.config.example.json .\publish\publish.config.json
Copy-Item .\publish\rolling.config.example.json .\publish\rolling.config.json
```

```powershell
# 单机打包并发布
.\publish\publish.ps1 -Env prod-01 -Version v1.0.0 -IncludeAdmin

# 多机顺序发布（打包一次，逐台调用 publish.ps1 -SkipBuild；不操作腾讯云 CLB）
.\publish\rolling.ps1 -Version v1.0.0 -CheckOnly
.\publish\rolling.ps1 -Version v1.0.0 -IncludeAdmin
.\publish\rolling.ps1 -Version v1.0.1 -Service sdk-service
```

## 发布保障与边界

- **保护路径永不覆盖**：`config/`、`logs/`、`ops/`、`run/nginx/`、`admin/config.js`、`analytics-web/config.js`。
- **并发锁**：远端全程持有 `/data/middle-platform/.publish.lock`，防并发发布。
- **滚动行为（`rolling`）**：预检所有选中实例状态（必要时自动恢复健康的残留 `down` 实例）→ 原子替换文件 → 支持 `batch-v1` 时按组每轮至多 1 个实例并行摘流/重启/连续 3 次 Ready/恢复，旧版脚本自动回退串行；任一实例失败立即停止并保持该实例摘除，不自动回滚二进制。
- **单机滚动边界**：不控制外部 CLB，不提供自动二进制回滚；`sdk-admin-1` 与 `analytics-service` 为单实例，重启期间对应接口短暂不可用。

## 本地自测

```bash
python -I scripts/ci_publish_smoke.py
bash ops/nginx/test-upstream-control.sh
```
