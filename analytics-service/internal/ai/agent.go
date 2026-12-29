package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/meta"
	"hitall.com/middle-platform/analytics-service/internal/query"
	"hitall.com/middle-platform/analytics-service/internal/settings"
	"hitall.com/middle-platform/analytics-service/internal/sqlguard"
)

const maxSQLRetries = 2

// ErrNotEnabled 表示服务端尚未启用 AI 分析能力。
var ErrNotEnabled = errors.New("AI 分析引擎尚未启用")

// SQLExecutor 抽象 sqlguard.Executor 便于单测 Mock。
type SQLExecutor interface {
	Execute(ctx context.Context, rawSQL string, scope sqlguard.Scope) (sqlguard.QueryResult, error)
}

type StatusInfo struct {
	Enabled      bool     `json:"enabled"`
	Configured   bool     `json:"configured"`
	Model        string   `json:"model"`
	MaxSteps     int      `json:"max_steps"`
	AllowedViews []string `json:"allowed_views"`
}

type ChatContext struct {
	RegionIDs      []int64  `json:"region_ids"`
	ServerGroupIDs []int64  `json:"server_group_ids"`
	GameID         int64    `json:"game_id"`
	Env            string   `json:"env"`
	ChannelAppIDs  []int64  `json:"channel_app_ids"`
	ServerIDs      []string `json:"server_ids"`
	StartDate      string   `json:"start_date"`
	EndDate        string   `json:"end_date"`
}

func (c ChatContext) Filter() query.Filter {
	return query.Filter{
		GameID:         c.GameID,
		Env:            c.Env,
		RegionIDs:      c.RegionIDs,
		ServerGroupIDs: c.ServerGroupIDs,
		ChannelAppIDs:  c.ChannelAppIDs,
		ServerIDs:      c.ServerIDs,
	}
}

type ChatTurn struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ChatRequest struct {
	Context ChatContext `json:"context"`
	History []ChatTurn  `json:"history"`
	Message string      `json:"message"`
}

// EventEmitter 接收 Agent 运行过程中的结构化 SSE 事件。
type EventEmitter func(event string, payload any) error

type Service struct {
	cfg     settings.AI
	llm     LLMClient
	query   *query.Service
	meta    *meta.Cache
	sqlExec SQLExecutor
}

func NewService(cfg settings.AI, querySvc *query.Service, metaCache *meta.Cache, sqlExec SQLExecutor) *Service {
	var llm LLMClient
	if cfg.Enabled && strings.TrimSpace(cfg.BaseURL) != "" && strings.TrimSpace(cfg.Model) != "" {
		timeout, err := time.ParseDuration(cfg.Timeout)
		if err != nil || timeout <= 0 {
			timeout = 60 * time.Second
		}
		llm = NewOpenAIClient(cfg.BaseURL, cfg.APIKey, timeout)
	}
	return &Service{
		cfg:     cfg,
		llm:     llm,
		query:   querySvc,
		meta:    metaCache,
		sqlExec: sqlExec,
	}
}

// NewServiceWithClient 供单元测试注入 Mock LLMClient。
func NewServiceWithClient(cfg settings.AI, llm LLMClient, querySvc *query.Service, metaCache *meta.Cache, sqlExec SQLExecutor) *Service {
	return &Service{
		cfg:     cfg,
		llm:     llm,
		query:   querySvc,
		meta:    metaCache,
		sqlExec: sqlExec,
	}
}

func (s *Service) Status() StatusInfo {
	if s == nil {
		return StatusInfo{AllowedViews: sqlguard.AllowedViews}
	}
	configured := strings.TrimSpace(s.cfg.BaseURL) != "" && strings.TrimSpace(s.cfg.Model) != ""
	model := ""
	if s.cfg.Enabled {
		model = s.cfg.Model
	}
	maxSteps := s.cfg.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 6
	}
	return StatusInfo{
		Enabled:      s.cfg.Enabled && s.llm != nil,
		Configured:   configured,
		Model:        model,
		MaxSteps:     maxSteps,
		AllowedViews: append([]string(nil), sqlguard.AllowedViews...),
	}
}

func (s *Service) Timeout() time.Duration {
	if s == nil {
		return 90 * time.Second
	}
	d, err := time.ParseDuration(s.cfg.Timeout)
	if err != nil || d <= 0 {
		return 60 * time.Second
	}
	return d + 30*time.Second
}

func toolTitle(name string) string {
	switch name {
	case "get_overview":
		return "查询核心大盘（标准口径）"
	case "get_retention":
		return "查询分群留存矩阵（标准口径）"
	case "get_retention_pay_buckets":
		return "查询付费区间分层留存（标准口径）"
	case "get_ltv":
		return "查询累计 LTV 分群（标准口径）"
	case "get_channel_revenue":
		return "查询渠道营收对比（标准口径）"
	case "get_product_revenue":
		return "查询商品/礼包营收（标准口径）"
	case "get_behavior_analysis":
		return "查询行为与流失（标准口径）"
	case "get_metric_definitions":
		return "检索官方指标口径手册"
	case "query_semantic_sql":
		return "查询语义只读视图 SQL"
	case "render_chart":
		return "生成绑定真实数据的图表"
	default:
		return name
	}
}

