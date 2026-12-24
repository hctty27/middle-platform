package transport

import (
	"context"
	"encoding/json"
	"fmt"

	"hitall.com/middle-platform/sdk-service/internal/model"
)

// PostAck 要求游戏明确返回 code=0、字符串 message 和 data:null，缺失字段不算成功。
func PostAck(ctx context.Context, client HTTPDoer, url string, target model.Target, payload []byte) error {
	raw, err := PostJSON(ctx, client, url, target, payload, 16*1024)
	if err != nil {
		return err
	}
	var output struct {
		Code    *int            `json:"code"`
		Message *string         `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &output) != nil || output.Code == nil || *output.Code != 0 ||
		output.Message == nil || string(output.Data) != "null" {
		return fmt.Errorf("%w: 游戏返回失败或响应不符合标准协议", model.ErrUpstream)
	}
	return nil
}
