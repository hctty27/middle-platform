# SDK Client (x-game-java)

Java 8 纯中台协议客户端，内置 Jackson 2.16.1 与 OkHttp 4.12.0，并通过 Shadow JAR 将运行时依赖重定位到 `com.hitalk.sdk.internal.*` 私有包名，避免与宿主游戏工程依赖冲突。本模块仅负责中台协议通信与签名验签；配置读取、业务参数组装与订单落库由游戏侧完成。公开配置接口及 `features` 的读取约定见 [渠道包动态功能配置](../game-config-features.md)。

## 构建与分发

本模块为独立 Gradle 工程（位于 `middle-platform/sdk-client/x-game-java/`），使用 **JDK 8** 执行以下命令运行单测并构建隔离产物：

```bash
./gradlew test shadowJar
```

隔离产物位于 `build/libs/hitalk-sdk-client-1.0.0.jar`（`*-plain.jar` 不是可独立分发的隔离产物）。游戏工程将该 JAR 复制到 `hitalk-h5-gameserver/libs/hitalk-sdk-client-1.0.0.jar`，并在 `build.gradle` 中通过 `compile files('libs/hitalk-sdk-client-1.0.0.jar')` 引入。如需本机联调 Maven 仓库，也可执行 `./gradlew publishToMavenLocal`。

## 初始化与基础配置

```java
SdkConfig config = SdkConfig.of(sdkUrl, sdkSecret, isProduct ? SdkEnv.PROD : SdkEnv.TEST);
SdkClient sdk = new SdkClient(config);
```

也可直接调用 `new SdkClient(sdkUrl, sdkSecret, "prod")` 或 `"test"`：

- `sdkUrl` 须为合法的 `http` / `https` 地址，不允许包含用户信息、查询串、锚点、反斜杠、空白字符及路径穿越片段（如 `..`、`/.`、`%2e`、`%2f`、`%5c`）；末尾多余斜杠会被自动规范化去除，路径前缀保留。
- `sdkSecret` 不可为空或仅包含空白字符，且保留原始字符不做静默裁剪。
- `env` 严格匹配 `"prod"` 或 `"test"`（也可使用 `SdkEnv.PROD` / `SdkEnv.TEST`），不提供默认回退。
- `appId` 须匹配 `^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`。

## 核心接口

### 1. 订单登记与支付通知地址

```java
sdk.registerOrder(appId, gameOrderId, amount, attach,
        new SdkClient.OrderIdentity(openId, roleId, originalServerId, currentServerId),
        new SdkClient.OrderProduct(productId, productName));
String notifyUrl = sdk.paymentNotifyUrl(appId);
```

- `amount` 单位为分（`1 <= amount <= 9007199254740991`），`attach` 不可为 `null`（UTF-8 编码不超过 4096 字节）。
- 旧版四参数重载 `registerOrder(appId, gameOrderId, amount, attach)` 仍可使用，不发送身份与商品字段；五参数重载不发送商品字段；同一订单重试时须保持首次登记的身份字段与商品字段（存在性及值）不变。
- 新规范 `OrderIdentity(openId, roleId, originalServerId)` / `OrderIdentity(openId, roleId, originalServerId, currentServerId)` 发送字符串 `open_id`、`role_id`、`original_server_id` 及可选 `current_server_id`（均非空、无首尾空白、无控制字符）。旧构造器 `OrderIdentity(int userId, int areaId, String openId)` 已标 `@Deprecated` 仅用于兼容老游戏服。
- 可选商品信息 `OrderProduct(productId, productName)` 对应 `product_id` 与 `product_name`（均为可选字符串，`null` 或空串序列化时省略，不得传 `null`）：SDK 直接透传非空值，由中台统一清洗归一化（去首尾空白、换行/制表转空格、移除其余控制字符、空值视作未传、按字符截断至 `128` / `256` 字符），不会因商品文案异常拒单。传入 `product == null` 时省略两个字段。这两个字段仅用于订单详情与运营分析（SKU 营收），不加入发货通知。
- 仅当服务端返回 HTTP 200、`code == 0` 且 `data.game_order_id` 一致、`data.registration_status == "REGISTERED"` 时正常返回，否则抛出 `SdkException`。

