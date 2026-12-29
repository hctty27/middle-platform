package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/meta"
	"hitall.com/middle-platform/analytics-service/internal/monitor"
	"hitall.com/middle-platform/analytics-service/internal/query"
	"hitall.com/middle-platform/analytics-service/internal/sqlguard"
)

type Config struct {
	Enabled bool
}

type Service struct {
	cfg            Config
	resolver       KeyResolver
	limiter        *RateLimiter
	query          *query.Service
	meta           *meta.Cache
	sqlExec        sqlguard.SQLExecutor
	monitorStore   *monitor.Store
	monitorEval    *monitor.Evaluator
	monitorEngine  *monitor.Engine
	queryServer    *mcp.Server
	readonlyServer *mcp.Server
	adminServer    *mcp.Server
	httpHandler    http.Handler
}

func NewService(
	cfg Config,
	resolver KeyResolver,
	querySvc *query.Service,
	metaCache *meta.Cache,
	sqlExec sqlguard.SQLExecutor,
	monitorStore *monitor.Store,
	monitorEval *monitor.Evaluator,
	monitorEngine *monitor.Engine,
) *Service {
	s := &Service{
		cfg:           cfg,
		resolver:      resolver,
		limiter:       NewRateLimiter(),
		query:         querySvc,
		meta:          metaCache,
		sqlExec:       sqlExec,
		monitorStore:  monitorStore,
		monitorEval:   monitorEval,
		monitorEngine: monitorEngine,
	}
	s.queryServer = s.buildServer(false)
	s.readonlyServer = s.buildServer(false)
	s.registerMonitorDiscovery(s.readonlyServer)
	s.adminServer = s.buildServer(true)

	streamHandler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		p, ok := PrincipalFromContext(r.Context())
		if !ok {
			return nil
		}
		if p.IsMonitorAdmin() {
			return s.adminServer
		}
		if p.SSOUserID != 0 {
			return s.queryServer
		}
		return s.readonlyServer
	}, &mcp.StreamableHTTPOptions{
		Stateless:                  true,
		JSONResponse:               true,
		DisableLocalhostProtection: true,
		MaxRequestBodyBytes:        1 << 20,
	})
	s.httpHandler = authMiddleware(resolver, s.limiter, streamHandler)
	return s
}

func (s *Service) Enabled() bool { return s != nil && s.cfg.Enabled }

func (s *Service) SemanticSQLEnabled() bool { return s.Enabled() && s.sqlExec != nil }

func (s *Service) HTTPHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.Enabled() {
			writeMCPError(w, http.StatusServiceUnavailable, "MCP Server 未启用")
			return
		}
		s.httpHandler.ServeHTTP(w, r)
	})
}

func (s *Service) AllowedViews() []string {
	type viewsProvider interface{ AllowedViews() []string }
	if vp, ok := s.sqlExec.(viewsProvider); ok {
		return vp.AllowedViews()
	}
	return append([]string(nil), sqlguard.AllowedViews...)
}

func (s *Service) SchemaGuide() string {
	return BuildSchemaGuideMarkdown(s.AllowedViews())
}

func (s *Service) buildServer(includeMonitorWrite bool) *mcp.Server {
	instructions := "研发中台游戏运营分析 MCP 服务。请先调用 list_games / get_filters 确认游戏、大区、区服组、环境、渠道包与区服 ID。"
	if includeMonitorWrite {
		instructions += "创建监控规则前务必先调用 list_notify_channels 与 preview_monitor_rule（24h 回测）。"
	}
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "ops-analytics-mcp",
		Version: "v1.0.0",
	}, &mcp.ServerOptions{
		Instructions: instructions,
	})

	s.registerResources(srv)
	s.registerDiscoveryTools(srv)
	s.registerQueryTools(srv)
	s.registerMonitorReadTools(srv)
	if includeMonitorWrite {
		s.registerMonitorDiscovery(srv)
		s.registerMonitorWriteTools(srv)
	}
	return srv
}

