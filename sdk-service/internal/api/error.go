package api

import (
	"context"
	"errors"
	"net/http"

	"hitall.com/middle-platform/sdk-service/internal/model"
	"hitall.com/middle-platform/sdk-service/internal/platform"
	"hitall.com/middle-platform/shared/signature"
)

func appendPlatformErrorReason(attrs []any, err error) []any {
	if reason, skew, ok := platform.FailureReason(err); ok {
		attrs = append(attrs, "reason", string(reason))
		if reason == signature.GameHMACTimestampSkew {
			attrs = append(attrs, "skew_seconds", skew)
		}
	}
	return attrs
}

// mapServiceError 将 SDK Service 通用异常映射为保持兼容的 HTTP 状态与业务文案。
func mapServiceError(err error, feature string) (int, string) {
	switch {
	case errors.Is(err, model.ErrNotFound):
		return http.StatusNotFound, "渠道包不存在或未绑定该环境"
	case errors.Is(err, model.ErrDisabled):
		return http.StatusForbidden, "当前渠道环境未开启" + feature
	case errors.Is(err, platform.ErrUnauthorized):
		return http.StatusUnauthorized, "平台请求签名验证失败"
	case errors.Is(err, model.ErrUpstream):
		if errors.Is(err, context.DeadlineExceeded) {
			if feature == "封解禁" {
				return http.StatusGatewayTimeout, "游戏封解禁接口请求超时，操作状态待确认"
			}
			return http.StatusGatewayTimeout, "游戏" + feature + "接口请求超时"
		}
		return http.StatusBadGateway, "游戏" + feature + "接口调用失败"
	case errors.Is(err, model.ErrInvalidConfig), errors.Is(err, model.ErrAdapterMissing):
		return http.StatusInternalServerError, feature + "服务配置不合法"
	default:
		return http.StatusServiceUnavailable, feature + "服务暂不可用"
	}
}
