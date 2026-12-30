package monitor

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/meta"
	"hitall.com/middle-platform/analytics-service/internal/notify"
)

type EngineConfig struct {
	Enabled            bool
	TickInterval       time.Duration
	EvalTimeout        time.Duration
	MaxRulesPerGame    int
	MinIntervalSeconds int
	DashboardURL       string
}

type UserLookup interface {
	UsersBySSOIDs(ctx context.Context, ssoIDs []int64) ([]auth.User, error)
}

type AppNotifier interface {
	Configured() bool
	ResolveOpenIDsByMobile(ctx context.Context, mobiles []string) (map[string]string, error)
	SendCardToOpenID(ctx context.Context, openID string, card notify.CardMessage, dedupUUID string) error
}

type Engine struct {
	store     *Store
	evaluator *Evaluator
	meta      *meta.Cache
	sender    *notify.Sender
	feishuApp AppNotifier
	users     UserLookup
	cfg       EngineConfig
	nowFunc   func() time.Time
}

func (e *Engine) SetFeishuApp(app AppNotifier)   { e.feishuApp = app }
func (e *Engine) SetUserLookup(users UserLookup) { e.users = users }
func (e *Engine) FeishuAppConfigured() bool      { return e != nil && e.feishuApp != nil && e.feishuApp.Configured() }

func NewEngine(store *Store, evaluator *Evaluator, metaCache *meta.Cache, sender *notify.Sender, cfg EngineConfig) *Engine {
	if cfg.TickInterval <= 0 {
		cfg.TickInterval = 30 * time.Second
	}
	if cfg.EvalTimeout <= 0 {
		cfg.EvalTimeout = 15 * time.Second
	}
	if cfg.MaxRulesPerGame <= 0 {
		cfg.MaxRulesPerGame = 50
	}
	if cfg.MinIntervalSeconds < 30 {
		cfg.MinIntervalSeconds = 60
	}
	if sender == nil {
		sender = notify.NewSender()
	}
	return &Engine{
		store:     store,
		evaluator: evaluator,
		meta:      metaCache,
		sender:    sender,
		cfg:       cfg,
		nowFunc:   time.Now,
	}
}

func (e *Engine) Config() EngineConfig { return e.cfg }

func (e *Engine) Run(ctx context.Context) {
	if !e.cfg.Enabled {
		slog.Info("监控巡检引擎未启用")
		return
	}
	slog.Info("监控巡检引擎已启动", "tick_interval", e.cfg.TickInterval.String(), "min_interval_sec", e.cfg.MinIntervalSeconds)
	ticker := time.NewTicker(e.cfg.TickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			slog.Info("监控巡检引擎已停止")
			return
		case <-ticker.C:
			e.tick(ctx)
		}
	}
}

func (e *Engine) tick(ctx context.Context) {
	rules, err := e.store.ListRules(ctx, 0, true)
	if err != nil {
		if err != ErrMonitorNotInitialized {
			slog.Warn("加载监控规则失败", "error", err)
		}
		return
	}
	now := e.nowFunc()
	due := make([]MonitorRule, 0, len(rules))
	for _, r := range rules {
		if r.TemplateCode == TplDailyDigest {
			if isDigestDue(r, now) {
				due = append(due, r)
			}
			continue
		}
		if r.LastEvalAt == nil || now.Sub(*r.LastEvalAt) >= time.Duration(r.IntervalSeconds)*time.Second {
			due = append(due, r)
		}
	}
	if len(due) == 0 {
		return
	}
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, rule := range due {
		select {
		case <-ctx.Done():
			return
		case sem <- struct{}{}:
		}
		wg.Add(1)
		go func(r MonitorRule) {
			defer wg.Done()
			defer func() { <-sem }()
			rCtx, cancel := context.WithTimeout(ctx, e.cfg.EvalTimeout)
			defer cancel()
			if _, err := e.processRule(rCtx, r, now, false); err != nil {
				slog.Warn("监控规则执行异常", "rule_id", r.ID, "name", r.Name, "error", err)
			}
		}(rule)
	}
	wg.Wait()
}

func isDigestDue(r MonitorRule, now time.Time) bool {
	nowSH := now.In(ch.ShanghaiLoc)
	if r.LastFiredAt != nil && r.LastFiredAt.In(ch.ShanghaiLoc).Format("2006-01-02") == nowSH.Format("2006-01-02") {
		return false
	}
	st := cfgString(r.Config, "schedule_time", "09:30")
	return nowSH.Format("15:04") >= st
}

