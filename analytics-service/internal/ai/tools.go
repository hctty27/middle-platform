package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/query"
	"hitall.com/middle-platform/analytics-service/internal/sqlguard"
)

// ToolArtifact 保存每次真实工具执行的透明证据（供前端证据卡片、CSV 导出与 render_chart 绑定）。
type ToolArtifact struct {
	ArtifactID  string           `json:"artifact_id"`
	SourceType  string           `json:"source_type"` // standard_api | semantic_sql
	ToolName    string           `json:"tool_name"`
	Title       string           `json:"title"`
	SQL         string           `json:"sql,omitempty"`
	OriginalSQL string           `json:"original_sql,omitempty"`
	Params      map[string]any   `json:"params,omitempty"`
	Columns     []string         `json:"columns"`
	Rows        []map[string]any `json:"rows"`
	RowCount    int              `json:"row_count"`
	Truncated   bool             `json:"truncated"`
	DurationMs  int64            `json:"duration_ms"`
}

// ChartSpec 为 render_chart 校验真实字段与绑定真实数据后推送给前端的图表载荷。
type ChartSpec struct {
	ArtifactID string           `json:"artifact_id"`
	ChartType  string           `json:"chart_type"` // bar | line | pie
	Title      string           `json:"title"`
	XField     string           `json:"x_field"`
	YFields    []string         `json:"y_fields"`
	YLabels    []string         `json:"y_labels"`
	Rows       []map[string]any `json:"rows"`
}

