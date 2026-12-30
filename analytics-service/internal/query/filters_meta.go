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

const (
	defaultFilterServers    = 8
	searchFilterServers     = 200
	maxServerSearchQueryLen = 64
)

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
	Servers          []ServerOption        `json:"servers"`
	ServersTruncated bool                  `json:"servers_truncated,omitempty"`
	Envs             []EnvOption           `json:"envs"`
	Timezone        string                `json:"timezone"`
	MaxLookbackDays *int                  `json:"max_lookback_days,omitempty"`
	MinQueryDate    string                `json:"min_query_date,omitempty"`
}

var defaultEnvOptions = []EnvOption{
	{Value: "all", Label: "正式服和测试服"},
	{Value: "prod", Label: "正式服 (prod)"},
	{Value: "test", Label: "测试服 (test)"},
}

func normalizeServerQuery(raw string) string {
	q := strings.TrimSpace(raw)
	if q == "" {
		return ""
	}
	runes := []rune(q)
	if len(runes) > maxServerSearchQueryLen {
		q = string(runes[:maxServerSearchQueryLen])
	}
	return q
}

func (s *Service) GetFilterOptions(ctx context.Context, principal auth.Principal, f Filter) (FilterOptions, error) {
	return s.GetFilterOptionsWithSearch(ctx, principal, f, "")
}

func (s *Service) GetFilterOptionsWithSearch(ctx context.Context, principal auth.Principal, f Filter, serverQ string) (FilterOptions, error) {
	if f.GameID > 0 {
		if err := f.Authorize(principal, s.meta); err != nil {
			return FilterOptions{}, err
		}
	}
	out := s.visibleNodes(principal, f.GameID)
	if f.GameID <= 0 {
		return out, nil
	}
	servers, truncated, err := s.listServers(ctx, f, normalizeServerQuery(serverQ))
	if err != nil {
		return FilterOptions{}, err
	}
	out.Servers = servers
	out.ServersTruncated = truncated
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

type serverListResult struct {
	Servers   []ServerOption
	Truncated bool
}

func (s *Service) listServers(ctx context.Context, f Filter, serverQ string) ([]ServerOption, bool, error) {
	key := s.buildCacheKey("list_servers", f, "q:"+strings.ToLower(serverQ))
	res, err := cachedDo(ctx, s, key, serverListCacheTTL, func(cCtx context.Context) (serverListResult, error) {
		list, truncated, e := s.listServersUncached(cCtx, f, serverQ)
		return serverListResult{Servers: list, Truncated: truncated}, e
	})
	return res.Servers, res.Truncated, err
}

func (s *Service) listServersUncached(ctx context.Context, f Filter, serverQ string) ([]ServerOption, bool, error) {
	gameID, env := f.GameID, f.Env
	nowStr := s.nowShanghai().Format("2006-01-02 15:04:05")
	limit := defaultFilterServers
	if serverQ != "" {
		limit = searchFilterServers
	}

	openClauses := []string{
		"game_id = @game_id",
		"server_id != ''",
		"open_time > toDateTime('1970-01-02 00:00:00', 'Asia/Shanghai')",
		"open_time <= toDateTime(@now_str, 'Asia/Shanghai')",
	}
	args := []any{
		clickhouse.Named("game_id", gameID),
		clickhouse.Named("now_str", nowStr),
	}
	openClauses, args = appendEnvFilter(openClauses, args, "env", env)

	if serverQ != "" {
		args = append(args, clickhouse.Named("srv_q", serverQ))
		openClauses = append(openClauses, "(positionCaseInsensitiveUTF8(server_id, @srv_q) > 0 OR positionCaseInsensitiveUTF8(server_name, @srv_q) > 0)")
	}

	if f.Scope.Restricted() {
		openClauses = append(openClauses, f.ScopeClause(""))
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
		ORDER BY max(open_time) DESC, server_id DESC
		LIMIT %d`, s.ch.Database(), strings.Join(openClauses, " AND "), limit+1)

	rows, err := s.ch.Conn().Query(qCtx, openSQL, args...)
	if err != nil {
		return nil, false, fmt.Errorf("查询已开服区服列表失败: %w", err)
	}
	defer rows.Close()

	var out []ServerOption
	rawCount := 0
	for rows.Next() {
		var id ServerIdentity
		var name, openTime string
		if err := rows.Scan(&id.Env, &id.RegionID, &id.ServerGroupID, &id.ServerID, &name, &openTime); err != nil {
			return nil, false, err
		}
		rawCount++
		if !s.meta.ValidServerGroup(gameID, id.RegionID, id.ServerGroupID, id.Env) {
			continue
		}
		name = strings.TrimSpace(name)
		if name == "" {
			name = formatFallbackServerName(id.ServerID)
		}
		out = append(out, ServerOption{
			ServerIdentity: id,
			ServerKey:      id.Key(),
			ServerName:     name,
			OpenTime:       openTime,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}

	if serverQ == "" {
		sort.Slice(out, func(i, j int) bool {
			if out[i].OpenTime != out[j].OpenTime {
				return out[i].OpenTime > out[j].OpenTime
			}
			if cmp := compareServerIDNatural(out[i].ServerID, out[j].ServerID); cmp != 0 {
				return cmp > 0
			}
			return out[i].ServerKey < out[j].ServerKey
		})
	} else {
		sort.Slice(out, func(i, j int) bool {
			if out[i].Env != out[j].Env {
				return out[i].Env == "prod"
			}
			if out[i].RegionID != out[j].RegionID {
				return out[i].RegionID < out[j].RegionID
			}
			if out[i].ServerGroupID != out[j].ServerGroupID {
				return out[i].ServerGroupID < out[j].ServerGroupID
			}
			if cmp := compareServerIDNatural(out[i].ServerID, out[j].ServerID); cmp != 0 {
				return cmp < 0
			}
			return out[i].ServerKey < out[j].ServerKey
		})
	}
	truncated := len(out) > limit || rawCount > limit
	if len(out) > limit {
		out = out[:limit]
	}
	return out, truncated, nil
}
