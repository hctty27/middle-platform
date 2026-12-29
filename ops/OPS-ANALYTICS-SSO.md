# 运营分析 SSO 上线与回滚

不修改游戏客户端、SDK 上报协议或配置中心。存量 ClickHouse 必须单独核查开服、在线排序键；旧键须先停写迁移。默认仍为 `hmac`；`sso` 和 `hmac` 互斥，SSO 故障时不会接受旧管理密钥。

## 1. 请 SSO 管理员确认

以下按仓库示例域名填写，正式域名不同时整体替换。所有 URL 必须为 HTTPS，前端与分析 API 同源。

| 项目 | 值 |
| --- | --- |
| App Code | `ops-analytics` |
| 首页 | `https://mp.skybluek.com/analytics/` |
| 授权跳转（GET） | `https://mp.skybluek.com/api/analytics/auth/sso/callback?tk={TICKET}` |
| Webhook（POST） | `https://mp.skybluek.com/api/analytics/auth/sso/webhook` |
| 订阅 | `user_banned`，原因 `banned` / `resigned` |

部署前拿到首位超级管理员的 SSO **数字 id**，不是手机号、用户名或 App Code。建议准备两名管理员。核实平台将 App Key 用作签名 Secret，ticket 必须短时有效、一次性、限定本应用。平台凭据应经安全渠道交付，曾在聊天中传递的真实密钥建议换新后部署。

默认由门户点击应用进入。直接打开工作台会先检查会话，未登录时显示“SSO 登录”，按钮走后端 `/api/analytics/auth/sso/login`，默认跳至 `https://sso.szjtnet.com` 门户。**不要把 `/oauth/ticket` 当成登录页**。如有专用入口，配置同源 `ANALYTICS_SSO_LOGIN_URL`；只有平台能原样回传 `state` 时才在该 URL 中使用 `{STATE}`。匹配时直接建立会话；未携带 `state` 的门户回调要求用户在两分钟内确认账号，以防登录串号。携带错误 `state` 则拒绝。

## 2. 数据库和服务

1. 备份独立的 **MySQL `ops_analytics`**，先按库的现状手工执行 SQL，再更新后端和前端。打包和启动均不自动迁移；不走 `config_center` 的版本序列。服务账号需该库的 SELECT、INSERT、UPDATE、DELETE。
   - 新库：[全量建表](../db/full/ops_analytics.sql)，包内 `sql/full/ops_analytics.sql`。旧库若还没有 SSO 表，先用全量脚本补齐缺失表。
   - **已上线 SSO 的旧库**：备份后，在独立 MySQL `ops_analytics` 库中，按编号依次完整执行 `db/ops_analytics/migrations/` 下的增量脚本：[V0001 个人 MCP](../db/ops_analytics/migrations/V0001__personal_mcp.sql)、[V0002 用户三级授权](../db/ops_analytics/migrations/V0002__data_scope.sql)、[V0003 监控和告警范围](../db/ops_analytics/migrations/V0003__monitor_scope.sql)、[V0004 可查数据天数窗口](../db/ops_analytics/migrations/V0004__query_window.sql)。已完成前期升级可按顺序跳过已执行脚本。四个脚本均可重复执行，须各自在同一连接完整运行。启动服务不会自动执行 SQL。检查 `analytics_user.data_scopes_json`、`max_lookback_days`、规则和告警的 `region_id`、`server_group_id` 和 `idx_game_scope`、告警的 `env`。全量脚本不会修改已存在的表。用有 ALTER 权限的账号在低峰期执行，确认 `analytics_mcp_key.owner_user_id` 及其唯一索引 `uk_mcp_owner`、`analytics_mcp_audit_log.sso_user_id` 已生成。旧记录新增字段为 NULL，不根据创建者推断使用人。不要把 SQL 执行到 ClickHouse 或配置库。
   - 上线前复核原只读用户和游戏范围：切换后**原只读也能用 AI、导出汇总、用个人 Key 查询授权游戏的语义视图（可能含用户、订单明细）**。仅限制原始批量导出入口不能阻止通过多次查询获取明细。`mcp.enabled` 控制 MCP 服务；自定义 SQL 和 SQL 监控必须配好 `clickhouse.readOnlyDsn` 或 `ANALYTICS_CLICKHOUSE_RO_DSN`，仅使用专用只读账号（见 [ClickHouse 配置](OPS-ANALYTICS-UPGRADE.md)），禁止复用读写账号。
2. **存量 ClickHouse**：另行备份，按 [开服、在线同号服迁移](OPS-ANALYTICS-SERVER-KEY.md) 检查并迁移；不能只重跑全量建表。`analytics-service` 和 `analytics-backfill` 启动均检查两张表的排序键，旧键会被拒绝。
3. 按 [原升级流程](OPS-ANALYTICS-UPGRADE.md) 发布新版前后端并保留运行时配置。后端 [示例](../analytics-service/configs/config.yaml) 可与旧 YAML 兼容。优先通过服务进程的受限环境注入凭据，并确保 Supervisor 子进程能读取。也可在服务器 `/data/middle-platform/config/analytics-service.yaml` 的 `auth.sso` 下填写带引号的 `appSecret`，限制文件和备份仅服务账号及必要运维人员可读。**不要将密钥写进前端、仓库、启动命令或日志**。旧版后端不识别 `appSecret`，回退到旧版前须删除该字段并按原方式注入密钥。