func (s *Service) registerResources(srv *mcp.Server) {
	srv.AddResource(&mcp.Resource{
		URI:         "analytics://schema-guide",
		Name:        "语义视图字段说明与口径指南",
		Description: "包含 v_roles / v_orders / v_daily_activity / v_server_open / v_server_online 字段清单与监控创建规范",
		MIMEType:    "text/markdown",
	}, func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{{
				URI:      req.Params.URI,
				MIMEType: "text/markdown",
				Text:     s.SchemaGuide(),
			}},
		}, nil
	})

	srv.AddResource(&mcp.Resource{
		URI:         "analytics://metrics-catalog",
		Name:        "官方指标口径手册",
		Description: "运营分析全部指标计算公式与说明",
		MIMEType:    "application/json",
	}, func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		b, _ := json.MarshalIndent(query.MetricCatalog(), "", "  ")
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{{
				URI:      req.Params.URI,
				MIMEType: "application/json",
				Text:     string(b),
			}},
		}, nil
	})
}

// --- 共用工具辅助 ---

type commonScopeArgs struct {
	RegionIDs      []int64  `json:"region_ids,omitempty" jsonschema:"可选：大区 ID 列表"`
	ServerGroupIDs []int64  `json:"server_group_ids,omitempty" jsonschema:"可选：区服组 ID 列表"`
	GameID         int64    `json:"game_id" jsonschema:"游戏 ID（先调 list_games 获取）"`
	Env            string   `json:"env,omitempty" jsonschema:"环境：prod（默认）/ test / all（包含测试服）"`
	ChannelAppIDs  []int64  `json:"channel_app_ids,omitempty" jsonschema:"可选：渠道包 ID 列表"`
	ServerIDs      []string `json:"server_ids,omitempty" jsonschema:"可选：get_filters 的 server_key 列表；裸服号匹配所有可见同号服"`
}

func (a commonScopeArgs) toFilter() query.Filter {
	return query.Filter{
		GameID:         a.GameID,
		RegionIDs:      a.RegionIDs,
		ServerGroupIDs: a.ServerGroupIDs,
		Env:            strings.TrimSpace(a.Env),
		ChannelAppIDs:  a.ChannelAppIDs,
		ServerIDs:      a.ServerIDs,
	}
}

func jsonTextResult(v any) *mcp.CallToolResult {
	b, err := json.Marshal(v)
	if err != nil {
		return errTextResult("结果序列化失败: " + err.Error())
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(b)}},
	}
}

func errTextResult(msg string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: msg}},
	}
}

func (s *Service) audit(ctx context.Context, p KeyPrincipal, toolName string, gameID int64, args any, status string, started time.Time, errMsg string) {
	if s.resolver == nil {
		return
	}
	summary := ""
	if args != nil {
		if b, err := json.Marshal(args); err == nil {
			summary = truncate(string(b), 480)
		}
	}
	go func() {
		aCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = s.resolver.InsertAudit(aCtx, AuditLog{
			SSOUserID:   p.SSOUserID,
			KeyID:       p.KeyID,
			KeyName:     p.KeyName,
			ToolName:    toolName,
			GameID:      gameID,
			ArgsSummary: summary,
			Status:      status,
			DurationMs:  int(time.Since(started).Milliseconds()),
			ErrorMsg:    errMsg,
			ClientIP:    p.ClientIP,
		})
	}()
}

func (s *Service) checkGame(ctx context.Context, toolName string, gameID int64, args any, started time.Time) (KeyPrincipal, *mcp.CallToolResult) {
	p, ok := PrincipalFromContext(ctx)
	if !ok {
		return KeyPrincipal{}, errTextResult("未认证请求")
	}
	if !p.CanAccessGame(gameID) {
		msg := fmt.Sprintf("无权访问游戏 game_id=%d", gameID)
		s.audit(ctx, p, toolName, gameID, args, "denied", started, msg)
		return p, errTextResult(msg)
	}
	return p, nil
}

func defaultDateRange(p auth.Principal, sd, ed string, days int) (string, string, error) {
	return query.ParseDateRangeForPrincipal(p, strings.TrimSpace(sd), strings.TrimSpace(ed), days, time.Now().In(ch.ShanghaiLoc))
}

