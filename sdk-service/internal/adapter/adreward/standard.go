package adreward

import (
	"context"
	"encoding/json"
	"fmt"

	"hitall.com/middle-platform/sdk-service/internal/adapter/transport"
	"hitall.com/middle-platform/sdk-service/internal/model"
)

type Standard struct {
	Client transport.HTTPDoer
}

func (a *Standard) Execute(ctx context.Context, target model.Target, input model.AdRewardRequest) error {
	if a.Client == nil {
		return fmt.Errorf("%w: 激励视频奖励 HTTP 客户端未配置", model.ErrInvalidConfig)
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return fmt.Errorf("%w: 序列化激励视频奖励请求失败: %v", model.ErrInvalidConfig, err)
	}
	return transport.PostAck(ctx, a.Client, target.AdRewardURL, target, payload)
}

var _ Adapter = (*Standard)(nil)
