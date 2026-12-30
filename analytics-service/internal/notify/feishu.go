// Package notify 实现飞书企业自建应用私聊交互式卡片（JSON 2.0）构建与手机号工具。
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

// CardMessage 描述待发送的飞书交互式卡片内容（渲染为 JSON 2.0）。
type CardMessage struct {
	Title        string // 卡片标题
	Subtitle     string // 卡片副标题（可选）
	Template     string // red / orange / blue / green / wathet
	Tags         []CardTag
	Metrics      []CardMetric
	Fields       []CardField
	SummaryMD    string // 主体 Markdown
	Table        *CardTable
	Actions      []CardAction
	FooterNote   string
	DashboardURL string // 兼容单按钮默认跳转（当 Actions 为空时生效）
}

type CardTag struct {
	Text  string
	Color string // neutral / blue / turquoise / lime / orange / violet / indigo / wathet / green / yellow / red / purple / carmine
}

type CardMetric struct {
	Label   string
	Value   string
	Subtext string
}

type CardField struct {
	Label string
	Value string
}

type CardTable struct {
	Title    string
	Columns  []CardTableColumn
	Rows     []map[string]any
	PageSize int
}

type CardTableColumn struct {
	Name        string
	DisplayName string
	DataType    string // text (default) / number / lark_md
	Align       string // left (default) / center / right
	Width       string // auto (default)
	Symbol      string
	Precision   *int
	Separator   bool
}

