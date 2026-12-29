package mcpserver

import (
	"context"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/query"
	"hitall.com/middle-platform/analytics-service/internal/sqlguard"
)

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
