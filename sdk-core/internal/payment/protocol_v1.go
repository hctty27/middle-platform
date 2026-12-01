package payment

import (
	"errors"
	"net/http"
	"time"

	"hitall.com/middle-platform/sdk-core/internal/model"
	"hitall.com/middle-platform/shared/signature"
)

// ErrSignature 表示支付平台 V1 签名或回调时间戳不合法。
var ErrSignature = errors.New("平台支付回调签名验证失败")

// SignatureError 携带平台回调验签失败的安全分类与时间偏差秒数。
type SignatureError struct {
	Reason      signature.GameHMACReason
	SkewSeconds int64
}

func (e *SignatureError) Error() string { return ErrSignature.Error() }
func (e *SignatureError) Unwrap() error { return ErrSignature }

// FailureReason 从平台回调签名错误中提取安全原因与时间偏差秒数。
func FailureReason(err error) (signature.GameHMACReason, int64, bool) {
	var se *SignatureError
	if errors.As(err, &se) && se != nil && se.Reason != "" {
		return se.Reason, se.SkewSeconds, true
	}
	return "", 0, false
}

// VerifyV1 严格匹配既有平台 V1 五字段签名，不过滤空字段。
// amount、attach、paid_at 不参与签名；调用方仍需独立校验金额。
func VerifyV1(h http.Header, body model.PaymentCallback, secret string) error {
	ts, nonce, provided := h.Get("x-timestamp"), h.Get("x-nonce"), h.Get("x-signature")
	if secret == "" {
		return &SignatureError{Reason: signature.GameHMACInvalidHeader}
	}
	if reason, skew := signature.CheckHeaders(ts, nonce, provided, time.Now()); reason != signature.GameHMACValid {
		return &SignatureError{Reason: reason, SkewSeconds: skew}
	}
	expected := signature.SignAllValues(body.OrderNo, body.GameOrderID, secret, nonce, ts)
	if !signature.EqualHex(expected, provided) {
		return &SignatureError{Reason: signature.GameHMACSignatureMismatch}
	}
	return nil
}