| 环境变量 | 配置 |
| --- | --- |
| `ANALYTICS_DB_DSN` | 独立分析库，或在 `analyticsDb.dsn` 配置；SSO 不允许回退到业务配置库 |
| `ANALYTICS_AUTH_MODE` | `sso`，也可改后端 `auth.mode`；环境变量优先 |
| `ANALYTICS_SSO_APP_SECRET` | 签名密钥必填。非空环境变量优先；未设置、为空或仅含空白时读取 `auth.sso.appSecret`，两处都没有有效值则拒绝启动 |
| `ANALYTICS_SSO_APP_CODE` | 可选，默认 `ops-analytics` |
| `ANALYTICS_SSO_BOOTSTRAP_ADMIN_IDS` | 首次启用时必须提供尚未注册的管理员数字 ID，多个用英文逗号分隔；也可用 `auth.sso.bootstrapAdminIds` 数组 |
| `ANALYTICS_SSO_LOGIN_URL` | 可选，平台提供的主动登录地址，留空使用门户 |

3. 确保系统时间同步。服务向 `auth.sso.baseUrl` 下的 `/oauth/ticket` 发起签名 POST，默认请求超时 5s。保留单实例部署：已登录会话保存在 MySQL，但未确认的登录和 Webhook nonce 在本机内存中；进程重启后未确认用户需重新发起登录。
4. 服务启动时检查表与可用管理员。初始化 ID 仅在**首次创建**用户时赋予超管，不会提升已存在的账号，更不能解封。首次登录验证完成后移除初始化 ID。不得用“首个登录者即管理员”代替配置。所有超管被 SSO 停用时须核实身份并配置另一位未注册管理员，不能绕过 SSO 禁用。

## 3. 反向代理与前端

在现有 HTTPS 站点保留 `/analytics/` 静态目录。按 [Nginx 配置示例](nginx/middle-platform.conf) 启用分析服务代理与精确的 callback 路由。沿用现有 `analytics_service` upstream，代理传递浏览器原始 Host（非默认端口要包含端口）和 Origin，禁止缓存认证响应，不跨域开放 Cookie。示例：

```nginx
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
```

上面假设 `server` 级已配置 `proxy_set_header Host $host;`。同时检查负载均衡、网关及错误日志的 URL 脱敏，不能记录 `tk`、Cookie、签名或完整请求头。SSO 签名不覆盖事件正文，建议向平台索取出口网段，并在网关对 Webhook 增加来源限制。Webhook 每次重试需新签名、时间戳与 nonce，事件 ID 保持不变。校验时间差不超过 5 秒，nonce 为 16 位小写字母和数字，30 秒防重放；事件 ID 使用 UUIDv7。事务成功后才返回 HTTP 200，失败需监控平台重试结果。

重启分析服务，在已部署的 `/analytics/config.js` 同步切换：

```js
window.__ANALYTICS_CONFIG__ = { apiBase: '', authMode: 'sso' }
```

确保运行时配置不被长期缓存。SSO 模式忽略自定义 API 域名。Session Cookie 固定为 `analytics_session`，仅 HTTPS、HttpOnly、SameSite=Lax，路径 `/api/analytics/`。默认绝对有效期 12h、空闲 2h，可在 `auth.sso.expire`、`auth.sso.idleTimeout` 调整。写请求校验 Origin 和 `X-Analytics-Request: 1`；业务请求的 `X-Analytics-User` 必须与当前会话中的 SSO ID 一致，防止另一个标签页换号后误操作。

## 4. 授权、下线及验收

