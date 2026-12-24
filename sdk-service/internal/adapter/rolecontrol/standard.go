package rolecontrol

import (
	"context"
	"encoding/json"
	"fmt"

	"hitall.com/middle-platform/sdk-service/internal/adapter/transport"
	"hitall.com/middle-platform/sdk-service/internal/model"
)

type HTTPDoer = transport.HTTPDoer

type Standard struct {
	Client HTTPDoer
}

func (a *Standard) Execute(ctx context.Context, target model.Target, input model.RoleControlRequest) error {
	if a.Client == nil {
		return fmt.Errorf("%w: 封解禁 HTTP 客户端未配置", model.ErrInvalidConfig)
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return fmt.Errorf("%w: 序列化封解禁请求失败: %v", model.ErrInvalidConfig, err)
	}
	return transport.PostAck(ctx, a.Client, target.RoleControlURL, target, payload)
}

var _ Adapter = (*Standard)(nil)
