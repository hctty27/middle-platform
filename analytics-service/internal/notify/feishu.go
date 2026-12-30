// Package notify 实现飞书自定义机器人 Webhook（加签）交互式卡片推送。
package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var ErrInvalidWebhookURL = errors.New("飞书 Webhook URL 不合法")

// CardMessage 描述待发送的飞书交互式卡片内容。
type CardMessage struct {
	Title       string // 卡片标题
	Template    string // red / orange / blue / green / wathet
	SummaryMD   string // 主体 Markdown（lark_md）
	Fields      []CardField
	FooterNote  string
	MentionAll  bool
	DashboardURL string
}

type CardField struct {
	Label string
	Value string
}

// Sender 封装飞书 Webhook 发送器（支持测试注入 HTTP Client 与允许自定义主机）。
type Sender struct {
	HTTPClient    *http.Client
	AllowAnyHost  bool // 仅限单元测试使用
	NowFunc       func() time.Time
}

func NewSender() *Sender {
	return &Sender{
		HTTPClient: &http.Client{Timeout: 10 * time.Second},
		NowFunc:    time.Now,
	}
}

// SignFeishu 严格按飞书自定义机器人加签算法生成 Base64 签名：
// stringToSign = "<unixSeconds>\n<secret>" 作为 HMAC-SHA256 key，对空消息计算 MAC。
func SignFeishu(secret string, unixSeconds int64) string {
	stringToSign := fmt.Sprintf("%d\n%s", unixSeconds, secret)
	mac := hmac.New(sha256.New, []byte(stringToSign))
	_, _ = mac.Write([]byte{})
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// ValidateFeishuWebhookURL 严格校验飞书/Lark 官方自定义机器人 Webhook 地址，防 SSRF。
func ValidateFeishuWebhookURL(rawURL string) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return fmt.Errorf("%w: 地址不能为空", ErrInvalidWebhookURL)
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" {
		return fmt.Errorf("%w: 必须使用 https 协议", ErrInvalidWebhookURL)
	}
	host := strings.ToLower(u.Hostname())
	if host != "open.feishu.cn" && host != "open.larksuite.com" {
		return fmt.Errorf("%w: 仅允许 open.feishu.cn 或 open.larksuite.com", ErrInvalidWebhookURL)
	}
	if !strings.HasPrefix(u.Path, "/open-apis/bot/v2/hook/") || len(strings.TrimPrefix(u.Path, "/open-apis/bot/v2/hook/")) < 8 {
		return fmt.Errorf("%w: 路径必须为 /open-apis/bot/v2/hook/<token>", ErrInvalidWebhookURL)
	}
	if u.User != nil {
		return fmt.Errorf("%w: 不允许携带用户信息", ErrInvalidWebhookURL)
	}
	return nil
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

// BuildCardObject 构建飞书交互式卡片对象（群 Webhook 与企业自建应用私聊共用）。
// allowMentionAll 为 false 时忽略 MentionAll，避免私聊出现 <at id=all></at>。
func BuildCardObject(card CardMessage, allowMentionAll bool) map[string]any {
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

	summary := strings.TrimSpace(card.SummaryMD)
	if allowMentionAll && card.MentionAll {
		summary = strings.TrimSpace(summary + "\n<at id=all></at>")
	}
	if summary != "" {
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

// BuildFeishuPayload 构建飞书自定义机器人 interactive 卡片 JSON 载荷（含可选加签）。
func BuildFeishuPayload(signingSecret string, unixSeconds int64, card CardMessage) map[string]any {
	payload := map[string]any{
		"msg_type": "interactive",
		"card":     BuildCardObject(card, true),
	}

	if strings.TrimSpace(signingSecret) != "" {
		payload["timestamp"] = strconv.FormatInt(unixSeconds, 10)
		payload["sign"] = SignFeishu(strings.TrimSpace(signingSecret), unixSeconds)
	}
	return payload
}

// SendFeishuCard 发送交互式卡片到飞书自定义机器人 Webhook。
func (s *Sender) SendFeishuCard(ctx context.Context, webhookURL, signingSecret string, card CardMessage) error {
	if s == nil {
		s = NewSender()
	}
	if !s.AllowAnyHost {
		if err := ValidateFeishuWebhookURL(webhookURL); err != nil {
			return err
		}
	}
	nowFunc := s.NowFunc
	if nowFunc == nil {
		nowFunc = time.Now
	}
	payload := BuildFeishuPayload(signingSecret, nowFunc().Unix(), card)
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("序列化飞书卡片失败: %w", err)
	}

	httpClient := s.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSpace(webhookURL), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("构造飞书请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("发送飞书 Webhook 失败: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	if err != nil {
		return fmt.Errorf("读取飞书响应失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("飞书返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	var parsed struct {
		Code       *int   `json:"code"`
		Msg        string `json:"msg"`
		StatusCode *int   `json:"StatusCode"`
		StatusMsg  string `json:"StatusMessage"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return fmt.Errorf("解析飞书响应失败: %w", err)
	}
	if parsed.Code != nil && *parsed.Code != 0 {
		return fmt.Errorf("飞书返回错误 code=%d msg=%s", *parsed.Code, parsed.Msg)
	}
	if parsed.StatusCode != nil && *parsed.StatusCode != 0 {
		return fmt.Errorf("飞书返回错误 StatusCode=%d msg=%s", *parsed.StatusCode, parsed.StatusMsg)
	}
	if parsed.Code == nil && parsed.StatusCode == nil {
		return fmt.Errorf("飞书响应缺少状态码: %s", strings.TrimSpace(string(respBody)))
	}
	return nil
}

// MaskWebhookURL 对 Webhook URL 仅保留域名、路径前缀与末尾 6 位。
func MaskWebhookURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "***"
	}
	token := strings.TrimPrefix(u.Path, "/open-apis/bot/v2/hook/")
	if len(token) <= 8 {
		return u.Scheme + "://" + u.Host + "/open-apis/bot/v2/hook/***"
	}
	return u.Scheme + "://" + u.Host + "/open-apis/bot/v2/hook/..." + token[len(token)-6:]
}