// RunRuleOnce 只按已授权的完整归属回读，防止鉴权与执行之间读到其他范围的 SQL。
func (e *Engine) RunRuleOnce(ctx context.Context, binding MonitorRule, forceNotify bool) (MonitorEvent, error) {
	r, err := e.store.getBoundRule(ctx, binding)
	if err != nil {
		return MonitorEvent{}, err
	}
	r.MaxLookbackDays = auth.StricterLookback(r.MaxLookbackDays, binding.MaxLookbackDays)
	return e.processRule(ctx, r, e.nowFunc(), forceNotify)
}

func CanReceiveRule(u auth.User, r MonitorRule) (bool, string) {
	if u.SSOStatus != "normal" {
		return false, "SSO已停用或离职"
	}
	if u.Status != "active" {
		return false, "账号未启用"
	}
	if !u.Can("monitor.read") {
		return false, "无监控读取权限"
	}
	if u.AllGames {
		return true, ""
	}
	if !slices.Contains(u.AllowedGameIDs, r.GameID) {
		return false, "无该游戏权限"
	}
	if !auth.ScopeFor(u.DataScopes, r.GameID).Allows(r.RegionID, r.ServerGroupID) {
		return false, "无该大区/服组权限"
	}
	return true, ""
}

func userDisplayLabel(u auth.User, fallbackID int64) string {
	if name := strings.TrimSpace(u.Name); name != "" {
		return name
	}
	return fmt.Sprintf("SSO#%d", fallbackID)
}

func (e *Engine) sendToSSOUsers(ctx context.Context, ssoIDs []int64, rule *MonitorRule, card notify.CardMessage, dedupPrefix string) (int, []string) {
	if e.feishuApp == nil || !e.feishuApp.Configured() {
		return 0, []string{"未配置飞书应用凭据"}
	}
	if e.users == nil {
		return 0, []string{"SSO 用户查询未就绪"}
	}
	uniqueIDs := make([]int64, 0, len(ssoIDs))
	seenID := make(map[int64]bool, len(ssoIDs))
	for _, id := range ssoIDs {
		if id > 0 && !seenID[id] {
			seenID[id] = true
			uniqueIDs = append(uniqueIDs, id)
		}
	}
	if len(uniqueIDs) == 0 {
		return 0, nil
	}

	users, err := e.users.UsersBySSOIDs(ctx, uniqueIDs)
	if err != nil {
		return 0, []string{"读取接收人信息失败"}
	}
	byID := make(map[int64]auth.User, len(users))
	for _, u := range users {
		byID[u.SSOUserID] = u
	}

	var errs []string
	targets := make([]auth.User, 0, len(uniqueIDs))
	mobiles := make([]string, 0, len(uniqueIDs))
	for _, id := range uniqueIDs {
		u, ok := byID[id]
		if !ok {
			errs = append(errs, fmt.Sprintf("SSO#%d: 用户不存在", id))
			continue
		}
		if rule != nil {
			if allowed, reason := CanReceiveRule(u, *rule); !allowed {
				errs = append(errs, fmt.Sprintf("%s: 已跳过(%s)", userDisplayLabel(u, id), reason))
				continue
			}
		} else if u.SSOStatus != "normal" || u.Status != "active" {
			errs = append(errs, fmt.Sprintf("%s: 已跳过(账号未启用或已离职)", userDisplayLabel(u, id)))
			continue
		}
		mobile := strings.TrimSpace(u.Username)
		if mobile == "" {
			errs = append(errs, fmt.Sprintf("%s: 缺少手机号", userDisplayLabel(u, id)))
			continue
		}
		targets = append(targets, u)
		mobiles = append(mobiles, mobile)
	}
	if len(targets) == 0 {
		return 0, errs
	}

	openIDs, err := e.feishuApp.ResolveOpenIDsByMobile(ctx, mobiles)
	if err != nil {
		errs = append(errs, "飞书用户ID解析失败: "+err.Error())
		return 0, errs
	}

	sent := 0
	for _, u := range targets {
		mobile := strings.TrimSpace(u.Username)
		oid := openIDs[mobile]
		if oid == "" {
			errs = append(errs, fmt.Sprintf("%s: 未匹配到飞书账号或不在应用可用范围", userDisplayLabel(u, u.SSOUserID)))
			continue
		}
		dedup := fmt.Sprintf("%s-%d", dedupPrefix, u.SSOUserID)
		if err := e.feishuApp.SendCardToOpenID(ctx, oid, card, dedup); err != nil {
			errs = append(errs, fmt.Sprintf("%s: 飞书私聊发送失败", userDisplayLabel(u, u.SSOUserID)))
			continue
		}
		sent++
	}
	return sent, errs
}