func (s *Service) registerDiscoveryTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_games",
		Description: "列出当前 API Key 有权访问的游戏列表（game_id、code、name）。调用任何分析或监控工具前建议先调此工具。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, _ := PrincipalFromContext(ctx)
		games := []meta.GameInfo{}
		if s.meta != nil {
			for _, g := range s.meta.ListGames() {
				if p.CanAccessGame(g.ID) {
					games = append(games, g)
				}
			}
		}
		s.audit(ctx, p, "list_games", 0, nil, "ok", started, "")
		return jsonTextResult(map[string]any{"games": games}), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_filters",
		Description: "获取指定游戏可用的大区、区服组、环境、渠道包（channel_app_id 与名称）和区服列表（server_key、server_id 与名称），用于消歧“测试服”“微信大区”等自然语言描述。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args commonScopeArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "get_filters", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		if s.query == nil {
			return errTextResult("查询服务未初始化"), nil, nil
		}
		filter := args.toFilter()
		principal := p.principal()
		if err := filter.Authorize(principal, s.meta); err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		res, err := s.query.GetFilterOptions(ctx, principal, filter)
		if err != nil {
			s.audit(ctx, p, "get_filters", args.GameID, args, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		apps := res.ChannelApps[:0]
		for _, app := range res.ChannelApps {
			match := func(id int64) bool { g, ok := s.meta.ServerGroup(id); return ok && filter.Scope.Allows(g.RegionID, id) }
			if filter.Env == "test" || !match(app.ProdServerGroupID) {
				app.ProdServerGroupID = 0
			}
			if filter.Env == "prod" || !match(app.TestServerGroupID) {
				app.TestServerGroupID = 0
			}
			if app.ProdServerGroupID > 0 || app.TestServerGroupID > 0 {
				apps = append(apps, app)
			}
		}
		res.ChannelApps = apps
		s.audit(ctx, p, "get_filters", args.GameID, args, "ok", started, "")
		return jsonTextResult(res), nil, nil
	})

	type metricArgs struct {
		Group string `json:"group,omitempty" jsonschema:"可选分组：realtime/scale/retention/ltv/revenue/quality/behavior"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_metric_definitions",
		Description: "查询官方指标口径手册（计算公式与业务说明）。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args metricArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, _ := PrincipalFromContext(ctx)
		all := query.MetricCatalog()
		out := make([]query.MetricDefinition, 0, len(all))
		g := strings.TrimSpace(args.Group)
		for _, m := range all {
			if g == "" || m.Group == g {
				out = append(out, m)
			}
		}
		s.audit(ctx, p, "get_metric_definitions", 0, args, "ok", started, "")
		return jsonTextResult(map[string]any{"metrics": out}), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_schema_guide",
		Description: "获取语义只读视图（v_roles / v_orders / v_daily_activity / v_server_open / v_server_online）字段说明、口径避坑指南与监控规则创建规范 Markdown。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, _ := PrincipalFromContext(ctx)
		s.audit(ctx, p, "get_schema_guide", 0, nil, "ok", started, "")
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: s.SchemaGuide()}},
		}, nil, nil
	})
}

func (s *Service) registerMonitorDiscovery(srv *mcp.Server) {
	srv.AddResource(&mcp.Resource{
		URI:         "analytics://monitor-templates",
		Name:        "监控规则内置模板清单",
		Description: "6 种内置监控模板编码、默认阈值与参数说明",
		MIMEType:    "application/json",
	}, func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		b, _ := json.MarshalIndent(monitor.Templates(), "", "  ")
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{{
				URI:      req.Params.URI,
				MIMEType: "application/json",
				Text:     string(b),
			}},
		}, nil
	})
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_notify_channels",
		Description: "列出平台已配置好的飞书/通知群渠道别名（不含 Webhook 密钥），创建监控规则时通过 notify_channel_ids 引用。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, _ := PrincipalFromContext(ctx)
		if s.monitorStore == nil {
			return errTextResult("监控存储未初始化"), nil, nil
		}
		chs, err := s.monitorStore.ListChannels(ctx)
		if err != nil {
			s.audit(ctx, p, "list_notify_channels", 0, nil, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		pub := make([]monitor.PublicChannelInfo, 0, len(chs))
		for _, c := range chs {
			option := monitor.PublicChannelInfo{ID: c.ID, Name: c.Name, Enabled: c.Enabled}
			if p.SSOUserID == 0 {
				option.Code, option.ChannelType, option.Description = c.Code, c.ChannelType, c.Description
			}
			pub = append(pub, option)
		}
		s.audit(ctx, p, "list_notify_channels", 0, nil, "ok", started, "")
		return jsonTextResult(map[string]any{"channels": pub}), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_monitor_templates",
		Description: "列出所有内置监控规则模板（瞬时批量注册、在线降 0/骤降、充值断流、大额充值、采集健康、定时运营简报）及其参数说明。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, _ := PrincipalFromContext(ctx)
		s.audit(ctx, p, "list_monitor_templates", 0, nil, "ok", started, "")
		return jsonTextResult(map[string]any{"templates": monitor.Templates()}), nil, nil
	})
}
