package query

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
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
	ServerIdentity
	ServerKey  string `json:"server_key"`
	ServerName string `json:"server_name"`
	OpenTime   string `json:"open_time,omitempty"`
}

type FilterOptions struct {
	Regions         []meta.Region         `json:"regions"`
	ServerGroups    []meta.ServerGroup    `json:"server_groups"`
	Games           []meta.GameInfo       `json:"games"`
	ChannelApps     []meta.ChannelAppInfo `json:"channel_apps"`
	Servers         []ServerOption        `json:"servers"`
	Envs            []EnvOption           `json:"envs"`
	Timezone        string                `json:"timezone"`
	MaxLookbackDays *int                  `json:"max_lookback_days,omitempty"`
	MinQueryDate    string                `json:"min_query_date,omitempty"`
}

var defaultEnvOptions = []EnvOption{
	{Value: "all", Label: "正式服和测试服"},
	{Value: "prod", Label: "正式服 (prod)"},
	{Value: "test", Label: "测试服 (test)"},
}

func (s *Service) GetFilterOptions(ctx context.Context, principal auth.Principal, f Filter) (FilterOptions, error) {
	if f.GameID > 0 {
		if err := f.Authorize(principal, s.meta); err != nil {
			return FilterOptions{}, err
		}
	}
	out := s.visibleNodes(principal, f.GameID)
	if f.GameID <= 0 {
		return out, nil
	}
	servers, err := s.listServers(ctx, f)
	if err != nil {
		return FilterOptions{}, err
	}
	out.Servers = servers
	return out, nil
}

func (s *Service) visibleNodes(p auth.Principal, gameID int64) FilterOptions {
	out := FilterOptions{Games: []meta.GameInfo{}, Regions: []meta.Region{}, ServerGroups: []meta.ServerGroup{}, ChannelApps: []meta.ChannelAppInfo{}, Servers: []ServerOption{}, Envs: defaultEnvOptions, Timezone: "Asia/Shanghai"}
	if minDate, days, limited := p.MinQueryDate(s.nowShanghai()); limited {
		out.MaxLookbackDays = auth.IntPtr(days)
		out.MinQueryDate = minDate
	}
	visible := map[int64]auth.DataScope{}
	for _, g := range s.meta.ListGames() {
		if CheckGameAccess(p, g.ID) == nil {
			visible[g.ID] = auth.ScopeFor(p.Scopes(), g.ID)
			out.Games = append(out.Games, g)
		}
	}
	regions, groups := s.meta.Nodes()
	parents := map[int64]bool{}
	allowed := map[int64]bool{}
	for _, group := range groups {
		if scope, ok := visible[group.GameID]; ok && scope.Allows(group.RegionID, group.ID) {
			out.ServerGroups = append(out.ServerGroups, group)
			parents[group.RegionID] = true
			if group.GameID == gameID {
				allowed[group.ID] = true
			}
		}
	}
	for _, region := range regions {
		if scope, ok := visible[region.GameID]; ok && (parents[region.ID] || scope.Allows(region.ID, 0)) {
			out.Regions = append(out.Regions, region)
		}
	}
	if scope, ok := visible[gameID]; ok {
		for _, app := range s.meta.ListChannelApps(gameID) {
			if !allowed[app.ProdServerGroupID] {
				app.ProdServerGroupID = 0
			}
			if !allowed[app.TestServerGroupID] {
				app.TestServerGroupID = 0
			}
			if !scope.Restricted() || app.ProdServerGroupID != 0 || app.TestServerGroupID != 0 {
				out.ChannelApps = append(out.ChannelApps, app)
			}
		}
	}
	return out
}

func (s *Service) listServers(ctx context.Context, f Filter) ([]ServerOption, error) {
	key := s.buildCacheKey("list_servers", f)
	return cachedDo(ctx, s, key, serverListCacheTTL, func(cCtx context.Context) ([]ServerOption, error) {
		return s.listServersUncached(cCtx, f)
	})
}