// TestChannel 向指定通知渠道发送测试交互卡片。
func (e *Engine) TestChannel(ctx context.Context, channelID uint64) error {
	chInfo, err := e.store.GetChannel(ctx, channelID)
	if err != nil {
		return err
	}
	if chInfo.ChannelType == ChannelTypeFeishuApp {
		card := notify.CardMessage{
			Title:    "✅ 运营分析监控渠道连通性测试",
			Template: notify.TemplateForSeverity(EventTest, SeverityInfo),
			Fields: []notify.CardField{
				{Label: "渠道名称", Value: chInfo.Name},
				{Label: "渠道类型", Value: "飞书应用私聊"},
				{Label: "测试时间", Value: e.nowFunc().In(ch.ShanghaiLoc).Format("2006-01-02 15:04:05")},
			},
			SummaryMD:    "BI 数据后台飞书应用私聊通道测试通过，后续监控告警与运营简报将按权限精准推送给您。",
			FooterNote:   "研发中台 · 运营分析监控中心",
			DashboardURL: e.cfg.DashboardURL,
		}
		sent, errs := e.sendToSSOUsers(ctx, chInfo.SSOUserIDs, nil, card, fmt.Sprintf("test-%d-%d", chInfo.ID, e.nowFunc().Unix()))
		if sent == 0 {
			if len(errs) > 0 {
				return fmt.Errorf("%s", strings.Join(errs, "; "))
			}
			return fmt.Errorf("渠道内无已启用且在职的接收人")
		}
		return nil
	}
	card := notify.CardMessage{
		Title:    "✅ 运营分析监控渠道连通性测试",
		Template: notify.TemplateForSeverity(EventTest, SeverityInfo),
		Fields: []notify.CardField{
			{Label: "渠道名称", Value: chInfo.Name},
			{Label: "AI 别名 (code)", Value: chInfo.Code},
			{Label: "测试时间", Value: e.nowFunc().In(ch.ShanghaiLoc).Format("2006-01-02 15:04:05")},
		},
		SummaryMD:    "飞书自定义机器人 Webhook 与加签校验通过，后续监控告警与运营简报将推送至本群。",
		FooterNote:   "研发中台 · 运营分析监控中心",
		DashboardURL: e.cfg.DashboardURL,
	}
	return e.sender.SendFeishuCard(ctx, chInfo.WebhookURL, chInfo.SigningSecret, card)
}

// DecideTransition 暴露纯状态机判定逻辑（方便单元测试覆盖）。
type Transition struct {
	NewState       string
	NewConsecutive int
	EventType      string // "" / firing / recovered / digest
	ShouldNotify   bool
	SkippedReason  string // "" / skipped_muted / skipped_cooldown
	UpdateFiredAt  bool
	UpdateNotified bool
}

func DecideTransition(r MonitorRule, triggered bool, now time.Time, forceNotify bool) Transition {
	if r.TemplateCode == TplDailyDigest {
		return Transition{
			NewState:       StateOK,
			NewConsecutive: 0,
			EventType:      EventDigest,
			ShouldNotify:   true,
			UpdateFiredAt:  true,
			UpdateNotified: true,
		}
	}
	isMuted := r.MutedUntil != nil && now.Before(*r.MutedUntil)
	inCooldown := r.LastNotifiedAt != nil && r.CooldownMinutes > 0 && now.Sub(*r.LastNotifiedAt) < time.Duration(r.CooldownMinutes)*time.Minute

	if triggered {
		nextCount := r.ConsecutiveCount + 1
		if forceNotify {
			return Transition{
				NewState:       StateFiring,
				NewConsecutive: nextCount,
				EventType:      EventFiring,
				ShouldNotify:   true,
				UpdateFiredAt:  true,
				UpdateNotified: true,
			}
		}
		if nextCount < max(1, r.ConsecutiveHits) {
			return Transition{
				NewState:       r.State,
				NewConsecutive: nextCount,
			}
		}
		tr := Transition{
			NewState:       StateFiring,
			NewConsecutive: nextCount,
			EventType:      EventFiring,
			UpdateFiredAt:  true,
		}
		if isMuted {
			tr.SkippedReason = NotifySkippedMuted
			return tr
		}
		if inCooldown && r.State == StateFiring {
			tr.SkippedReason = NotifySkippedCooldown
			return tr
		}
		tr.ShouldNotify = true
		tr.UpdateNotified = true
		return tr
	}

	// Not triggered
	if r.State == StateFiring {
		tr := Transition{
			NewState:       StateOK,
			NewConsecutive: 0,
			EventType:      EventRecovered,
		}
		if r.NotifyOnRecover {
			if isMuted && !forceNotify {
				tr.SkippedReason = NotifySkippedMuted
			} else {
				tr.ShouldNotify = true
				tr.UpdateNotified = true
			}
		}
		return tr
	}
	return Transition{
		NewState:       StateOK,
		NewConsecutive: 0,
	}
}

