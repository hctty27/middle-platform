package configschema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	archivepolicy "hitall.com/middle-platform/shared/eventarchive"
)

const MaxFeaturesBytes = 64 * 1024

// Field 同时用于 SDK 配置的 Schema 输出与写入校验。
type Field struct {
	Key, Title, Description, Group, Placeholder, Format string
	Secret                                              bool
	Order                                               int
}

var fields = map[string][]Field{
	"game": {
		{Key: "gameSecret", Title: "游戏主密钥", Description: "游戏服与 SDK 共用的服务端签名密钥", Group: "安全与签名", Secret: true, Order: 1},
		{Key: "serviceAdapters", Title: "服务适配器", Description: "留空时使用标准适配器，只有特殊游戏需要指定", Group: "服务适配器", Order: 2},
	},
	"region": {
		{Key: "payNotifyUrl", Title: "支付通知地址", Description: "SDK Core 支付成功后通知游戏服的完整地址", Group: "支付配置", Format: "uri", Placeholder: "https://game.example.com/pay/notify", Order: 1},
		{Key: "roleQueryUrl", Title: "角色查询地址", Description: "SDK Service 查询游戏角色的接口地址", Group: "用户与角色", Format: "uri", Order: 3},
		{Key: "serverQueryUrl", Title: "区服查询地址", Description: "SDK Service 查询游戏区服的接口地址", Group: "区服接口", Format: "uri", Order: 4},
		{Key: "roleControlUrl", Title: "封解禁地址", Description: "SDK Service 封号、解封、禁言、解禁言接口地址", Group: "用户与角色", Format: "uri", Order: 5},
	},
	"server_group": {},
	"channel_app": {
		{Key: "amountCheck", Title: "金额校验", Description: "所有环境共用；默认开启。关闭后允许平台确认的折扣支付", Group: "支付配置", Order: 6},
		{Key: "tsKey", Title: "TS Key", Description: "SDK Core 公开配置接口返回的可选字段", Group: "公开配置", Order: 1},
		{Key: "appSecret", Title: "平台 App Secret", Description: "平台回调验签使用的服务端密钥", Group: "安全与签名", Secret: true, Order: 2},
		{Key: "eventReportChannel", Title: "上报渠道", Description: "所有事件共用，适用于所有环境；选项来自事件平台目录，未配置时不转发", Group: "事件上报", Placeholder: "未配置（禁用）", Order: 3},
		{Key:"eventArchive", Title:"事件保存", Description:"按渠道包保存原始游戏及区服事件", Group:"事件保存", Order:5},
		{Key: "features", Title: "功能配置", Description: "可选功能开关和自定义扩展配置；禁止存放密钥、Token 等敏感信息", Group: "功能配置", Order: 4},
	},
}

var reportCode = regexp.MustCompile("^[a-z][a-z0-9_]{0,63}$")

var owners = func() map[string]string {
	out := make(map[string]string)
	for kind, list := range fields {
		for _, field := range list {
			out[field.Key] = kind
		}
	}
	return out
}()

var adapterNames = map[string]string{
	"role_query":   "角色查询",
	"server_query": "区服查询", "role_control": "封解禁",
}