func (s *Service) listServersUncached(ctx context.Context, f Filter) ([]ServerOption, error) {
	gameID, env := f.GameID, f.Env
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

	if f.Scope.Restricted() {
		openClauses = append(openClauses, f.ScopeClause(""))
		onlineClauses = append(onlineClauses, f.ScopeClause(""))
		actClauses = append(actClauses, f.ScopeClause("original_server_id"))
	}
	merged := map[ServerIdentity]*ServerOption{}
	ensure := func(id ServerIdentity) *ServerOption {
		if item, ok := merged[id]; ok {
			return item
		}
		item := &ServerOption{ServerIdentity: id, ServerKey: id.Key()}
		merged[id] = item
		return item
	}

	qCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	openSQL := fmt.Sprintf(`
		SELECT
			env, region_id, server_group_id, server_id,
			argMax(server_name, open_time) AS srv_name,
			formatDateTime(max(open_time), '%%Y-%%m-%%d %%H:%%i:%%S') AS open_time_str
		FROM %s.dwd_server_open FINAL
		WHERE %s
		GROUP BY env, region_id, server_group_id, server_id
		LIMIT %d`, s.ch.Database(), strings.Join(openClauses, " AND "), maxFilterServers)
	onlineSQL := fmt.Sprintf(`
		SELECT env, region_id, server_group_id, server_id, argMaxIf(server_name, stat_time_5m, server_name != '') AS srv_name
		FROM %s.dwd_server_online FINAL
		WHERE %s
		GROUP BY env, region_id, server_group_id, server_id
		LIMIT %d`, s.ch.Database(), strings.Join(onlineClauses, " AND "), maxFilterServers)
	actSQL := fmt.Sprintf(`
		SELECT DISTINCT env, %s AS bound_group, original_server_id
		FROM %s.dwd_user_daily_activity
		WHERE %s AND bound_group > 0
		LIMIT %d`, f.groupExpr("env", "channel_app_id"), s.ch.Database(), strings.Join(actClauses, " AND "), maxFilterServers)

	type openItem struct {
		id       ServerIdentity
		name     string
		openTime string
	}
	type onlineItem struct {
		id   ServerIdentity
		name string
	}
	var (
		openList   []openItem
		onlineList []onlineItem
		actList    []ServerIdentity
		firstErr   error
		errOnce    sync.Once
		wg         sync.WaitGroup
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		rows, err := s.ch.Conn().Query(qCtx, openSQL, args...)
		if err != nil {
			errOnce.Do(func() { firstErr = fmt.Errorf("查询开服记录失败: %w", err); cancel() })
			return
		}
		defer rows.Close()
		for rows.Next() {
			var it openItem
			if err := rows.Scan(&it.id.Env, &it.id.RegionID, &it.id.ServerGroupID, &it.id.ServerID, &it.name, &it.openTime); err != nil {
				errOnce.Do(func() { firstErr = err; cancel() })
				return
			}
			openList = append(openList, it)
		}
		if err := rows.Err(); err != nil {
			errOnce.Do(func() { firstErr = err; cancel() })
		}
	}()
	go func() {
		defer wg.Done()
		oRows, err := s.ch.Conn().Query(qCtx, onlineSQL, args...)
		if err != nil {
			errOnce.Do(func() { firstErr = fmt.Errorf("查询在线区服列表失败: %w", err); cancel() })
			return
		}
		defer oRows.Close()
		for oRows.Next() {
			var it onlineItem
			if err := oRows.Scan(&it.id.Env, &it.id.RegionID, &it.id.ServerGroupID, &it.id.ServerID, &it.name); err != nil {
				errOnce.Do(func() { firstErr = err; cancel() })
				return
			}
			onlineList = append(onlineList, it)
		}
		if err := oRows.Err(); err != nil {
			errOnce.Do(func() { firstErr = err; cancel() })
		}
	}()
	go func() {
		defer wg.Done()
		aRows, err := s.ch.Conn().Query(qCtx, actSQL, args...)
		if err != nil {
			errOnce.Do(func() { firstErr = fmt.Errorf("查询活跃区服列表失败: %w", err); cancel() })
			return
		}
		defer aRows.Close()
		for aRows.Next() {
			var id ServerIdentity
			if err := aRows.Scan(&id.Env, &id.ServerGroupID, &id.ServerID); err != nil {
				errOnce.Do(func() { firstErr = err; cancel() })
				return
			}
			actList = append(actList, id)
		}
		if err := aRows.Err(); err != nil {
			errOnce.Do(func() { firstErr = err; cancel() })
		}
	}()
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	for _, it := range openList {
		item := ensure(it.id)
		item.ServerName = strings.TrimSpace(it.name)
		item.OpenTime = it.openTime
	}
	for _, it := range onlineList {
		item := ensure(it.id)
		if item.ServerName == "" {
			item.ServerName = strings.TrimSpace(it.name)
		}
	}
	for _, id := range actList {
		ensure(f.withRegion(id))
	}

	out := make([]ServerOption, 0, len(merged))
	for _, item := range merged {
		if !s.meta.ValidServerGroup(gameID, item.RegionID, item.ServerGroupID, item.Env) {
			continue
		}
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
		return out[i].ServerKey < out[j].ServerKey
	})
	if len(out) > maxFilterServers {
		out = out[:maxFilterServers]
	}
	return out, nil
}
