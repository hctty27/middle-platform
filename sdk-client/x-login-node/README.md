# SDK Client (x-login-node)

Node.js 纯中台协议客户端（零第三方依赖，仅使用 Node 内置模块），统一提供给 `login` 和 `chat` 进程使用。本模块不包含游戏库表查询、行字段映射或游戏进程配置读取逻辑。

## 测试与分发

在 `middle-platform/sdk-client/x-login-node/` 执行以下命令运行单元测试（Node.js 18+）：

```bash
node --test test/*.test.js
```

分发方式为**直接复制单文件产物**：将 [src/hitalk-sdk-client.js](src/hitalk-sdk-client.js) 原样复制到各游戏的以下路径即可，业务代码通过 `require` 直接加载：

- `login/libs/hitalk-sdk-client.js`
- `chat/libs/hitalk-sdk-client.js`

> [!IMPORTANT]
> 请勿在游戏 `login/` 或 `chat/` 目录下执行 `npm install`（其 `package.json` 含历史本地/空版本依赖如 `"node-db": ""`），直接替换单文件 `hitalk-sdk-client.js` 即可，不会影响现有 `node_modules`。

## 导出能力

- **版本与参数校验**：
  - `VERSION`（与 `package.json` 及单文件首行注释版本号保持一致）
  - `isValidAppId(appId)`（与 Java/Go 中台一致，匹配 `^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`）
- **签名与验签**：`sign`、`verify`（`HITALK-HMAC-SHA256`，拒绝空白密钥，原始请求体字节验签与 5 分钟时间窗口校验）
- **配置与路径解析**：`resolveRuntime(config, isProduct, servicePath)`（按 `isProduct` 选择 `prod` / `test`，保留 `sdk_url` 路径前缀并拦截空白、反斜杠及 `..` / `/.` / `%2e` / `%2f` / `%5c` 等路径穿越）
- **安全传输与确认**：
  - `postJson` / `postJsonDetailed`（校验证书、严格要求 HTTP `200`、限制响应大小 64 KiB、支持硬超时与 `AbortSignal` 取消）
  - `confirmed`（严格校验 `{code: 0, data: true}`）
- **安全诊断摘要**：
  - `formatDiagnostic`、`sanitizeRequestId`、`sanitizeServerMessage`（输出与 Java `SdkException.toLogFields()` 一致的结构化摘要，如 `category=HTTP httpStatus=401 businessCode=401 requestId=... msg=...`，绝不泄露密钥、签名头、请求体或非 JSON 原始响应）
- **中台主动接口**：
  - `checkUser(input, dependencies)`：`POST /api/service/user/check/{env}`，异常和非法入参 fail closed 返回 `false`；支持可选 `onError(detail)` 回调输出安全诊断摘要
  - `postEvent` / `postEventDetailed(runtime, appId, event, dependencies)`：`POST /api/service/events/{env}`，拦截超过 64 KiB 的事件报文
  - `createEventReporter(config, isProduct, options)`：带在途并发上限（默认 32）和告警节流（默认 10s）的事件上报器，默认输出失败安全诊断摘要
- **回调入参解析与分页**：`parseRoleQuery`、`parseServerQuery`、`parseRoleControl`、`page`
