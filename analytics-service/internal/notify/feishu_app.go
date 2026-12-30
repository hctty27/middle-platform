package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	defaultFeishuBaseURL = "https://open.feishu.cn"
	openIDCacheTTL       = 6 * time.Hour
	batchGetIDChunkSize  = 50

	outOfScopeMsg = "不在飞书应用「BI 数据后台」可用范围内，请联系管理员在飞书管理后台调整应用可用范围"
)

var ErrFeishuAppNotConfigured = errors.New("未配置飞书企业自建应用凭据")

// FeishuAppConfig 描述飞书企业自建应用凭据配置。
type FeishuAppConfig struct {
	AppID     string
	AppSecret string
	BaseURL   string
}

type cachedOpenID struct {
	openID    string
	expiresAt time.Time
}

// FeishuAppClient 封装飞书企业自建应用鉴权、手机号换 open_id 缓存与私聊卡片发送。
type FeishuAppClient struct {
	appID      string
	appSecret  string
	baseURL    string
	HTTPClient *http.Client
	NowFunc    func() time.Time

	tokenMu        sync.Mutex
	cachedToken    string
	tokenExpiresAt time.Time

	openIDMu    sync.Mutex
	openIDCache map[string]cachedOpenID
}

func NewFeishuAppClient(cfg FeishuAppConfig) *FeishuAppClient {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = defaultFeishuBaseURL
	}
	return &FeishuAppClient{
		appID:       strings.TrimSpace(cfg.AppID),
		appSecret:   strings.TrimSpace(cfg.AppSecret),
		baseURL:     base,
		HTTPClient:  &http.Client{Timeout: 10 * time.Second},
		NowFunc:     time.Now,
		openIDCache: make(map[string]cachedOpenID),
	}
}

func (c *FeishuAppClient) Configured() bool {
	return c != nil && c.appID != "" && c.appSecret != ""
}

func (c *FeishuAppClient) InvalidateOpenIDCache() {
	if c == nil {
		return
	}
	c.openIDMu.Lock()
	c.openIDCache = make(map[string]cachedOpenID)
	c.openIDMu.Unlock()
}

func (c *FeishuAppClient) now() time.Time {
	if c != nil && c.NowFunc != nil {
		return c.NowFunc()
	}
	return time.Now()
}

func (c *FeishuAppClient) httpClient() *http.Client {
	if c != nil && c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 10 * time.Second}
}

func isTokenInvalidCode(code int) bool {
	switch code {
	case 99991661, 99991663, 99991664, 99991668:
		return true
	default:
		return false
	}
}

func isOutOfScopeCode(code int) bool {
	return code == 230013 || code == 232024
}

func formatFeishuCodeErr(code int, msg string) error {
	if isOutOfScopeCode(code) {
		return errors.New(outOfScopeMsg)
	}
	return fmt.Errorf("飞书返回错误 code=%d msg=%s", code, msg)
}

