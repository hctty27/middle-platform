package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"hitall.com/middle-platform/sdk-service/internal/auth"
	"hitall.com/middle-platform/sdk-service/internal/model"
	"hitall.com/middle-platform/sdk-service/internal/platform"
	"hitall.com/middle-platform/shared/environment"
	"hitall.com/middle-platform/shared/logging"
	"hitall.com/middle-platform/shared/signature"
)

// EventReporter 定义事件上报的业务入口。
type EventReporter interface {
	ReportEvent(r *http.Request, env, appID string, body []byte) error
}

// SubscribeSender 定义订阅消息推送的业务入口。
type SubscribeSender interface {
	SendSubscribe(*http.Request, string, string, []byte) error
}

var errInvalidOutbound = errors.New("上报或订阅消息参数不合法")
var errOutboundTooLarge = errors.New("事件或订阅消息请求体超过 64KiB")

// parseOutbound 限制请求体大小；事件请求还校验字段与重复键。
// 保留原始请求体供后续游戏请求验签，避免重编码改变签名输入。
func parseOutbound(w http.ResponseWriter, r *http.Request, code string) ([]byte, error) {
	if r.URL.RawQuery != "" ||
		!strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		return nil, errInvalidOutbound
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64*1024))
	if err != nil {
		var sizeError *http.MaxBytesError
		if errors.As(err, &sizeError) {
			return nil, errOutboundTooLarge
		}
		return nil, errInvalidOutbound
	}
	if code == "subscribe_message" {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
			return nil, errInvalidOutbound
		}
		return raw, nil
	}
	fields := map[string]json.RawMessage{}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return nil, errInvalidOutbound
	}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, errInvalidOutbound
		}
		key, ok := token.(string)
		if !ok || fields[key] != nil {
			return nil, errInvalidOutbound
		}
		if code != "event_report" || (key != "event" && key != "ext" && key != "event_time_ms") {
			return nil, errInvalidOutbound
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return nil, errInvalidOutbound
		}
		fields[key] = value
	}
	end, err := decoder.Token()
	if err != nil || end != json.Delim('}') {
		return nil, errInvalidOutbound
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errInvalidOutbound
	}
	event, ok := readOutboundString(fields["event"], 128, true)
	if !ok || strings.TrimSpace(event) != event {
		return nil, errInvalidOutbound
	}
	rawTime, present := fields["event_time_ms"]
	if !present {
		return nil, errInvalidOutbound
	}
	var at int64
	if json.Unmarshal(rawTime, &at) != nil || at <= 0 {
		return nil, errInvalidOutbound
	}
	ext := bytes.TrimSpace(fields["ext"])
	if len(ext) == 0 || ext[0] != '{' {
		return nil, errInvalidOutbound
	}
	return raw, nil
}

// readOutboundString 检查 JSON 字符串类型、长度及必填约束。
func readOutboundString(raw json.RawMessage, max int, required bool) (string, bool) {
	if len(raw) == 0 {
		return "", !required
	}
	if raw[0] != '"' {
		return "", false
	}
	var value string
	if json.Unmarshal(raw, &value) != nil || len(value) > max {
		return "", false
	}
	if required && strings.TrimSpace(value) == "" {
		return "", false
	}
	return value, true
}

func serveEventReport(w http.ResponseWriter, r *http.Request, events EventReporter) {
	// Keep the former explicit "sync" header compatible, but no longer support async mode.
	modes := r.Header.Values("X-Report-Mode")
	if len(modes) > 1 || (len(modes) == 1 && modes[0] != "sync") {
		writeJSON(w, http.StatusBadRequest, response{Code: 400, Message: "异步事件上报已移除，X-Report-Mode 仅兼容 sync"})
		return
	}
	serveOutbound(w, r, "event_report", func(r *http.Request, env, appID string, body []byte) error {
		return events.ReportEvent(r, env, appID, body)
	})
}