// Schema 返回字段描述；服务适配器和 features 分别支持其定义的开放字段。
func Schema(nodeType string) (map[string]any, bool) {
	definitions, ok := fields[nodeType]
	if !ok {
		return nil, false
	}
	properties := make(map[string]any, len(definitions))
	for _, field := range definitions {
		item := map[string]any{
			"type": "string", "title": field.Title, "description": field.Description,
			"x-group": field.Group, "x-order": field.Order, "x-placeholder": field.Placeholder,
		}
		if field.Key == "amountCheck" {
			item["type"] = "boolean"
			item["default"] = true
			item["x-editor"] = "switch"
		}
		if field.Key=="eventArchive" {
			item["type"]="object"
			item["x-editor"]="event-archive"
			item["additionalProperties"]=false
			item["required"]=[]string{"enabled","mode","eventTypes"}
			item["properties"]=map[string]any{
				"enabled":map[string]any{"type":"boolean"},
				"mode":map[string]any{"type":"string","enum":[]string{"all","selected"}},
				"eventTypes":map[string]any{"type":"array","items":map[string]any{"type":"string"}},
			}
		}
		if field.Key == "features" {
			item["type"] = "object"
			item["additionalProperties"] = true
			item["x-maxBytes"] = MaxFeaturesBytes
			item["properties"] = map[string]any{
				"checkText": map[string]any{
					"type": "integer", "title": "检测文本", "description": "1 开启，0 关闭；选填",
					"enum": []int{0, 1}, "x-editor": "switch", "x-order": 1,
				},
				"pay": map[string]any{
					"type": "integer", "title": "支付", "description": "1 开启，0 关闭；选填",
					"enum": []int{0, 1}, "x-editor": "switch", "x-order": 2,
				},
			}
		}
		if field.Secret {
			item["writeOnly"] = true
		}
		if field.Format != "" {
			item["format"] = field.Format
			item["pattern"] = "^https?://"
		}
		if field.Key == "eventReportChannel" {
			item["enum"] = []string{""} // populated by SDK Admin from the event platform catalog
		}
		if field.Key == "serviceAdapters" {
			nested := make(map[string]any, len(adapterNames))
			order := map[string]int{"role_query": 2, "server_query": 3, "role_control": 4}
			for key, title := range adapterNames {
				nested[key] = map[string]any{"type": "string", "title": title + "适配器",
					"description": "不填写则使用 standard", "default": "standard",
					"x-order": order[key], "x-placeholder": "留空默认 standard"}
			}
			item["type"] = "object"
			item["properties"] = nested
			item["additionalProperties"] = map[string]any{"type": "string"}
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

// Validate 严格校验已知字段类型、字段归属及 HTTP 地址，未知字段原样保留。
func Validate(nodeType, raw string) error {
	definitions, ok := fields[nodeType]
	if !ok {
		return fmt.Errorf("不支持的节点类型 %q", nodeType)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &object); err != nil || object == nil {
		return errors.New("配置必须是 JSON 对象")
	}
	for key := range object {
		if nodeType == "channel_app" && key == "chatAdapter" {
			return errors.New("chatAdapter 已更名为 eventReportChannel")
		}
		if owner, known := owners[key]; known && owner != nodeType {
			return fmt.Errorf("%s 不属于 %s 节点", key, nodeType)
		}
	}
	for _, field := range definitions {
		value, exists := object[field.Key]
		if !exists {
			continue
		}
		if field.Key=="eventArchive" {if _,err:=archivepolicy.Parse(value);err!=nil{return err};continue}
		if field.Key == "features" {
			var features map[string]json.RawMessage
			if err := json.Unmarshal(value, &features); err != nil || features == nil {
				return errors.New("features 必须是 JSON 对象")
			}
			var compact bytes.Buffer
			if err := json.Compact(&compact, value); err != nil {
				return fmt.Errorf("features JSON 不合法: %w", err)
			}
			if compact.Len() > MaxFeaturesBytes {
				return fmt.Errorf("features 不能超过 %d 字节", MaxFeaturesBytes)
			}
			for _, key := range []string{"checkText", "pay"} {
				item, exists := features[key]
				if !exists {
					continue
				}
				switch string(bytes.TrimSpace(item)) {
				case "0", "1":
				default:
					return fmt.Errorf("features.%s 必须是数字 0 或 1", key)
				}
			}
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
			if string(value) == "null" || json.Unmarshal(value, &adapter) != nil || (adapter != "" && !reportCode.MatchString(adapter)) {
				return errors.New("eventReportChannel 必须为空或合法平台编码")
			}
			continue
		}
		if field.Key == "serviceAdapters" {
			var adapters map[string]json.RawMessage
			if err := json.Unmarshal(value, &adapters); err != nil || adapters == nil {
				return errors.New("serviceAdapters 必须是 JSON 对象")
			}
			for key, item := range adapters {
				var name string
				if string(item) == "null" || json.Unmarshal(item, &name) != nil {
					return fmt.Errorf("serviceAdapters.%s 必须是字符串", key)
				}
			}
			continue
		}
		var content string
		if string(value) == "null" || json.Unmarshal(value, &content) != nil {
			return fmt.Errorf("%s 必须是字符串", field.Key)
		}
		if field.Format == "uri" && strings.TrimSpace(content) != "" {
			parsed, err := url.Parse(content)
			if err != nil || parsed == nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
				return fmt.Errorf("%s 必须是完整的 HTTP/HTTPS 地址", field.Key)
			}
		}
	}
	return nil
}
