package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"hitall.com/middle-platform/sdk-service/internal/model"
)

func TestLookupAdReward(t *testing.T) {
	const callback = `https://game.example.com/ad/reward`
	const config = `{"adRewardUrl":"` + callback + `"}`
	for _, tc := range []struct {
		name, region    string
		global, channel int64
		want            error
	}{
		{"enabled", config, 1, 1, nil},
		{"global disabled", config, 0, 1, model.ErrDisabled},
		{"channel disabled", config, 1, 0, model.ErrDisabled},
		{"no fallback", `{"roleControlUrl":"https://game.example.com/other"}`, 1, 1, model.ErrInvalidConfig},
		{"query string", `{"adRewardUrl":"https://game.example.com/ad?x=1"}`, 1, 1, model.ErrInvalidConfig},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := sql.OpenDB(&checkConnector{columns: []string{"config", "code", "game_config", "region_config", "global_enabled", "channel_enabled"}, rows: [][]driver.Value{{`{"appSecret":"app"}`, "game1", `{"gameSecret":"game"}`, tc.region, tc.global, tc.channel}}})
			defer db.Close()
			target, err := New(db).LookupService(context.Background(), "100019", "prod", "ad_reward")
			if !errors.Is(err, tc.want) || (err == nil && (target.AdRewardURL != callback || target.AdapterName != "standard")) {
				t.Fatalf("route=%q adapter=%q error=%v", target.AdRewardURL, target.AdapterName, err)
			}
		})
	}
}
