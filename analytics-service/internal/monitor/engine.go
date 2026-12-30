package monitor

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"errors"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/meta"
	"hitall.com/middle-platform/analytics-service/internal/notify"
)

var ErrRecipientForbidden = errors.New("仅可选择对该规则范围有权限的在职成员")

const (
	msgNoMobile     = "尚未首次登录系统，暂无手机号"
	msgUnconfigured = "服务端未配置飞书应用凭据"
	msgOutOfScope   = "不在飞书应用「BI 数据后台」可用范围内，或手机号与飞书不一致"
	msgCheckFailed  = "飞书状态探测失败，保存不受影响"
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
	Users(ctx context.Context, id int64) ([]auth.User, error)
	UsersBySSOIDs(ctx context.Context, ssoIDs []int64) ([]auth.User, error)
}

type AppNotifier interface {
	Configured() bool
	InvalidateOpenIDCache()
	ResolveOpenIDsByMobile(ctx context.Context, mobiles []string) (map[string]string, error)
	SendCardToOpenID(ctx context.Context, openID string, card notify.CardMessage, dedupUUID string) error
}

type Engine struct {
	store     *Store
	evaluator *Evaluator
	meta      *meta.Cache
	feishuApp AppNotifier
	users     UserLookup
	cfg       EngineConfig
	nowFunc   func() time.Time
}

func (e *Engine) SetFeishuApp(app AppNotifier)   { e.feishuApp = app }
func (e *Engine) SetUserLookup(users UserLookup) { e.users = users }
func (e *Engine) FeishuAppConfigured() bool      { return e != nil && e.feishuApp != nil && e.feishuApp.Configured() }

