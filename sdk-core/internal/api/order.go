package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"unicode/utf8"

	"hitall.com/middle-platform/sdk-core/internal/auth"
	"hitall.com/middle-platform/sdk-core/internal/model"
	"hitall.com/middle-platform/sdk-core/internal/payment"
	"hitall.com/middle-platform/sdk-core/internal/service"
	"hitall.com/middle-platform/shared/environment"
	"hitall.com/middle-platform/shared/logging"
)

var safeOrderAppIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

type orderDecodeError struct {
	reason  string
	message string
}

func (e *orderDecodeError) Error() string { return e.message }
func (e *orderDecodeError) Unwrap() error { return service.ErrInvalidOrder }

func orderDecodeFailureReason(err error) string {
	var de *orderDecodeError
	if errors.As(err, &de) && de != nil && de.reason != "" {
		return de.reason
	}
	return "invalid_request"
}

// OrderAPI 定义订单登记鉴权、入库和平台回调处理所需的业务能力。
type OrderAPI interface {
	VerifyRegistration(*http.Request, []byte, string, string) (service.VerifiedRegistration, error)
	Register(context.Context, string, string, model.RegisterOrder, service.VerifiedRegistration) error
	Receive(context.Context, string, http.Header, model.PaymentCallback) (string, error)
}

// decodeOrderJSON 严格拒绝顶层重复键、未知字段、缺字段和非 JSON 对象。
func decodeOrderJSON(raw []byte, required []string, target any, optional ...string) error {
	if !utf8.Valid(raw) {
		return &orderDecodeError{reason: "invalid_utf8", message: "请求体不是有效 UTF-8"}
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return &orderDecodeError{reason: "invalid_json_object", message: "请求体必须是 JSON 对象"}
	}
	values := make(map[string]json.RawMessage)
	allowed := make(map[string]bool, len(required))
	for _, k := range required {
		allowed[k] = true
	}
	for _, k := range optional {
		allowed[k] = true
	}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return &orderDecodeError{reason: "invalid_json_syntax", message: "请求体 JSON 语法不合法"}
		}
		key, ok := token.(string)
		if !ok || !allowed[key] || values[key] != nil {
			return &orderDecodeError{reason: "invalid_or_duplicate_field", message: "请求体包含重复或不支持的字段"}
		}
		var item json.RawMessage
		if err = decoder.Decode(&item); err != nil {
			return &orderDecodeError{reason: "invalid_json_syntax", message: "请求体字段值 JSON 语法不合法"}
		}
		if bytes.Equal(bytes.TrimSpace(item), []byte("null")) {
			return &orderDecodeError{reason: "null_field", message: "请求字段 " + key + " 不能为 null"}
		}
		values[key] = item
	}
	if _, err = decoder.Token(); err != nil {
		return &orderDecodeError{reason: "invalid_json_syntax", message: "请求体 JSON 结构不完整"}
	}
	if err = decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return &orderDecodeError{reason: "trailing_json", message: "请求体存在多余 JSON 内容"}
	}
	for _, k := range required {
		if values[k] == nil {
			return &orderDecodeError{reason: "missing_required_field", message: "缺少必填字段: " + k}
		}
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err = d.Decode(target); err != nil {
		return &orderDecodeError{reason: "invalid_field_type", message: "请求字段类型不合法"}
	}
	return nil
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	return io.ReadAll(r.Body)
}

func orderError(w http.ResponseWriter, err error) {
	code := http.StatusServiceUnavailable
	message := "订单服务暂时不可用"
	switch {
	case errors.Is(err, model.ErrOrderNotFound), errors.Is(err, model.ErrNotFound):
		code = http.StatusNotFound
		message = "订单或渠道包不存在"
	case errors.Is(err, model.ErrOrderConflict):
		code = http.StatusConflict
		message = "订单数据冲突"
	case errors.Is(err, service.ErrInvalidOrder):
		code = http.StatusBadRequest
		message = "订单请求参数不合法"
		var de *orderDecodeError
		if errors.As(err, &de) && de != nil && de.message != "" {
			message = de.message
		}
	case errors.Is(err, auth.ErrUnauthorized):
		code = http.StatusUnauthorized
		message = auth.ClientMessage(err)
	case errors.Is(err, payment.ErrSignature):
		code = http.StatusUnauthorized
		message = "请求签名验证失败"
	case errors.Is(err, model.ErrInvalidConfig):
		code = http.StatusUnprocessableEntity
		message = service.ConfigClientMessage(err)
	}
	writeJSON(w, code, response{Code: code, Message: message})
}

func logInvalidOrderRequest(r *http.Request, env, appid, reason string) {
	safeAppID := ""
	if safeOrderAppIDPattern.MatchString(appid) {
		safeAppID = appid
	}
	safeEnv := ""
	if normalized, ok := environment.Normalize(env); ok {
		safeEnv = normalized
	}
	logging.FromContext(r.Context()).InfoContext(r.Context(), "订单登记请求参数不合法",
		"app_id", safeAppID, "env", safeEnv, "reason", reason)
}

func registerOrderRoutes(mux *http.ServeMux, svc OrderAPI, options RouterOptions) {
	registerWithTimeout(mux, "POST /api/core/orders/{env}/{appid}", options.RequestTimeout, func(w http.ResponseWriter, r *http.Request) {
		env, appid := r.PathValue("env"), r.PathValue("appid")
		if r.URL.RawQuery != "" {
			err := &orderDecodeError{reason: "unexpected_query", message: "订单登记接口不支持查询参数"}
			logInvalidOrderRequest(r, env, appid, orderDecodeFailureReason(err))
			orderError(w, err)
			return
		}
		raw, err := readBody(w, r)
		if err != nil {
			logInvalidOrderRequest(r, env, appid, "body_too_large_or_unreadable")
			writeJSON(w, http.StatusRequestEntityTooLarge, response{Code: 413, Message: "请求体格式不合法或超过大小限制"})
			return
		}
		verified, err := svc.VerifyRegistration(r, raw, env, appid)
		if err != nil {
			orderError(w, err)
			return
		}
		var req model.RegisterOrder
		if err = decodeOrderJSON(raw, []string{"game_order_id", "amount", "attach"}, &req, "role_id", "original_server_id", "current_server_id", "open_id", "product_id", "product_name", "user_id", "area_id"); err != nil {
			logInvalidOrderRequest(r, env, appid, orderDecodeFailureReason(err))
			orderError(w, err)
			return
		}
		if err = svc.Register(r.Context(), env, appid, req, verified); err != nil {
			orderError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, response{Code: 0, Message: "success",
			Data: map[string]string{"game_order_id": req.GameOrderID, "registration_status": "REGISTERED"}})
	})
	registerWithTimeout(mux, "POST /api/core/pay/notify/{appid}", options.RequestTimeout, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			orderError(w, service.ErrInvalidOrder)
			return
		}
		raw, err := readBody(w, r)
		if err != nil {
			writeJSON(w, http.StatusRequestEntityTooLarge, response{Code: 413, Message: "请求体格式不合法或超过大小限制"})
			return
		}
		var req model.PaymentCallback
		if err = decodeOrderJSON(raw,
			[]string{"order_no", "game_order_id", "amount", "attach", "paid_at"}, &req); err != nil {
			orderError(w, service.ErrInvalidOrder)
			return
		}
		nonce, err := svc.Receive(r.Context(), r.PathValue("appid"), r.Header, req)
		if err != nil {
			orderError(w, err)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(nonce))
	})
}
