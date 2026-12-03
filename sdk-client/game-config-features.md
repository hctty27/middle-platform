# 渠道包动态功能配置

游戏服务端通过公开配置接口获取当前 AppID 对应的渠道包配置：

```http
GET /api/core/config/{env}/{appid}
```

接口无需签名。环境支持 `prod`、`test` 和兼容值 `review`（`review` 按测试环境读取）。现有响应外层结构不变，`data` 新增 `features`：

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

## 字段约定

- `features` 始终是 JSON 对象；渠道包未配置该字段时接口返回空对象 `{}`。
- 根节点必须是对象，最大 64 KiB；内部键名和值类型不设白名单。
- 内部值支持 JSON 字符串、数字、布尔值、对象、数组和 `null`，可按具体功能约定含义。
- 未识别的键应忽略；未配置的键由游戏端按对应功能的默认值处理。
- `checkText` 首期约定整数 `1` 表示开启文本检测，整数 `0` 表示关闭；未配置时游戏端默认关闭。其他键应分别定义自己的类型、取值和默认值，不要将整个 `features` 统一解释为 0/1。
- 正式环境、测试环境共用同一份渠道包 JSON 配置；review 请求使用测试环境绑定，但 `features` 仍来自该渠道包的共享配置。

## 安全边界

`features` 会直接通过公开配置接口返回给游戏端，不能放入 `appSecret`、游戏密钥、Token、密码或任何只应保留在服务端的敏感信息。需要保密的配置必须留在服务端专用配置中，不得放进 `features`。

## 兼容性

旧游戏端可以忽略新增的 `features` 字段，不影响现有 `snKey`、`zoneKey` 和 `tsKey`。读取配置的游戏端应容忍未知键，并对缺失键使用安全默认值。配置修改的可见性受 SDK Core 现有公开配置缓存 TTL 影响（默认 5 秒）。