### 2. 普通事件上报、区服事件上报与订阅消息

```java
sdk.reportEvent(appId, "role_login", System.currentTimeMillis(), extMap);
sdk.sendSubscribe(appId, subscribeBody);
Map<String, Object> raw = sdk.post("/api/service/custom/test", appId, payload);
```

- `reportEvent(appId, event, eventTimeMs, ext)` 和 `reportServerEvent(gameCode, regionCode, serverGroupCode, event, eventTimeMs, ext)` 是唯一事件上报方法，必须传入顶层 Unix 毫秒时间。旧重载已删除。完整字段及事件名参见 [游戏事件迁移文档](../../admin/public/docs/game-event-migration.md)。
- 角色升级使用 `SdkEvent.roleLevelUp(role, levelUpAtMs)` 或 `SdkEvent.roleLevelUp(role, previousLevel, levelUpAtMs)` 上报 `role_level_up`：`role` 必须已设置非负 `role_level`（升级后等级），`previousLevel` 可选（非负，升级前等级）；中台需执行 `V0040`，默认仅归档不转发渠道。
- 关卡通过使用 `SdkEvent.roleStagePass(role, stageId, passAtMs)` 或 `SdkEvent.roleStagePass(role, stageId, stageName, previousStageId, passAtMs)` 上报 `role_stage_pass`：`role` 与非空 `stageId` 必填，`stageName`、`previousStageId` 可选（非 `null` 时不得为空白）；中台需执行 `V0042`，默认仅归档不转发渠道。
- `reportEvent` 调用 `POST /api/service/events/{env}`，要求序列化后的请求体不超过 **64 KiB**；仅 HTTP 200 且 `{code: 0, data: true}` 时正常返回。
- `reportServerEvent` 调用固定路径 `POST /api/service/events/server`，传入 `gameCode`、`regionCode`、`serverGroupCode`、`event` 和 `ext`；环境由中台从大区节点确定，不在 URL 或请求体中传环境。返回值为 `data` 中的逐渠道包分发结果（`total`、`success`、`failed`、`skipped`、`results`）。请求体上限同为 **64 KiB**；中台默认支持 `server_open`（玩心）和 `server_online`（方舟，需 V0034），标准协议 `ext` 必须包含 `server_id`、`server_name`，顶层 `event_time_ms` 为 Unix 毫秒；不接受 `ext.open_at_ms`；`server_open_type` 可选，整数 `1` 表示自动开服，`2` 表示手动开服；不传时中台默认补 `2` 并发送给玩心。对于 `server_online`，`ext` 必填 `server_id`、`server_name`、`online_count`；可选 `ios_online_count`、`android_online_count`、`pc_online_count`、`h5_online_count`、`other_online_count`，均为非负整数；省略则不转发，不传职业字段。SDK 将 `ext` 原样序列化并参与游戏级签名，不需要为该字段修改 SDK 方法签名。
- `sendSubscribe` 调用 `POST /api/service/subscribe/{env}`（使用更长的读取超时 Profile），同样要求 HTTP 200 且 `{code: 0, data: true}`。
- 所有请求均禁止重定向与自动重试，同步执行；超时或网络异常不代表中台未收到，是否重试由调用方根据业务幂等规则决定。

区服事件调用示例（Java 8）：

```java
import java.util.LinkedHashMap;
import java.util.Map;

Map<String, Object> ext = new LinkedHashMap<>();
ext.put("server_id", "1001");
ext.put("server_name", "一区");
Map<String, Object> report = sdk.reportServerEvent(
        "game001", "region001", "group001", "server_open", System.currentTimeMillis(), ext);
```

区服事件上报使用游戏级签名，不发送 `x-app-id` 或 `x-game-code`，也不在路径中包含环境；游戏身份由签名覆盖的请求体携带。签名原文为：

```text
HITALK-HMAC-SHA256\nPOST\nURL编码路径\n时间戳\nNonce\n请求体
```