func NewEngine(store *Store, evaluator *Evaluator, metaCache *meta.Cache, cfg EngineConfig) *Engine {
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
	return &Engine{
		store:     store,
		evaluator: evaluator,
		meta:      metaCache,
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

// ListRecipients 返回有权限接收指定范围规则告警的在职系统用户，并探测飞书应用可达性（绝不返回手机号或角色）。
func (e *Engine) ListRecipients(ctx context.Context, scopeRule MonitorRule, refresh bool) ([]RecipientOption, bool, error) {
	configured := e.FeishuAppConfigured()
	if refresh && e.feishuApp != nil {
		e.feishuApp.InvalidateOpenIDCache()
	}
	if e.users == nil {
		return []RecipientOption{}, configured, nil
	}
	allUsers, err := e.users.Users(ctx, 0)
	if err != nil {
		return nil, configured, err
	}

	eligible := make([]auth.User, 0, len(allUsers))
	for _, u := range allUsers {
		if scopeRule.GameID > 0 {
			if ok, _ := CanReceiveRule(u, scopeRule); !ok {
				continue
			}
		} else {
			if u.SSOStatus != "normal" || u.Status != "active" || !u.Can("monitor.read") {
				continue
			}
		}
		eligible = append(eligible, u)
	}
	slices.SortFunc(eligible, func(a, b auth.User) int {
		if a.SSOUserID < b.SSOUserID {
			return -1
		}
		if a.SSOUserID > b.SSOUserID {
			return 1
		}
		return 0
	})

	mobiles := make([]string, 0, len(eligible))
	for _, u := range eligible {
		if m := strings.TrimSpace(u.Username); m != "" {
			mobiles = append(mobiles, m)
		}
	}

	var openIDs map[string]string
	probeFailed := false
	if configured && len(mobiles) > 0 {
		openIDs, err = e.feishuApp.ResolveOpenIDsByMobile(ctx, mobiles)
		if err != nil {
			probeFailed = true
		}
	}

	out := make([]RecipientOption, 0, len(eligible))
	for _, u := range eligible {
		opt := RecipientOption{
			SSOUserID: u.SSOUserID,
			Name:      userDisplayLabel(u, u.SSOUserID),
		}
		m := strings.TrimSpace(u.Username)
		switch {
		case m == "":
			opt.FeishuStatus = FeishuStatusNoMobile
			opt.FeishuMessage = msgNoMobile
		case !configured:
			opt.FeishuStatus = FeishuStatusUnconfigured
			opt.FeishuMessage = msgUnconfigured
		case probeFailed:
			opt.FeishuStatus = FeishuStatusCheckFailed
			opt.FeishuMessage = msgCheckFailed
		case openIDs[m] == "":
			opt.FeishuStatus = FeishuStatusOutOfScope
			opt.FeishuMessage = msgOutOfScope
		default:
			opt.FeishuStatus = FeishuStatusOK
		}
		out = append(out, opt)
	}
	return out, configured, nil
}

// CheckExtraMobiles 校验并探测超管输入的系统外飞书手机号是否可触达。
func (e *Engine) CheckExtraMobiles(ctx context.Context, rawMobiles []string, refresh bool) ([]MobileCheckResult, bool) {
	configured := e.FeishuAppConfigured()
	if refresh && e.feishuApp != nil {
		e.feishuApp.InvalidateOpenIDCache()
	}
	results := make([]MobileCheckResult, 0, len(rawMobiles))
	seen := make(map[string]bool, len(rawMobiles))
	validMobiles := make([]string, 0, len(rawMobiles))

	for _, raw := range rawMobiles {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		norm, err := notify.NormalizeMobile(trimmed)
		if err != nil {
			results = append(results, MobileCheckResult{
				Mobile:        trimmed,
				FeishuStatus:  FeishuStatusInvalid,
				FeishuMessage: err.Error(),
			})
			continue
		}
		if seen[norm] {
			continue
		}
		seen[norm] = true
		validMobiles = append(validMobiles, norm)
		results = append(results, MobileCheckResult{Mobile: norm})
	}

	var openIDs map[string]string
	probeFailed := false
	if configured && len(validMobiles) > 0 {
		var err error
		openIDs, err = e.feishuApp.ResolveOpenIDsByMobile(ctx, validMobiles)
		if err != nil {
			probeFailed = true
		}
	}

	for i := range results {
		if results[i].FeishuStatus == FeishuStatusInvalid {
			continue
		}
		switch {
		case !configured:
			results[i].FeishuStatus = FeishuStatusUnconfigured
			results[i].FeishuMessage = msgUnconfigured
		case probeFailed:
			results[i].FeishuStatus = FeishuStatusCheckFailed
			results[i].FeishuMessage = msgCheckFailed
		case openIDs[results[i].Mobile] == "":
			results[i].FeishuStatus = FeishuStatusOutOfScope
			results[i].FeishuMessage = msgOutOfScope
		default:
			results[i].FeishuStatus = FeishuStatusOK
		}
	}
	return results, configured
}

type dmTarget struct {
	label  string
	mobile string
	dedup  string
}

func (e *Engine) sendTargets(ctx context.Context, targets []dmTarget, card notify.CardMessage) (int, []string) {
	if e.feishuApp == nil || !e.feishuApp.Configured() {
		return 0, []string{msgUnconfigured}
	}
	if len(targets) == 0 {
		return 0, nil
	}
	mobiles := make([]string, 0, len(targets))
	for _, t := range targets {
		mobiles = append(mobiles, t.mobile)
	}
	openIDs, err := e.feishuApp.ResolveOpenIDsByMobile(ctx, mobiles)
	if err != nil {
		return 0, []string{"飞书用户ID解析失败: " + err.Error()}
	}

	var errs []string
	sent := 0
	for _, t := range targets {
		oid := openIDs[t.mobile]
		if oid == "" {
			errs = append(errs, fmt.Sprintf("%s: %s", t.label, msgOutOfScope))
			continue
		}
		if err := e.feishuApp.SendCardToOpenID(ctx, oid, card, t.dedup); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %s", t.label, err.Error()))
			continue
		}
		sent++
	}
	return sent, errs
}

func (e *Engine) resolveRuleTargets(ctx context.Context, ssoIDs []int64, extraMobiles []string, rule *MonitorRule, dedupPrefix string) ([]dmTarget, []string) {
	var errs []string
	targets := make([]dmTarget, 0, len(ssoIDs)+len(extraMobiles))
	seenMobile := make(map[string]bool, len(ssoIDs)+len(extraMobiles))

	uniqueIDs := make([]int64, 0, len(ssoIDs))
	seenID := make(map[int64]bool, len(ssoIDs))
	for _, id := range ssoIDs {
		if id > 0 && !seenID[id] {
			seenID[id] = true
			uniqueIDs = append(uniqueIDs, id)
		}
	}

	if len(uniqueIDs) > 0 {
		if e.users == nil {
			errs = append(errs, "SSO 用户查询未就绪")
		} else {
			users, err := e.users.UsersBySSOIDs(ctx, uniqueIDs)
			if err != nil {
				errs = append(errs, "读取接收人信息失败")
			} else {
				byID := make(map[int64]auth.User, len(users))
				for _, u := range users {
					byID[u.SSOUserID] = u
				}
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
						errs = append(errs, fmt.Sprintf("%s: %s", userDisplayLabel(u, id), msgNoMobile))
						continue
					}
					if seenMobile[mobile] {
						continue
					}
					seenMobile[mobile] = true
					targets = append(targets, dmTarget{
						label:  userDisplayLabel(u, id),
						mobile: mobile,
						dedup:  fmt.Sprintf("%s-u%d", dedupPrefix, id),
					})
				}
			}
		}
	}

	for idx, raw := range extraMobiles {
		mobile, err := notify.NormalizeMobile(raw)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		if seenMobile[mobile] {
			continue
		}
		seenMobile[mobile] = true
		targets = append(targets, dmTarget{
			label:  "外部(" + notify.MaskMobile(mobile) + ")",
			mobile: mobile,
			dedup:  fmt.Sprintf("%s-m%d", dedupPrefix, idx),
		})
	}
	return targets, errs
}

