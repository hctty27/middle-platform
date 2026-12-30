package serverquery

import (
	"context"
	"encoding/json"
	"fmt"

	"hitall.com/middle-platform/sdk-service/internal/adapter/transport"
	"hitall.com/middle-platform/sdk-service/internal/model"
)

const maxServerResponseBytes = 2 * 1024 * 1024

type HTTPDoer = transport.HTTPDoer

type Standard struct {
	Client HTTPDoer
}

func (a *Standard) Query(ctx context.Context, target model.Target, in model.ServerQueryRequest) (model.ServerQueryResult, error) {
	if a.Client == nil {
		return model.ServerQueryResult{}, fmt.Errorf("%w: 区服查询 HTTP 客户端未配置", model.ErrInvalidConfig)
	}
	payload, err := json.Marshal(in)
	if err != nil {
		return model.ServerQueryResult{}, fmt.Errorf("%w: 序列化区服查询请求失败: %v", model.ErrInvalidConfig, err)
	}
	raw, err := transport.PostJSON(ctx, a.Client, target.ServerQueryURL, target, payload, maxServerResponseBytes)
	if err != nil {
		return model.ServerQueryResult{}, err
	}
	var output struct {
		Code    *int    `json:"code"`
		Message *string `json:"message"`
		Data    *struct {
			Total *int64              `json:"total"`
			List  *[]model.ServerInfo `json:"list"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &output) != nil || output.Code == nil || *output.Code != 0 ||
		output.Message == nil || output.Data == nil || output.Data.Total == nil ||
		*output.Data.Total < 0 || output.Data.List == nil ||
		len(*output.Data.List) > in.PageSize || len(*output.Data.List) > 1000 ||
		int64(len(*output.Data.List)) > *output.Data.Total {
		return model.ServerQueryResult{}, fmt.Errorf("%w: 游戏区服查询响应不符合标准协议", model.ErrUpstream)
	}
	list := *output.Data.List
	for i := range list {
		// 待开服或预约合服使用未来时间戳时，游戏侧可能算出负数天数，统一归一化为 0 以符合对外非负契约。
		if list[i].OpenDays != nil && *list[i].OpenDays < 0 {
			*list[i].OpenDays = 0
		}
		if list[i].MergeDays != nil && *list[i].MergeDays < 0 {
			*list[i].MergeDays = 0
		}
		if !list[i].Valid() {
			return model.ServerQueryResult{}, fmt.Errorf("%w: 游戏区服信息缺少必填字段或类型不合法", model.ErrUpstream)
		}
	}
	return model.ServerQueryResult{Total: *output.Data.Total, List: list}, nil
}

var _ Adapter = (*Standard)(nil)
