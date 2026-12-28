# 运营分析 SSO 上线与回滚

仅切换 `analytics-web` 与 `analytics-service`。不修改中台管理端、数据采集或 ClickHouse。默认仍为 `hmac`；`sso` 和 `hmac` 互斥，SSO 故障时不会接受旧管理密钥。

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

1. 在独立的 **MySQL `ops_analytics`** 上执行 [全量幂等建表脚本](../db/full/ops_analytics.sql)。新旧库均用同一个文件，发布包对应 `sql/full/ops_analytics.sql`，不走 `config_center` 的版本序列。新增 `analytics_user`、`analytics_user_game`、`analytics_auth_session`、`analytics_sso_event`、`analytics_auth_audit`，不覆盖原有数据。服务账号需该库的 SELECT、INSERT、UPDATE、DELETE。
2. 按 [原升级流程](OPS-ANALYTICS-UPGRADE.md) 先发布新版前后端并保留运行时配置。后端 [示例](../analytics-service/configs/config.yaml) 可与旧 YAML 兼容。优先通过服务进程的受限环境注入凭据，并确保 Supervisor 子进程能读取。也可在服务器 `/data/middle-platform/config/analytics-service.yaml` 的 `auth.sso` 下填写带引号的 `appSecret`，限制文件和备份仅服务账号及必要运维人员可读。**不要将密钥写进前端、仓库、启动命令或日志**。旧版后端不识别 `appSecret`，回退到旧版前须删除该字段并按原方式注入密钥。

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

- 首位管理员登录后进入 **系统管理 → 用户权限**。普通用户首次登录为待授权，分配角色和游戏后可点击“刷新权限”。游戏范围分为指定游戏、全部游戏、不分配；空列表不会授予全量访问。权限变更在下一次后端请求生效，已打开的页面刷新以更新菜单。
- 只读可查授权游戏的看板、监控和个人钉选；运营还可管理规则、使用已启用的 AI 和导出汇总；仅超管可管理用户、通知渠道、MCP、审计和导出原始明细。历史共享工作区保留在 `middle-platform-admin`，不会自动复制给 SSO 用户；个人工作区使用 `sso:<id>`。原有旧版工作台仍由 `legacy_ai=1` 控制。
- “退出登录”仅结束当前运营分析会话，不会退出公司门户。“强制退出”撤销目标用户全部会话；本地禁用、SSO 封禁和离职同时停用由该 SSO 身份创建的个人 MCP Key。超管降权也停用个人 Key。既有共享 Key 仍独立认证，切换时需清点、回收或轮换可能由个人持有的历史 Key 和共用管理密钥。
- 本地启用不会解除 SSO 封禁。当前协议没有解封事件；须由 SSO 管理员确认解封和恢复流程，禁止登录时自动重置封禁状态。系统管理的操作日志显示最近 200 条记录。
- 联调使用测试账号：确认门户跳转、票据失效/重用被拒、手工密钥无法调用 `/v1` 业务接口、未授权用户看不到数据、指定游戏外的查询/导出/规则 ID 操作返回 403、只读无写入权限、最后一个有效管理员不能被本地禁用或降权。验证多浏览器会话被封禁后下一次请求失败；重复事件只记一次；现有共享 MCP Key、健康检查与数据采集不受影响。部署时需要真实平台验证，不以模拟服务代替。

## 5. 回滚

仅在受控维护窗口回滚。恢复后端 `auth.mode` 和前端 `authMode` 为 `hmac`，确认没有环境变量覆盖，注入受控的 `ADMIN_AUTH_SECRET` 并重启分析服务。不得开放双认证。保留新表和审计数据；切回 SSO 前撤销遗留会话，并与平台核对、补齐回滚期间的封禁事件（HMAC 模式不接收 SSO Webhook）。
