package mcpserver

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/query"
	"hitall.com/middle-platform/analytics-service/internal/sqlguard"
)

func (s *Service) registerQueryTools(srv *mcp.Server, includeSemanticSQL bool) {
	type realtimeArgs struct {
		commonScopeArgs
		Date         string `json:"date,omitempty" jsonschema:"YYYY-MM-DD，留空默认今日"`
		Compare      string `json:"compare,omitempty" jsonschema:"对比基准：yesterday / last_week / none"`
		IncludeTrend *bool  `json:"include_trend,omitempty" jsonschema:"是否附带 5 分钟分时在线与 24 小时趋势数组，默认 true；仅看实时总览与活跃服榜可传 false 精简输出"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_realtime",
		Description: "【标准坐标系】获取实时监控总览、活跃区服榜及可选的分时在线/充值/新增趋势。",
		Annotations: readOnlyAnnotations("获取实时监控数据"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args realtimeArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "get_realtime", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		if s.query == nil {
			return errTextResult("查询服务未初始化"), nil, nil
		}
		filter := args.toFilter()
		principal := p.principal()
		if err := filter.Authorize(principal, s.meta); err != nil {
			return s.failTool(ctx, p, "get_realtime", args.GameID, args, started, err), nil, nil
		}
		d, err := query.ParseDateForPrincipal(principal, args.Date, time.Now().In(ch.ShanghaiLoc))
		if err != nil {
			return s.failTool(ctx, p, "get_realtime", args.GameID, args, started, err), nil, nil
		}
		cmp := strings.TrimSpace(args.Compare)
		if cmp == "" {
			cmp = "yesterday"
		}
		includeTrend := args.IncludeTrend == nil || *args.IncludeTrend
		if !includeTrend {
			ov, err := s.query.GetRealtimeOverview(ctx, filter, d, cmp)
			if err != nil {
				return s.failTool(ctx, p, "get_realtime", args.GameID, args, started, err), nil, nil
			}
			s.audit(ctx, p, "get_realtime", args.GameID, args, "ok", started, "")
			return jsonTextResult(map[string]any{"overview": ov}), nil, nil
		}
		var (
			ov    query.RealtimeOverview
			trend query.RealtimeTrend
			ovErr error
			trErr error
			wg    sync.WaitGroup
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			ov, ovErr = s.query.GetRealtimeOverview(ctx, filter, d, cmp)
		}()
		go func() {
			defer wg.Done()
			trend, trErr = s.query.GetRealtimeTrend(ctx, filter, d, cmp)
		}()
		wg.Wait()
		if ovErr != nil {
			return s.failTool(ctx, p, "get_realtime", args.GameID, args, started, ovErr), nil, nil
		}
		if trErr != nil {
			return s.failTool(ctx, p, "get_realtime", args.GameID, args, started, trErr), nil, nil
		}
		s.audit(ctx, p, "get_realtime", args.GameID, args, "ok", started, "")
		return jsonTextResult(map[string]any{"overview": ov, "trend": trend}), nil, nil
	})

	type overviewArgs struct {
		commonScopeArgs
		StartDate  string `json:"start_date,omitempty" jsonschema:"开始日期 YYYY-MM-DD，默认近 14 天"`
		EndDate    string `json:"end_date,omitempty" jsonschema:"结束日期 YYYY-MM-DD"`
		EntityType string `json:"entity_type,omitempty" jsonschema:"统计主体：open_id（默认，按账号）/ role_id（按角色）"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_overview",
		Description: "【标准坐标系】获取核心大盘汇总、环比以及每日明细（含 DAU、新增、充值、付费率、ARPU/ARPPU、新用户付费率/ARPU/ARPPU、10m/30m留存，支持按账号/角色切换）。",
		Annotations: readOnlyAnnotations("获取核心大盘数据"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args overviewArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "get_overview", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		if s.query == nil {
			return errTextResult("查询服务未初始化"), nil, nil
		}
		filter := args.toFilter()
		principal := p.principal()
		if err := filter.Authorize(principal, s.meta); err != nil {
			return s.failTool(ctx, p, "get_overview", args.GameID, args, started, err), nil, nil
		}
		sd, ed, err := defaultDateRange(principal, args.StartDate, args.EndDate, 14)
		if err != nil {
			return s.failTool(ctx, p, "get_overview", args.GameID, args, started, err), nil, nil
		}
		et, err := query.ParseEntityType(args.EntityType)
		if err != nil {
			return s.failTool(ctx, p, "get_overview", args.GameID, args, started, err), nil, nil
		}
		var (
			sum      query.OverviewSummaryResult
			daily    query.OverviewDailyResult
			sumErr   error
			dailyErr error
			wg       sync.WaitGroup
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			sum, sumErr = s.query.GetOverviewSummaryWithOptions(ctx, filter, sd, ed, et)
		}()
		go func() {
			defer wg.Done()
			daily, dailyErr = s.query.GetOverviewDailyWithSummary(ctx, filter, sd, ed, et, false)
		}()
		wg.Wait()
		if sumErr != nil {
			return s.failTool(ctx, p, "get_overview", args.GameID, args, started, sumErr), nil, nil
		}
		if dailyErr != nil {
			return s.failTool(ctx, p, "get_overview", args.GameID, args, started, dailyErr), nil, nil
		}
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
		Annotations: readOnlyAnnotations("获取分群留存矩阵"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args retentionArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "get_retention", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		if s.query == nil {
			return errTextResult("查询服务未初始化"), nil, nil
		}
		filter := args.toFilter()
		principal := p.principal()
		if err := filter.Authorize(principal, s.meta); err != nil {
			return s.failTool(ctx, p, "get_retention", args.GameID, args, started, err), nil, nil
		}
		sd, ed, err := defaultDateRange(principal, args.StartDate, args.EndDate, 14)
		if err != nil {
			return s.failTool(ctx, p, "get_retention", args.GameID, args, started, err), nil, nil
		}
		ct, err := query.ParseCohortType(args.CohortType)
		if err != nil {
			return s.failTool(ctx, p, "get_retention", args.GameID, args, started, err), nil, nil
		}
		et, err := query.ParseEntityType(args.EntityType)
		if err != nil {
			return s.failTool(ctx, p, "get_retention", args.GameID, args, started, err), nil, nil
		}
		rt, err := query.ParseRetentionType(args.RetentionType)
		if err != nil {
			return s.failTool(ctx, p, "get_retention", args.GameID, args, started, err), nil, nil
		}
		res, err := s.query.GetRetentionCohortWithOptions(ctx, filter, sd, ed, ct, et, rt)
		if err != nil {
			return s.failTool(ctx, p, "get_retention", args.GameID, args, started, err), nil, nil
		}
		s.audit(ctx, p, "get_retention", args.GameID, args, "ok", started, "")
		return jsonTextResult(res), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_retention_pay_buckets",
		Description: "【标准坐标系】按 D0 累计充值 8 档（0 / 0.01-6 / 7-49 / 50-100 / 101-200 / 201-500 / 501-1000 / 1000+）统计 D1-D30 留存率。",
		Annotations: readOnlyAnnotations("获取付费分层留存"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args retentionArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "get_retention_pay_buckets", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		if s.query == nil {
			return errTextResult("查询服务未初始化"), nil, nil
		}
		filter := args.toFilter()
		principal := p.principal()
		if err := filter.Authorize(principal, s.meta); err != nil {
			return s.failTool(ctx, p, "get_retention_pay_buckets", args.GameID, args, started, err), nil, nil
		}
		sd, ed, err := defaultDateRange(principal, args.StartDate, args.EndDate, 14)
		if err != nil {
			return s.failTool(ctx, p, "get_retention_pay_buckets", args.GameID, args, started, err), nil, nil
		}
		ct, err := query.ParseCohortType(args.CohortType)
		if err != nil {
			return s.failTool(ctx, p, "get_retention_pay_buckets", args.GameID, args, started, err), nil, nil
		}
		et, err := query.ParseEntityType(args.EntityType)
		if err != nil {
			return s.failTool(ctx, p, "get_retention_pay_buckets", args.GameID, args, started, err), nil, nil
		}
		rt, err := query.ParseRetentionType(args.RetentionType)
		if err != nil {
			return s.failTool(ctx, p, "get_retention_pay_buckets", args.GameID, args, started, err), nil, nil
		}
		res, err := s.query.GetRetentionByPayBucket(ctx, filter, sd, ed, ct, et, rt)
		if err != nil {
			return s.failTool(ctx, p, "get_retention_pay_buckets", args.GameID, args, started, err), nil, nil
		}
		s.audit(ctx, p, "get_retention_pay_buckets", args.GameID, args, "ok", started, "")
		return jsonTextResult(res), nil, nil
	})

	type ltvArgs struct {
		commonScopeArgs
		StartDate  string `json:"start_date,omitempty" jsonschema:"开始日期 YYYY-MM-DD，默认近 14 天"`
		EndDate    string `json:"end_date,omitempty" jsonschema:"结束日期 YYYY-MM-DD"`
		CohortType string `json:"cohort_type,omitempty" jsonschema:"new_reg / rolling_reg / all_create"`
		EntityType string `json:"entity_type,omitempty" jsonschema:"统计主体：open_id（默认，按账号）/ role_id（按角色）"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_ltv",
		Description: "【标准坐标系】获取分群累计 LTV（LTV1-LTV600 与相对首日付费倍数）及分群付费率，支持按账号/角色切换。",
		Annotations: readOnlyAnnotations("获取累计 LTV 分群矩阵"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args ltvArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "get_ltv", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		if s.query == nil {
			return errTextResult("查询服务未初始化"), nil, nil
		}
		filter := args.toFilter()
		principal := p.principal()
		if err := filter.Authorize(principal, s.meta); err != nil {
			return s.failTool(ctx, p, "get_ltv", args.GameID, args, started, err), nil, nil
		}
		sd, ed, err := defaultDateRange(principal, args.StartDate, args.EndDate, 14)
		if err != nil {
			return s.failTool(ctx, p, "get_ltv", args.GameID, args, started, err), nil, nil
		}
		ct, err := query.ParseCohortType(args.CohortType)
		if err != nil {
			return s.failTool(ctx, p, "get_ltv", args.GameID, args, started, err), nil, nil
		}
		et, err := query.ParseEntityType(args.EntityType)
		if err != nil {
			return s.failTool(ctx, p, "get_ltv", args.GameID, args, started, err), nil, nil
		}
		res, err := s.query.GetLTVCohortWithOptions(ctx, filter, sd, ed, ct, et)
		if err != nil {
			return s.failTool(ctx, p, "get_ltv", args.GameID, args, started, err), nil, nil
		}
		s.audit(ctx, p, "get_ltv", args.GameID, args, "ok", started, "")
		return jsonTextResult(res), nil, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_ltv_pay_buckets",
		Description: "【标准坐标系】按 D0 首日累计实付金额 8 档分层统计累计 LTV（LTV1-LTV600）及相对首日付费倍数。",
		Annotations: readOnlyAnnotations("获取付费分层 LTV"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args ltvArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "get_ltv_pay_buckets", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		if s.query == nil {
			return errTextResult("查询服务未初始化"), nil, nil
		}
		filter := args.toFilter()
		principal := p.principal()
		if err := filter.Authorize(principal, s.meta); err != nil {
			return s.failTool(ctx, p, "get_ltv_pay_buckets", args.GameID, args, started, err), nil, nil
		}
		sd, ed, err := defaultDateRange(principal, args.StartDate, args.EndDate, 14)
		if err != nil {
			return s.failTool(ctx, p, "get_ltv_pay_buckets", args.GameID, args, started, err), nil, nil
		}
		ct, err := query.ParseCohortType(args.CohortType)
		if err != nil {
			return s.failTool(ctx, p, "get_ltv_pay_buckets", args.GameID, args, started, err), nil, nil
		}
		et, err := query.ParseEntityType(args.EntityType)
		if err != nil {
			return s.failTool(ctx, p, "get_ltv_pay_buckets", args.GameID, args, started, err), nil, nil
		}
		res, err := s.query.GetLTVByPayBucket(ctx, filter, sd, ed, ct, et)
		if err != nil {
			return s.failTool(ctx, p, "get_ltv_pay_buckets", args.GameID, args, started, err), nil, nil
		}
		s.audit(ctx, p, "get_ltv_pay_buckets", args.GameID, args, "ok", started, "")
		return jsonTextResult(res), nil, nil
	})

	type dateRangeArgs struct {
		commonScopeArgs
		StartDate string `json:"start_date,omitempty" jsonschema:"开始日期 YYYY-MM-DD，默认近 14 天"`
		EndDate   string `json:"end_date,omitempty" jsonschema:"结束日期 YYYY-MM-DD"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_channel_revenue",
		Description: "【标准坐标系】获取渠道包维度的 DAU、新增、充值金额、营收占比、付费率、ARPU、ARPPU。",
		Annotations: readOnlyAnnotations("获取渠道营收对比"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args dateRangeArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "get_channel_revenue", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		if s.query == nil {
			return errTextResult("查询服务未初始化"), nil, nil
		}
		filter := args.toFilter()
		principal := p.principal()
		if err := filter.Authorize(principal, s.meta); err != nil {
			return s.failTool(ctx, p, "get_channel_revenue", args.GameID, args, started, err), nil, nil
		}
		sd, ed, err := defaultDateRange(principal, args.StartDate, args.EndDate, 14)
		if err != nil {
			return s.failTool(ctx, p, "get_channel_revenue", args.GameID, args, started, err), nil, nil
		}
		res, err := s.query.GetChannelRevenue(ctx, filter, sd, ed)
		if err != nil {
			return s.failTool(ctx, p, "get_channel_revenue", args.GameID, args, started, err), nil, nil
		}
		s.audit(ctx, p, "get_channel_revenue", args.GameID, args, "ok", started, "")
		return jsonTextResult(res), nil, nil
	})

	type payTiersArgs struct {
		commonScopeArgs
		StartDate string `json:"start_date,omitempty" jsonschema:"开始日期 YYYY-MM-DD，默认近 14 天"`
		EndDate   string `json:"end_date,omitempty" jsonschema:"结束日期 YYYY-MM-DD"`
		Mode      string `json:"mode,omitempty" jsonschema:"分布模式：order（默认，按单笔订单金额档位）/ user（按玩家累计充值档位）"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_pay_tiers",
		Description: "【标准坐标系】获取付费档位分布（支持按单笔订单金额档位或按玩家周期累计充值档位统计人数、订单数与营收占比）。",
		Annotations: readOnlyAnnotations("获取付费档位分布"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args payTiersArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "get_pay_tiers", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		if s.query == nil {
			return errTextResult("查询服务未初始化"), nil, nil
		}
		filter := args.toFilter()
		principal := p.principal()
		if err := filter.Authorize(principal, s.meta); err != nil {
			return s.failTool(ctx, p, "get_pay_tiers", args.GameID, args, started, err), nil, nil
		}
		sd, ed, err := defaultDateRange(principal, args.StartDate, args.EndDate, 14)
		if err != nil {
			return s.failTool(ctx, p, "get_pay_tiers", args.GameID, args, started, err), nil, nil
		}
		mode, err := query.ParseTierMode(args.Mode)
		if err != nil {
			return s.failTool(ctx, p, "get_pay_tiers", args.GameID, args, started, err), nil, nil
		}
		res, err := s.query.GetPayTiers(ctx, filter, sd, ed, mode)
		if err != nil {
			return s.failTool(ctx, p, "get_pay_tiers", args.GameID, args, started, err), nil, nil
		}
		s.audit(ctx, p, "get_pay_tiers", args.GameID, args, "ok", started, "")
		return jsonTextResult(res), nil, nil
	})

	type monthlyRevenueArgs struct {
		commonScopeArgs
		StartMonth string `json:"start_month,omitempty" jsonschema:"开始月份 YYYY-MM（可选，留空默认近 6 个月）"`
		EndMonth   string `json:"end_month,omitempty" jsonschema:"结束月份 YYYY-MM（可选）"`
		Months     string `json:"months,omitempty" jsonschema:"可选：逗号分隔月份列表如 2026-01,2026-02"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_monthly_revenue",
		Description: "【标准坐标系】获取月度渠道营收报表，按月展示总营收、各渠道包月度流水、订单数与付费人数。",
		Annotations: readOnlyAnnotations("获取月度渠道营收报表"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args monthlyRevenueArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "get_monthly_revenue", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		if s.query == nil {
			return errTextResult("查询服务未初始化"), nil, nil
		}
		filter := args.toFilter()
		principal := p.principal()
		if err := filter.Authorize(principal, s.meta); err != nil {
			return s.failTool(ctx, p, "get_monthly_revenue", args.GameID, args, started, err), nil, nil
		}
		sm, em, sd, ed, monthList, err := query.ParseMonthRangeForPrincipal(
			principal, args.StartMonth, args.EndMonth, args.Months, time.Now().In(ch.ShanghaiLoc),
		)
		if err != nil {
			return s.failTool(ctx, p, "get_monthly_revenue", args.GameID, args, started, err), nil, nil
		}
		res, err := s.query.GetMonthlyRevenue(ctx, filter, sm, em, sd, ed, monthList)
		if err != nil {
			return s.failTool(ctx, p, "get_monthly_revenue", args.GameID, args, started, err), nil, nil
		}
		s.audit(ctx, p, "get_monthly_revenue", args.GameID, args, "ok", started, "")
		return jsonTextResult(res), nil, nil
	})

	type productArgs struct {
		commonScopeArgs
		StartDate   string `json:"start_date,omitempty" jsonschema:"开始日期 YYYY-MM-DD，默认近 14 天"`
		EndDate     string `json:"end_date,omitempty" jsonschema:"结束日期 YYYY-MM-DD"`
		Granularity string `json:"granularity,omitempty" jsonschema:"summary / daily"`
		Keyword     string `json:"keyword,omitempty" jsonschema:"可选关键词搜索"`
		SortBy      string `json:"sort_by,omitempty" jsonschema:"revenue / orders / payers"`
		SortOrder   string `json:"sort_order,omitempty" jsonschema:"排序方向：desc（默认）/ asc"`
		Page        int    `json:"page,omitempty" jsonschema:"页码，默认 1"`
		PageSize    int    `json:"page_size,omitempty" jsonschema:"每页条数，默认 30，最大 100"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_product_revenue",
		Description: "【标准坐标系】获取商品/礼包（SKU）营收分析，支持汇总或按日、关键词筛选、排序与分页。",
		Annotations: readOnlyAnnotations("获取商品/礼包营收分析"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args productArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "get_product_revenue", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		if s.query == nil {
			return errTextResult("查询服务未初始化"), nil, nil
		}
		filter := args.toFilter()
		principal := p.principal()
		if err := filter.Authorize(principal, s.meta); err != nil {
			return s.failTool(ctx, p, "get_product_revenue", args.GameID, args, started, err), nil, nil
		}
		sd, ed, err := defaultDateRange(principal, args.StartDate, args.EndDate, 14)
		if err != nil {
			return s.failTool(ctx, p, "get_product_revenue", args.GameID, args, started, err), nil, nil
		}
		gran, err := query.ParseProductGranularity(args.Granularity)
		if err != nil {
			return s.failTool(ctx, p, "get_product_revenue", args.GameID, args, started, err), nil, nil
		}
		sortBy, sortOrder, err := query.ParseProductSort(args.SortBy, args.SortOrder)
		if err != nil {
			return s.failTool(ctx, p, "get_product_revenue", args.GameID, args, started, err), nil, nil
		}
		page := args.Page
		if page <= 0 {
			page = 1
		}
		ps := args.PageSize
		if ps <= 0 || ps > 100 {
			ps = 30
		}
		res, err := s.query.GetProductRevenue(ctx, filter, sd, ed, gran, args.Keyword, sortBy, sortOrder, page, ps)
		if err != nil {
			return s.failTool(ctx, p, "get_product_revenue", args.GameID, args, started, err), nil, nil
		}
		s.audit(ctx, p, "get_product_revenue", args.GameID, args, "ok", started, "")
		return jsonTextResult(res), nil, nil
	})

	type behaviorArgs struct {
		commonScopeArgs
		StartDate  string `json:"start_date,omitempty" jsonschema:"开始日期 YYYY-MM-DD，默认近 30 天"`
		EndDate    string `json:"end_date,omitempty" jsonschema:"结束日期 YYYY-MM-DD"`
		Kind       string `json:"kind" jsonschema:"分析维度：online_duration / levels / stages / professions"`
		Scope      string `json:"scope,omitempty" jsonschema:"created / active"`
		ChurnDays  int    `json:"churn_days,omitempty" jsonschema:"流失判定天数（1-90），默认 7"`
		BucketSize int32  `json:"bucket_size,omitempty" jsonschema:"等级段步长（1-50），默认 10"`
		Search     string `json:"search,omitempty" jsonschema:"可选：分析维度为 stages 时的关卡关键词筛选"`
		Page       int    `json:"page,omitempty" jsonschema:"页码（levels / stages），默认 1"`
		PageSize   int    `json:"page_size,omitempty" jsonschema:"每页条数（levels / stages），默认 50，最大 200"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_behavior_analysis",
		Description: "【标准坐标系】获取在线时长分布、等级段分布与流失、关卡推进漏斗（支持搜索与分页）或职业分布。",
		Annotations: readOnlyAnnotations("获取行为与流失分析"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args behaviorArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, deny := s.checkGame(ctx, "get_behavior_analysis", args.GameID, args, started)
		if deny != nil {
			return deny, nil, nil
		}
		if s.query == nil {
			return errTextResult("查询服务未初始化"), nil, nil
		}
		filter := args.toFilter()
		principal := p.principal()
		if err := filter.Authorize(principal, s.meta); err != nil {
			return s.failTool(ctx, p, "get_behavior_analysis", args.GameID, args, started, err), nil, nil
		}
		sd, ed, err := defaultDateRange(principal, args.StartDate, args.EndDate, 30)
		if err != nil {
			return s.failTool(ctx, p, "get_behavior_analysis", args.GameID, args, started, err), nil, nil
		}
		scope, err := query.ParseBehaviorScope(args.Scope)
		if err != nil {
			return s.failTool(ctx, p, "get_behavior_analysis", args.GameID, args, started, err), nil, nil
		}
		churnRaw := ""
		if args.ChurnDays != 0 {
			churnRaw = strconv.Itoa(args.ChurnDays)
		}
		churnDays, err := query.ParseChurnDays(churnRaw)
		if err != nil {
			return s.failTool(ctx, p, "get_behavior_analysis", args.GameID, args, started, err), nil, nil
		}
		bucketRaw := ""
		if args.BucketSize != 0 {
			bucketRaw = strconv.FormatInt(int64(args.BucketSize), 10)
		}
		bucket, err := query.ParseLevelBucketSize(bucketRaw)
		if err != nil {
			return s.failTool(ctx, p, "get_behavior_analysis", args.GameID, args, started, err), nil, nil
		}
		page := args.Page
		if page <= 0 {
			page = 1
		}
		ps := args.PageSize
		if ps <= 0 || ps > 200 {
			ps = 50
		}
		var res any
		switch strings.TrimSpace(args.Kind) {
		case "online_duration":
			res, err = s.query.GetOnlineDuration(ctx, filter, sd, ed)
		case "levels":
			res, err = s.query.GetLevelDistribution(ctx, filter, sd, ed, scope, churnDays, bucket, page, ps)
		case "stages":
			res, err = s.query.GetStageFunnel(ctx, filter, sd, ed, scope, churnDays, args.Search, page, ps)
		case "professions":
			res, err = s.query.GetProfessionStats(ctx, filter, sd, ed, scope, churnDays)
		default:
			err = fmt.Errorf("kind 仅支持 online_duration / levels / stages / professions")
		}
		if err != nil {
			return s.failTool(ctx, p, "get_behavior_analysis", args.GameID, args, started, err), nil, nil
		}
		s.audit(ctx, p, "get_behavior_analysis", args.GameID, args, "ok", started, "")
		return jsonTextResult(res), nil, nil
	})

	if includeSemanticSQL {
		type sqlArgs struct {
			commonScopeArgs
			SQL string `json:"sql" jsonschema:"单条 SELECT 或 WITH ... SELECT 只读 SQL，仅可查询允许的语义视图；查 v_daily_activity/v_orders/v_roles 请务必带明确的日期范围过滤"`
		}
		mcp.AddTool(srv, &mcp.Tool{
			Name:        "query_semantic_sql",
			Description: "【只读语义视图 SQL】仅在标准工具无法满足长尾需求时使用。建议先调 get_schema_guide 查看字段，并务必加日期过滤条件（stat_date/paid_date/created_date）避免大表扫描超时。强制只读账号 + 游戏、大区和区服组隔离 + 15s 超时 + 500 行上限。",
			Annotations: readOnlyAnnotations("执行只读语义视图 SQL"),
		}, func(ctx context.Context, _ *mcp.CallToolRequest, args sqlArgs) (*mcp.CallToolResult, any, error) {
			started := time.Now()
			p, deny := s.checkGame(ctx, "query_semantic_sql", args.GameID, args, started)
			if deny != nil {
				return deny, nil, nil
			}
			filter := args.toFilter()
			if err := filter.Authorize(p.principal(), s.meta); err != nil {
				return s.failTool(ctx, p, "query_semantic_sql", args.GameID, args, started, err), nil, nil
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
				ServerRanges:   filter.ServerRanges,
			})
			if err != nil {
				return s.failTool(ctx, p, "query_semantic_sql", args.GameID, args, started, err), nil, nil
			}
			s.audit(ctx, p, "query_semantic_sql", args.GameID, args, "ok", started, "")
			return jsonTextResult(res), nil, nil
		})
	}
}
