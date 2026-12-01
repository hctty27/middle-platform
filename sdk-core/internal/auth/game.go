// Package auth 实现游戏侧的统一签名与验证。
package auth

import (
	"encoding/json"
	"errors"
	"strings"

	"hitall.com/middle-platform/shared/signature"
)

var ErrUnauthorized = errors.New("游戏请求签名验证失败")
var ErrGameSecret = errors.New("gameSecret 必须是非空字符串")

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
		return "请求签名验证失败"
	}
	switch reason {
	case signature.GameHMACTimestampSkew:
		return "请求时间戳偏差超过允许范围"
	case signature.GameHMACInvalidHeader:
		return "请求签名头缺失或格式不合法"
	case signature.GameHMACSignatureMismatch:
		return "请求签名不匹配"
	default:
		return "请求签名验证失败"
	}
}

// ParseGameSecret 将游戏配置中的密钥原样作为 UTF-8 字符串，不再做 Base64 或 HKDF 处理。
func ParseGameSecret(raw json.RawMessage) ([]byte, error) {
	var cfg struct {
		GameSecret *string `json:"gameSecret"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil || cfg.GameSecret == nil ||
		strings.TrimSpace(*cfg.GameSecret) == "" {
		return nil, ErrGameSecret
	}
	return []byte(*cfg.GameSecret), nil
}