func (c *FeishuAppClient) getTenantAccessToken(ctx context.Context, forceRefresh bool) (string, error) {
	if !c.Configured() {
		return "", ErrFeishuAppNotConfigured
	}
	now := c.now()
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()

	if !forceRefresh && c.cachedToken != "" && now.Before(c.tokenExpiresAt) {
		return c.cachedToken, nil
	}

	reqBody, err := json.Marshal(map[string]string{
		"app_id":     c.appID,
		"app_secret": c.appSecret,
	})
	if err != nil {
		return "", fmt.Errorf("序列化飞书 token 请求失败: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/open-apis/auth/v3/tenant_access_token/internal", bytes.NewReader(reqBody))
	if err != nil {
		return "", fmt.Errorf("构造飞书 token 请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return "", errors.New("请求飞书 tenant_access_token 网络失败")
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	if err != nil {
		return "", errors.New("读取飞书 tenant_access_token 响应失败")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("飞书 token 接口返回 HTTP %d", resp.StatusCode)
	}

	var parsed struct {
		Code              int    `json:"code"`
		Msg               string `json:"msg"`
		TenantAccessToken string `json:"tenant_access_token"`
		Expire            int    `json:"expire"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", errors.New("解析飞书 token 响应失败")
	}
	if parsed.Code != 0 {
		return "", fmt.Errorf("飞书 token 获取失败 code=%d msg=%s", parsed.Code, strings.TrimSpace(parsed.Msg))
	}
	if strings.TrimSpace(parsed.TenantAccessToken) == "" {
		return "", errors.New("飞书 token 响应缺少 tenant_access_token")
	}

	expire := parsed.Expire
	if expire <= 0 {
		expire = 7200
	}
	ttlSec := expire - 300
	if half := expire / 2; ttlSec < half {
		ttlSec = half
	}
	if ttlSec < 1 {
		ttlSec = 1
	}
	c.cachedToken = parsed.TenantAccessToken
	c.tokenExpiresAt = now.Add(time.Duration(ttlSec) * time.Second)
	return c.cachedToken, nil
}

func (c *FeishuAppClient) invalidateToken(bad string) {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	if c.cachedToken == bad {
		c.cachedToken = ""
		c.tokenExpiresAt = time.Time{}
	}
}

func (c *FeishuAppClient) doAuthedJSON(ctx context.Context, method, path string, payload any, out any) (int, string, error) {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return 0, "", fmt.Errorf("序列化飞书请求失败: %w", err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		token, err := c.getTenantAccessToken(ctx, attempt > 0)
		if err != nil {
			return 0, "", err
		}
		req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(bodyBytes))
		if err != nil {
			return 0, "", fmt.Errorf("构造飞书请求失败: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json; charset=utf-8")

		resp, err := c.httpClient().Do(req)
		if err != nil {
			return 0, "", errors.New("调用飞书开放平台网络失败")
		}
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		resp.Body.Close()
		if readErr != nil {
			return 0, "", errors.New("读取飞书开放平台响应失败")
		}

		var env struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
		}
		if err := json.Unmarshal(respBody, &env); err == nil && isTokenInvalidCode(env.Code) && attempt == 0 {
			c.invalidateToken(token)
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			if env.Code != 0 {
				if isOutOfScopeCode(env.Code) {
					return env.Code, strings.TrimSpace(env.Msg), errors.New(outOfScopeMsg)
				}
				return env.Code, strings.TrimSpace(env.Msg), fmt.Errorf("飞书返回错误 HTTP %d code=%d msg=%s", resp.StatusCode, env.Code, strings.TrimSpace(env.Msg))
			}
			return 0, "", fmt.Errorf("飞书返回 HTTP %d", resp.StatusCode)
		}
		if out != nil {
			if err := json.Unmarshal(respBody, out); err != nil {
				return 0, "", errors.New("解析飞书响应失败")
			}
		} else if err := json.Unmarshal(respBody, &env); err != nil {
			return 0, "", errors.New("解析飞书响应失败")
		}
		return env.Code, strings.TrimSpace(env.Msg), nil
	}
	return 0, "", errors.New("飞书 token 重试后仍失败")
}

// ResolveOpenIDsByMobile 按手机号批量解析飞书 open_id。
// 仅对成功解析且在职的用户做 6 小时缓存；未匹配/无权限不缓存，便于调整可见范围后立即生效。
func (c *FeishuAppClient) ResolveOpenIDsByMobile(ctx context.Context, mobiles []string) (map[string]string, error) {
	if !c.Configured() {
		return nil, ErrFeishuAppNotConfigured
	}
	now := c.now()
	result := make(map[string]string, len(mobiles))
	seen := make(map[string]bool, len(mobiles))
	uncached := make([]string, 0, len(mobiles))

	c.openIDMu.Lock()
	for _, raw := range mobiles {
		m := strings.TrimSpace(raw)
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		if entry, ok := c.openIDCache[m]; ok && now.Before(entry.expiresAt) {
			result[m] = entry.openID
			continue
		}
		uncached = append(uncached, m)
	}
	c.openIDMu.Unlock()

	for start := 0; start < len(uncached); start += batchGetIDChunkSize {
		end := start + batchGetIDChunkSize
		if end > len(uncached) {
			end = len(uncached)
		}
		chunk := uncached[start:end]

		var parsed struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
			Data struct {
				UserList []struct {
					UserID string `json:"user_id"`
					Mobile string `json:"mobile"`
					Status struct {
						IsResigned bool `json:"is_resigned"`
						IsExited   bool `json:"is_exited"`
					} `json:"status"`
				} `json:"user_list"`
			} `json:"data"`
		}
		reqPayload := map[string]any{
			"mobiles":          chunk,
			"include_resigned": false,
		}
		code, msg, err := c.doAuthedJSON(ctx, http.MethodPost, "/open-apis/contact/v3/users/batch_get_id?user_id_type=open_id", reqPayload, &parsed)
		if err != nil {
			return nil, err
		}
		if code != 0 {
			return nil, formatFeishuCodeErr(code, msg)
		}

		c.openIDMu.Lock()
		expiresAt := now.Add(openIDCacheTTL)
		for _, item := range parsed.Data.UserList {
			m := strings.TrimSpace(item.Mobile)
			oid := strings.TrimSpace(item.UserID)
			if m == "" || oid == "" || item.Status.IsResigned || item.Status.IsExited {
				continue
			}
			c.openIDCache[m] = cachedOpenID{openID: oid, expiresAt: expiresAt}
			result[m] = oid
		}
		c.openIDMu.Unlock()
	}

	return result, nil
}

// SendCardToOpenID 以企业自建应用机器人身份向指定 open_id 发送私聊交互式卡片。
func (c *FeishuAppClient) SendCardToOpenID(ctx context.Context, openID string, card CardMessage, dedupUUID string) error {
	if !c.Configured() {
		return ErrFeishuAppNotConfigured
	}
	openID = strings.TrimSpace(openID)
	if openID == "" {
		return errors.New("飞书接收人 open_id 不能为空")
	}
	cardObj := BuildCardObject(card)
	cardBytes, err := json.Marshal(cardObj)
	if err != nil {
		return fmt.Errorf("序列化飞书私聊卡片失败: %w", err)
	}
	body := map[string]any{
		"receive_id": openID,
		"msg_type":   "interactive",
		"content":    string(cardBytes),
	}
	if u := strings.TrimSpace(dedupUUID); u != "" {
		if len(u) > 50 {
			u = u[:50]
		}
		body["uuid"] = u
	}

	code, msg, err := c.doAuthedJSON(ctx, http.MethodPost, "/open-apis/im/v1/messages?receive_id_type=open_id", body, nil)
	if err != nil {
		return err
	}
	if code != 0 {
		return formatFeishuCodeErr(code, msg)
	}
	return nil
}