// ValidateRecipientIDs 校验规则绑定的系统内 SSO 通知人是否存在；当 requireScoped 为 true 时，
// 要求所有新增 ID（不在 existingIDs 中）都满足 CanReceiveRule。
func (e *Engine) ValidateRecipientIDs(ctx context.Context, ids []int64, rule MonitorRule, requireScoped bool, existingIDs []int64) error {
	if len(ids) == 0 {
		return nil
	}
	if e == nil || e.users == nil {
		return badReq("仅 SSO 模式支持配置系统用户通知人")
	}
	found, err := e.users.UsersBySSOIDs(ctx, ids)
	if err != nil {
		return err
	}
	byID := make(map[int64]auth.User, len(found))
	for _, u := range found {
		byID[u.SSOUserID] = u
	}
	existing := make(map[int64]bool, len(existingIDs))
	for _, id := range existingIDs {
		existing[id] = true
	}
	for _, id := range ids {
		u, ok := byID[id]
		if !ok {
			return badReq(fmt.Sprintf("接收人 SSO ID %d 不存在", id))
		}
		if requireScoped && !existing[id] {
			if allowed, _ := CanReceiveRule(u, rule); !allowed {
				return fmt.Errorf("%w: %s", ErrRecipientForbidden, userDisplayLabel(u, id))
			}
		}
	}
	return nil
}

// TestNotifyUser 向当前登录的 SSO 用户本人发送一张飞书应用私聊测试卡片。
func (e *Engine) TestNotifyUser(ctx context.Context, ssoUserID int64) error {
	if ssoUserID <= 0 {
		return badReq("无效的用户 ID")
	}
	if !e.FeishuAppConfigured() {
		return fmt.Errorf("%s", msgUnconfigured)
	}
	card := notify.CardMessage{
		Title:    "✅ 运营分析监控通知连通性测试",
		Template: notify.TemplateForSeverity(EventTest, SeverityInfo),
		Fields: []notify.CardField{
			{Label: "通知方式", Value: "飞书应用私聊（BI 数据后台）"},
			{Label: "测试时间", Value: e.nowFunc().In(ch.ShanghaiLoc).Format("2006-01-02 15:04:05")},
		},
		SummaryMD:    "BI 数据后台飞书应用私聊通道测试通过，后续监控告警与运营简报将直接私聊推送给您。",
		FooterNote:   "研发中台 · 运营分析监控中心",
		DashboardURL: e.cfg.DashboardURL,
	}
	dedup := fmt.Sprintf("test-self-%d-%d", ssoUserID, e.nowFunc().Unix())
	targets, errs := e.resolveRuleTargets(ctx, []int64{ssoUserID}, nil, nil, dedup)
	sent, sendErrs := e.sendTargets(ctx, targets, card)
	errs = append(errs, sendErrs...)
	if sent == 0 {
		if len(errs) > 0 {
			return fmt.Errorf("%s", strings.Join(errs, "; "))
		}
		return fmt.Errorf("未找到可发送的目标用户")
	}
	return nil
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
	if len(r.NotifySSOUserIDs) == 0 && len(r.NotifyExtraMobiles) == 0 {
		return NotifyFailed, "规则未配置通知人"
	}
	card := e.buildCard(r, ev, out, now)
	dedupPrefix := fmt.Sprintf("m-%d-%s-%d", r.ID, ev.EventType, now.Unix())
	targets, errs := e.resolveRuleTargets(ctx, r.NotifySSOUserIDs, r.NotifyExtraMobiles, &r, dedupPrefix)
	sentCount, sendErrs := e.sendTargets(ctx, targets, card)
	errs = append(errs, sendErrs...)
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
		DashboardURL: e.cfg.DashboardURL,
	}
}