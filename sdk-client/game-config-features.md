# 渠道包动态功能配置

游戏服务端通过公开配置接口获取当前 AppID 对应的渠道包配置：

```http
GET /api/core/config/{env}/{appid}
```

接口无需签名。环境支持 `prod`、`test` 和兼容值 `review`（`review` 按测试环境读取）。接口响应外层结构不变，`data.features` 始终是当前请求环境对应的普通 JSON 对象，不会把 `test` / `prod` 包装层返回给游戏：

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "snKey": "app001",
    "zoneKey": "zone001",
    "features": {
      "checkText": 1,
      "textMaxLength": 200,
      "checkMode": "strict",
      "customOptions": {
        "enabled": true,
        "level": 2
      },
      "supportedLanguages": ["zh-CN", "en-US"]
    }
  }
}
```

## 后台存储结构

渠道包的完整 `config` 中，`features` 按环境保存两份：

```json
{
  "features": {
    "test": {
      "checkText": 1,
      "textMaxLength": 200
    },
    "prod": {
      "checkText": 0,
      "textMaxLength": 100
    }
  }
}
```

- `test` 是测试环境，`prod` 是正式环境。
- 后台使用两个独立 Tab 编辑；修改其中一份不会影响另一份。
- 每个环境必须是 JSON 对象，单环境最大 64 KiB；对象内部键名和值类型不设白名单。
- 每个环境可以有不同的键和值。值支持字符串、数字、布尔值、对象、数组和 `null`。
- 两个环境对象都必须存在，可以配置为空对象 `{}`；未配置整个 `features` 时接口返回空对象，不会回退到另一环境。缺少的功能键由游戏端按该功能的默认值处理。
- `review` 请求按测试环境处理，返回 `features.test`。

## 字段约定

- 未识别的键应忽略；游戏端只读取自己认识的功能键。
- `checkText` 首期约定整数 `1` 表示开启文本检测，整数 `0` 表示关闭；未配置时游戏端默认关闭。其他键应分别定义自己的类型、取值和默认值，不要将整个 `features` 统一解释为 0/1。
- 测试环境和正式环境独立配置；测试环境的变更不会影响正式环境。

## 存量数据迁移

已有版本的 `features` 是平铺对象。执行 [V0031](../db/incremental/V0031__channel_app_features_env.sql) 后，迁移脚本会把原对象完整复制到 `test` 和 `prod` 两份，确保升级前两个环境的行为一致；不会丢弃原有键值，也不新增表或列。执行前备份 `config_center.sdk_channel_app`，迁移后确认脚本末尾的 `features_missing_environment` 查询结果为 0。

## 安全边界

`features` 会直接通过公开配置接口返回给游戏端，不能放入 `appSecret`、游戏密钥、Token、密码或任何只应保留在服务端的敏感信息。需要保密的配置必须留在服务端专用配置中，不得放进 `features`。

## 兼容性与缓存

旧游戏端可以忽略新增的 `features` 字段，不影响现有 `snKey`、`zoneKey` 和 `tsKey`。游戏端应容忍未知键，并对缺失键使用安全默认值。配置修改的可见性受 SDK Core 现有公开配置缓存 TTL 影响（默认 5 秒）；缓存键包含 AppID 和环境，测试与正式环境不会互相污染。