func toolDefinitions() []ToolDefinition {
	return []ToolDefinition{
		{
			Type: "function",
			Function: ToolFuncSchema{
				Name:        "get_overview",
				Description: "【标准坐标系】获取核心大盘汇总、环比以及每日明细（含 DAU、新增注册、总充值、付费率、ARPU、ARPPU、新用户付费率、新用户ARPU、新用户ARPPU、10m留存、30m留存）。",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"start_date": map[string]any{"type": "string", "description": "开始日期 YYYY-MM-DD，省略则用默认上下文"},
						"end_date":   map[string]any{"type": "string", "description": "结束日期 YYYY-MM-DD，省略则用默认上下文"},
					},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFuncSchema{
				Name:        "get_retention",
				Description: "【标准坐标系】获取 D1-D30 分群留存矩阵（支持按账号 open_id / 按角色 role_id，支持活跃留存 / 付费用户活跃留存 / 付费复购留存）。",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"start_date":     map[string]any{"type": "string"},
						"end_date":       map[string]any{"type": "string"},
						"cohort_type":    map[string]any{"type": "string", "enum": []string{"new_reg", "all_create", "rolling_reg"}},
						"entity_type":    map[string]any{"type": "string", "enum": []string{"open_id", "role_id"}},
						"retention_type": map[string]any{"type": "string", "enum": []string{"active", "paying_active", "paying_repurchase"}},
					},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFuncSchema{
				Name:        "get_retention_pay_buckets",
				Description: "【标准坐标系】按 D0 当日累计实付金额分为 8 档（0元 / 0.01-6 / 7-49 / 50-100 / 101-200 / 201-500 / 501-1000 / 1000+）统计各档位 D1-D30 留存率。",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"start_date":     map[string]any{"type": "string"},
						"end_date":       map[string]any{"type": "string"},
						"cohort_type":    map[string]any{"type": "string", "enum": []string{"new_reg", "all_create", "rolling_reg"}},
						"entity_type":    map[string]any{"type": "string", "enum": []string{"open_id", "role_id"}},
						"retention_type": map[string]any{"type": "string", "enum": []string{"active", "paying_active", "paying_repurchase"}},
					},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFuncSchema{
				Name:        "get_ltv",
				Description: "【标准坐标系】获取分群累计 LTV1-LTV30 与分群付费率。",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"start_date":  map[string]any{"type": "string"},
						"end_date":    map[string]any{"type": "string"},
						"cohort_type": map[string]any{"type": "string", "enum": []string{"new_reg", "all_create", "rolling_reg"}},
					},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFuncSchema{
				Name:        "get_channel_revenue",
				Description: "【标准坐标系】获取渠道包维度的 DAU、新增、充值金额、营收占比、付费率、ARPU、ARPPU。",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"start_date": map[string]any{"type": "string"},
						"end_date":   map[string]any{"type": "string"},
					},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFuncSchema{
				Name:        "get_product_revenue",
				Description: "【标准坐标系】获取商品/礼包（SKU）营收分析，支持汇总或按日、关键词搜索、排序。",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"start_date":  map[string]any{"type": "string"},
						"end_date":    map[string]any{"type": "string"},
						"granularity": map[string]any{"type": "string", "enum": []string{"summary", "daily"}},
						"keyword":     map[string]any{"type": "string"},
						"sort_by":     map[string]any{"type": "string", "enum": []string{"revenue", "orders", "payers"}},
						"page_size":   map[string]any{"type": "integer", "description": "默认 20，最大 100"},
					},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFuncSchema{
				Name:        "get_behavior_analysis",
				Description: "【标准坐标系】获取在线时长分布、等级段分布与流失、关卡推进漏斗或职业分布。",
				Parameters: map[string]any{
					"type":     "object",
					"required": []string{"dimension"},
					"properties": map[string]any{
						"dimension":  map[string]any{"type": "string", "enum": []string{"online", "levels", "stages", "professions"}},
						"start_date": map[string]any{"type": "string"},
						"end_date":   map[string]any{"type": "string"},
						"churn_days": map[string]any{"type": "integer", "description": "流失判定天数，默认 7"},
					},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFuncSchema{
				Name:        "get_metric_definitions",
				Description: "【标准坐标系】查询官方指标口径手册（共 48 条指标计算公式与说明）。",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"keyword": map[string]any{"type": "string"},
						"group":   map[string]any{"type": "string"},
					},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFuncSchema{
				Name:        "query_semantic_sql",
				Description: "【只读语义视图 SQL】仅在标准工具无法满足长尾需求时使用。只允许单条 SELECT/WITH，且仅能查询 v_roles / v_orders / v_daily_activity / v_server_open 四个视图。",
				Parameters: map[string]any{
					"type":     "object",
					"required": []string{"sql"},
					"properties": map[string]any{
						"title": map[string]any{"type": "string", "description": "简短中文查询标题"},
						"sql":   map[string]any{"type": "string", "description": "ClickHouse SELECT 或 WITH ... SELECT 语句"},
					},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFuncSchema{
				Name:        "render_chart",
				Description: "【可视化渲染】基于本次对话已返回的工具 artifact_id 与真实列名绘制图表，前端直接读取真实行数据，绝不经过模型转写。",
				Parameters: map[string]any{
					"type":     "object",
					"required": []string{"artifact_id", "chart_type", "title", "x_field", "y_fields"},
					"properties": map[string]any{
						"artifact_id": map[string]any{"type": "string"},
						"chart_type":  map[string]any{"type": "string", "enum": []string{"bar", "line", "pie"}},
						"title":       map[string]any{"type": "string"},
						"x_field":     map[string]any{"type": "string", "description": "横轴/分类字段名，必须存在于 artifact columns"},
						"y_fields":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "一个或多个数值列名"},
						"y_labels":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "对应中文图例名，可选"},
					},
				},
			},
		},
	}
}

func (s *Service) resolveDateRange(principal auth.Principal, reqStart, reqEnd string, def ChatContext) (string, string, error) {
	sd := strings.TrimSpace(reqStart)
	ed := strings.TrimSpace(reqEnd)
	if sd == "" {
		sd = def.StartDate
	}
	if ed == "" {
		ed = def.EndDate
	}
	return query.ParseDateRangeForPrincipal(principal, sd, ed, 14, time.Now().In(ch.ShanghaiLoc))
}

func (s *Service) executeTool(
	ctx context.Context,
	principal auth.Principal,
	call ToolCall,
	chatCtx ChatContext,
	artifacts map[string]*ToolArtifact,
	nextArtifactID func() string,
	sqlRetries *int,
) (artifact *ToolArtifact, chart *ChartSpec, llmSummary string, toolErr error) {
	name := call.Function.Name
	rawArgs := strings.TrimSpace(call.Function.Arguments)
	if rawArgs == "" {
		rawArgs = "{}"
	}

	filter := chatCtx.Filter()
	if err := filter.Authorize(principal, s.meta); err != nil {
		return nil, nil, "", err
	}
	start := time.Now()
	switch name {
	case "get_overview":
		if s.query == nil {
			return nil, nil, "", fmt.Errorf("分析查询服务未初始化")
		}
		var in struct {
			StartDate string `json:"start_date"`
			EndDate   string `json:"end_date"`
		}
		if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
			return nil, nil, "", fmt.Errorf("参数解析失败: %w", err)
		}
		sd, ed, err := s.resolveDateRange(principal, in.StartDate, in.EndDate, chatCtx)
		if err != nil {
			return nil, nil, "", err
		}
		sum, err := s.query.GetOverviewSummary(ctx, filter, sd, ed)
		if err != nil {
			return nil, nil, "", err
		}
		daily, err := s.query.GetOverviewDaily(ctx, filter, sd, ed)
		if err != nil {
			return nil, nil, "", err
		}
		cols := []string{"stat_date", "dau", "new_reg", "revenue_yuan", "paid_orders", "paying_users", "pay_rate", "arpu", "arppu", "new_reg_pay_rate", "new_reg_arpu", "new_reg_arppu", "ret_10m_rate", "ret_30m_rate", "pcu", "acu"}
		rows := make([]map[string]any, 0, len(daily.Rows))
		for _, r := range daily.Rows {
			rows = append(rows, map[string]any{
				"stat_date":        r.StatDate,
				"dau":              r.DAU,
				"new_reg":          r.NewReg,
				"revenue_yuan":     roundFloat(float64(r.RevenueCent) / 100.0),
				"paid_orders":      r.PaidOrders,
				"paying_users":     r.PayingUsers,
				"pay_rate":         r.PayRate,
				"arpu":             r.ARPU,
				"arppu":            r.ARPPU,
				"new_reg_pay_rate": r.NewRegPayRate,
				"new_reg_arpu":     r.NewRegARPU,
				"new_reg_arppu":    r.NewRegARPPU,
				"ret_10m_rate":     r.Ret10mRate,
				"ret_30m_rate":     r.Ret30mRate,
				"pcu":              r.PCU,
				"acu":              r.ACU,
			})
		}
		art := &ToolArtifact{
			ArtifactID: nextArtifactID(),
			SourceType: "standard_api",
			ToolName:   name,
			Title:      fmt.Sprintf("核心大盘（%s ~ %s）", sd, ed),
			Params:     map[string]any{"start_date": sd, "end_date": ed, "game_id": filter.GameID, "env": filter.Env},
			Columns:    cols,
			Rows:       rows,
			RowCount:   len(rows),
			DurationMs: time.Since(start).Milliseconds(),
		}
		artifacts[art.ArtifactID] = art
		payload := map[string]any{
			"artifact_id": art.ArtifactID,
			"summary":     sum.Current,
			"deltas":      sum.Deltas,
			"prev_period": map[string]string{"start": sum.PrevStartDate, "end": sum.PrevEndDate},
			"daily_rows":  limitPreviewRows(rows, 40),
		}
		return art, nil, mustJSON(payload), nil

	case "get_retention":
		if s.query == nil {
			return nil, nil, "", fmt.Errorf("分析查询服务未初始化")
		}
		var in struct {
			StartDate     string `json:"start_date"`
			EndDate       string `json:"end_date"`
			CohortType    string `json:"cohort_type"`
			EntityType    string `json:"entity_type"`
			RetentionType string `json:"retention_type"`
		}
		if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
			return nil, nil, "", fmt.Errorf("参数解析失败: %w", err)
		}
		sd, ed, err := s.resolveDateRange(principal, in.StartDate, in.EndDate, chatCtx)
		if err != nil {
			return nil, nil, "", err
		}
		ct, err := query.ParseCohortType(in.CohortType)
		if err != nil {
			return nil, nil, "", err
		}
		et, err := query.ParseEntityType(in.EntityType)
		if err != nil {
			return nil, nil, "", err
		}
		rt, err := query.ParseRetentionType(in.RetentionType)
		if err != nil {
			return nil, nil, "", err
		}
		res, err := s.query.GetRetentionCohortWithOptions(ctx, filter, sd, ed, ct, et, rt)
		if err != nil {
			return nil, nil, "", err
		}
		cols := []string{"cohort_date", "cohort_size", "D1", "D2", "D3", "D7", "D14", "D30"}
		toRow := func(r query.RetentionCohortRow) map[string]any {
			m := map[string]any{"cohort_date": r.CohortDate, "cohort_size": r.CohortSize}
			for _, c := range r.Cells {
				if c.Day == 1 || c.Day == 2 || c.Day == 3 || c.Day == 7 || c.Day == 14 || c.Day == 30 {
					key := fmt.Sprintf("D%d", c.Day)
					if c.Matured && c.Rate != nil {
						m[key] = *c.Rate
					} else {
						m[key] = nil
					}
				}
			}
			return m
		}
		rows := make([]map[string]any, 0, len(res.Rows)+1)
		rows = append(rows, toRow(res.Summary))
		for _, r := range res.Rows {
			rows = append(rows, toRow(r))
		}
		art := &ToolArtifact{
			ArtifactID: nextArtifactID(),
			SourceType: "standard_api",
			ToolName:   name,
			Title:      fmt.Sprintf("留存矩阵 %s/%s（%s ~ %s）", et, rt, sd, ed),
			Params:     map[string]any{"start_date": sd, "end_date": ed, "cohort_type": ct, "entity_type": et, "retention_type": rt},
			Columns:    cols,
			Rows:       rows,
			RowCount:   len(rows),
			DurationMs: time.Since(start).Milliseconds(),
		}
		artifacts[art.ArtifactID] = art
		return art, nil, mustJSON(map[string]any{"artifact_id": art.ArtifactID, "summary": toRow(res.Summary), "rows": limitPreviewRows(rows, 40)}), nil

	case "get_retention_pay_buckets":
		if s.query == nil {
			return nil, nil, "", fmt.Errorf("分析查询服务未初始化")
		}
		var in struct {
			StartDate     string `json:"start_date"`
			EndDate       string `json:"end_date"`
			CohortType    string `json:"cohort_type"`
			EntityType    string `json:"entity_type"`
			RetentionType string `json:"retention_type"`
		}
		if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
			return nil, nil, "", fmt.Errorf("参数解析失败: %w", err)
		}
		sd, ed, err := s.resolveDateRange(principal, in.StartDate, in.EndDate, chatCtx)
		if err != nil {
			return nil, nil, "", err
		}
		ct, err := query.ParseCohortType(in.CohortType)
		if err != nil {
			return nil, nil, "", err
		}
		et, err := query.ParseEntityType(in.EntityType)
		if err != nil {
			return nil, nil, "", err
		}
		rt, err := query.ParseRetentionType(in.RetentionType)
		if err != nil {
			return nil, nil, "", err
		}
		res, err := s.query.GetRetentionByPayBucket(ctx, filter, sd, ed, ct, et, rt)
		if err != nil {
			return nil, nil, "", err
		}
		cols := []string{"bucket_label", "cohort_size", "share_pct", "D1", "D3", "D7", "D14", "D30"}
		toRow := func(r query.RetentionPayBucketRow) map[string]any {
			m := map[string]any{"bucket_label": r.BucketLabel, "cohort_size": r.CohortSize, "share_pct": r.SharePct}
			for _, c := range r.Cells {
				if c.Day == 1 || c.Day == 3 || c.Day == 7 || c.Day == 14 || c.Day == 30 {
					key := fmt.Sprintf("D%d", c.Day)
					if c.Matured && c.Rate != nil {
						m[key] = *c.Rate
					} else {
						m[key] = nil
					}
				}
			}
			return m
		}
		rows := make([]map[string]any, 0, len(res.Rows)+1)
		for _, r := range res.Rows {
			rows = append(rows, toRow(r))
		}
		rows = append(rows, toRow(res.Summary))
		art := &ToolArtifact{
			ArtifactID: nextArtifactID(),
			SourceType: "standard_api",
			ToolName:   name,
			Title:      fmt.Sprintf("付费区间分层留存 %s/%s（%s ~ %s）", et, rt, sd, ed),
			Params:     map[string]any{"start_date": sd, "end_date": ed, "cohort_type": ct, "entity_type": et, "retention_type": rt},
			Columns:    cols,
			Rows:       rows,
			RowCount:   len(rows),
			DurationMs: time.Since(start).Milliseconds(),
		}
		artifacts[art.ArtifactID] = art
		return art, nil, mustJSON(map[string]any{"artifact_id": art.ArtifactID, "rows": rows}), nil

	case "get_ltv":
		if s.query == nil {
			return nil, nil, "", fmt.Errorf("分析查询服务未初始化")
		}
		var in struct {
			StartDate  string `json:"start_date"`
			EndDate    string `json:"end_date"`
			CohortType string `json:"cohort_type"`
		}
		if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
			return nil, nil, "", fmt.Errorf("参数解析失败: %w", err)
		}
		sd, ed, err := s.resolveDateRange(principal, in.StartDate, in.EndDate, chatCtx)
		if err != nil {
			return nil, nil, "", err
		}
		ct, err := query.ParseCohortType(in.CohortType)
		if err != nil {
			return nil, nil, "", err
		}
		res, err := s.query.GetLTVCohort(ctx, filter, sd, ed, ct)
		if err != nil {
			return nil, nil, "", err
		}
		cols := []string{"cohort_date", "cohort_size", "pay_rate", "LTV1", "LTV3", "LTV7", "LTV14", "LTV30"}
		toRow := func(r query.LTVCohortRow) map[string]any {
			m := map[string]any{"cohort_date": r.CohortDate, "cohort_size": r.CohortSize, "pay_rate": r.PayRate}
			for _, c := range r.Cells {
				if c.Day == 1 || c.Day == 3 || c.Day == 7 || c.Day == 14 || c.Day == 30 {
					key := fmt.Sprintf("LTV%d", c.Day)
					if c.Matured && c.LTVYuan != nil {
						m[key] = *c.LTVYuan
					} else {
						m[key] = nil
					}
				}
			}
			return m
		}
		rows := make([]map[string]any, 0, len(res.Rows)+1)
		rows = append(rows, toRow(res.Summary))
		for _, r := range res.Rows {
			rows = append(rows, toRow(r))
		}
		art := &ToolArtifact{
			ArtifactID: nextArtifactID(),
			SourceType: "standard_api",
			ToolName:   name,
			Title:      fmt.Sprintf("累计 LTV 分群（%s ~ %s）", sd, ed),
			Params:     map[string]any{"start_date": sd, "end_date": ed, "cohort_type": ct},
			Columns:    cols,
			Rows:       rows,
			RowCount:   len(rows),
			DurationMs: time.Since(start).Milliseconds(),
		}
		artifacts[art.ArtifactID] = art
		return art, nil, mustJSON(map[string]any{"artifact_id": art.ArtifactID, "summary": toRow(res.Summary), "rows": limitPreviewRows(rows, 40)}), nil

	case "get_channel_revenue":
		if s.query == nil {
			return nil, nil, "", fmt.Errorf("分析查询服务未初始化")
		}
		var in struct {
			StartDate string `json:"start_date"`
			EndDate   string `json:"end_date"`
		}
		if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
			return nil, nil, "", fmt.Errorf("参数解析失败: %w", err)
		}
		sd, ed, err := s.resolveDateRange(principal, in.StartDate, in.EndDate, chatCtx)
		if err != nil {
			return nil, nil, "", err
		}
		res, err := s.query.GetChannelRevenue(ctx, filter, sd, ed)
		if err != nil {
			return nil, nil, "", err
		}
		cols := []string{"channel_app_name", "dau", "new_reg", "revenue_yuan", "revenue_share", "paid_orders", "paying_users", "pay_rate", "arpu", "arppu"}
		rows := make([]map[string]any, 0, len(res.Rows))
		for _, r := range res.Rows {
			rows = append(rows, map[string]any{
				"channel_app_name": r.ChannelAppName,
				"dau":              r.DAU,
				"new_reg":          r.NewReg,
				"revenue_yuan":     roundFloat(float64(r.RevenueCent) / 100.0),
				"revenue_share":    r.RevenueShare,
				"paid_orders":      r.PaidOrders,
				"paying_users":     r.PayingUsers,
				"pay_rate":         r.PayRate,
				"arpu":             r.ARPU,
				"arppu":            r.ARPPU,
			})
		}
		art := &ToolArtifact{
			ArtifactID: nextArtifactID(),
			SourceType: "standard_api",
			ToolName:   name,
			Title:      fmt.Sprintf("渠道营收对比（%s ~ %s）", sd, ed),
			Params:     map[string]any{"start_date": sd, "end_date": ed},
			Columns:    cols,
			Rows:       rows,
			RowCount:   len(rows),
			DurationMs: time.Since(start).Milliseconds(),
		}
		artifacts[art.ArtifactID] = art
		return art, nil, mustJSON(map[string]any{"artifact_id": art.ArtifactID, "summary": res.Summary, "rows": limitPreviewRows(rows, 40)}), nil

	case "get_product_revenue":
		if s.query == nil {
			return nil, nil, "", fmt.Errorf("分析查询服务未初始化")
		}
		var in struct {
			StartDate   string `json:"start_date"`
			EndDate     string `json:"end_date"`
			Granularity string `json:"granularity"`
			Keyword     string `json:"keyword"`
			SortBy      string `json:"sort_by"`
			PageSize    int    `json:"page_size"`
		}
		if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
			return nil, nil, "", fmt.Errorf("参数解析失败: %w", err)
		}
		sd, ed, err := s.resolveDateRange(principal, in.StartDate, in.EndDate, chatCtx)
		if err != nil {
			return nil, nil, "", err
		}
		gran, err := query.ParseProductGranularity(in.Granularity)
		if err != nil {
			return nil, nil, "", err
		}
		sb, so, err := query.ParseProductSort(in.SortBy, "desc")
		if err != nil {
			return nil, nil, "", err
		}
		ps := in.PageSize
		if ps <= 0 {
			ps = 20
		}
		if ps > 100 {
			ps = 100
		}
		res, err := s.query.GetProductRevenue(ctx, filter, sd, ed, gran, in.Keyword, sb, so, 1, ps)
		if err != nil {
			return nil, nil, "", err
		}
		cols := []string{"product_name", "product_id", "paid_orders", "order_share_pct", "paying_users", "orders_per_payer", "revenue_yuan", "revenue_share_pct", "avg_order_yuan"}
		if gran == query.ProductGranularityDaily {
			cols = append([]string{"stat_date"}, cols...)
		}
		rows := make([]map[string]any, 0, len(res.Rows))
		for _, r := range res.Rows {
			m := map[string]any{
				"product_name":      r.ProductName,
				"product_id":        r.ProductID,
				"paid_orders":       r.PaidOrders,
				"order_share_pct":   r.OrderSharePct,
				"paying_users":      r.PayingUsers,
				"orders_per_payer":  r.OrdersPerPayer,
				"revenue_yuan":      roundFloat(float64(r.RevenueCent) / 100.0),
				"revenue_share_pct": r.RevenueSharePct,
				"avg_order_yuan":    r.AvgOrderYuan,
			}
			if gran == query.ProductGranularityDaily {
				m["stat_date"] = r.StatDate
			}
			rows = append(rows, m)
		}
		art := &ToolArtifact{
			ArtifactID: nextArtifactID(),
			SourceType: "standard_api",
			ToolName:   name,
			Title:      fmt.Sprintf("商品/礼包营收（%s ~ %s）", sd, ed),
			Params:     map[string]any{"start_date": sd, "end_date": ed, "granularity": gran, "keyword": in.Keyword, "sort_by": sb},
			Columns:    cols,
			Rows:       rows,
			RowCount:   len(rows),
			Truncated:  res.Total > uint64(len(rows)),
			DurationMs: time.Since(start).Milliseconds(),
		}
		artifacts[art.ArtifactID] = art
		return art, nil, mustJSON(map[string]any{"artifact_id": art.ArtifactID, "summary": res.Summary, "total": res.Total, "rows": limitPreviewRows(rows, 40)}), nil

	case "get_behavior_analysis":
		if s.query == nil {
			return nil, nil, "", fmt.Errorf("分析查询服务未初始化")
		}
		var in struct {
			Dimension string `json:"dimension"`
			StartDate string `json:"start_date"`
			EndDate   string `json:"end_date"`
			ChurnDays int    `json:"churn_days"`
		}
		if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
			return nil, nil, "", fmt.Errorf("参数解析失败: %w", err)
		}
		sd, ed, err := s.resolveDateRange(principal, in.StartDate, in.EndDate, chatCtx)
		if err != nil {
			return nil, nil, "", err
		}
		churn := in.ChurnDays
		if churn <= 0 {
			churn = 7
		}
		switch in.Dimension {
		case "online":
			res, err := s.query.GetOnlineDuration(ctx, filter, sd, ed)
			if err != nil {
				return nil, nil, "", err
			}
			cols, rows := structSliceToTable(res.Daily)
			art := &ToolArtifact{
				ArtifactID: nextArtifactID(),
				SourceType: "standard_api",
				ToolName:   name,
				Title:      fmt.Sprintf("在线时长分析（%s ~ %s）", sd, ed),
				Params:     map[string]any{"dimension": "online", "start_date": sd, "end_date": ed},
				Columns:    cols,
				Rows:       rows,
				RowCount:   len(rows),
				DurationMs: time.Since(start).Milliseconds(),
			}
			artifacts[art.ArtifactID] = art
			return art, nil, mustJSON(map[string]any{"artifact_id": art.ArtifactID, "summary": res.Summary, "buckets": res.Buckets, "daily": limitPreviewRows(rows, 30)}), nil
		case "levels":
			res, err := s.query.GetLevelDistribution(ctx, filter, sd, ed, "created", churn, 10, 1, 50)
			if err != nil {
				return nil, nil, "", err
			}
			cols, rows := structSliceToTable(res.Rows)
			art := &ToolArtifact{
				ArtifactID: nextArtifactID(),
				SourceType: "standard_api",
				ToolName:   name,
				Title:      fmt.Sprintf("等级分布与流失（%s ~ %s）", sd, ed),
				Params:     map[string]any{"dimension": "levels", "start_date": sd, "end_date": ed, "churn_days": churn},
				Columns:    cols,
				Rows:       rows,
				RowCount:   len(rows),
				DurationMs: time.Since(start).Milliseconds(),
			}
			artifacts[art.ArtifactID] = art
			return art, nil, mustJSON(map[string]any{"artifact_id": art.ArtifactID, "summary": res.Summary, "rows": limitPreviewRows(rows, 40)}), nil
		case "stages":
			res, err := s.query.GetStageFunnel(ctx, filter, sd, ed, "created", churn, "", 1, 50)
			if err != nil {
				return nil, nil, "", err
			}
			cols, rows := structSliceToTable(res.Rows)
			art := &ToolArtifact{
				ArtifactID: nextArtifactID(),
				SourceType: "standard_api",
				ToolName:   name,
				Title:      fmt.Sprintf("关卡推进漏斗（%s ~ %s）", sd, ed),
				Params:     map[string]any{"dimension": "stages", "start_date": sd, "end_date": ed, "churn_days": churn},
				Columns:    cols,
				Rows:       rows,
				RowCount:   len(rows),
				DurationMs: time.Since(start).Milliseconds(),
			}
			artifacts[art.ArtifactID] = art
			return art, nil, mustJSON(map[string]any{"artifact_id": art.ArtifactID, "summary": res.Summary, "rows": limitPreviewRows(rows, 40)}), nil
		case "professions":
			res, err := s.query.GetProfessionStats(ctx, filter, sd, ed, "created", churn)
			if err != nil {
				return nil, nil, "", err
			}
			cols, rows := structSliceToTable(res.Rows)
			art := &ToolArtifact{
				ArtifactID: nextArtifactID(),
				SourceType: "standard_api",
				ToolName:   name,
				Title:      fmt.Sprintf("职业分布与付费（%s ~ %s）", sd, ed),
				Params:     map[string]any{"dimension": "professions", "start_date": sd, "end_date": ed, "churn_days": churn},
				Columns:    cols,
				Rows:       rows,
				RowCount:   len(rows),
				DurationMs: time.Since(start).Milliseconds(),
			}
			artifacts[art.ArtifactID] = art
			return art, nil, mustJSON(map[string]any{"artifact_id": art.ArtifactID, "summary": res.Summary, "rows": limitPreviewRows(rows, 40)}), nil
		default:
			return nil, nil, "", fmt.Errorf("dimension 仅支持 online/levels/stages/professions")
		}

	case "get_metric_definitions":
		var in struct {
			Keyword string `json:"keyword"`
			Group   string `json:"group"`
		}
		_ = json.Unmarshal([]byte(rawArgs), &in)
		kw := strings.ToLower(strings.TrimSpace(in.Keyword))
		grp := strings.TrimSpace(in.Group)
		all := query.MetricCatalog()
		filtered := make([]query.MetricDefinition, 0, len(all))
		for _, m := range all {
			if grp != "" && m.Group != grp {
				continue
			}
			if kw != "" && !strings.Contains(strings.ToLower(m.Name+m.Key+m.Formula+m.Description), kw) {
				continue
			}
			filtered = append(filtered, m)
		}
		cols, rows := structSliceToTable(filtered)
		art := &ToolArtifact{
			ArtifactID: nextArtifactID(),
			SourceType: "standard_api",
			ToolName:   name,
			Title:      fmt.Sprintf("指标口径字典（命中 %d 条）", len(filtered)),
			Params:     map[string]any{"keyword": in.Keyword, "group": in.Group},
			Columns:    cols,
			Rows:       rows,
			RowCount:   len(rows),
			DurationMs: time.Since(start).Milliseconds(),
		}
		artifacts[art.ArtifactID] = art
		return art, nil, mustJSON(map[string]any{"artifact_id": art.ArtifactID, "metrics": limitPreviewRows(rows, 40)}), nil

	case "query_semantic_sql":
		if s.sqlExec == nil {
			return nil, nil, "", fmt.Errorf("自定义 SQL 未启用，请配置独立的 ClickHouse 只读账号")
		}
		var in struct {
			Title string `json:"title"`
			SQL   string `json:"sql"`
		}
		if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
			return nil, nil, "", fmt.Errorf("参数解析失败: %w", err)
		}
		minDate, _, _ := principal.MinQueryDate(time.Now().In(ch.ShanghaiLoc))
		scope := sqlguard.Scope{
			GameID:         chatCtx.GameID,
			AllowedGameIDs: principal.AllowedGameIDs,
			DataScope:      filter.Scope,
			MinDate:        minDate,
			Bindings:       filter.Bindings,
			Env:            filter.Env,
			ChannelAppIDs:  filter.ChannelAppIDs,
			ServerIDs:      filter.ServerIDs,
		}
		res, err := s.sqlExec.Execute(ctx, in.SQL, scope)
		if err != nil {
			*sqlRetries++
			return &ToolArtifact{
				ArtifactID: nextArtifactID(),
				SourceType: "semantic_sql",
				ToolName:   name,
				Title:      defaultStr(in.Title, "语义视图只读查询（失败）"),
				SQL:        defaultStr(res.ExecutedSQL, in.SQL),
				DurationMs: time.Since(start).Milliseconds(),
			}, nil, "", err
		}
		art := &ToolArtifact{
			ArtifactID:  nextArtifactID(),
			SourceType:  "semantic_sql",
			ToolName:    name,
			Title:       defaultStr(in.Title, "语义视图只读查询"),
			SQL:         res.ExecutedSQL,
			OriginalSQL: in.SQL,
			Columns:     res.Columns,
			Rows:        res.Rows,
			RowCount:    res.RowCount,
			Truncated:   res.Truncated,
			DurationMs:  res.DurationMs,
		}
		artifacts[art.ArtifactID] = art
		return art, nil, mustJSON(map[string]any{
			"artifact_id": art.ArtifactID,
			"columns":     art.Columns,
			"row_count":   art.RowCount,
			"truncated":   art.Truncated,
			"data_policy": "明细仅在本地证据卡展示，不提供行值；可按列名绑定图表，不能推测数值。",
		}), nil

	case "render_chart":
		var in struct {
			ArtifactID string   `json:"artifact_id"`
			ChartType  string   `json:"chart_type"`
			Title      string   `json:"title"`
			XField     string   `json:"x_field"`
			YFields    []string `json:"y_fields"`
			YLabels    []string `json:"y_labels"`
		}
		if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
			return nil, nil, "", fmt.Errorf("参数解析失败: %w", err)
		}
		art, ok := artifacts[in.ArtifactID]
		if !ok {
			return nil, nil, "", fmt.Errorf("未找到对应的 artifact_id: %s", in.ArtifactID)
		}
		if in.ChartType != "bar" && in.ChartType != "line" && in.ChartType != "pie" {
			return nil, nil, "", fmt.Errorf("chart_type 仅支持 bar/line/pie")
		}
		if len(in.YFields) == 0 {
			return nil, nil, "", fmt.Errorf("y_fields 至少需要一个数值列名")
		}
		colSet := map[string]bool{}
		for _, c := range art.Columns {
			colSet[c] = true
		}
		if !colSet[in.XField] {
			return nil, nil, "", fmt.Errorf("x_field %q 不存在于 artifact 列 %v", in.XField, art.Columns)
		}
		for _, yf := range in.YFields {
			if !colSet[yf] {
				return nil, nil, "", fmt.Errorf("y_field %q 不存在于 artifact 列 %v", yf, art.Columns)
			}
		}
		labels := in.YLabels
		if len(labels) != len(in.YFields) {
			labels = append([]string(nil), in.YFields...)
		}
		spec := &ChartSpec{
			ArtifactID: art.ArtifactID,
			ChartType:  in.ChartType,
			Title:      defaultStr(in.Title, art.Title),
			XField:     in.XField,
			YFields:    in.YFields,
			YLabels:    labels,
			Rows:       limitPreviewRows(art.Rows, 60),
		}
		return nil, spec, fmt.Sprintf(`{"ok":true,"rendered_chart":%q,"rows":%d}`, spec.Title, len(spec.Rows)), nil

	default:
		return nil, nil, "", fmt.Errorf("未知工具: %s", name)
	}
}

func structSliceToTable(val any) ([]string, []map[string]any) {
	raw, err := json.Marshal(val)
	if err != nil {
		return nil, nil
	}
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil || len(rows) == 0 {
		return []string{}, []map[string]any{}
	}
	seen := map[string]bool{}
	var cols []string
	for _, k := range sortedKeys(rows[0]) {
		seen[k] = true
		cols = append(cols, k)
	}
	for _, r := range rows[1:] {
		for _, k := range sortedKeys(r) {
			if !seen[k] {
				seen[k] = true
				cols = append(cols, k)
			}
		}
	}
	return cols, rows
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	for i := 1; i < len(keys); i++ {
		cur := keys[i]
		j := i - 1
		for j >= 0 && keys[j] > cur {
			keys[j+1] = keys[j]
			j--
		}
		keys[j+1] = cur
	}
	return keys
}

func limitPreviewRows(rows []map[string]any, limit int) []map[string]any {
	if len(rows) <= limit {
		return rows
	}
	return rows[:limit]
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return `{}`
	}
	return string(b)
}

func roundFloat(v float64) float64 {
	return float64(int64(v*100+0.5)) / 100.0
}

func defaultStr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return strings.TrimSpace(s)
}