type CardAction struct {
	Text string
	URL  string
	Type string // primary_filled (default for first) / default / primary / danger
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

// BuildCardObject 构建飞书私聊交互式卡片对象（JSON 2.0）。
func BuildCardObject(card CardMessage) map[string]any {
	tpl := strings.TrimSpace(card.Template)
	if tpl == "" {
		tpl = "blue"
	}

	header := map[string]any{
		"template": tpl,
		"padding":  "12px 12px 12px 12px",
		"title": map[string]any{
			"tag":     "plain_text",
			"content": card.Title,
		},
	}
	if sub := strings.TrimSpace(card.Subtitle); sub != "" {
		header["subtitle"] = map[string]any{
			"tag":     "plain_text",
			"content": sub,
		}
	}
	if len(card.Tags) > 0 {
		tags := make([]any, 0, 3)
		for _, t := range card.Tags {
			txt := strings.TrimSpace(t.Text)
			if txt == "" {
				continue
			}
			color := strings.TrimSpace(t.Color)
			if color == "" {
				color = "neutral"
			}
			tags = append(tags, map[string]any{
				"tag": "text_tag",
				"text": map[string]any{
					"tag":     "plain_text",
					"content": txt,
				},
				"color": color,
			})
			if len(tags) >= 3 {
				break
			}
		}
		if len(tags) > 0 {
			header["text_tag_list"] = tags
		}
	}

	elements := make([]any, 0, 8)

	// 1. KPI 指标卡（2 列一行）
	for i := 0; i < len(card.Metrics); i += 2 {
		cols := make([]any, 0, 2)
		for j := 0; j < 2; j++ {
			if i+j < len(card.Metrics) {
				m := card.Metrics[i+j]
				md := fmt.Sprintf("<font color='grey'>%s</font>\n**%s**", m.Label, m.Value)
				if sub := strings.TrimSpace(m.Subtext); sub != "" {
					md += "\n" + sub
				}
				cols = append(cols, map[string]any{
					"tag":              "column",
					"width":            "weighted",
					"weight":           1,
					"background_style": "grey",
					"padding":          "8px 10px 8px 10px",
					"vertical_align":   "top",
					"elements": []any{
						map[string]any{
							"tag":     "markdown",
							"content": md,
						},
					},
				})
			} else {
				cols = append(cols, map[string]any{
					"tag":              "column",
					"width":            "weighted",
					"weight":           1,
					"background_style": "default",
					"elements":         []any{},
				})
			}
		}
		elements = append(elements, map[string]any{
			"tag":                "column_set",
			"flex_mode":          "none",
			"horizontal_spacing": "8px",
			"background_style":   "default",
			"columns":            cols,
		})
	}

	// 2. 普通键值对字段（2 列一行）
	for i := 0; i < len(card.Fields); i += 2 {
		cols := make([]any, 0, 2)
		for j := 0; j < 2; j++ {
			if i+j < len(card.Fields) {
				f := card.Fields[i+j]
				cols = append(cols, map[string]any{
					"tag":            "column",
					"width":          "weighted",
					"weight":         1,
					"vertical_align": "top",
					"elements": []any{
						map[string]any{
							"tag":     "markdown",
							"content": fmt.Sprintf("<font color='grey'>%s</font>\n**%s**", f.Label, f.Value),
						},
					},
				})
			} else {
				cols = append(cols, map[string]any{
					"tag":      "column",
					"width":    "weighted",
					"weight":   1,
					"elements": []any{},
				})
			}
		}
		elements = append(elements, map[string]any{
			"tag":                "column_set",
			"flex_mode":          "none",
			"horizontal_spacing": "12px",
			"columns":            cols,
		})
	}

	// 3. 主体 Markdown
	if summary := strings.TrimSpace(card.SummaryMD); summary != "" {
		elements = append(elements, map[string]any{
			"tag":     "markdown",
			"content": summary,
		})
	}

	// 4. 原生表格
	if card.Table != nil && len(card.Table.Columns) > 0 && len(card.Table.Rows) > 0 {
		if title := strings.TrimSpace(card.Table.Title); title != "" {
			elements = append(elements, map[string]any{
				"tag":     "markdown",
				"content": title,
			})
		}
		cols := make([]any, 0, len(card.Table.Columns))
		for _, c := range card.Table.Columns {
			dataType := strings.TrimSpace(c.DataType)
			if dataType == "" {
				dataType = "text"
			}
			align := strings.TrimSpace(c.Align)
			if align == "" {
				align = "left"
			}
			width := strings.TrimSpace(c.Width)
			if width == "" {
				width = "auto"
			}
			col := map[string]any{
				"name":             c.Name,
				"display_name":     c.DisplayName,
				"data_type":        dataType,
				"horizontal_align": align,
				"vertical_align":   "center",
				"width":            width,
			}
			if dataType == "number" && (c.Symbol != "" || c.Precision != nil || c.Separator) {
				format := map[string]any{}
				if c.Symbol != "" {
					format["symbol"] = c.Symbol
				}
				if c.Precision != nil {
					format["precision"] = *c.Precision
				}
				if c.Separator {
					format["separator"] = true
				}
				col["format"] = format
			}
			cols = append(cols, col)
		}
		pageSize := card.Table.PageSize
		if pageSize <= 0 {
			pageSize = 5
		}
		elements = append(elements, map[string]any{
			"tag":        "table",
			"page_size":  pageSize,
			"row_height": "low",
			"header_style": map[string]any{
				"text_align":       "left",
				"text_size":        "normal",
				"background_style": "grey",
				"text_color":       "grey",
				"bold":             true,
				"lines":            1,
			},
			"columns": cols,
			"rows":    card.Table.Rows,
		})
	}

	// 5. 操作按钮（JSON 2.0 禁止使用 action 容器）
	resolvedActions := make([]CardAction, 0, len(card.Actions)+1)
	for _, a := range card.Actions {
		u := strings.TrimSpace(a.URL)
		t := strings.TrimSpace(a.Text)
		if u == "" || t == "" {
			continue
		}
		resolvedActions = append(resolvedActions, CardAction{
			Text: t,
			URL:  u,
			Type: strings.TrimSpace(a.Type),
		})
	}
	if len(resolvedActions) == 0 && strings.TrimSpace(card.DashboardURL) != "" {
		resolvedActions = append(resolvedActions, CardAction{
			Text: "打开运营分析台",
			URL:  strings.TrimSpace(card.DashboardURL),
			Type: "primary_filled",
		})
	}
	if len(resolvedActions) == 1 {
		elements = append(elements, buildButtonElement(resolvedActions[0], 0))
	} else if len(resolvedActions) > 1 {
		btnCols := make([]any, 0, len(resolvedActions))
		for i, a := range resolvedActions {
			btnCols = append(btnCols, map[string]any{
				"tag":            "column",
				"width":          "auto",
				"vertical_align": "center",
				"elements": []any{
					buildButtonElement(a, i),
				},
			})
		}
		elements = append(elements, map[string]any{
			"tag":                "column_set",
			"flex_mode":          "none",
			"horizontal_spacing": "8px",
			"columns":            btnCols,
		})
	}

	// 6. 页脚（JSON 2.0 使用 notation 灰色 plain_text 替代 note 组件）
	if footer := strings.TrimSpace(card.FooterNote); footer != "" {
		elements = append(elements, map[string]any{
			"tag": "hr",
		}, map[string]any{
			"tag": "div",
			"text": map[string]any{
				"tag":        "plain_text",
				"content":    footer,
				"text_size":  "notation",
				"text_color": "grey",
			},
		})
	}

	return map[string]any{
		"schema": "2.0",
		"config": map[string]any{
			"update_multi": true,
			"width_mode":   "default",
		},
		"header": header,
		"body": map[string]any{
			"direction":        "vertical",
			"padding":          "12px 12px 12px 12px",
			"vertical_spacing": "8px",
			"elements":         elements,
		},
	}
}

func buildButtonElement(a CardAction, index int) map[string]any {
	btnType := strings.TrimSpace(a.Type)
	if btnType == "" {
		if index == 0 {
			btnType = "primary_filled"
		} else {
			btnType = "default"
		}
	}
	return map[string]any{
		"tag":  "button",
		"type": btnType,
		"size": "medium",
		"text": map[string]any{
			"tag":     "plain_text",
			"content": a.Text,
		},
		"behaviors": []any{
			map[string]any{
				"type":        "open_url",
				"default_url": a.URL,
			},
		},
	}
}