- 普通用户首次登录为待授权。超管进入 **系统管理 → 用户权限**，勾选业务权限和数据范围。可选全部游戏、整款游戏、大区或指定区服组；可跨游戏混选。显式勾选父级会继承未来新增的下级，逐个选满子级不会提升为父级。存量整游戏授权保持不变，部分授权只存入 `analytics_user.data_scopes_json`，不向旧游戏授权表写入对应游戏。历史空范围仍无权查游戏数据及领取 Key。网页和个人 MCP 每次请求重新鉴权，页面刷新或客户端重新连接可更新菜单和工具列表。
- `viewer` = 完整查询（含参考看板、汇总导出、语义 SQL、字段指南、个人 MCP 和查看监控）；`operator` = 查询 + 监控（包括 SQL 规则管理）；`super_admin` = 全部游戏与系统管理。用户、通知渠道、历史 Key 回收、调用及操作审计、原始批量导出仅限超管。保留原数据库编码，不重写用户及游戏授权。旧版内置 AI 工作台与钉选看板已下线（历史表保留不删）。
- 已授权用户首次进入 **数据中心 → 我的 MCP** 时自动领取个人 Key（`oap_`），一人一个，明文仅本次返回。将配置复制到受信任的客户端，不要发送给 AI、贴到工单或提交仓库。遗失后本人重置并更新所有客户端。超管停用后旧 Key 永久失效；重新开放后由本人再次进入领取新 Key。登录退出或强制退出只撤销网页会话，不撤销个人 Key。
- 本地禁用、SSO 封禁或离职停用个人 Key 及该账号创建的历史手动 Key；恢复本地账号不会自动恢复密钥。超管降权只停用其历史手动 Key，个人 Key 跟随新权限。历史共享 Key 保留原有权限，不自动绑定用户；切换个人 Key 后逐个核对并吊销不再使用的旧 Key。SSO 模式不再允许创建或编辑手动 Key。已保存的定时监控由系统运行，人员交接时应复核规则和接收渠道。
- 本地启用不会解除 SSO 封禁。当前协议没有解封事件；须由 SSO 管理员确认解封和恢复流程，禁止登录时自动重置封禁状态。系统管理的操作日志显示最近 200 条记录。
- 联调使用测试账号：确认门户跳转、票据失效/重用被拒、手工密钥无法调用 `/v1` 业务接口、未授权用户看不到数据、指定游戏外的查询/导出/规则 ID 操作返回 403、查询用户不能修改监控、最后一个有效管理员不能被本地禁用或降权。用同一 Key 验证查询、跨游戏拒绝、监控加权和降权，检查调用审计中的 SSO ID，重置后旧 Key 应失效。验证多浏览器会话及个人 Key 被封禁后下一次请求失败；重复事件只记一次；现有共享 MCP Key、健康检查与数据采集不受影响。部署时需要真实平台验证，不以模拟服务代替。

### 三级范围验收

- 看板默认 `env=prod`；勾选包含测试服使用 `env=all`（prod 和 test）。大区、区服组、渠道包多选；具体区服在「更多」。大区与区服组同时筛选时取交集。“全部”仅指当前授权范围。
- 角色、活跃、订单及首次注册/付费使用**当前**游戏下的环境和渠道包绑定，不依赖开服记录。部分授权或指定大区/组时，未绑定、环境不匹配、无效归属的数据不计入；不限定节点的整游戏总计仍可包含未绑定业务数据，但不将其猜配到具体服的榜单。正式和测试按各自的绑定成对过滤，同包不能串环境。
- **本版不支持按历史绑定归属**。改绑后，旧数据也会随当前绑定改变可见范围。对已发生跨组改绑或需要保留原可见范围的游戏，勿直接开放部分授权；先核对历史归属。
- 开服和在线直接按上报的游戏、环境、大区、区服组和服号统计，在线还区分 5 分钟时间槽，不按渠道包拆分。旧表已合并丢失的记录不能靠迁移复原。验收时用不同组两个同号服和同一组多个包，核对在线总数、名称、订单、排行榜、监控、导出及同一个人 Key 的结果。新查询在 `server_ids` 传 `get_filters` 返回的 `server_key`，无需解析；历史裸服号在可见范围内匹配全部同号服，需逐项复核旧规则。
- 监控每条规则绑定一个整游戏、整大区或单组，不允许改绑。多选时新建规则需明确选择单个范围。旧规则和历史告警按整游戏保留，不下放给部分授权人员。默认监控列表仅看正式服规则及明确记录为正式服的事件；勾选包含测试服也会显示混合环境和未记录环境的历史事件。存量定时规则不会因列表筛选改变执行范围。
- 用只获单组授权的账号检查：指定父大区仍只能查该组；指定兄弟组应拒绝；不能预览、创建、修改或删除整区规则。用相同个人 Key 验证降权后不能读取原范围。不要把历史共享 Key 交给部分授权人员。

## 5. 回滚

回退前先阅读 [ClickHouse 回滚边界](OPS-ANALYTICS-SERVER-KEY.md)。旧程序无法识别精确 `server_key`，也可能合并同号服。回退三级授权前必须先暂停所有使用精确服号或大区/区服组的规则，确认没有在途评估任务，再恢复匹配的旧服务与页面。旧引擎会忽略范围并按整游戏运行，不能让旧服务继续运行这些规则。保留新增字段与索引，禁止旧管理页修改已配置部分授权的用户及规则；回退期间这些用户不会自动得到整游戏授权。

仅回退个人 MCP 功能：在维护窗口恢复配套的上一版 SSO 后端与前端，保留 SSO 配置、新字段和索引。旧后端不识别个人凭据的摘要，不能使用新的个人 Key；旧版管理页可能列出个人记录，不要编辑或删除 `role='personal'` 或 `owner_user_id IS NOT NULL` 的行。回退之前停用已领取的个人 Key，重新升级后由管理员重新开放、用户重新领取，避免旧凭据再次生效。不回滚数据库快照覆盖上线后的禁用、离职和审计记录。

如需回退整个 SSO：

仅在受控维护窗口回滚。恢复后端 `auth.mode` 和前端 `authMode` 为 `hmac`，确认没有环境变量覆盖，注入受控的 `ADMIN_AUTH_SECRET` 并重启分析服务。不得开放双认证。保留新表和审计数据；切回 SSO 前撤销遗留会话，并与平台核对、补齐回滚期间的封禁事件（HMAC 模式不接收 SSO Webhook）。