func (e *Engine) processRule(ctx context.Context, r MonitorRule, now time.Time, forceNotify bool) (MonitorEvent, error) {
	ev := MonitorEvent{
		RuleID: r.ID, RuleName: r.Name, GameID: r.GameID,
		RegionID: r.RegionID, ServerGroupID: r.ServerGroupID, Env: r.Env,
		NotifyStatus: NotifyNone,
	}
	out, err := e.evaluator.Evaluate(ctx, r, now)
	r.LastEvalAt = &now
	if err != nil {
		r.LastError = truncate(err.Error(), 500)
		_ = e.store.UpdateRuleRuntimeState(ctx, r)
		ev.EventType = EventEvalError
		ev.Severity = SeverityWarning
		ev.Summary = "规则评估失败: " + err.Error()
		_ = e.store.InsertEvent(ctx, ev)
		return ev, err
	}

	val := out.MetricValue
	r.LastValue = &val
	r.LastSummary = truncate(out.Summary, 500)
	r.LastError = ""

	tr := DecideTransition(r, out.Triggered, now, forceNotify)
	r.State = tr.NewState
	r.ConsecutiveCount = tr.NewConsecutive
	if tr.UpdateFiredAt {
		t := now
		r.LastFiredAt = &t
	}

	eventType := tr.EventType
	if eventType == "" && forceNotify {
		eventType = EventTest
	}
	ev.EventType = eventType
	ev.Severity = r.Severity
	ev.MetricValue = &val
	ev.Threshold = &r.Threshold
	ev.Summary = out.Summary
	ev.Details = out.Details

	shouldSend := tr.ShouldNotify || (forceNotify && tr.EventType == "")
	if shouldSend {
		status, nErr := e.dispatch(ctx, r, ev, out, now)
		ev.NotifyStatus = status
		ev.NotifyError = nErr
		if status == NotifySent && tr.UpdateNotified {
			t := now
			r.LastNotifiedAt = &t
		}
	} else if tr.SkippedReason != "" {
		ev.NotifyStatus = tr.SkippedReason
	}

	if err := e.store.UpdateRuleRuntimeState(ctx, r); err != nil {
		return ev, err
	}
	if ev.EventType != "" {
		if err := e.store.InsertEvent(ctx, ev); err != nil {
			return ev, err
		}
	}
	return ev, nil
}

func (e *Engine) dispatch(ctx context.Context, r MonitorRule, ev MonitorEvent, out EvalOutput, now time.Time) (string, string) {
	if len(r.NotifyChannelIDs) == 0 && r.NotifySSOUserID <= 0 {
		return NotifyFailed, "规则未绑定通知渠道或接收人"
	}
	var channels []NotifyChannel
	var err error
	if len(r.NotifyChannelIDs) > 0 {
		channels, err = e.store.GetChannelsByIDs(ctx, r.NotifyChannelIDs)
		if err != nil {
			return NotifyFailed, "读取通知渠道失败: " + err.Error()
		}
		if len(channels) == 0 && r.NotifySSOUserID <= 0 {
			return NotifyFailed, "绑定的通知渠道不存在或已停用"
		}
	}

	card := e.buildCard(r, ev, out, now)
	var errs []string
	sentCount := 0
	ssoUserIDs := make([]int64, 0, 8)
	if r.NotifySSOUserID > 0 {
		ssoUserIDs = append(ssoUserIDs, r.NotifySSOUserID)
	}
	for _, c := range channels {
		switch c.ChannelType {
		case ChannelTypeFeishuWebhook:
			if err := e.sender.SendFeishuCard(ctx, c.WebhookURL, c.SigningSecret, card); err != nil {
				// HTTP 错误可能包含完整 Webhook；不可写入事件或返回给规则执行者。
				errs = append(errs, fmt.Sprintf("%s: 飞书推送失败", c.Code))
			} else {
				sentCount++
			}
		case ChannelTypeFeishuApp:
			ssoUserIDs = append(ssoUserIDs, c.SSOUserIDs...)
		default:
			errs = append(errs, fmt.Sprintf("%s: 暂不支持渠道类型 %s", c.Code, c.ChannelType))
		}
	}
	if len(ssoUserIDs) > 0 {
		dedupPrefix := fmt.Sprintf("m-%d-%s-%d", r.ID, ev.EventType, now.Unix())
		appSent, appErrs := e.sendToSSOUsers(ctx, ssoUserIDs, &r, card, dedupPrefix)
		sentCount += appSent
		errs = append(errs, appErrs...)
	}
	if len(errs) > 0 {
		if sentCount > 0 {
			return NotifySent, strings.Join(errs, "; ")
		}
		return NotifyFailed, strings.Join(errs, "; ")
	}
	return NotifySent, ""
}