func (req ChatRequest) Validate() error {
	msg := strings.TrimSpace(req.Message)
	if msg == "" {
		return fmt.Errorf("提问内容不能为空")
	}
	if utf8.RuneCountInString(msg) > 4000 {
		return fmt.Errorf("提问内容过长（最多 4000 字符）")
	}
	if req.Context.GameID <= 0 {
		return fmt.Errorf("缺少有效的 game_id")
	}

	return nil
}

// RunChatStream 执行多轮 Tool-Calling Agent Loop 并实时推送 SSE 事件。
func (s *Service) RunChatStream(ctx context.Context, principal auth.Principal, req ChatRequest, emit EventEmitter) error {
	if s == nil || !s.cfg.Enabled || s.llm == nil {
		return ErrNotEnabled
	}
	if err := req.Validate(); err != nil {
		return err
	}
	msg := strings.TrimSpace(req.Message)

	started := time.Now()
	gameName := ""
	if s.meta != nil {
		if g, ok := s.meta.Game(req.Context.GameID); ok {
			gameName = g.Name
		}
	}

	messages := []ChatMessage{
		{Role: "system", Content: buildSystemPrompt(req.Context, gameName)},
	}
	// 仅保留最近 10 轮合法历史消息，控制上下文长度
	hist := req.History
	if len(hist) > 10 {
		hist = hist[len(hist)-10:]
	}
	for _, h := range hist {
		role := strings.TrimSpace(h.Role)
		content := strings.TrimSpace(h.Content)
		if content == "" || (role != "user" && role != "assistant") {
			continue
		}
		if utf8.RuneCountInString(content) > 2000 {
			content = string([]rune(content)[:2000])
		}
		messages = append(messages, ChatMessage{Role: role, Content: content})
	}
	messages = append(messages, ChatMessage{Role: "user", Content: msg})

	tools := toolDefinitions()
	if s.sqlExec == nil {
		tools = slices.DeleteFunc(tools, func(t ToolDefinition) bool { return t.Function.Name == "query_semantic_sql" })
		messages[0].Content += "\n当前未启用自定义 SQL；仅使用可用的标准工具。"
	}
	maxSteps := s.cfg.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 6
	}
	maxTokens := s.cfg.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}

	artifacts := map[string]*ToolArtifact{}
	artifactSeq := 0
	nextArtifactID := func() string {
		artifactSeq++
		return fmt.Sprintf("art_%d", artifactSeq)
	}
	sqlRetries := 0
	stepsUsed := 0

	for step := 1; step <= maxSteps; step++ {
		stepsUsed = step
		if err := emit("status", map[string]any{
			"step":    step,
			"phase":   "thinking",
			"message": fmt.Sprintf("第 %d 步：正在分析问题并规划查询...", step),
		}); err != nil {
			return err
		}

		resp, err := s.llm.ChatStream(ctx, ChatCompletionRequest{
			Model:       s.cfg.Model,
			Messages:    messages,
			Tools:       tools,
			ToolChoice:  "auto",
			MaxTokens:   maxTokens,
			Temperature: 0.1,
			Stream:      true,
		}, func(d StreamDelta) error {
			return emit("delta", map[string]any{"content": d.Content})
		})
		if err != nil {
			_ = emit("error", map[string]any{"message": err.Error()})
			return err
		}

		if len(resp.ToolCalls) == 0 {
			return emit("done", map[string]any{
				"total_steps": stepsUsed,
				"duration_ms": time.Since(started).Milliseconds(),
			})
		}

		messages = append(messages, ChatMessage{
			Role:      "assistant",
			Content:   resp.Content,
			ToolCalls: resp.ToolCalls,
		})

		for _, call := range resp.ToolCalls {
			title := toolTitle(call.Function.Name)
			if err := emit("tool_start", map[string]any{
				"call_id":   call.ID,
				"tool_name": call.Function.Name,
				"title":     title,
			}); err != nil {
				return err
			}

			if call.Function.Name == "query_semantic_sql" && sqlRetries >= maxSQLRetries {
				errMsg := "只读 SQL 已达到最大重试次数（2 次），请改用更简洁的查询或向用户说明限制。"
				if err := emit("tool_result", map[string]any{
					"call_id":   call.ID,
					"tool_name": call.Function.Name,
					"title":     title,
					"error":     errMsg,
				}); err != nil {
					return err
				}
				messages = append(messages, ChatMessage{
					Role:       "tool",
					ToolCallID: call.ID,
					Name:       call.Function.Name,
					Content:    fmt.Sprintf(`{"error":%q}`, errMsg),
				})
				continue
			}

			art, chart, summary, toolErr := s.executeTool(ctx, principal, call, req.Context, artifacts, nextArtifactID, &sqlRetries)
			if toolErr != nil {
				errPayload := map[string]any{
					"call_id":   call.ID,
					"tool_name": call.Function.Name,
					"title":     title,
					"error":     toolErr.Error(),
				}
				if art != nil {
					errPayload["artifact_id"] = art.ArtifactID
					errPayload["source_type"] = art.SourceType
					errPayload["sql"] = art.SQL
					errPayload["duration_ms"] = art.DurationMs
				}
				if err := emit("tool_result", errPayload); err != nil {
					return err
				}
				// 数据库错误可能带出处理失败的行值，不能用作模型输入。
				modelErr := toolErr.Error()
				if call.Function.Name == "query_semantic_sql" && !errors.Is(toolErr, sqlguard.ErrSQLRejected) {
					modelErr = "只读查询执行失败，请核对视图、字段及类型或改用标准工具"
				}
				messages = append(messages, ChatMessage{
					Role:       "tool",
					ToolCallID: call.ID,
					Name:       call.Function.Name,
					Content:    mustJSON(map[string]string{"error": modelErr}),
				})
				continue
			}

			if art != nil {
				if err := emit("tool_result", map[string]any{
					"call_id":      call.ID,
					"artifact_id":  art.ArtifactID,
					"tool_name":    art.ToolName,
					"title":        art.Title,
					"source_type":  art.SourceType,
					"sql":          art.SQL,
					"original_sql": art.OriginalSQL,
					"params":       art.Params,
					"duration_ms":  art.DurationMs,
					"row_count":    art.RowCount,
					"truncated":    art.Truncated,
					"columns":      art.Columns,
					"rows":         art.Rows,
				}); err != nil {
					return err
				}
			}
			if chart != nil {
				if err := emit("chart", chart); err != nil {
					return err
				}
			}
			messages = append(messages, ChatMessage{
				Role:       "tool",
				ToolCallID: call.ID,
				Name:       call.Function.Name,
				Content:    summary,
			})
		}
	}

	err := errors.New("已达到分析步骤上限，回答未完成，请缩小提问范围后重试")
	_ = emit("error", map[string]any{"message": err.Error()})
	return err
}

