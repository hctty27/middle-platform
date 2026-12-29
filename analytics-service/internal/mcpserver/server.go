package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"hitall.com/middle-platform/analytics-service/internal/ai"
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
	sqlExec        ai.SQLExecutor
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
	sqlExec ai.SQLExecutor,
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

func (s *Service) registerQueryTools(srv *mcp.Server) {
	type realtimeArgs struct {
		commonScopeArgs
		Date    string `json:"date,omitempty" jsonschema:"YYYY-MM-DD，留空默认今日"`
		Compare string `json:"compare,omitempty" jsonschema:"对比基准：yesterday / last_week / none"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_realtime",
		Description: "【标准坐标系】获取实时监控总览与分时在线/充值/新增趋势及活跃区服榜。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args realtimeArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "get_realtime", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		filter := args.toFilter()
		principal := p.principal()
		if err := filter.Authorize(principal, s.meta); err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		d, err := query.ParseDateForPrincipal(principal, args.Date, time.Now().In(ch.ShanghaiLoc))
		if err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		cmp := strings.TrimSpace(args.Compare)
		if cmp == "" {
			cmp = "yesterday"
		}
		ov, err := s.query.GetRealtimeOverview(ctx, filter, d, cmp)
		if err != nil {
			s.audit(ctx, p, "get_realtime", args.GameID, args, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		trend, _ := s.query.GetRealtimeTrend(ctx, filter, d, cmp)
		s.audit(ctx, p, "get_realtime", args.GameID, args, "ok", started, "")
		return jsonTextResult(map[string]any{"overview": ov, "trend": trend}), nil, nil
	})

	type dateRangeArgs struct {
		commonScopeArgs
		StartDate string `json:"start_date,omitempty" jsonschema:"开始日期 YYYY-MM-DD，默认近 14 天"`
		EndDate   string `json:"end_date,omitempty" jsonschema:"结束日期 YYYY-MM-DD"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_overview",
		Description: "【标准坐标系】获取核心大盘汇总、环比以及每日明细（含 DAU、新增、充值、付费率、ARPU/ARPPU、新用户付费率/ARPU/ARPPU、10m/30m留存）。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args dateRangeArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "get_overview", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		filter := args.toFilter()
		principal := p.principal()
		if err := filter.Authorize(principal, s.meta); err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		sd, ed, err := defaultDateRange(principal, args.StartDate, args.EndDate, 14)
		if err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		sum, err := s.query.GetOverviewSummary(ctx, filter, sd, ed)
		if err != nil {
			s.audit(ctx, p, "get_overview", args.GameID, args, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		daily, _ := s.query.GetOverviewDaily(ctx, filter, sd, ed)
		s.audit(ctx, p, "get_overview", args.GameID, args, "ok", started, "")
		return jsonTextResult(map[string]any{"summary": sum, "daily": daily.Rows}), nil, nil
	})

	type retentionArgs struct {
		commonScopeArgs
		StartDate     string `json:"start_date,omitempty" jsonschema:"YYYY-MM-DD"`
		EndDate       string `json:"end_date,omitempty" jsonschema:"YYYY-MM-DD"`
		CohortType    string `json:"cohort_type,omitempty" jsonschema:"new_reg / rolling_reg / all_create"`
		EntityType    string `json:"entity_type,omitempty" jsonschema:"open_id / role_id"`
		RetentionType string `json:"retention_type,omitempty" jsonschema:"active / paying_active / paying_repurchase"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_retention",
		Description: "【标准坐标系】获取 D1-D30 分群留存矩阵（支持按账号/角色、活跃/付费活跃/复购留存）。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args retentionArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "get_retention", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		filter := args.toFilter()
		principal := p.principal()
		if err := filter.Authorize(principal, s.meta); err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		sd, ed, err := defaultDateRange(principal, args.StartDate, args.EndDate, 14)
		if err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		ct, err := query.ParseCohortType(args.CohortType)
		if err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		et, err := query.ParseEntityType(args.EntityType)
		if err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		rt, err := query.ParseRetentionType(args.RetentionType)
		if err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		res, err := s.query.GetRetentionCohortWithOptions(ctx, filter, sd, ed, ct, et, rt)
		if err != nil {
			s.audit(ctx, p, "get_retention", args.GameID, args, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		s.audit(ctx, p, "get_retention", args.GameID, args, "ok", started, "")
		return jsonTextResult(res), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_retention_pay_buckets",
		Description: "【标准坐标系】按 D0 累计充值 8 档（0 / 0.01-6 / 7-49 / 50-100 / 101-200 / 201-500 / 501-1000 / 1000+）统计 D1-D30 留存率。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args retentionArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "get_retention_pay_buckets", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		filter := args.toFilter()
		principal := p.principal()
		if err := filter.Authorize(principal, s.meta); err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		sd, ed, err := defaultDateRange(principal, args.StartDate, args.EndDate, 14)
		if err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		ct, _ := query.ParseCohortType(args.CohortType)
		et, _ := query.ParseEntityType(args.EntityType)
		rt, _ := query.ParseRetentionType(args.RetentionType)
		res, err := s.query.GetRetentionByPayBucket(ctx, filter, sd, ed, ct, et, rt)
		if err != nil {
			s.audit(ctx, p, "get_retention_pay_buckets", args.GameID, args, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		s.audit(ctx, p, "get_retention_pay_buckets", args.GameID, args, "ok", started, "")
		return jsonTextResult(res), nil, nil
	})

	type ltvArgs struct {
		commonScopeArgs
		StartDate  string `json:"start_date,omitempty"`
		EndDate    string `json:"end_date,omitempty"`
		CohortType string `json:"cohort_type,omitempty" jsonschema:"new_reg / rolling_reg / all_create"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_ltv",
		Description: "【标准坐标系】获取分群累计 LTV1-LTV30 与分群付费率。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args ltvArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "get_ltv", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		filter := args.toFilter()
		principal := p.principal()
		if err := filter.Authorize(principal, s.meta); err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		sd, ed, err := defaultDateRange(principal, args.StartDate, args.EndDate, 14)
		if err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		ct, err := query.ParseCohortType(args.CohortType)
		if err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		res, err := s.query.GetLTVCohort(ctx, filter, sd, ed, ct)
		if err != nil {
			s.audit(ctx, p, "get_ltv", args.GameID, args, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		s.audit(ctx, p, "get_ltv", args.GameID, args, "ok", started, "")
		return jsonTextResult(res), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_channel_revenue",
		Description: "【标准坐标系】获取渠道包维度的 DAU、新增、充值金额、营收占比、付费率、ARPU、ARPPU。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args dateRangeArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "get_channel_revenue", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		filter := args.toFilter()
		principal := p.principal()
		if err := filter.Authorize(principal, s.meta); err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		sd, ed, err := defaultDateRange(principal, args.StartDate, args.EndDate, 14)
		if err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		res, err := s.query.GetChannelRevenue(ctx, filter, sd, ed)
		if err != nil {
			s.audit(ctx, p, "get_channel_revenue", args.GameID, args, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		s.audit(ctx, p, "get_channel_revenue", args.GameID, args, "ok", started, "")
		return jsonTextResult(res), nil, nil
	})

	type productArgs struct {
		commonScopeArgs
		StartDate   string `json:"start_date,omitempty"`
		EndDate     string `json:"end_date,omitempty"`
		Granularity string `json:"granularity,omitempty" jsonschema:"summary / daily"`
		Keyword     string `json:"keyword,omitempty" jsonschema:"可选关键词搜索"`
		SortBy      string `json:"sort_by,omitempty" jsonschema:"revenue / orders / payers"`
		PageSize    int    `json:"page_size,omitempty" jsonschema:"默认 30，最大 100"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_product_revenue",
		Description: "【标准坐标系】获取商品/礼包（SKU）营收分析，支持汇总或按日、关键词筛选和排序。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args productArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "get_product_revenue", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		filter := args.toFilter()
		principal := p.principal()
		if err := filter.Authorize(principal, s.meta); err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		sd, ed, err := defaultDateRange(principal, args.StartDate, args.EndDate, 14)
		if err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		gran, _ := query.ParseProductGranularity(args.Granularity)
		sortBy := strings.TrimSpace(args.SortBy)
		if sortBy == "" {
			sortBy = query.ProductSortRevenue
		}
		ps := args.PageSize
		if ps <= 0 || ps > 100 {
			ps = 30
		}
		res, err := s.query.GetProductRevenue(ctx, filter, sd, ed, gran, args.Keyword, sortBy, query.ProductOrderDesc, 1, ps)
		if err != nil {
			s.audit(ctx, p, "get_product_revenue", args.GameID, args, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		s.audit(ctx, p, "get_product_revenue", args.GameID, args, "ok", started, "")
		return jsonTextResult(res), nil, nil
	})

	type behaviorArgs struct {
		commonScopeArgs
		StartDate  string `json:"start_date,omitempty"`
		EndDate    string `json:"end_date,omitempty"`
		Kind       string `json:"kind" jsonschema:"分析维度：online_duration / levels / stages / professions"`
		Scope      string `json:"scope,omitempty" jsonschema:"created / active"`
		ChurnDays  int    `json:"churn_days,omitempty" jsonschema:"流失判定天数，默认 7"`
		BucketSize int32  `json:"bucket_size,omitempty" jsonschema:"等级段步长，默认 10"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_behavior_analysis",
		Description: "【标准坐标系】获取在线时长分布、等级段分布与流失、关卡推进漏斗或职业分布。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args behaviorArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "get_behavior_analysis", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		filter := args.toFilter()
		principal := p.principal()
		if err := filter.Authorize(principal, s.meta); err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		sd, ed, err := defaultDateRange(principal, args.StartDate, args.EndDate, 30)
		if err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		scope, _ := query.ParseBehaviorScope(args.Scope)
		churnDays := args.ChurnDays
		if churnDays <= 0 {
			churnDays = 7
		}
		bucket := args.BucketSize
		if bucket <= 0 {
			bucket = 10
		}
		var res any
		switch strings.TrimSpace(args.Kind) {
		case "online_duration":
			res, err = s.query.GetOnlineDuration(ctx, filter, sd, ed)
		case "levels":
			res, err = s.query.GetLevelDistribution(ctx, filter, sd, ed, scope, churnDays, bucket, 1, 50)
		case "stages":
			res, err = s.query.GetStageFunnel(ctx, filter, sd, ed, scope, churnDays, "", 1, 50)
		case "professions":
			res, err = s.query.GetProfessionStats(ctx, filter, sd, ed, scope, churnDays)
		default:
			return errTextResult("kind 仅支持 online_duration / levels / stages / professions"), nil, nil
		}
		if err != nil {
			s.audit(ctx, p, "get_behavior_analysis", args.GameID, args, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		s.audit(ctx, p, "get_behavior_analysis", args.GameID, args, "ok", started, "")
		return jsonTextResult(res), nil, nil
	})

	type sqlArgs struct {
		commonScopeArgs
		SQL string `json:"sql" jsonschema:"单条 SELECT 或 WITH ... SELECT 只读 SQL，仅可查询允许的语义视图"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "query_semantic_sql",
		Description: "【只读语义视图 SQL】仅在标准工具无法满足长尾需求时使用。建议先调 get_schema_guide 查看字段。强制只读账号 + 游戏、大区和区服组隔离 + 15s 超时 + 500 行上限。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args sqlArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "query_semantic_sql", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		filter := args.toFilter()
		if err := filter.Authorize(p.principal(), s.meta); err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		if !p.AllowSemanticSQL {
			s.audit(ctx, p, "query_semantic_sql", args.GameID, args, "denied", started, "Key 未授权执行只读 SQL")
			return errTextResult("当前 MCP API Key 未开启语义 SQL 权限（allow_semantic_sql=false）"), nil, nil
		}
		if s.sqlExec == nil {
			return errTextResult("服务端未配置 ClickHouse 只读账号（clickhouse.readOnlyDsn），自定义 SQL 暂不可用"), nil, nil
		}
		minDate, _, _ := p.principal().MinQueryDate(time.Now().In(ch.ShanghaiLoc))
		res, err := s.sqlExec.Execute(ctx, args.SQL, sqlguard.Scope{
			GameID:         args.GameID,
			AllowedGameIDs: p.AllowedGameIDs,
			DataScope:      filter.Scope,
			MinDate:        minDate,
			Bindings:       filter.Bindings,
			Env:            filter.Env,
			ChannelAppIDs:  filter.ChannelAppIDs,
			ServerIDs:      filter.ServerIDs,
		})
		if err != nil {
			s.audit(ctx, p, "query_semantic_sql", args.GameID, args, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		s.audit(ctx, p, "query_semantic_sql", args.GameID, args, "ok", started, "")
		return jsonTextResult(res), nil, nil
	})
}

func (p KeyPrincipal) monitorScope(gameID int64) monitor.GameScope {
	if gameID > 0 && p.CanAccessGame(gameID) {
		return monitor.GameScope{DataScopes: p.DataScopes, IDs: []int64{gameID}}
	}
	if gameID != 0 {
		return monitor.GameScope{}
	}
	return monitor.GameScope{DataScopes: p.DataScopes, All: p.AllGames, IDs: p.AllowedGameIDs}
}

func (s *Service) registerMonitorReadTools(srv *mcp.Server) {
	type listRulesArgs struct {
		Env            string  `json:"env,omitempty" jsonschema:"prod、test 或 all（含历史）"`
		RegionIDs      []int64 `json:"region_ids,omitempty" jsonschema:"可选：大区 ID 列表"`
		ServerGroupIDs []int64 `json:"server_group_ids,omitempty" jsonschema:"可选：区服组 ID 列表"`
		GameID         int64   `json:"game_id,omitempty" jsonschema:"可选：按游戏 ID 过滤，0 表示所有授权游戏"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_monitor_rules",
		Description: "查询当前生效或已暂停的监控规则列表（含状态、最近检测值、阈值、飞书渠道 ID）。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args listRulesArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, _ := PrincipalFromContext(ctx)
		if args.GameID != 0 && !p.CanAccessGame(args.GameID) {
			return errTextResult(fmt.Sprintf("无权访问游戏 game_id=%d", args.GameID)), nil, nil
		}
		if s.monitorStore == nil {
			return errTextResult("监控存储未初始化"), nil, nil
		}
		scope := p.monitorScope(args.GameID)
		scope.Env = args.Env
		if scope.Env == "" && p.SSOUserID > 0 {
			scope.Env = "prod"
		}
		if len(args.RegionIDs) > query.MaxSliceFilterItems || len(args.ServerGroupIDs) > query.MaxSliceFilterItems {
			return errTextResult("筛选条件过多"), nil, nil
		}
		scope.RegionIDs, scope.ServerGroupIDs = args.RegionIDs, args.ServerGroupIDs
		rules, err := s.monitorStore.ListRulesInScope(ctx, scope, false)
		if err != nil {
			s.audit(ctx, p, "list_monitor_rules", args.GameID, args, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		filtered := make([]monitor.MonitorRule, 0, len(rules))
		for _, r := range rules {
			if p.allowsNode(r.GameID, r.RegionID, r.ServerGroupID) {
				filtered = append(filtered, r)
			}
		}
		s.audit(ctx, p, "list_monitor_rules", args.GameID, args, "ok", started, "")
		return jsonTextResult(map[string]any{"rules": filtered}), nil, nil
	})

	type alertHistoryArgs struct {
		Env            string  `json:"env,omitempty" jsonschema:"prod、test 或 all（含历史）"`
		RegionIDs      []int64 `json:"region_ids,omitempty" jsonschema:"可选：大区 ID 列表"`
		ServerGroupIDs []int64 `json:"server_group_ids,omitempty" jsonschema:"可选：区服组 ID 列表"`
		GameID         int64   `json:"game_id,omitempty" jsonschema:"可选游戏 ID"`
		RuleID         uint64  `json:"rule_id,omitempty" jsonschema:"可选规则 ID"`
		Limit          int     `json:"limit,omitempty" jsonschema:"返回条数，默认 30，最大 100"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_alert_history",
		Description: "查询监控触发/恢复/简报/异常历史记录，可用于分析近期异常原因。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args alertHistoryArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, _ := PrincipalFromContext(ctx)
		if args.GameID != 0 && !p.CanAccessGame(args.GameID) {
			return errTextResult(fmt.Sprintf("无权访问游戏 game_id=%d", args.GameID)), nil, nil
		}
		if s.monitorStore == nil {
			return errTextResult("监控存储未初始化"), nil, nil
		}
		lim := args.Limit
		if lim <= 0 || lim > 100 {
			lim = 30
		}
		scope := p.monitorScope(args.GameID)
		scope.Env = args.Env
		if scope.Env == "" && p.SSOUserID > 0 {
			scope.Env = "prod"
		}
		if len(args.RegionIDs) > query.MaxSliceFilterItems || len(args.ServerGroupIDs) > query.MaxSliceFilterItems {
			return errTextResult("筛选条件过多"), nil, nil
		}
		scope.RegionIDs, scope.ServerGroupIDs = args.RegionIDs, args.ServerGroupIDs
		if minDate, _, limited := p.principal().MinQueryDate(time.Now().In(ch.ShanghaiLoc)); limited {
			if t, err := time.ParseInLocation("2006-01-02", minDate, ch.ShanghaiLoc); err == nil {
				u := t.UTC()
				scope.MinCreatedAt = &u
			}
		}
		evs, err := s.monitorStore.ListEventsInScope(ctx, scope, args.RuleID, lim)
		if err != nil {
			s.audit(ctx, p, "get_alert_history", args.GameID, args, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		out := make([]monitor.MonitorEvent, 0, len(evs))
		for _, ev := range evs {
			if p.allowsNode(ev.GameID, ev.RegionID, ev.ServerGroupID) {
				out = append(out, ev)
			}
		}
		s.audit(ctx, p, "get_alert_history", args.GameID, args, "ok", started, "")
		return jsonTextResult(map[string]any{"events": out}), nil, nil
	})
}

type ruleInputArgs struct {
	RegionID         int64          `json:"region_id,omitempty" jsonschema:"大区 ID，选择区服组时必填"`
	ServerGroupID    int64          `json:"server_group_id,omitempty" jsonschema:"区服组 ID，不填为整个大区"`
	Name             string         `json:"name" jsonschema:"规则名称（简洁清晰）"`
	Description      string         `json:"description,omitempty" jsonschema:"规则说明"`
	GameID           int64          `json:"game_id" jsonschema:"目标游戏 ID"`
	Env              string         `json:"env,omitempty" jsonschema:"可选：prod（默认）/ test / all"`
	ChannelAppIDs    []int64        `json:"channel_app_ids,omitempty" jsonschema:"可选：渠道包 ID 列表"`
	ServerIDs        []string       `json:"server_ids,omitempty" jsonschema:"可选：get_filters 的 server_key 列表；裸服号匹配所有可见同号服"`
	RuleType         string         `json:"rule_type" jsonschema:"template 或 semantic_sql"`
	TemplateCode     string         `json:"template_code,omitempty" jsonschema:"模板编码：burst_registration / online_zero_or_drop / revenue_stall_or_drop / big_order / ingest_health / daily_digest"`
	Config           map[string]any `json:"config,omitempty" jsonschema:"模板参数 JSON 对象（先调 list_monitor_templates 查看）"`
	CustomSQL        string         `json:"custom_sql,omitempty" jsonschema:"当 rule_type 为 semantic_sql 时的只读 SQL，首行需返回数值列 metric_value"`
	Comparator       string         `json:"comparator" jsonschema:"比较符：gt / gte / lt / lte / eq / neq / always"`
	Threshold        float64        `json:"threshold" jsonschema:"告警阈值"`
	Severity         string         `json:"severity,omitempty" jsonschema:"info / warning / critical（默认 warning）"`
	IntervalSeconds  int            `json:"interval_seconds,omitempty" jsonschema:"检测周期（秒），最小 60，默认 300"`
	ConsecutiveHits  int            `json:"consecutive_hits,omitempty" jsonschema:"连续命中几次才触发（1~10），默认 1"`
	CooldownMinutes  int            `json:"cooldown_minutes,omitempty" jsonschema:"冷却静默期（分钟），默认 30"`
	NotifyOnRecover  *bool          `json:"notify_on_recover,omitempty" jsonschema:"恢复时是否发飞书绿卡（默认 true）"`
	NotifyChannelIDs []uint64       `json:"notify_channel_ids,omitempty" jsonschema:"飞书通知渠道 ID 列表（先调 list_notify_channels 获取）"`
	Enabled          *bool          `json:"enabled,omitempty" jsonschema:"是否立即启用（默认 true）"`
}

func (a ruleInputArgs) toRule(createdBy string) monitor.MonitorRule {
	if a.Env == "" {
		a.Env = "prod"
	}
	notifyRec := true
	if a.NotifyOnRecover != nil {
		notifyRec = *a.NotifyOnRecover
	}
	enabled := true
	if a.Enabled != nil {
		enabled = *a.Enabled
	}
	return monitor.MonitorRule{
		Name:        a.Name,
		Description: a.Description,
		GameID:      a.GameID, RegionID: a.RegionID, ServerGroupID: a.ServerGroupID,
		Env:              a.Env,
		ChannelAppIDs:    a.ChannelAppIDs,
		ServerIDs:        a.ServerIDs,
		RuleType:         a.RuleType,
		TemplateCode:     a.TemplateCode,
		Config:           a.Config,
		CustomSQL:        a.CustomSQL,
		Comparator:       a.Comparator,
		Threshold:        a.Threshold,
		Severity:         a.Severity,
		IntervalSeconds:  a.IntervalSeconds,
		ConsecutiveHits:  a.ConsecutiveHits,
		CooldownMinutes:  a.CooldownMinutes,
		NotifyOnRecover:  notifyRec,
		NotifyChannelIDs: a.NotifyChannelIDs,
		Enabled:          enabled,
		CreatedBy:        createdBy,
	}
}

func (s *Service) registerMonitorWriteTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "preview_monitor_rule",
		Description: "【创建前必调】Dry-Run 试跑监控规则：返回当前实时指标值、是否命中阈值，以及过去 24 小时模拟命中次数与峰值（防炸群）。不会写入数据库或发飞书。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args ruleInputArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "preview_monitor_rule", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		if s.monitorEval == nil {
			return errTextResult("监控评估器未初始化"), nil, nil
		}
		rule := args.toRule("mcp-preview")
		rule.MaxLookbackDays = auth.CloneIntPtr(p.MaxLookbackDays)
		minInt := 60
		if s.monitorEngine != nil {
			minInt = s.monitorEngine.Config().MinIntervalSeconds
		}
		if !p.allowsNode(rule.GameID, rule.RegionID, rule.ServerGroupID) || rule.ValidateNode(s.meta) != nil {
			return errTextResult("无权操作该范围的规则或节点无效"), nil, nil
		}
		if err := monitor.ValidateRule(&rule, minInt, s.AllowedViews()); err != nil {
			s.audit(ctx, p, "preview_monitor_rule", args.GameID, args, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		if rule.RuleType == monitor.RuleTypeSemanticSQL && !p.AllowSemanticSQL {
			return errTextResult("当前 API Key 未授权使用自定义语义 SQL"), nil, nil
		}
		res, err := s.monitorEval.Preview(ctx, rule, time.Now())
		if err != nil {
			s.audit(ctx, p, "preview_monitor_rule", args.GameID, args, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		s.audit(ctx, p, "preview_monitor_rule", args.GameID, args, "ok", started, "")
		return jsonTextResult(res), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "create_monitor_rule",
		Description: "创建监控规则并由服务端确定性周期巡检与飞书推送。建议先调用 preview_monitor_rule 确认阈值合理。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args ruleInputArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "create_monitor_rule", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		if s.monitorStore == nil {
			return errTextResult("监控存储未初始化"), nil, nil
		}
		rule := args.toRule("mcp:" + p.KeyName)
		rule.MaxLookbackDays = auth.CloneIntPtr(p.MaxLookbackDays)
		minInt, maxPerGame := 60, 50
		if s.monitorEngine != nil {
			cfg := s.monitorEngine.Config()
			minInt, maxPerGame = cfg.MinIntervalSeconds, cfg.MaxRulesPerGame
		}
		if !p.allowsNode(rule.GameID, rule.RegionID, rule.ServerGroupID) || rule.ValidateNode(s.meta) != nil {
			return errTextResult("无权操作该范围的规则或节点无效"), nil, nil
		}
		if err := monitor.ValidateRule(&rule, minInt, s.AllowedViews()); err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		if rule.RuleType == monitor.RuleTypeSemanticSQL && !p.AllowSemanticSQL {
			return errTextResult("当前 API Key 未授权创建自定义语义 SQL 规则"), nil, nil
		}
		if rule.Enabled {
			if cnt, err := s.monitorStore.CountEnabledRules(ctx, rule.GameID); err == nil && cnt >= maxPerGame {
				return errTextResult(fmt.Sprintf("该游戏启用规则数已达上限 %d 条", maxPerGame)), nil, nil
			}
		}
		created, err := s.monitorStore.CreateRule(ctx, rule)
		if err != nil {
			s.audit(ctx, p, "create_monitor_rule", args.GameID, args, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		s.audit(ctx, p, "create_monitor_rule", args.GameID, args, "ok", started, "")
		return jsonTextResult(created), nil, nil
	})

	type updateRuleArgs struct {
		RuleID           uint64         `json:"rule_id" jsonschema:"要更新的规则 ID"`
		Name             *string        `json:"name,omitempty"`
		Description      *string        `json:"description,omitempty"`
		Threshold        *float64       `json:"threshold,omitempty"`
		Comparator       *string        `json:"comparator,omitempty"`
		Severity         *string        `json:"severity,omitempty"`
		IntervalSeconds  *int           `json:"interval_seconds,omitempty"`
		ConsecutiveHits  *int           `json:"consecutive_hits,omitempty"`
		CooldownMinutes  *int           `json:"cooldown_minutes,omitempty"`
		Enabled          *bool          `json:"enabled,omitempty"`
		MuteMinutes      *int           `json:"mute_minutes,omitempty" jsonschema:"可选：临时静默多少分钟（传 0 解除静默）"`
		NotifyChannelIDs []uint64       `json:"notify_channel_ids,omitempty"`
		Config           map[string]any `json:"config,omitempty"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "update_monitor_rule",
		Description: "修改现有监控规则（如调整阈值、改推送群、暂停/恢复启用、临时静默 X 分钟）。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args updateRuleArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, _ := PrincipalFromContext(ctx)
		if s.monitorStore == nil {
			return errTextResult("监控存储未初始化"), nil, nil
		}
		r, err := s.monitorStore.GetRule(ctx, args.RuleID)
		if err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		if !p.allowsNode(r.GameID, r.RegionID, r.ServerGroupID) || r.ValidateNode(s.meta) != nil {
			s.audit(ctx, p, "update_monitor_rule", r.GameID, args, "denied", started, "无权操作该游戏规则")
			return errTextResult(fmt.Sprintf("无权操作游戏 game_id=%d 的规则", r.GameID)), nil, nil
		}
		if r.RuleType == monitor.RuleTypeSemanticSQL && !p.AllowSemanticSQL {
			return errTextResult("当前 Key 未授权语义 SQL"), nil, nil
		}
		if args.Name != nil {
			r.Name = *args.Name
		}
		if args.Description != nil {
			r.Description = *args.Description
		}
		if args.Threshold != nil {
			r.Threshold = *args.Threshold
		}
		if args.Comparator != nil {
			r.Comparator = *args.Comparator
		}
		if args.Severity != nil {
			r.Severity = *args.Severity
		}
		if args.IntervalSeconds != nil {
			r.IntervalSeconds = *args.IntervalSeconds
		}
		if args.ConsecutiveHits != nil {
			r.ConsecutiveHits = *args.ConsecutiveHits
		}
		if args.CooldownMinutes != nil {
			r.CooldownMinutes = *args.CooldownMinutes
		}
		if args.Enabled != nil {
			r.Enabled = *args.Enabled
		}
		if args.NotifyChannelIDs != nil {
			r.NotifyChannelIDs = args.NotifyChannelIDs
		}
		if args.Config != nil {
			r.Config = args.Config
		}
		if args.MuteMinutes != nil {
			if *args.MuteMinutes <= 0 {
				r.MutedUntil = nil
			} else {
				t := time.Now().Add(time.Duration(*args.MuteMinutes) * time.Minute)
				r.MutedUntil = &t
			}
		}
		r.MaxLookbackDays = auth.CloneIntPtr(p.MaxLookbackDays)
		minInt := 60
		if s.monitorEngine != nil {
			minInt = s.monitorEngine.Config().MinIntervalSeconds
		}
		if err := monitor.ValidateRule(&r, minInt, s.AllowedViews()); err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		updated, err := s.monitorStore.UpdateRule(ctx, r)
		if err != nil {
			s.audit(ctx, p, "update_monitor_rule", r.GameID, args, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		s.audit(ctx, p, "update_monitor_rule", r.GameID, args, "ok", started, "")
		return jsonTextResult(updated), nil, nil
	})

	type deleteRuleArgs struct {
		RuleID uint64 `json:"rule_id" jsonschema:"要删除的规则 ID"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "delete_monitor_rule",
		Description: "删除指定监控规则。",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args deleteRuleArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, _ := PrincipalFromContext(ctx)
		if s.monitorStore == nil {
			return errTextResult("监控存储未初始化"), nil, nil
		}
		r, err := s.monitorStore.GetRule(ctx, args.RuleID)
		if err != nil {
			return errTextResult(err.Error()), nil, nil
		}
		if !p.allowsNode(r.GameID, r.RegionID, r.ServerGroupID) || r.ValidateNode(s.meta) != nil {
			s.audit(ctx, p, "delete_monitor_rule", r.GameID, args, "denied", started, "无权删除该游戏规则")
			return errTextResult(fmt.Sprintf("无权删除游戏 game_id=%d 的规则", r.GameID)), nil, nil
		}
		if err := s.monitorStore.DeleteRuleInScope(ctx, r); err != nil {
			s.audit(ctx, p, "delete_monitor_rule", r.GameID, args, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		s.audit(ctx, p, "delete_monitor_rule", r.GameID, args, "ok", started, "")
		return jsonTextResult(map[string]any{"deleted": true, "rule_id": args.RuleID}), nil, nil
	})
}
