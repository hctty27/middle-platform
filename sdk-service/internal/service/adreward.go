package service

import (
	"net/http"
	"time"

	"hitall.com/middle-platform/sdk-service/internal/adapter/adreward"
	"hitall.com/middle-platform/sdk-service/internal/model"
	"hitall.com/middle-platform/sdk-service/internal/platform"
)

// AdRewardService 负责激励视频奖励请求的服务路由、验签与游戏适配。
type AdRewardService struct {
	Routes   ServiceRouteReader
	Adapters *adreward.Registry
}

// Execute 使用平台约定字段验签，并将激励视频奖励操作交给对应游戏适配器。
func (s *AdRewardService) Execute(r *http.Request, env, appID string, input model.AdRewardRequest) error {
	target, err := s.Routes.LookupService(r.Context(), appID, env, "ad_reward")
	if err != nil {
		return err
	}
	if err := platform.VerifyFields(r, appID, target.AppSecret, time.Now(), input.SignatureValues()...); err != nil {
		return err
	}
	implementation, err := s.Adapters.Get(target.AdapterName)
	if err != nil {
		return err
	}
	return implementation.Execute(r.Context(), target, input)
}
