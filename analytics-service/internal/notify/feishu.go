// Package notify 实现飞书企业自建应用私聊交互式卡片构建与手机号工具。
package notify

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var (
	cnMobileRe   = regexp.MustCompile(`^1[3-9]\d{9}$`)
	e164MobileRe = regexp.MustCompile(`^\+\d{6,15}$`)
)

// CardMessage 描述待发送的飞书交互式卡片内容。
type CardMessage struct {
	Title        string // 卡片标题
	Template     string // red / orange / blue / green / wathet
	SummaryMD    string // 主体 Markdown（lark_md）
	Fields       []CardField
	FooterNote   string
	DashboardURL string
}

type CardField struct {
	Label string
	Value string
}

// NormalizeMobile 规范化并校验手机号：支持中国大陆 11 位手机号或带国家码的 E.164 格式。
func NormalizeMobile(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("手机号不能为空")
	}
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "-", "")
	if cnMobileRe.MatchString(s) || e164MobileRe.MatchString(s) {
		return s, nil
	}
	return "", fmt.Errorf("手机号格式不合法: %s", MaskMobile(s))
}

// MaskMobile 脱敏手机号（如 138****5678），防止明文写入事件或日志。
func MaskMobile(mobile string) string {
	s := strings.TrimSpace(mobile)
	if s == "" {
		return ""
	}
	if len(s) == 11 {
		return s[:3] + "****" + s[7:]
	}
	if len(s) <= 6 {
		return "***"
	}
	return s[:3] + "****" + s[len(s)-3:]
}

// TemplateForSeverity 将告警级别/事件类型映射为飞书卡片头部色板。
func TemplateForSeverity(eventType, severity string) string {
	switch strings.ToLower(eventType) {
	case "recovered":
		return "green"
	case "test":
		return "wathet"
	case "digest":
		return "blue"
	}
	switch strings.ToLower(severity) {
	case "critical":
		return "red"
	case "warning":
		return "orange"
	default:
		return "blue"
	}
}

// BuildCardObject 构建飞书私聊交互式卡片对象。
func BuildCardObject(card CardMessage) map[string]any {
	tpl := strings.TrimSpace(card.Template)
	if tpl == "" {
		tpl = "blue"
	}
	elements := make([]any, 0, 5)

	if len(card.Fields) > 0 {
		fields := make([]any, 0, len(card.Fields))
		for _, f := range card.Fields {
			fields = append(fields, map[string]any{
				"is_short": true,
				"text": map[string]any{
					"tag":     "lark_md",
					"content": fmt.Sprintf("**%s**\n%s", f.Label, f.Value),
				},
			})
		}
		elements = append(elements, map[string]any{
			"tag":    "div",
			"fields": fields,
		})
	}

	if summary := strings.TrimSpace(card.SummaryMD); summary != "" {
		elements = append(elements, map[string]any{
			"tag": "div",
			"text": map[string]any{
				"tag":     "lark_md",
				"content": summary,
			},
		})
	}

	if strings.TrimSpace(card.DashboardURL) != "" {
		elements = append(elements, map[string]any{
			"tag": "action",
			"actions": []any{
				map[string]any{
					"tag":  "button",
					"type": "primary",
					"text": map[string]any{
						"tag":     "plain_text",
						"content": "打开运营分析台",
					},
					"url": strings.TrimSpace(card.DashboardURL),
				},
			},
		})
	}

	if strings.TrimSpace(card.FooterNote) != "" {
		elements = append(elements, map[string]any{
			"tag": "hr",
		}, map[string]any{
			"tag": "note",
			"elements": []any{
				map[string]any{
					"tag":     "plain_text",
					"content": strings.TrimSpace(card.FooterNote),
				},
			},
		})
	}

	return map[string]any{
		"config": map[string]any{
			"wide_screen_mode": true,
		},
		"header": map[string]any{
			"template": tpl,
			"title": map[string]any{
				"tag":     "plain_text",
				"content": card.Title,
			},
		},
		"elements": elements,
	}
}