func classifyOutboundFailure(err error) (failure string, reason string, skew int64, hasSkew bool) {
	switch {
	case errors.Is(err, model.ErrNotFound):
		return "not_found", "", 0, false
	case errors.Is(err, model.ErrDisabled):
		return "service_disabled", "", 0, false
	case errors.Is(err, auth.ErrUnauthorized):
		if authReason, authSkew, ok := auth.FailureReason(err); ok {
			return "signature_invalid", string(authReason), authSkew, authReason == signature.GameHMACTimestampSkew
		}
		return "signature_invalid", "", 0, false
	case errors.Is(err, model.ErrInvalidChat):
		return "invalid_chat", "", 0, false
	case errors.Is(err, model.ErrUnsupportedGameEvent):
		return "unsupported_game_event", "", 0, false
	case errors.Is(err, model.ErrInvalidRoleEvent):
		return "invalid_role_event", "", 0, false
	case errors.Is(err, model.ErrInvalidConfig):
		return "invalid_config", "", 0, false
	case errors.Is(err, platform.ErrPublishEndpointMissing):
		return "endpoint_missing", "", 0, false
	case errors.Is(err, platform.ErrPublishRejected):
		if errors.Is(err, context.DeadlineExceeded) {
			return "platform_timeout", "", 0, false
		}
		return "platform_rejected", "", 0, false
	default:
		return "internal_error", "", 0, false
	}
}

// serveOutbound 统一处理环境校验、请求解析、服务错误映射及成功响应。
func serveOutbound(w http.ResponseWriter, r *http.Request, code string,
	send func(*http.Request, string, string, []byte) error) {
	env, appID := r.PathValue("env"), r.Header.Get("x-app-id")
	env, validEnv := environment.Normalize(env)
	if !validEnv || !appIDPattern.MatchString(appID) {
		writeJSON(w, 400, response{Code: 400, Message: "环境或渠道 AppID 不合法"})
		return
	}
	body, err := parseOutbound(w, r, code)
	if err != nil {
		failure := "invalid_body"
		if errors.Is(err, errOutboundTooLarge) {
			failure = "payload_too_large"
			writeJSON(w, 413, response{Code: 413, Message: "请求体超过 64KiB"})
		} else {
			writeJSON(w, 400, response{Code: 400, Message: "事件上报或订阅消息参数不合法"})
		}
		logging.FromContext(r.Context()).InfoContext(r.Context(),
			"渠道上报参数校验失败", "service_code", code, "app_id", appID, "env", env, "failure", failure)
		return
	}
	if err := send(r, env, appID, body); err != nil {
		status, message := http.StatusServiceUnavailable, "渠道服务暂不可用"
		switch {
		case errors.Is(err, model.ErrNotFound):
			status, message = 404, "渠道包不存在或未绑定该环境"
		case errors.Is(err, model.ErrDisabled):
			status, message = 403, "当前渠道环境未启用对应服务"
		case errors.Is(err, auth.ErrUnauthorized):
			status, message = 401, auth.ClientMessage(err)
		case errors.Is(err, model.ErrInvalidChat):
			status, message = 400, "聊天事件参数不合法或不支持"
		case errors.Is(err, model.ErrUnsupportedGameEvent):
			status, message = 400, "未登记的游戏事件"
		case errors.Is(err, model.ErrInvalidRoleEvent):
			status, message = 400, "角色事件参数不合法"
		case errors.Is(err, model.ErrInvalidConfig):
			status, message = 422, "渠道服务配置不合法"
		case errors.Is(err, platform.ErrPublishEndpointMissing):
			status, message = 503, "未配置平台接收地址"
		case errors.Is(err, platform.ErrPublishRejected):
			status, message = 502, "平台消息处理失败"
			if errors.Is(err, context.DeadlineExceeded) {
				status, message = 504, "平台消息处理超时"
			}
		}
		failure, reason, skew, hasSkew := classifyOutboundFailure(err)
		attrs := []any{"service_code", code, "app_id", appID, "env", env, "status", status, "failure", failure}
		if reason != "" {
			attrs = append(attrs, "reason", reason)
		}
		if hasSkew {
			attrs = append(attrs, "skew_seconds", skew)
		}
		if code != "event_report" {
			// An upstream or injected error may echo event contents. Log only the
			// classified outcome for events, including malformed chat variants.
			attrs = append(attrs, "error", err)
		}
		logging.FromContext(r.Context()).WarnContext(r.Context(), "渠道上报服务执行失败", attrs...)
		writeJSON(w, status, response{Code: status, Message: message})
		return
	}
	message := "ok"
	if code == "event_report" {
		message = "success"
	}
	writeJSON(w, 200, response{Code: 0, Message: message, Data: true})
}
