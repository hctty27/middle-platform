# 游戏服务端事件上报协议迁移说明

适用：已完成新协议切换的游戏服务端。中台只接受本文件定义的新协议；旧版 event/ext 格式及旧 SDK 重载已移除。

## 1. 接口与签名不变

- 角色及聊天：POST /api/service/events/{env}，x-app-id 为渠道 AppID；沿用现有游戏 HMAC-SHA256 签名。
- 区服：POST /api/service/events/server，无 env、x-app-id、x-game-code；game_code、region_code、server_group_code 置于 Body，使用原游戏级签名。
- Content-Type: application/json；x-timestamp 为 Unix 秒，x-nonce 为 16 位小写十六进制，x-signature 为 64 位小写十六进制；签名覆盖实际发送的原始 Body，不能签名后修改。
- 请求上限 64 KiB；同步上报，不自动重试，不保证顺序或业务去重。

## 2. 游戏事件名与时间字段迁移

|业务|唯一 event|事件时间字段|
|---|---|---|---|
|登录|role_login|顶层 event_time_ms|
|创角|role_create|顶层 event_time_ms|
|下线|role_offline|顶层 event_time_ms|
|有效创角|role_create_effective|顶层 event_time_ms|
|活跃|role_active|顶层 event_time_ms|
|角色升级|role_level_up|顶层 event_time_ms|
|关卡通过|role_stage_pass|顶层 event_time_ms|
|聊天|role_chat|顶层 event_time_ms|
|开服|server_open|顶层 event_time_ms|
|在线|server_online|顶层 event_time_ms|

所有事件必须提供顶层 event_time_ms（正 int64，Unix 毫秒）。下线还必须提供 ext.login_at_ms（不得晚于 event_time_ms），它表示本次登录时间，并非旧协议兼容字段。只允许表中唯一事件名；旧事件名、旧时间字段、旧家族字段及字符串 active_value 均拒绝。所有事件必须在中台登记并启用，新事件还须配置对应平台映射。

## 3. 公共字段

role、sender、recipient 共用下列字段：

|字段|类型|要求|
|---|---|---|
|open_id|非空 string|必填，渠道用户 ID|
|role_id|非空 string|必填|
|role_name|非空 string|必填|
|original_server_id|非空 string|必填，创角区服，合服不变|
|original_server_name|非空 string|必填|
|current_server_id/current_server_name|string|可选，当前区服|
|role_level/vip_level|非负 int64|聊天 sender 的 role_level/vip_level 及角色升级 role 的 role_level 必填，其余可选|
|profession_id/profession_name|string|可选|
|reincarnation_level|非负 int64|可选|
|recharge_total_cent|非负 int64|可选，累计充值金额（分）|
|ip|string|可选|

family 使用 {"family_id":"f1","family_name":"家族"}，两个字段均须为非空字符串。可选字段没有真实值时省略，不传 null；字段名严格区分大小写，不传未知或重复字段。游戏可以复用完整角色对象，中台按渠道需要提取。

## 4. 新协议请求示例

以下 JSON 单独复制使用，示例时间为事件发生时间，不是签名头时间。

### 登录
```json
{"event":"role_login","event_time_ms":1793700000123,"ext":{"role":{"open_id":"u1","role_id":"r1","role_name":"角色甲","original_server_id":"s1","original_server_name":"一区"},"family":{"family_id":"f1","family_name":"家族"}}}
```
role 必填，family 可选。

### 创角
```json
{"event":"role_create","event_time_ms":1793700000123,"ext":{"role":{"open_id":"u1","role_id":"r1","role_name":"角色甲","original_server_id":"s1","original_server_name":"一区"},"os":"android","device_brand":"Huawei"}}
```
role 必填；os、device_brand 可选。

### 下线
```json
{"event":"role_offline","event_time_ms":1793700300456,"ext":{"role":{"open_id":"u1","role_id":"r1","role_name":"角色甲","original_server_id":"s1","original_server_name":"一区"},"login_at_ms":1793700000123}}
```
role、login_at_ms 必填；family 可选。

### 有效创角
```json
{"event":"role_create_effective","event_time_ms":1793700000123,"ext":{"role":{"open_id":"u1","role_id":"r1","role_name":"角色甲","original_server_id":"s1","original_server_name":"一区"},"effective_value":1}}
```
role 必填；effective_value 为非负 int64，可省略（默认 1，显式 0 保留）。不要传 active_value。

### 活跃
```json
{"event":"role_active","event_time_ms":1793700000123,"ext":{"role":{"open_id":"u1","role_id":"r1","role_name":"角色甲","original_server_id":"s1","original_server_name":"一区"},"active_value":42}}
```
role、active_value 必填；active_value 为非负 int64，不接受字符串；family 可选。不要传 effective_value。

### 角色升级
```json
{"event":"role_level_up","event_time_ms":1793700000123,"ext":{"role":{"open_id":"u1","role_id":"r1","role_name":"角色甲","original_server_id":"s1","original_server_name":"一区","role_level":20},"previous_level":19}}
```
role 必填且其中的 role_level 必填（非负 int64，表示升级后等级）；previous_level 可选（非负 int64，表示升级前等级，无值时省略，不传 null）。不包含 family、combat_power、currency_balance、role_created_at_ms。默认开启中台归档（V0040），暂不转发渠道平台；后续如需转发可通过管理后台补充平台映射。