密钥为客户端配置中的游戏密钥（`sdk_secret`），请求头仅包含 `x-timestamp`（Unix 秒）、`x-nonce`（16 位小写十六进制）和 `x-signature`（64 位小写十六进制）。参与签名的请求体字节与实际发送字节完全一致。

## 请求签名与入站验签

游戏与中台之间的订单登记、发货通知、事件、订阅及业务回调统一使用 `HITALK-HMAC-SHA256`，普通游戏接口随请求携带 `x-app-id`、`x-timestamp`（Unix 秒）、`x-nonce`（16 位小写十六进制）和 `x-signature`（64 位小写十六进制）。HMAC 密钥为 `sdk_secret` 的 UTF-8 字节，签名原文为以下 UTF-8 文本在最后一个换行后直接拼接**实际发送的原始请求体字节**：

```text
HITALK-HMAC-SHA256\n请求方法\nURL编码路径\nAppID\n时间戳\nNonce\n请求体
```

验签工具 `SdkRequestVerifier.verify(secret, expectedAppId, method, requestTarget, appId, timestamp, nonce, signature, body)` 要求：
- `method` 为 `POST`，`requestTarget` 取服务器实际收到的原始编码路径（不可含 `?`、`#` 或换行，不得信任客户端转发头）。
- `body` 为限制大小后读取的原始字节，不可反序列化后重新编码。
- 校验前后 5 分钟时间窗口，但不内置 nonce 去重，防重放与业务幂等需由接收方处理。

## 支付发货通知接入（`SdkPayNotification`）

`SdkPayNotification` 与具体 Web 框架解耦。HTTP 适配层须先校验路径且拒绝查询串，再限量读取原始请求体构造 `SdkPayNotification.Request`：

```java
byte[] body = SdkPayNotification.readBody(inputStream);
SdkPayNotification.Request sdkRequest = new SdkPayNotification.Request(
        method, rawPath, contentType, contentEncoding,
        appId, timestamp, nonce, signature, body);

final SdkPayNotification notification;
try {
    notification = SdkPayNotification.verify(sdkRequest, candidateSecrets);
} catch (SdkPayNotification.InvalidNotificationException e) {
    // 使用 e.getStatus() 返回 400 或 401 非成功响应
    return;
}

if (!notification.verifyTarget(targetSecret, expectedAppId)) {
    // 返回 401/403，拒绝处理
    return;
}

boolean accepted = gameConfirmPayment(notification); // 游戏核对本地订单、金额、渠道并确认到账或幂等已处理
// 成功返回 HTTP 200，响应体直接写入 notification.getNonce()；失败返回非 200
```

- `candidateSecrets` 与 `targetSecret`、`expectedAppId` 必须来自可信本地配置，不可直接信任请求头或未认证的 `attach`。
- 发货通知 `amount` 始终为游戏原始下单金额，折扣实付金额不进入通知；待人工发货订单仅在放行后通知，禁止发货订单不通知，SDK 接口无需变更。
- `verifyTarget` 通过后仍须在业务层核对 `notification.getGameOrderId()`、`notification.getAmount()`、`notification.getAttach()` 和 `notification.getAppId()` 是否与本地订单记录一致。

## 错误处理

请求失败时抛出继承自 `IOException` 的 `SdkException`：

```java
try {
    sdk.registerOrder(appId, gameOrderId, amount, attach);
} catch (SdkException e) {
    // 推荐直接记录 e.toLogFields()，或按 e.getCategory()、e.getHttpStatus()、e.getBusinessCode() 处理
} catch (IOException e) {
    // 兼容按 IOException 捕获的旧调用点
}
```

- `getCategory()` 区分 `NETWORK`、`TIMEOUT`、`HTTP`、`BUSINESS`、`INVALID_RESPONSE`、`ORDER_NOT_CONFIRMED`。
- `toLogFields()` 输出经过脱敏与长度限制的安全诊断字段（`category`、`httpStatus`、`businessCode`、`reason`、`requestId`、`cause`、`msg`），绝不包含密钥、签名头、请求参数或非 JSON 原始响应体。
- 入参或配置不合法直接抛出 `IllegalArgumentException`。
