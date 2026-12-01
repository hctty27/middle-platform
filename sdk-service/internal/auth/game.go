// Package auth 验证游戏服务器向 SDK Service 发起的业务请求。
package auth

import (
	"errors"
	"net/http"
	"time"

	"hitall.com/middle-platform/shared/signature"
)

var ErrUnauthorized = errors.New("游戏请求签名验证失败")

// VerificationError 携带游戏请求验签失败的安全分类及时间偏差秒数。
type VerificationError struct {
	Reason      signature.GameHMACReason
	SkewSeconds int64
}

func (e *VerificationError) Error() string { return ErrUnauthorized.Error() }
func (e *VerificationError) Unwrap() error { return ErrUnauthorized }

// FailureReason 从鉴权错误中提取安全失败原因和时间偏差秒数。
func FailureReason(err error) (signature.GameHMACReason, int64, bool) {
	var ve *VerificationError
	if errors.As(err, &ve) && ve != nil && ve.Reason != "" {
		return ve.Reason, ve.SkewSeconds, true
	}
	return "", 0, false
}

// ClientMessage 返回面向游戏服的安全 401 错误提示。
func ClientMessage(err error) string {
	reason, _, ok := FailureReason(err)
	if !ok {
		return "游戏请求签名验证失败"
	}
	switch reason {
	case signature.GameHMACTimestampSkew:
		return "游戏请求时间戳偏差超过允许范围"
	case signature.GameHMACInvalidHeader:
		return "游戏请求签名头缺失或格式不合法"
	case signature.GameHMACSignatureMismatch:
		return "游戏请求签名不匹配"
	default:
		return "游戏请求签名验证失败"
	}
}

func VerifyGameRequest(r *http.Request, appID, secret string, body []byte, now time.Time) error {
	res := signature.VerifyGameHMACResult(r, []byte(secret), appID, body, now)
	if !res.OK {
		return &VerificationError{Reason: res.Reason, SkewSeconds: res.SkewSeconds}
	}
	return nil
}
