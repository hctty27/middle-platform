package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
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

type serverProfile struct {
	monitorRead      bool
	monitorDiscovery bool
	monitorWrite     bool
	semanticSQL      bool
	ingestStatus     bool
}

type Service struct {
	cfg            Config
	resolver       KeyResolver
	limiter        *RateLimiter
	touchThrottle  *usageThrottle
	query          *query.Service
	meta           *meta.Cache
	sqlExec        sqlguard.SQLExecutor
	monitorStore   *monitor.Store
	monitorEval    *monitor.Evaluator
	monitorEngine  *monitor.Engine
	ingestStatusFn func() map[string]any
	serversMu      sync.RWMutex
	servers        map[serverProfile]*mcp.Server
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
		touchThrottle: newUsageThrottle(time.Minute),
		query:         querySvc,
		meta:          metaCache,
		sqlExec:       sqlExec,
		monitorStore:  monitorStore,
		monitorEval:   monitorEval,
		monitorEngine: monitorEngine,
		servers:       make(map[serverProfile]*mcp.Server),
	}
	// 启动时预构建完整组合，确保所有工具 JSON Schema 在初始化阶段即完成校验。
	_ = s.buildServer(serverProfile{
		monitorRead:      true,
		monitorDiscovery: true,
		monitorWrite:     true,
		semanticSQL:      true,
		ingestStatus:     true,
	})

	streamHandler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		p, ok := PrincipalFromContext(r.Context())
		if !ok {
			return nil
		}
		return s.serverFor(p)
	}, &mcp.StreamableHTTPOptions{
		Stateless:                  true,
		JSONResponse:               true,
		DisableLocalhostProtection: true,
		MaxRequestBodyBytes:        1 << 20,
	})
	s.httpHandler = authMiddleware(resolver, s.limiter, s.touchThrottle, streamHandler)
	return s
}

// SetIngestStatusProvider 注入采集与同步状态提供器，向具备系统管理权限的调用方暴露 get_ingest_status 工具。
func (s *Service) SetIngestStatusProvider(fn func() map[string]any) {
	if s == nil {
		return
	}
	s.serversMu.Lock()
	defer s.serversMu.Unlock()
	s.ingestStatusFn = fn
	s.servers = make(map[serverProfile]*mcp.Server)
}

func (s *Service) serverFor(p KeyPrincipal) *mcp.Server {
	prof := serverProfile{
		monitorRead:      p.CanReadMonitor || p.IsMonitorAdmin() || p.SSOUserID == 0,
		monitorWrite:     p.IsMonitorAdmin(),
		monitorDiscovery: p.IsMonitorAdmin() || p.SSOUserID == 0,
		semanticSQL:      s.sqlExec != nil && p.AllowSemanticSQL,
		ingestStatus:     s.ingestStatusFn != nil && p.CanViewIngest,
	}
	s.serversMu.RLock()
	srv, ok := s.servers[prof]
	s.serversMu.RUnlock()
	if ok {
		return srv
	}
	s.serversMu.Lock()
	defer s.serversMu.Unlock()
	if srv, ok = s.servers[prof]; ok {
		return srv
	}
	srv = s.buildServer(prof)
	s.servers[prof] = srv
	return srv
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

func boolPtr(v bool) *bool { return &v }

func readOnlyAnnotations(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		Title:          title,
		ReadOnlyHint:   true,
		IdempotentHint: true,
		OpenWorldHint:  boolPtr(false),
	}
}

func additiveAnnotations(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    false,
		DestructiveHint: boolPtr(false),
		IdempotentHint:  false,
		OpenWorldHint:   boolPtr(false),
	}
}

func updateAnnotations(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    false,
		DestructiveHint: boolPtr(false),
		IdempotentHint:  true,
		OpenWorldHint:   boolPtr(false),
	}
}

func destructiveAnnotations(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    false,
		DestructiveHint: boolPtr(true),
		IdempotentHint:  true,
		OpenWorldHint:   boolPtr(false),
	}
}

