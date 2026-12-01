package signature

import (
	"crypto/subtle"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
)

const requestWindow = 5 * time.Minute

// ValidHeaders 验证历史平台 SHA-1 协议的秒级时间戳、16 位小写 nonce 和 40 位小写签名。
// 不改变业务层的 AppID、环境、请求方法及字段集合校验。
func ValidHeaders(timestamp, nonce, signed string, now time.Time) bool {
	reason, _ := CheckHeaders(timestamp, nonce, signed, now)
	return reason == GameHMACValid
}

// CheckHeaders 验证历史平台 SHA-1 协议请求头并返回细化的失败原因及时间偏差秒数。
func CheckHeaders(timestamp, nonce, signed string, now time.Time) (GameHMACReason, int64) {
	if len(nonce) != 16 || len(signed) != 40 ||
		strings.ToLower(nonce) != nonce || strings.ToLower(signed) != signed {
		return GameHMACInvalidHeader, 0
	}
	if _, err := hex.DecodeString(nonce); err != nil {
		return GameHMACInvalidHeader, 0
	}
	if _, err := hex.DecodeString(signed); err != nil {
		return GameHMACInvalidHeader, 0
	}
	stamp, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return GameHMACInvalidHeader, 0
	}
	t := time.Unix(stamp, 0)
	if now.Sub(t) > requestWindow || t.Sub(now) > requestWindow {
		return GameHMACTimestampSkew, stamp - now.Unix()
	}
	return GameHMACValid, 0
}

// EqualHex 比较服务端计算出的十六进制摘要与请求签名，不区分业务字段来源。
// 保留协议对小写形式的要求：大小写不同即为不匹配。
func EqualHex(expected, provided string) bool {
	return subtle.ConstantTimeCompare([]byte(expected), []byte(provided)) == 1
}
