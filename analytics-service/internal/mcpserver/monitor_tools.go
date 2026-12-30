package mcpserver

import (
	"context"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/monitor"
	"hitall.com/middle-platform/analytics-service/internal/query"
)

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
		Description: "查询当前生效或已暂停的监控规则列表（含状态、最近检测值、阈值、通知人 SSO ID）。",
		Annotations: readOnlyAnnotations("查询监控规则列表"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args listRulesArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, _ := PrincipalFromContext(ctx)
		if args.GameID != 0 && !p.CanAccessGame(args.GameID) {
			msg := fmt.Sprintf("无权访问游戏 game_id=%d", args.GameID)
			s.audit(ctx, p, "list_monitor_rules", args.GameID, args, "denied", started, msg)
			return errTextResult(msg), nil, nil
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
				filtered = append(filtered, projectRuleForMCP(p, r))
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
		Annotations: readOnlyAnnotations("查询监控告警历史"),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args alertHistoryArgs) (*mcp.CallToolResult, any, error) {
		started := time.Now()
		p, _ := PrincipalFromContext(ctx)
		if args.GameID != 0 && !p.CanAccessGame(args.GameID) {
			msg := fmt.Sprintf("无权访问游戏 game_id=%d", args.GameID)
			s.audit(ctx, p, "get_alert_history", args.GameID, args, "denied", started, msg)
			return errTextResult(msg), nil, nil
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
	NotifyOnRecover    *bool          `json:"notify_on_recover,omitempty" jsonschema:"恢复时是否发飞书绿卡（默认 true）"`
	NotifySSOUserIDs   []int64        `json:"notify_sso_user_ids,omitempty" jsonschema:"飞书应用私聊通知人 SSO ID 列表（先调 list_monitor_recipients 获取；个人 Key 留空默认通知本人）"`
	NotifyExtraMobiles []string       `json:"notify_extra_mobiles,omitempty" jsonschema:"仅超级管理员可用：额外通知的系统外公司飞书手机号列表"`
	Enabled            *bool          `json:"enabled,omitempty" jsonschema:"是否立即启用（默认 true）"`
}

func projectRuleForMCP(p KeyPrincipal, r monitor.MonitorRule) monitor.MonitorRule {
	r.NotifyExtraMobileCount = len(r.NotifyExtraMobiles)
	if !p.IsSuperAdmin {
		r.NotifyExtraMobiles = []string{}
	}
	return r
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
		Name:               a.Name,
		Description:        a.Description,
		GameID:             a.GameID,
		RegionID:           a.RegionID,
		ServerGroupID:      a.ServerGroupID,
		Env:                a.Env,
		ChannelAppIDs:      a.ChannelAppIDs,
		ServerIDs:          a.ServerIDs,
		RuleType:           a.RuleType,
		TemplateCode:       a.TemplateCode,
		Config:             a.Config,
		CustomSQL:          a.CustomSQL,
		Comparator:         a.Comparator,
		Threshold:          a.Threshold,
		Severity:           a.Severity,
		IntervalSeconds:    a.IntervalSeconds,
		ConsecutiveHits:    a.ConsecutiveHits,
		CooldownMinutes:    a.CooldownMinutes,
		NotifyOnRecover:    notifyRec,
		NotifySSOUserIDs:   a.NotifySSOUserIDs,
		NotifyExtraMobiles: a.NotifyExtraMobiles,
		Enabled:            enabled,
		CreatedBy:          createdBy,
	}
}

func (s *Service) registerMonitorWriteTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "preview_monitor_rule",
		Description: "【创建前必调】Dry-Run 试跑监控规则：返回当前实时指标值、是否命中阈值，以及过去 24 小时模拟命中次数与峰值（防炸群）。不会写入数据库或发飞书。",
		Annotations: readOnlyAnnotations("试跑并回测监控规则"),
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
			msg := "无权操作该范围的规则或节点无效"
			s.audit(ctx, p, "preview_monitor_rule", args.GameID, args, "denied", started, msg)
			return errTextResult(msg), nil, nil
		}
		if err := monitor.ValidateRule(&rule, minInt, s.AllowedViews()); err != nil {
			s.audit(ctx, p, "preview_monitor_rule", args.GameID, args, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		if rule.RuleType == monitor.RuleTypeSemanticSQL && !p.AllowSemanticSQL {
			msg := "当前 API Key 未授权使用自定义语义 SQL"
			s.audit(ctx, p, "preview_monitor_rule", args.GameID, args, "denied", started, msg)
			return errTextResult(msg), nil, nil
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
		Annotations: additiveAnnotations("创建监控规则"),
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
			msg := "无权操作该范围的规则或节点无效"
			s.audit(ctx, p, "create_monitor_rule", args.GameID, args, "denied", started, msg)
			return errTextResult(msg), nil, nil
		}
		if p.SSOUserID > 0 && len(rule.NotifySSOUserIDs) == 0 && len(rule.NotifyExtraMobiles) == 0 {
			rule.NotifySSOUserIDs = []int64{p.SSOUserID}
		}
		if !p.IsSuperAdmin && len(rule.NotifyExtraMobiles) > 0 {
			msg := "仅超级管理员可配置系统外飞书手机号通知"
			s.audit(ctx, p, "create_monitor_rule", args.GameID, args, "denied", started, msg)
			return errTextResult(msg), nil, nil
		}
		if err := monitor.ValidateRule(&rule, minInt, s.AllowedViews()); err != nil {
			s.audit(ctx, p, "create_monitor_rule", args.GameID, args, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		if len(rule.NotifySSOUserIDs) > 0 {
			if p.SSOUserID == 0 {
				msg := "仅 SSO 模式支持配置系统用户通知人"
				s.audit(ctx, p, "create_monitor_rule", args.GameID, args, "error", started, msg)
				return errTextResult(msg), nil, nil
			}
			if s.monitorEngine != nil {
				if err := s.monitorEngine.ValidateRecipientIDs(ctx, rule.NotifySSOUserIDs, rule, !p.IsSuperAdmin, nil); err != nil {
					s.audit(ctx, p, "create_monitor_rule", args.GameID, args, "denied", started, err.Error())
					return errTextResult(err.Error()), nil, nil
				}
			}
		}
		if rule.RuleType == monitor.RuleTypeSemanticSQL && !p.AllowSemanticSQL {
			msg := "当前 API Key 未授权创建自定义语义 SQL 规则"
			s.audit(ctx, p, "create_monitor_rule", args.GameID, args, "denied", started, msg)
			return errTextResult(msg), nil, nil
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
		return jsonTextResult(projectRuleForMCP(p, created)), nil, nil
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
		MuteMinutes        *int           `json:"mute_minutes,omitempty" jsonschema:"可选：临时静默多少分钟（传 0 解除静默）"`
		NotifySSOUserIDs   []int64        `json:"notify_sso_user_ids,omitempty" jsonschema:"飞书应用私聊通知人 SSO ID 列表"`
		NotifyExtraMobiles []string       `json:"notify_extra_mobiles,omitempty" jsonschema:"仅超级管理员可用：额外通知的系统外公司飞书手机号列表"`
		Config             map[string]any `json:"config,omitempty"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "update_monitor_rule",
		Description: "修改现有监控规则（如调整阈值、改通知人、暂停/恢复启用、临时静默 X 分钟）。",
		Annotations: updateAnnotations("更新监控规则"),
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
		existingIDs := append([]int64(nil), r.NotifySSOUserIDs...)
		if args.NotifySSOUserIDs != nil {
			r.NotifySSOUserIDs = args.NotifySSOUserIDs
		}
		if args.NotifyExtraMobiles != nil {
			if !p.IsSuperAdmin {
				msg := "仅超级管理员可修改系统外飞书手机号通知"
				s.audit(ctx, p, "update_monitor_rule", r.GameID, args, "denied", started, msg)
				return errTextResult(msg), nil, nil
			}
			r.NotifyExtraMobiles = args.NotifyExtraMobiles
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
		if args.NotifySSOUserIDs != nil && len(r.NotifySSOUserIDs) > 0 {
			if p.SSOUserID == 0 {
				return errTextResult("仅 SSO 模式支持配置系统用户通知人"), nil, nil
			}
			if s.monitorEngine != nil {
				if err := s.monitorEngine.ValidateRecipientIDs(ctx, r.NotifySSOUserIDs, r, !p.IsSuperAdmin, existingIDs); err != nil {
					s.audit(ctx, p, "update_monitor_rule", r.GameID, args, "denied", started, err.Error())
					return errTextResult(err.Error()), nil, nil
				}
			}
		}
		updated, err := s.monitorStore.UpdateRule(ctx, r)
		if err != nil {
			s.audit(ctx, p, "update_monitor_rule", r.GameID, args, "error", started, err.Error())
			return errTextResult(err.Error()), nil, nil
		}
		s.audit(ctx, p, "update_monitor_rule", r.GameID, args, "ok", started, "")
		return jsonTextResult(projectRuleForMCP(p, updated)), nil, nil
	})

	type deleteRuleArgs struct {
		RuleID uint64 `json:"rule_id" jsonschema:"要删除的规则 ID"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "delete_monitor_rule",
		Description: "删除指定监控规则。",
		Annotations: destructiveAnnotations("删除监控规则"),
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
