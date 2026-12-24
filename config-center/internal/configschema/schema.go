package configschema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// Field 是基础配置预置字段的唯一元数据来源。
type Field struct {
	Key, Title, Description, Group, Placeholder string
	Secret                                      bool
	Order                                       int
}

var fields = map[string][]Field{
	"game": {},
	"region": {
		{Key: "loginServerIp", Title: "登录服 IP", Description: "登录服 IP，最长 64 个字符", Group: "区服接入", Placeholder: "请输入登录服 IP", Order: 1},
		{Key: "loginDomain", Title: "登录服域名", Description: "登录服域名，最长 255 个字符", Group: "区服接入", Placeholder: "请输入登录服域名", Order: 2},
		{Key: "chatDomain", Title: "聊天服域名", Description: "聊天服域名，最长 255 个字符", Group: "区服接入", Placeholder: "请输入聊天服域名", Order: 3},
		{Key: "loginUrl", Title: "登录地址", Description: "登录地址，最长 500 个字符", Group: "区服接入", Placeholder: "请输入登录地址", Order: 4},
		{Key: "jumpIp", Title: "跳板机 IP", Description: "跳板机 IP，最长 32 个字符", Group: "区服接入", Placeholder: "请输入跳板机 IP", Order: 5},
		{Key: "regionAlias", Title: "大区别名", Description: "大区别名，最长 32 个字符", Group: "区服接入", Placeholder: "请输入大区别名", Order: 6},
		{Key: "mergeDomain", Title: "合服域名", Description: "合服域名，最长 500 个字符", Group: "区服接入", Placeholder: "请输入合服域名", Order: 7},
		{Key: "gameConfigDb", Title: "游戏配置库", Description: "游戏配置库信息，以字符串形式存储，不限制具体内容", Group: "数据库配置", Placeholder: "请输入游戏配置库", Order: 8},
	},
	"server_group": {},
	"channel_app": {
		{Key: "amountCheck", Title: "金额校验", Description: "所有环境共用；默认开启。关闭后允许平台确认的折扣支付", Group: "支付配置", Order: 6},
		{Key: "tsKey", Title: "TS Key", Description: "SDK Core 公开配置接口可返回该字段（可选）", Group: "公开配置", Placeholder: "请输入 TS Key", Order: 1},
		{Key: "appSecret", Title: "平台 App Secret", Description: "平台回调验签使用的服务端密钥", Group: "安全与签名", Placeholder: "请输入平台 App Secret", Secret: true, Order: 2},
		{Key: "eventReportChannel", Title: "上报渠道", Group: "事件上报", Order: 3},
	},
}

func validateChannelFeatures(raw json.RawMessage) error {
	var features map[string]json.RawMessage
	if err := json.Unmarshal(raw, &features); err != nil || features == nil {
		return errors.New("features 必须是 JSON 对象")
	}
	for _, key := range []string{"checkText", "pay"} {
		value, exists := features[key]
		if !exists {
			continue
		}
		switch string(bytes.TrimSpace(value)) {
		case "0", "1":
		default:
			return fmt.Errorf("features.%s 必须是数字 0 或 1", key)
		}
	}
	return nil
}

// SDK 专属配置不得被重新写入基础配置和同步快照。
var sdkOwned = map[string]string{
	"gameSecret": "game", "serviceAdapters": "game", "eventArchive": "channel_app",
	"payNotifyUrl": "region", "userCheckUrl": "region",
	"roleQueryUrl": "region", "serverQueryUrl": "region", "roleControlUrl": "region", "adRewardUrl": "region",
}

// Schema 返回 JSON Schema 2020-12 格式，允许额外业务字段。
func Schema(nodeType string) (map[string]any, bool) {
	definitions, ok := fields[nodeType]
	if !ok || nodeType == "channel_app" {
		return nil, false
	}
	properties := make(map[string]any, len(definitions))
	for _, field := range definitions {
		item := map[string]any{
			"type": "string", "title": field.Title, "description": field.Description,
			"x-group": field.Group, "x-order": field.Order, "x-placeholder": field.Placeholder,
		}
		if field.Secret {
			item["writeOnly"] = true
		}
		properties[field.Key] = item
	}
	return map[string]any{
		"nodeType": nodeType, "schemaVersion": 1,
		"schema": map[string]any{
			"$schema": "https://json-schema.org/draft/2020-12/schema",
			"type":    "object", "properties": properties,
			"required": []string{}, "additionalProperties": true,
		},
	}, true
}

// Validate 与 Schema 共用字段定义，额外校验 SDK 字段归属。
func Validate(nodeType, raw string) error {
	definitions, ok := fields[nodeType]
	if !ok {
		return fmt.Errorf("不支持的节点类型 %q", nodeType)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &object); err != nil || object == nil {
		return errors.New("配置必须是 JSON 对象")
	}
	if nodeType == "channel_app" {
		if features, exists := object["features"]; exists {
			if err := validateChannelFeatures(features); err != nil {
				return err
			}
		}
	}
	for key := range object {
		if nodeType == "channel_app" && key == "chatAdapter" {
			return errors.New("chatAdapter 已更名为 eventReportChannel")
		}
		if _, exists := sdkOwned[key]; exists {
			return fmt.Errorf("%s 已迁移到 SDK 专属配置", key)
		}
	}
	for _, field := range definitions {
		value, exists := object[field.Key]
		if !exists {
			continue
		}
		if field.Key == "amountCheck" {
			switch string(bytes.TrimSpace(value)) {
			case "true", "false":
			default:
				return errors.New("amountCheck 必须是布尔值")
			}
			continue
		}
		if field.Key == "eventReportChannel" {
			var adapter string
			if string(value) == "null" || json.Unmarshal(value, &adapter) != nil || (adapter != "" && adapter != "fangzhou" && adapter != "wanxin") {
				return errors.New("eventReportChannel 必须为空、fangzhou 或 wanxin")
			}
			continue
		}
		var content string
		if string(value) == "null" {
			continue
		}
		if json.Unmarshal(value, &content) != nil {
			return fmt.Errorf("%s 必须是字符串", field.Key)
		}
	}
	return nil
}
