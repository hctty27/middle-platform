package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"hitall.com/middle-platform/sdk-service/internal/auth"
	"hitall.com/middle-platform/sdk-service/internal/model"
	"hitall.com/middle-platform/shared/logging"
	"hitall.com/middle-platform/shared/signature"
)

type ServerEventNotifier interface {
	ReportServerEvent(*http.Request, model.ServerEventRequest, []byte) (model.ServerEventReport, error)
}

var errInvalidServerEventBody = errors.New("区服事件请求体不合法")

func validServerEventString(s string, limit int) bool {
	return s != "" && strings.TrimSpace(s) == s && utf8.RuneCountInString(s) <= limit
}

// Preserve the exact signed body and reject unknown or duplicate fields.
func parseServerEvent(w http.ResponseWriter, r *http.Request) (model.ServerEventRequest, []byte, error) {
	var input model.ServerEventRequest
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || r.URL.RawQuery != "" || r.URL.ForceQuery {
		return input, nil, errInvalidServerEventBody
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64*1024))
	if err != nil {
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) {
			return input, nil, errOutboundTooLarge
		}
		return input, nil, errInvalidServerEventBody
	}
	if !utf8.Valid(raw) {
		return input, nil, errInvalidServerEventBody
	}
	allowed := map[string]bool{"game_code":true, "region_code":true, "server_group_code":true, "event":true, "ext":true, "event_time_ms":true}
	seen := make(map[string]bool, len(allowed))
	d := json.NewDecoder(bytes.NewReader(raw))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return input, nil, errInvalidServerEventBody
	}
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || !allowed[key] || seen[key] {
			return input, nil, errInvalidServerEventBody
		}
		seen[key] = true
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return input, nil, errInvalidServerEventBody
		}
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') || (!seen["game_code"] || !seen["region_code"] || !seen["server_group_code"] || !seen["event"] || !seen["ext"]) {
		return input, nil, errInvalidServerEventBody
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return input, nil, errInvalidServerEventBody
	}
	if json.Unmarshal(raw, &input) != nil ||
		!validServerEventString(input.GameCode, 128) || !validServerEventString(input.RegionCode, 128) ||
		!validServerEventString(input.ServerGroupCode, 128) || !validServerEventString(input.Event, 128) ||
		len(bytes.TrimSpace(input.Ext)) == 0 || bytes.TrimSpace(input.Ext)[0] != '{' {
		return input, nil, errInvalidServerEventBody
	}
	if seen["event_time_ms"] && (input.EventTimeMS == nil || *input.EventTimeMS <= 0) {
		return input, nil, errInvalidServerEventBody
	}
	return input, raw, nil
}

func serveServerEvent(w http.ResponseWriter, r *http.Request, notifier ServerEventNotifier) {
	modes := r.Header.Values("X-Report-Mode")
	if len(modes) > 1 || (len(modes) == 1 && modes[0] != "sync") {
		writeJSON(w, 400, response{Code:400, Message:"仅支持同步上报"})
		return
	}
	input, raw, err := parseServerEvent(w, r)
	if err != nil {
		if errors.Is(err, errOutboundTooLarge) {
			writeJSON(w, 413, response{Code:413, Message:"请求体超过 64KiB"})
		} else {
			writeJSON(w, 400, response{Code:400, Message:"区服事件参数不合法"})
		}
		return
	}
	report, err := notifier.ReportServerEvent(r, input, raw)
	logger := logging.FromContext(r.Context())
	attrs := []any{"game_code",input.GameCode,"region_code",input.RegionCode,"server_group_code",input.ServerGroupCode,"event",input.Event}
	if err != nil {
		status, message := 503, "区服事件上报服务暂不可用"
		switch {
		case errors.Is(err, model.ErrUnsupportedServerEvent):
			status, message = 400, "不支持的区服事件"
		case errors.Is(err, model.ErrInvalidServerEvent):
			status, message = 400, "区服事件参数不合法"
		case errors.Is(err, model.ErrNotFound):
			status, message = 404, "游戏、大区或区服组不存在或层级不匹配"
		case errors.Is(err, model.ErrDisabled):
			status, message = 403, "游戏、大区或区服组未启用"
		case errors.Is(err, auth.ErrUnauthorized):
			status, message = 401, auth.ClientMessage(err)
		case errors.Is(err, model.ErrInvalidConfig):
			status, message = 422, "游戏或区服事件上报配置不合法"
		}
		attrs = append(attrs, "status", status)
		if reason, skew, ok := auth.FailureReason(err); ok {
			attrs = append(attrs,"reason",string(reason))
			if reason == signature.GameHMACTimestampSkew {
				attrs = append(attrs,"skew_seconds",skew)
			}
		}
		logger.WarnContext(r.Context(),"游戏区服事件处理失败",attrs...)
		writeJSON(w,status,response{Code:status,Message:message})
		return
	}
	status, code, message := 200, 0, "ok"
	attrs = append(attrs,"env",report.Env,"total",report.Total,"success",report.Success,"failed",report.Failed,"skipped",report.Skipped)
	if report.Failed > 0 {
		status, code, message = 502, 502, "渠道包区服事件上报失败"
		logger.WarnContext(r.Context(),"游戏区服事件分发失败",attrs...)
	} else {
		logger.DebugContext(r.Context(),"游戏区服事件分发完成",attrs...)
	}
	writeJSON(w,status,response{Code:code,Message:message,Data:report})
}
