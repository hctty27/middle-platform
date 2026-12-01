package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"hitall.com/middle-platform/sdk-service/internal/auth"
	"hitall.com/middle-platform/sdk-service/internal/model"
	"hitall.com/middle-platform/shared/logging"
	"hitall.com/middle-platform/shared/signature"
)

type ServerOpenNotifier interface {
	ReportServerOpen(*http.Request, model.ServerOpenRequest, []byte) (model.ServerOpenReport, error)
}

var errInvalidServerOpenBody = errors.New("开服通知请求体不合法")

func validOpenString(s string, limit int) bool {
	return s != "" && strings.TrimSpace(s) == s && utf8.RuneCountInString(s) <= limit
}

// Preserve the exact signed body and reject unknown or duplicate fields.
func parseServerOpenNotice(w http.ResponseWriter, r *http.Request) (model.ServerOpenRequest, []byte, error) {
	var input model.ServerOpenRequest
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || r.URL.RawQuery != "" || r.URL.ForceQuery {
		return input, nil, errInvalidServerOpenBody
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64*1024))
	if err != nil {
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) {
			return input, nil, errOutboundTooLarge
		}
		return input, nil, errInvalidServerOpenBody
	}
	if !utf8.Valid(raw) {
		return input, nil, errInvalidServerOpenBody
	}
	allowed := map[string]bool{"game_code":true, "region_code":true, "server_group_code":true, "server_id":true, "server_name":true, "open_time":true}
	seen := make(map[string]bool, len(allowed))
	d := json.NewDecoder(bytes.NewReader(raw))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return input, nil, errInvalidServerOpenBody
	}
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || !allowed[key] || seen[key] {
			return input, nil, errInvalidServerOpenBody
		}
		seen[key] = true
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return input, nil, errInvalidServerOpenBody
		}
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') || len(seen) != len(allowed) {
		return input, nil, errInvalidServerOpenBody
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return input, nil, errInvalidServerOpenBody
	}
	if json.Unmarshal(raw, &input) != nil ||
		!validOpenString(input.GameCode, 128) || !validOpenString(input.RegionCode, 128) ||
		!validOpenString(input.ServerGroupCode, 128) || !validOpenString(input.ServerID, 128) ||
		!validOpenString(input.ServerName, 256) || input.OpenTime <= 0 || input.OpenTime > math.MaxInt64/1000 {
		return input, nil, errInvalidServerOpenBody
	}
	return input, raw, nil
}

func serveServerOpenNotice(w http.ResponseWriter, r *http.Request, notifier ServerOpenNotifier) {
	modes := r.Header.Values("X-Report-Mode")
	if len(modes) > 1 || (len(modes) == 1 && modes[0] != "sync") {
		writeJSON(w, 400, response{Code:400, Message:"仅支持同步上报"})
		return
	}
	input, raw, err := parseServerOpenNotice(w, r)
	if err != nil {
		if errors.Is(err, errOutboundTooLarge) {
			writeJSON(w, 413, response{Code:413, Message:"请求体超过 64KiB"})
		} else {
			writeJSON(w, 400, response{Code:400, Message:"开服通知参数不合法"})
		}
		return
	}
	report, err := notifier.ReportServerOpen(r, input, raw)
	logger := logging.FromContext(r.Context())
	attrs := []any{"game_code",input.GameCode,"region_code",input.RegionCode,"server_group_code",input.ServerGroupCode,"server_id",input.ServerID}
	if err != nil {
		status, message := 503, "开服上报服务暂不可用"
		switch {
		case errors.Is(err, model.ErrNotFound):
			status, message = 404, "游戏、大区或区服组不存在或层级不匹配"
		case errors.Is(err, model.ErrDisabled):
			status, message = 403, "游戏、大区或区服组未启用"
		case errors.Is(err, auth.ErrUnauthorized):
			status, message = 401, auth.ClientMessage(err)
		case errors.Is(err, model.ErrInvalidConfig):
			status, message = 422, "游戏或开服上报配置不合法"
		}
		attrs = append(attrs, "status", status)
		if reason, skew, ok := auth.FailureReason(err); ok {
			attrs = append(attrs,"reason",string(reason))
			if reason == signature.GameHMACTimestampSkew {
				attrs = append(attrs,"skew_seconds",skew)
			}
		}
		logger.WarnContext(r.Context(),"游戏开服通知处理失败",attrs...)
		writeJSON(w,status,response{Code:status,Message:message})
		return
	}
	status, code, message := 200, 0, "ok"
	attrs = append(attrs,"env",report.Env,"total",report.Total,"success",report.Success,"failed",report.Failed,"skipped",report.Skipped)
	if report.Failed > 0 {
		status, code, message = 502, 502, "渠道包开服上报失败"
		logger.WarnContext(r.Context(),"游戏开服通知分发失败",attrs...)
	} else {
		logger.DebugContext(r.Context(),"游戏开服通知分发完成",attrs...)
	}
	writeJSON(w,status,response{Code:code,Message:message,Data:report})
}
