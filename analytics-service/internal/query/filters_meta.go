package query

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/meta"
)

const maxFilterServers = 500

type EnvOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type ServerOption struct {
	ServerID   string `json:"server_id"`
	ServerName string `json:"server_name"`
	OpenTime   string `json:"open_time,omitempty"`
}

type FilterOptions struct {
	Games       []meta.GameInfo       `json:"games"`
	ChannelApps []meta.ChannelAppInfo `json:"channel_apps"`
	Servers     []ServerOption        `json:"servers"`
	Envs        []EnvOption           `json:"envs"`
	Timezone    string                `json:"timezone"`
}

var defaultEnvOptions = []EnvOption{
	{Value: "", Label: "全部环境"},
	{Value: "prod", Label: "正式服 (prod)"},
	{Value: "test", Label: "测试服 (test)"},
	{Value: "review", Label: "提审服 (review)"},
}

// GetFilterOptions 汇总游戏/渠道包（内存缓存）与区服列表（ClickHouse）。
func (s *Service) GetFilterOptions(ctx context.Context, principal auth.Principal, gameID int64, env string) (FilterOptions, error) {
	if gameID > 0 {
		if err := CheckGameAccess(principal, gameID); err != nil {
			return FilterOptions{}, err
		}
	}

	allGames := s.meta.ListGames()
	games := make([]meta.GameInfo, 0, len(allGames))
	for _, g := range allGames {
		if CheckGameAccess(principal, g.ID) == nil {
			games = append(games, g)
		}
	}

	out := FilterOptions{
		Games:       games,
		ChannelApps: []meta.ChannelAppInfo{},
		Servers:     []ServerOption{},
		Envs:        defaultEnvOptions,
		Timezone:    "Asia/Shanghai",
	}

	if gameID <= 0 {
		return out, nil
	}

	if apps := s.meta.ListChannelApps(gameID); apps != nil {
		out.ChannelApps = apps
	}

	servers, err := s.listServers(ctx, gameID, env)
	if err != nil {
		return FilterOptions{}, err
	}
	out.Servers = servers
	return out, nil
}

func (s *Service) listServers(ctx context.Context, gameID int64, env string) ([]ServerOption, error) {
	sinceDate := s.nowShanghai().AddDate(0, 0, -90).Format("2006-01-02")

	openClauses := []string{"game_id = @game_id", "server_id != ''"}
	onlineClauses := []string{"game_id = @game_id", "server_id != ''", "stat_time_5m >= toDateTime(@since_date, 'Asia/Shanghai')"}
	actClauses := []string{"game_id = @game_id", "original_server_id != ''", "stat_date >= toDate(@since_date)"}
	args := []any{
		clickhouse.Named("game_id", gameID),
		clickhouse.Named("since_date", sinceDate),
	}
	openClauses, args = appendEnvFilter(openClauses, args, "env", env)
	onlineClauses, _ = appendEnvFilter(onlineClauses, nil, "env", env)
	actClauses, _ = appendEnvFilter(actClauses, nil, "env", env)

	merged := map[string]*ServerOption{}
	ensure := func(id string) *ServerOption {
		if item, ok := merged[id]; ok {
			return item
		}
		item := &ServerOption{ServerID: id}
		merged[id] = item
		return item
	}

	qCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	// 1. dwd_server_open FINAL（权威区服名与开服时间）
	openSQL := fmt.Sprintf(`
		SELECT
			server_id,
			argMax(server_name, open_time) AS srv_name,
			formatDateTime(max(open_time), '%%Y-%%m-%%d %%H:%%i:%%S') AS open_time_str
		FROM %s.dwd_server_open FINAL
		WHERE %s
		GROUP BY server_id
		LIMIT %d`, s.ch.Database(), strings.Join(openClauses, " AND "), maxFilterServers)

	rows, err := s.ch.Conn().Query(qCtx, openSQL, args...)
	if err != nil {
		return nil, fmt.Errorf("查询开服记录失败: %w", err)
	}
	for rows.Next() {
		var id, name, openTime string
		if err := rows.Scan(&id, &name, &openTime); err != nil {
			rows.Close()
			return nil, err
		}
		item := ensure(id)
		item.ServerName = strings.TrimSpace(name)
		item.OpenTime = openTime
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	// 2. dwd_server_online（近 90 天去重补充名称）
	onlineSQL := fmt.Sprintf(`
		SELECT server_id, argMaxIf(server_name, stat_time_5m, server_name != '') AS srv_name
		FROM %s.dwd_server_online
		WHERE %s
		GROUP BY server_id
		LIMIT %d`, s.ch.Database(), strings.Join(onlineClauses, " AND "), maxFilterServers)
	oRows, err := s.ch.Conn().Query(qCtx, onlineSQL, args...)
	if err != nil {
		return nil, fmt.Errorf("查询在线区服列表失败: %w", err)
	}
	for oRows.Next() {
		var id, name string
		if err := oRows.Scan(&id, &name); err != nil {
			oRows.Close()
			return nil, err
		}
		item := ensure(id)
		if item.ServerName == "" {
			item.ServerName = strings.TrimSpace(name)
		}
	}
	if err := oRows.Err(); err != nil {
		oRows.Close()
		return nil, err
	}
	oRows.Close()

	// 3. dwd_user_daily_activity（近 90 天去重兜底）
	actSQL := fmt.Sprintf(`
		SELECT DISTINCT original_server_id
		FROM %s.dwd_user_daily_activity
		WHERE %s
		LIMIT %d`, s.ch.Database(), strings.Join(actClauses, " AND "), maxFilterServers)
	aRows, err := s.ch.Conn().Query(qCtx, actSQL, args...)
	if err != nil {
		return nil, fmt.Errorf("查询活跃区服列表失败: %w", err)
	}
	for aRows.Next() {
		var id string
		if err := aRows.Scan(&id); err != nil {
			aRows.Close()
			return nil, err
		}
		ensure(id)
	}
	if err := aRows.Err(); err != nil {
		aRows.Close()
		return nil, err
	}
	aRows.Close()

	out := make([]ServerOption, 0, len(merged))
	for _, item := range merged {
		if item.ServerName == "" {
			item.ServerName = "区服 #" + item.ServerID
		}
		out = append(out, *item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].OpenTime != out[j].OpenTime {
			if out[i].OpenTime == "" {
				return false
			}
			if out[j].OpenTime == "" {
				return true
			}
			return out[i].OpenTime > out[j].OpenTime
		}
		return out[i].ServerID < out[j].ServerID
	})
	if len(out) > maxFilterServers {
		out = out[:maxFilterServers]
	}
	return out, nil
}
