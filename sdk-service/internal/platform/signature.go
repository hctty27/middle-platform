// Package platform 验证平台主动发起的服务请求。
package platform

import (
	"errors"
	"net/http"
	"time"

	"hitall.com/middle-platform/shared/signature"
)

var ErrUnauthorized = errors.New("平台请求签名校验失败")

// SignatureError 携带平台入站签名校验失败的安全分类与时间偏差秒数。
type SignatureError struct {
	Reason      signature.GameHMACReason
	SkewSeconds int64
}

func (e *SignatureError) Error() string { return ErrUnauthorized.Error() }
func (e *SignatureError) Unwrap() error { return ErrUnauthorized }

// FailureReason 从平台签名错误中提取安全原因与时间偏差秒数。
func FailureReason(err error) (signature.GameHMACReason, int64, bool) {
	var se *SignatureError
	if errors.As(err, &se) && se != nil && se.Reason != "" {
		return se.Reason, se.SkewSeconds, true
	}
	return "", 0, false
}

// VerifyRequest 保留用户核验接口的调用方式。
func VerifyRequest(r *http.Request, appID, secret, openID string, now time.Time) error {
	if openID == "" {
		return &SignatureError{Reason: signature.GameHMACInvalidHeader}
	}
	return VerifyFields(r, appID, secret, now, openID)
}

// VerifyFields 保持平台协议：Header 四项与接口传入的业务字段值参与签名。
func VerifyFields(r *http.Request, appID, secret string, now time.Time, bodyValues ...string) error {
	ts := r.Header.Get("x-timestamp")
	nonce := r.Header.Get("x-nonce")
	provided := r.Header.Get("x-signature")
	if appID == "" || secret == "" || r.Header.Get("x-app-id") != appID {
		return &SignatureError{Reason: signature.GameHMACInvalidHeader}
	}
	if reason, skew := signature.CheckHeaders(ts, nonce, provided, now); reason != signature.GameHMACValid {
		return &SignatureError{Reason: reason, SkewSeconds: skew}
	}
	values := append([]string{secret, appID, ts, nonce}, bodyValues...)
	expected := signature.SignValues(values...)
	if !signature.EqualHex(expected, provided) {
		return &SignatureError{Reason: signature.GameHMACSignatureMismatch}
	}
	return nil
}