func (e *Engine) buildCard(r MonitorRule, ev MonitorEvent, out EvalOutput, now time.Time) notify.CardMessage {
	gameName := fmt.Sprintf("游戏#%d", r.GameID)
	if e.meta != nil {
		if g, ok := e.meta.Game(r.GameID); ok && g.Name != "" {
			gameName = g.Name
		}
	}
	envLabel := r.Env
	if envLabel == "" {
		envLabel = "全部环境"
	} else if envLabel == "all" {
		envLabel = "prod + test"
	}
	scopeParts := []string{envLabel}
	if r.RegionID > 0 {
		scopeParts = append(scopeParts, fmt.Sprintf("大区#%d", r.RegionID))
	}
	if r.ServerGroupID > 0 {
		scopeParts = append(scopeParts, fmt.Sprintf("服组#%d", r.ServerGroupID))
	}
	if len(r.ServerIDs) > 0 {
		scopeParts = append(scopeParts, fmt.Sprintf("%d个区服", len(r.ServerIDs)))
	}
	if len(r.ChannelAppIDs) > 0 {
		scopeParts = append(scopeParts, fmt.Sprintf("%d个渠道", len(r.ChannelAppIDs)))
	}

	prefix := "🔔 监控告警"
	switch ev.EventType {
	case EventRecovered:
		prefix = "✅ 告警已恢复"
	case EventDigest:
		prefix = "📊 运营日报"
	case EventTest:
		prefix = "🧪 规则手动试跑"
	default:
		if r.Severity == SeverityCritical {
			prefix = "🚨 严重告警"
		}
	}

	summary := out.Summary
	if len(out.Details) > 0 && r.TemplateCode != TplDailyDigest {
		var sb strings.Builder
		sb.WriteString(summary)
		sb.WriteString("\n\n**样本明细（Top ")
		sb.WriteString(fmt.Sprintf("%d", len(out.Details)))
		sb.WriteString("）**")
		for i, row := range out.Details {
			parts := make([]string, 0, len(row))
			for k, v := range row {
				parts = append(parts, fmt.Sprintf("%s=%v", k, v))
			}
			sb.WriteString(fmt.Sprintf("\n%d. %s", i+1, strings.Join(parts, " · ")))
		}
		summary = sb.String()
	}

	fields := []notify.CardField{
		{Label: "游戏", Value: gameName},
		{Label: "范围", Value: strings.Join(scopeParts, " / ")},
	}
	if r.TemplateCode != TplDailyDigest {
		fields = append(fields,
			notify.CardField{Label: "当前值", Value: fmt.Sprintf("%.4g %s", out.MetricValue, out.Unit)},
			notify.CardField{Label: "阈值条件", Value: fmt.Sprintf("%s %.4g", ComparatorLabel(r.Comparator), r.Threshold)},
		)
	}
	return notify.CardMessage{
		Title:        fmt.Sprintf("%s：%s", prefix, r.Name),
		Template:     notify.TemplateForSeverity(ev.EventType, r.Severity),
		Fields:       fields,
		SummaryMD:    summary,
		FooterNote:   fmt.Sprintf("规则 #%d · %s · Asia/Shanghai", r.ID, now.In(ch.ShanghaiLoc).Format("2006-01-02 15:04:05")),
		MentionAll:   ev.EventType == EventFiring && r.Severity == SeverityCritical,
		DashboardURL: e.cfg.DashboardURL,
	}
}