func (s *Service) buildServer(prof serverProfile) *mcp.Server {
	instructions := "研发中台游戏运营分析 MCP 服务。请先调用 list_games / get_filters 确认游戏、大区、区服组、环境、渠道包与区服 ID；优先使用标准聚合工具以确保与看板口径 100% 同源。"
	if prof.monitorWrite {
		instructions += "创建监控规则前务必先调用 list_monitor_recipients 与 preview_monitor_rule（24h 回测）。"
	}
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "ops-analytics-mcp",
		Version: "v1.1.0",
	}, &mcp.ServerOptions{
		Instructions: instructions,
	})

	s.registerResources(srv)
	s.registerPrompts(srv, prof.monitorWrite)
	s.registerDiscoveryTools(srv, prof.ingestStatus)
	s.registerQueryTools(srv, prof.semanticSQL)
	if prof.monitorRead {
		s.registerMonitorReadTools(srv)
	}
	if prof.monitorDiscovery {
		s.registerMonitorDiscovery(srv)
	}
	if prof.monitorWrite {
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

func promptTarget(args map[string]string, key, fallback string) string {
	if v := strings.TrimSpace(args[key]); v != "" {
		return v
	}
	return fallback
}

func (s *Service) registerPrompts(srv *mcp.Server, includeMonitorWrite bool) {
	srv.AddPrompt(&mcp.Prompt{
		Name:        "daily_overview_diagnosis",
		Title:       "核心大盘与环比诊断",
		Description: "按标准口径查询指定游戏近 N 天核心大盘数据并给出同比/环比异动归因",
		Arguments: []*mcp.PromptArgument{
			{Name: "game", Description: "目标游戏名称或 ID（留空则先调用 list_games 确认）"},
			{Name: "days", Description: "统计天数，默认 7"},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		game := promptTarget(req.Params.Arguments, "game", "目标游戏")
		days := promptTarget(req.Params.Arguments, "days", "7")
		text := fmt.Sprintf("请先调用 list_games 和 get_filters 确认「%s」的 game_id 及授权范围，然后调用 get_overview 查询近 %s 天正式服核心大盘数据，对比上一等长周期分析 DAU、新增注册、充值金额、付费率、ARPU/ARPPU、新用户付费率及 10m/30m 留存的关键变化与异动日期。", game, days)
		return &mcp.GetPromptResult{
			Description: "核心大盘诊断流程",
			Messages: []*mcp.PromptMessage{{
				Role:    "user",
				Content: &mcp.TextContent{Text: text},
			}},
		}, nil
	})

	srv.AddPrompt(&mcp.Prompt{
		Name:        "retention_and_ltv_check",
		Title:       "留存与付费分层 LTV 分析",
		Description: "对比 D1-D30 留存、付费分层留存与 LTV 表现，定位用户质量变化",
		Arguments: []*mcp.PromptArgument{
			{Name: "game", Description: "目标游戏名称或 ID"},
			{Name: "days", Description: "分群日期跨度天数，默认 14"},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		game := promptTarget(req.Params.Arguments, "game", "目标游戏")
		days := promptTarget(req.Params.Arguments, "days", "14")
		text := fmt.Sprintf("请先确认「%s」的 game_id，然后分别调用 get_retention、get_retention_pay_buckets、get_ltv 与 get_ltv_pay_buckets 分析近 %s 天的整体留存趋势、各 D0 付费档位留存差异以及累计 LTV/首日倍数表现，总结高价值用户与免费用户的核心分化点。", game, days)
		return &mcp.GetPromptResult{
			Description: "留存与 LTV 分层分析流程",
			Messages: []*mcp.PromptMessage{{
				Role:    "user",
				Content: &mcp.TextContent{Text: text},
			}},
		}, nil
	})

	srv.AddPrompt(&mcp.Prompt{
		Name:        "revenue_structure_analysis",
		Title:       "营收结构深度拆解",
		Description: "从渠道、商品/礼包 SKU、付费档位与月度趋势四个维度拆解营收结构",
		Arguments: []*mcp.PromptArgument{
			{Name: "game", Description: "目标游戏名称或 ID"},
			{Name: "days", Description: "统计天数，默认 14"},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		game := promptTarget(req.Params.Arguments, "game", "目标游戏")
		days := promptTarget(req.Params.Arguments, "days", "14")
		text := fmt.Sprintf("请先确认「%s」的 game_id，然后结合 get_channel_revenue、get_product_revenue（Top 15）、get_pay_tiers（按订单与按用户）及 get_monthly_revenue，拆解近 %s 天及近期的渠道营收贡献、核心礼包占比、付费档位分布和月度走势。", game, days)
		return &mcp.GetPromptResult{
			Description: "营收结构多维拆解流程",
			Messages: []*mcp.PromptMessage{{
				Role:    "user",
				Content: &mcp.TextContent{Text: text},
			}},
		}, nil
	})

	srv.AddPrompt(&mcp.Prompt{
		Name:        "behavior_churn_audit",
		Title:       "流失卡点与行为排查",
		Description: "排查等级流失高峰、关卡推进卡点、在线时长分布与职业付费特征",
		Arguments: []*mcp.PromptArgument{
			{Name: "game", Description: "目标游戏名称或 ID"},
			{Name: "days", Description: "统计天数，默认 14"},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		game := promptTarget(req.Params.Arguments, "game", "目标游戏")
		days := promptTarget(req.Params.Arguments, "days", "14")
		text := fmt.Sprintf("请先确认「%s」的 game_id，调用 get_behavior_analysis 分别查询近 %s 天的 levels、stages、online_duration 与 professions 四个维度，定位流失率最高的等级段、最明显的关卡卡点以及不同职业的留存与付费差异。", game, days)
		return &mcp.GetPromptResult{
			Description: "游戏行为与流失排查流程",
			Messages: []*mcp.PromptMessage{{
				Role:    "user",
				Content: &mcp.TextContent{Text: text},
			}},
		}, nil
	})

	if includeMonitorWrite {
		srv.AddPrompt(&mcp.Prompt{
			Name:        "create_monitor_rule_guide",
			Title:       "指令式创建监控规则（含 24h 回测）",
			Description: "严格按照消歧、选模板、24h 回测防炸群、创建并回显摘要的标准流程配置飞书监控告警",
			Arguments: []*mcp.PromptArgument{
				{Name: "requirement", Description: "自然语言监控需求，例如：监控正式服微信大区在线骤降并推飞书", Required: true},
			},
		}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			requirement := promptTarget(req.Params.Arguments, "requirement", "核心指标异常监控")
			text := fmt.Sprintf("请帮我按标准 4 步流程落地以下监控需求：「%s」。1) 先调用 list_games、get_filters 和 list_monitor_recipients 消歧范围与飞书应用私聊通知人；2) 调用 list_monitor_templates 优先匹配内置模板；3) 调用 preview_monitor_rule 做 24 小时回测并评估误报/刷屏风险；4) 确认合理后调用 create_monitor_rule 创建并清晰回显规则摘要。", requirement)
			return &mcp.GetPromptResult{
				Description: "监控规则标准创建工作流",
				Messages: []*mcp.PromptMessage{{
					Role:    "user",
					Content: &mcp.TextContent{Text: text},
				}},
			}, nil
		})
	}
}

// --- 共用工具辅助 ---

type commonScopeArgs struct {
	RegionIDs      []int64  `json:"region_ids,omitempty" jsonschema:"可选：大区 ID 列表"`
	ServerGroupIDs []int64  `json:"server_group_ids,omitempty" jsonschema:"可选：区服组 ID 列表"`
	GameID         int64    `json:"game_id" jsonschema:"游戏 ID（先调 list_games 获取）"`
	Env            string   `json:"env,omitempty" jsonschema:"环境：prod（默认）/ test / all（包含测试服）"`
	ChannelAppIDs  []int64  `json:"channel_app_ids,omitempty" jsonschema:"可选：渠道包 ID 列表"`
	ServerIDs      []string `json:"server_ids,omitempty" jsonschema:"可选：get_filters 的 server_key 列表；裸服号匹配所有可见同号服"`
	ServerRanges   []string `json:"server_ranges,omitempty" jsonschema:"可选：纯数字区服闭区间列表，格式 env:region_id:server_group_id:from~to"`
}

func (a commonScopeArgs) toFilter() query.Filter {
	return query.Filter{
		GameID:         a.GameID,
		RegionIDs:      a.RegionIDs,
		ServerGroupIDs: a.ServerGroupIDs,
		Env:            strings.TrimSpace(a.Env),
		ChannelAppIDs:  a.ChannelAppIDs,
		ServerIDs:      a.ServerIDs,
		ServerRanges:   a.ServerRanges,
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

func (s *Service) failTool(ctx context.Context, p KeyPrincipal, toolName string, gameID int64, args any, started time.Time, err error) *mcp.CallToolResult {
	status := "error"
	if errors.Is(err, query.ErrForbidden) {
		status = "denied"
	}
	s.audit(ctx, p, toolName, gameID, args, status, started, err.Error())
	return errTextResult(err.Error())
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

func (s *Service) registerDiscoveryTools(srv *mcp.Server, includeIngestStatus bool) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_games",
		Description: "列出当前账号/Key 有权访问的游戏列表（game_id、code、name），并附带部分游戏的大区/区服组范围限制与可查回溯期限提示。调用任何分析或监控工具前建议先调此工具。",
		Annotations: readOnlyAnnotations("列出授权游戏与范围"),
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
		payload := map[string]any{"games": games}
		if len(p.DataScopes) > 0 && !p.AllGames {
			payload["data_scopes"] = p.DataScopes
		}
		if minDate, maxDays, limited := p.principal().MinQueryDate(time.Now().In(ch.ShanghaiLoc)); limited {
			payload["max_lookback_days"] = maxDays
			payload["min_query_date"] = minDate
		}
		s.audit(ctx, p, "list_games", 0, nil, "ok", started, "")
		return jsonTextResult(payload), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_filters",
		Description: "获取指定游戏可用的大区、区服组、环境、渠道包（channel_app_id 与名称）和区服列表（server_key、server_id 与名称），用于消歧“测试服”“微信大区”等自然语言描述。",
		Annotations: readOnlyAnnotations("获取筛选维度与区服清单"),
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
			return s.failTool(ctx, p, "get_filters", args.GameID, args, started, err), nil, nil
		}
		res, err := s.query.GetFilterOptions(ctx, principal, filter)
		if err != nil {
			return s.failTool(ctx, p, "get_filters", args.GameID, args, started, err), nil, nil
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
		Annotations: readOnlyAnnotations("查询指标口径手册"),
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
		Annotations: readOnlyAnnotations("获取语义视图指南"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, _ := PrincipalFromContext(ctx)
		s.audit(ctx, p, "get_schema_guide", 0, nil, "ok", started, "")
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: s.SchemaGuide()}},
		}, nil, nil
	})

	if includeIngestStatus {
		mcp.AddTool(srv, &mcp.Tool{
			Name:        "get_ingest_status",
			Description: "查询 NATS 埋点消费、MySQL 订单同步水位与元数据缓存健康状态，用于排查数据延迟或断流问题。",
			Annotations: readOnlyAnnotations("查询数据采集与同步状态"),
		}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			started := time.Now()
			p, _ := PrincipalFromContext(ctx)
			if !p.CanViewIngest {
				s.audit(ctx, p, "get_ingest_status", 0, nil, "denied", started, "无权查看采集同步状态")
				return errTextResult("无权查看采集同步状态"), nil, nil
			}
			if s.ingestStatusFn == nil {
				return errTextResult("采集状态提供器未初始化"), nil, nil
			}
			status := s.ingestStatusFn()
			s.audit(ctx, p, "get_ingest_status", 0, nil, "ok", started, "")
			return jsonTextResult(status), nil, nil
		})
	}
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
	type listRecipientsArgs struct {
		GameID        int64 `json:"game_id,omitempty" jsonschema:"可选：按目标游戏过滤有权限接收通知的在职同事"`
		RegionID      int64 `json:"region_id,omitempty" jsonschema:"可选：大区 ID"`
		ServerGroupID int64 `json:"server_group_id,omitempty" jsonschema:"可选：区服组 ID"`
		Refresh       bool  `json:"refresh,omitempty" jsonschema:"可选：是否强制刷新飞书可用范围状态缓存"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_monitor_recipients",
		Description: "列出可接收监控飞书应用私聊通知的系统用户（仅返回姓名、sso_user_id 与飞书可用范围状态，不含手机号），创建或修改规则时通过 notify_sso_user_ids 引用。",
		Annotations: readOnlyAnnotations("列出监控飞书通知人"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args listRecipientsArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, _ := PrincipalFromContext(ctx)
		if args.GameID != 0 && !p.allowsNode(args.GameID, args.RegionID, args.ServerGroupID) {
			msg := fmt.Sprintf("无权查看 game_id=%d 范围的通知人", args.GameID)
			s.audit(ctx, p, "list_monitor_recipients", args.GameID, args, "denied", started, msg)
			return errTextResult(msg), nil, nil
		}
		if s.monitorEngine == nil {
			return errTextResult("监控引擎未初始化"), nil, nil
		}
		scopeRule := monitor.MonitorRule{GameID: args.GameID, RegionID: args.RegionID, ServerGroupID: args.ServerGroupID}
		recipients, configured, err := s.monitorEngine.ListRecipients(ctx, scopeRule, args.Refresh)
		if err != nil {
			s.audit(ctx, p, "list_monitor_recipients", args.GameID, args, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		s.audit(ctx, p, "list_monitor_recipients", args.GameID, args, "ok", started, "")
		return jsonTextResult(map[string]any{"recipients": recipients, "feishu_app_configured": configured}), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_monitor_templates",
		Description: "列出所有内置监控规则模板（瞬时批量注册、在线降 0/骤降、充值断流、大额充值、采集健康、定时运营简报）及其参数说明。",
		Annotations: readOnlyAnnotations("列出监控规则模板"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, _ := PrincipalFromContext(ctx)
		s.audit(ctx, p, "list_monitor_templates", 0, nil, "ok", started, "")
		return jsonTextResult(map[string]any{"templates": monitor.Templates()}), nil, nil
	})
}