// PinnedChartMeta 描述钉选卡片绑定的图表配置。
type PinnedChartMeta struct {
	ChartType string   `json:"chart_type"`
	Title     string   `json:"title"`
	XField    string   `json:"x_field"`
	YFields   []string `json:"y_fields"`
	YLabels   []string `json:"y_labels"`
}

// RunPinnedTool 只对标准报表绑定全局筛选；SQL 卡片也必须叠加当前授权、环境与区域筛选。
func (s *Service) RunPinnedTool(
	ctx context.Context,
	principal auth.Principal,
	chatCtx ChatContext,
	sourceType, toolName, sqlText string,
	params map[string]any,
	chartMeta *PinnedChartMeta,
) (*ToolArtifact, *ChartSpec, error) {
	if s == nil {
		return nil, nil, fmt.Errorf("分析服务未初始化")
	}
	if chatCtx.GameID <= 0 {
		return nil, nil, fmt.Errorf("缺少有效的 game_id")
	}
	artifacts := map[string]*ToolArtifact{}
	seq := 0
	nextID := func() string {
		seq++
		return fmt.Sprintf("pin_%d", seq)
	}
	retries := 0

	var call ToolCall
	call.ID = "pinned_run"
	call.Type = "function"
	if (sourceType == "semantic_sql") != (toolName == "query_semantic_sql") {
		return nil, nil, &query.BadRequestError{Msg: "钉选类型与工具不匹配，请重新钉选"}
	}
	if sourceType == "semantic_sql" {
		argsBytes, _ := json.Marshal(map[string]any{"title": "钉选 SQL", "sql": sqlText})
		call.Function = ToolCallFunction{Name: "query_semantic_sql", Arguments: string(argsBytes)}
	} else {
		p := map[string]any{}
		for k, v := range params {
			p[k] = v
		}
		// 始终跟随当前顶部全局筛选日期范围
		if chatCtx.StartDate != "" {
			p["start_date"] = chatCtx.StartDate
		}
		if chatCtx.EndDate != "" {
			p["end_date"] = chatCtx.EndDate
		}
		argsBytes, _ := json.Marshal(p)
		call.Function = ToolCallFunction{Name: toolName, Arguments: string(argsBytes)}
	}

	art, _, _, err := s.executeTool(ctx, principal, call, chatCtx, artifacts, nextID, &retries)
	if err != nil {
		return art, nil, err
	}
	var chart *ChartSpec
	if art != nil && chartMeta != nil && chartMeta.XField != "" && len(chartMeta.YFields) > 0 {
		cArgs, _ := json.Marshal(map[string]any{
			"artifact_id": art.ArtifactID,
			"chart_type":  chartMeta.ChartType,
			"title":       chartMeta.Title,
			"x_field":     chartMeta.XField,
			"y_fields":    chartMeta.YFields,
			"y_labels":    chartMeta.YLabels,
		})
		_, chart, _, _ = s.executeTool(ctx, principal, ToolCall{
			ID:       "pinned_chart",
			Type:     "function",
			Function: ToolCallFunction{Name: "render_chart", Arguments: string(cArgs)},
		}, chatCtx, artifacts, nextID, &retries)
	}
	return art, chart, nil
}