### 关卡通过
```json
{"event":"role_stage_pass","event_time_ms":1793700000123,"ext":{"role":{"open_id":"u1","role_id":"r1","role_name":"角色甲","original_server_id":"s1","original_server_name":"一区","role_level":20},"stage_id":"100105","stage_name":"第一章-第5关","previous_stage_id":"100104"}}
```
role 与 stage_id（非空字符串）必填；stage_name、previous_stage_id 可选（非空字符串，无值时省略，不传 null）。默认开启中台归档（V0042），暂不转发渠道平台；后续如需转发可通过管理后台补充平台映射。

### 聊天
```json
{"event":"role_chat","event_time_ms":1793700000123,"ext":{"chat_type":"private","content":"你好","sender":{"open_id":"u1","role_id":"r1","role_name":"角色甲","original_server_id":"s1","original_server_name":"一区","role_level":80,"vip_level":5},"recipient":{"open_id":"u2","role_id":"r2","role_name":"角色乙","original_server_id":"s1","original_server_name":"一区"}}}
```
chat_type、content、sender 必填；private 必传 recipient，不传 family；family 必传 family，不传 recipient；local/cross_server 都不传两者；message_id 可选，不用于自动去重。发送端仅上报一次；方舟支持四种聊天类型，玩心不支持家族聊天。

### 开服
```json
{"game_code":"game001","region_code":"01","server_group_code":"test","event":"server_open","event_time_ms":1793700000123,"ext":{"server_id":"1001","server_name":"一区","server_open_type":2}}
```
外层六字段必填；server_id、server_name 必填，server_open_type 可选（1 自动、2 手动，默认 2）。仅向符合条件的玩心渠道包分发；环境由大区确定。

### 区服在线
```json
{"game_code":"game001","region_code":"01","server_group_code":"test","event":"server_online","event_time_ms":1793700000123,"ext":{"server_id":"1001","server_name":"一区","online_count":128}}
```
区服在线人数上报。外层六字段必填；server_id、server_name、online_count 必填，五类终端在线人数均可选，均为非负 int64，允许 0；无真实值时省略，不传 null，不默认补 0，不传 profession_id/profession_name。仅向符合条件的方舟渠道包分发 online，timestamp 转为 Unix 秒；默认不归档（渠道包可自行选择，已配置全部事件的包仍会归档）。

| ext 字段 | 类型 | 要求 |
|---|---|---|
| server_id | string | 必填，区服 ID（1–128 字符，首尾无空白） |
| server_name | string | 必填，区服名（1–256 字符，首尾无空白） |
| online_count | 非负 int64 | 必填，总在线人数 |
| ios_online_count | 非负 int64 | 可选，iOS 在线人数 |
| android_online_count | 非负 int64 | 可选，Android 在线人数 |
| pc_online_count | 非负 int64 | 可选，PC 在线人数 |
| h5_online_count | 非负 int64 | 可选，H5 在线人数 |
| other_online_count | 非负 int64 | 可选，其他 在线人数 |

## 5. Java SDK

```java
sdk.reportEvent(appId, "role_login", loginAtMs, ext);
sdk.reportEvent(appId, SdkEvent.roleLevelUp(role, previousLevel, levelUpAtMs));
sdk.reportEvent(appId, SdkEvent.roleStagePass(role, stageId, stageName, previousStageId, passAtMs));
Map<String, Object> result = sdk.reportServerEvent(
    gameCode, regionCode, serverGroupCode, "server_open", openAtMs, ext);
// onlineExt 包含 server_id、server_name、online_count 及可选终端人数
sdk.reportServerEvent(gameCode, regionCode, serverGroupCode, "server_online", onlineAtMs, onlineExt);
```

Java SDK 只保留带 long eventTimeMs 的新方法；不再提供旧重载。ext 不放事件主时间字段。使用实际发生时间，不要在重试时替换为当前时间。

## 6. 返回与联调

角色/聊天成功 HTTP 200、{"code":0,"message":"success","data":true}。参数错误 400、验签失败 401、渠道关闭 403、未找到 404、配置不支持 422、平台失败 502、超时 504。区服成功 HTTP 200，data 为 env、total、success、failed、skipped、results；存在失败时 HTTP 502 并保留逐包结果。重复上报可能重复投递；超时不代表未送达。

游戏已切换新协议。部署中台前先执行 V0028、V0029 数据库脚本，再部署服务端；已升级至 V0033 的库执行 V0034 后可上报区服在线，无需新增接口或修改 SDK；执行 V0040 后可上报角色升级（`role_level_up`，默认仅归档不转发渠道，并自动为存量渠道包补齐归档配置）；执行 V0042 后可上报关卡通过（`role_stage_pass`，默认仅归档不转发渠道，并自动为存量渠道包补齐归档配置）；先在测试环境验证十类默认事件及平台实际接收，再发布生产。平台 event/ext、字段类型、单位、业务默认值和签名不变。完整机器可读定义见 game-server.openapi.json。


> V0030：本文件字段列表为初始默认定义。中台管理后台「事件管理 → 事件定义」的已发布 Schema 为运行时校验依据。标准事件与自定义事件共用 Schema 校验器，修改字段前应与游戏开发方确认，平台映射独立维护。
