// Package monitor 实现确定性运营监控规则存储、评估回测与飞书交互卡片告警引擎。
package monitor

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/meta"
	"hitall.com/middle-platform/analytics-service/internal/notify"
	"hitall.com/middle-platform/analytics-service/internal/query"
	"hitall.com/middle-platform/analytics-service/internal/sqlguard"
)

var (
	ErrMonitorNotInitialized = errors.New("监控数据表尚未初始化，请先在独立库 ops_analytics 执行 db/ops_analytics/schema.sql")
	ErrNotFound              = errors.New("记录不存在")
	ErrBadRequest            = errors.New("参数不合法")
)

const (
	RuleTypeTemplate    = "template"
	RuleTypeSemanticSQL = "semantic_sql"

	TplBurstRegistration  = "burst_registration"
	TplOnlineZeroOrDrop   = "online_zero_or_drop"
	TplRevenueStallOrDrop = "revenue_stall_or_drop"
	TplBigOrder           = "big_order"
	TplIngestHealth       = "ingest_health"
	TplDailyDigest        = "daily_digest"

	SeverityInfo     = "info"
	SeverityWarning  = "warning"
	SeverityCritical = "critical"

	StateOK     = "ok"
	StateFiring = "firing"

	EventFiring    = "firing"
	EventRecovered = "recovered"
	EventDigest    = "digest"
	EventTest      = "test"
	EventEvalError = "eval_error"

	NotifyNone            = "none"
	NotifySent            = "sent"
	NotifyFailed          = "failed"
	NotifySkippedMuted    = "skipped_muted"
	NotifySkippedCooldown = "skipped_cooldown"

	FeishuStatusOK           = "ok"
	FeishuStatusOutOfScope   = "out_of_scope"
	FeishuStatusNoMobile     = "no_mobile"
	FeishuStatusUnconfigured = "unconfigured"
	FeishuStatusCheckFailed  = "check_failed"
	FeishuStatusInvalid      = "invalid"

	MaxNotifySSOUsers     = 100
	MaxNotifyExtraMobiles = 50
)

// RecipientOption 供监控中心与 MCP 选择系统内通知人，不含手机号与角色明细。
type RecipientOption struct {
	SSOUserID     int64  `json:"sso_user_id"`
	Name          string `json:"name"`
	FeishuStatus  string `json:"feishu_status"`
	FeishuMessage string `json:"feishu_message,omitempty"`
}

// MobileCheckResult 描述超管输入的系统外飞书手机号校验与探测结果。
type MobileCheckResult struct {
	Mobile        string `json:"mobile"`
	FeishuStatus  string `json:"feishu_status"`
	FeishuMessage string `json:"feishu_message,omitempty"`
}

// NormalizeNotifySSOUserIDs 校验并去重排序系统内通知人 SSO ID。
func NormalizeNotifySSOUserIDs(ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return []int64{}, nil
	}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, badReq("通知人 SSO ID 必须为正整数")
		}
		out = append(out, id)
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > MaxNotifySSOUsers {
		return nil, badReq(fmt.Sprintf("单条规则最多支持 %d 位系统通知人", MaxNotifySSOUsers))
	}
	return out, nil
}

// NormalizeNotifyExtraMobiles 校验、规范化并去重排序系统外飞书手机号。
func NormalizeNotifyExtraMobiles(mobiles []string) ([]string, error) {
	if len(mobiles) == 0 {
		return []string{}, nil
	}
	out := make([]string, 0, len(mobiles))
	for _, raw := range mobiles {
		m, err := notify.NormalizeMobile(raw)
		if err != nil {
			return nil, badReq(err.Error())
		}
		out = append(out, m)
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > MaxNotifyExtraMobiles {
		return nil, badReq(fmt.Sprintf("单条规则最多支持 %d 个系统外手机号", MaxNotifyExtraMobiles))
	}
	return out, nil
}

type MonitorRule struct {
	ID               uint64         `json:"id"`
	Name             string         `json:"name"`
	Description      string         `json:"description"`
	GameID           int64          `json:"game_id"`
	RegionID         int64          `json:"region_id"`
	ServerGroupID    int64          `json:"server_group_id"`
	Env              string         `json:"env"`
	ChannelAppIDs    []int64        `json:"channel_app_ids"`
	ServerIDs        []string       `json:"server_ids"`
	RuleType         string         `json:"rule_type"`
	TemplateCode     string         `json:"template_code"`
	Config           map[string]any `json:"config"`
	CustomSQL        string         `json:"custom_sql"`
	MaxLookbackDays  *int           `json:"max_lookback_days,omitempty"`
	Comparator       string         `json:"comparator"`
	Threshold        float64        `json:"threshold"`
	Severity         string         `json:"severity"`
	IntervalSeconds  int            `json:"interval_seconds"`
	ConsecutiveHits  int            `json:"consecutive_hits"`
	CooldownMinutes  int            `json:"cooldown_minutes"`
	NotifyOnRecover        bool           `json:"notify_on_recover"`
	NotifySSOUserIDs       []int64        `json:"notify_sso_user_ids"`
	NotifyExtraMobiles     []string       `json:"notify_extra_mobiles"`
	NotifyExtraMobileCount int            `json:"notify_extra_mobile_count"`
	Enabled                bool           `json:"enabled"`
	MutedUntil       *time.Time     `json:"muted_until"`
	State            string         `json:"state"`
	ConsecutiveCount int            `json:"consecutive_count"`
	LastEvalAt       *time.Time     `json:"last_eval_at"`
	LastValue        *float64       `json:"last_value"`
	LastSummary      string         `json:"last_summary"`
	LastError        string         `json:"last_error"`
	LastFiredAt      *time.Time     `json:"last_fired_at"`
	LastNotifiedAt   *time.Time     `json:"last_notified_at"`
	CreatedBy        string         `json:"created_by"`
	CreatedAt        time.Time      `json:"created_at"`
	UpdatedAt        time.Time      `json:"updated_at"`
}

type MonitorEvent struct {
	Env           string           `json:"env"`
	ID            uint64           `json:"id"`
	RuleID        uint64           `json:"rule_id"`
	RuleName      string           `json:"rule_name"`
	GameID        int64            `json:"game_id"`
	RegionID      int64            `json:"region_id"`
	ServerGroupID int64            `json:"server_group_id"`
	EventType     string           `json:"event_type"`
	Severity      string           `json:"severity"`
	MetricValue   *float64         `json:"metric_value"`
	Threshold     *float64         `json:"threshold"`
	Summary       string           `json:"summary"`
	Details       []map[string]any `json:"details"`
	NotifyStatus  string           `json:"notify_status"`
	NotifyError   string           `json:"notify_error"`
	CreatedAt     time.Time        `json:"created_at"`
}

type DailyDigestProduct struct {
	Rank            int
	ProductName     string
	RevenueYuan     float64
	PaidOrders      uint64
	RevenueSharePct float64
}

type DailyDigestSnapshot struct {
	StatDate    string
	PrevDate    string
	Current     query.OverviewRow
	Previous    query.OverviewRow
	Deltas      query.OverviewDeltas
	TopProducts []DailyDigestProduct
}

type EvalOutput struct {
	MetricValue float64              `json:"metric_value"`
	Unit        string               `json:"unit"`
	Triggered   bool                 `json:"triggered"`
	Summary     string               `json:"summary"`
	Details     []map[string]any     `json:"details"`
	SQL         string               `json:"sql,omitempty"`
	DurationMs  int64                `json:"duration_ms"`
	Digest      *DailyDigestSnapshot `json:"-"`
}

type PreviewResult struct {
	EvalOutput
	BacktestSupported bool     `json:"backtest_supported"`
	Backtest24hSlots  int      `json:"backtest_24h_slots"`
	Backtest24hHits   int      `json:"backtest_24h_hits"`
	Backtest24hPeak   *float64 `json:"backtest_24h_peak,omitempty"`
	BacktestNote      string   `json:"backtest_note,omitempty"`
}

type TemplateParam struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Default     any      `json:"default"`
	Options     []string `json:"options,omitempty"`
	Description string   `json:"description"`
}

type TemplateInfo struct {
	Code               string          `json:"code"`
	Name               string          `json:"name"`
	Category           string          `json:"category"`
	Description        string          `json:"description"`
	DefaultComparator  string          `json:"default_comparator"`
	DefaultThreshold   float64         `json:"default_threshold"`
	DefaultIntervalSec int             `json:"default_interval_seconds"`
	Unit               string          `json:"unit"`
	Params             []TemplateParam `json:"params"`
}

func Templates() []TemplateInfo {
	return []TemplateInfo{
		{
			Code:               TplBurstRegistration,
			Name:               "瞬时批量注册/创角",
			Category:           "风控与拉新",
			Description:        "统计最近 N 分钟内的创角次数或去重注册账号数，命中后附带 Top 区服/渠道/IP 分布。",
			DefaultComparator:  "gte",
			DefaultThreshold:   50,
			DefaultIntervalSec: 300,
			Unit:               "个",
			Params: []TemplateParam{
				{Name: "window_minutes", Type: "int", Default: 5, Description: "统计时间窗口（分钟，1~120）"},
				{Name: "entity_mode", Type: "string", Default: "role_create", Options: []string{"role_create", "unique_open_id"}, Description: "role_create=创角事件数，unique_open_id=去重账号数"},
			},
		},
		{
			Code:               TplOnlineZeroOrDrop,
			Name:               "在线降 0 / 骤降 / 快照断流",
			Category:           "实时稳定性",
			Description:        "监测 5 分钟区服在线快照（dwd_server_online），支持汇总降 0、单服降 0、环比骤降%、同比昨日骤降%、快照断流分钟数。",
			DefaultComparator:  "lte",
			DefaultThreshold:   0,
			DefaultIntervalSec: 300,
			Unit:               "人 / % / 分钟",
			Params: []TemplateParam{
				{Name: "mode", Type: "string", Default: "total_zero", Options: []string{"total_zero", "any_server_zero", "drop_pct_vs_prev", "drop_pct_vs_yesterday", "stale_minutes"}, Description: "检测模式：total_zero 汇总在线人数（无快照时视为 0）；any_server_zero 任一活跃区服在线为 0 的服数；drop_pct_vs_prev 较前 N 分钟跌幅%；drop_pct_vs_yesterday 较昨日同刻跌幅%；stale_minutes 最新快照距今分钟数"},
				{Name: "compare_minutes", Type: "int", Default: 15, Description: "drop_pct_vs_prev 对比间隔（分钟，5~180）"},
				{Name: "stale_minutes", Type: "int", Default: 15, Description: "total_zero 判定无快照断流的阈值（分钟，5~180）"},
			},
		},
		{
			Code:               TplRevenueStallOrDrop,
			Name:               "充值断流 / 骤降",
			Category:           "营收监控",
			Description:        "统计最近 N 分钟已成功支付实付金额（元），或较昨日同窗口跌幅百分比。",
			DefaultComparator:  "lte",
			DefaultThreshold:   0,
			DefaultIntervalSec: 600,
			Unit:               "元 / %",
			Params: []TemplateParam{
				{Name: "window_minutes", Type: "int", Default: 60, Description: "统计窗口（分钟，5~1440）"},
				{Name: "mode", Type: "string", Default: "amount_yuan", Options: []string{"amount_yuan", "drop_pct_vs_yesterday"}, Description: "amount_yuan=窗口实付金额(元)，drop_pct_vs_yesterday=较昨日同窗口跌幅%"},
			},
		},
		{
			Code:               TplBigOrder,
			Name:               "大额单笔充值播报",
			Category:           "营收监控",
			Description:        "监测最近 N 分钟内是否存在达到阈值的单笔实付订单，命中后列出订单摘要。",
			DefaultComparator:  "gte",
			DefaultThreshold:   648,
			DefaultIntervalSec: 300,
			Unit:               "元",
			Params: []TemplateParam{
				{Name: "window_minutes", Type: "int", Default: 5, Description: "统计窗口（分钟，1~120）"},
			},
		},
		{
			Code:               TplIngestHealth,
			Name:               "事件采集断流",
			Category:           "数据链路",
			Description:        "检查 dwd_role_event 最新一条事件距当前时间的分钟数，及时发现埋点或 NATS 链路中断。",
			DefaultComparator:  "gte",
			DefaultThreshold:   30,
			DefaultIntervalSec: 300,
			Unit:               "分钟",
			Params:             []TemplateParam{},
		},
		{
			Code:               TplDailyDigest,
			Name:               "定时运营简报",
			Category:           "定时播报",
			Description:        "按 Asia/Shanghai 每日定时向飞书发送昨日核心大盘、新户付费、D1/D7 留存与 Top 5 商品/礼包摘要。",
			DefaultComparator:  "always",
			DefaultThreshold:   0,
			DefaultIntervalSec: 60,
			Unit:               "次/日",
			Params: []TemplateParam{
				{Name: "schedule_time", Type: "string", Default: "09:30", Description: "每日发送时间 HH:MM（Asia/Shanghai）"},
			},
		},
	}
}

func IsValidTemplate(code string) bool {
	for _, t := range Templates() {
		if t.Code == code {
			return true
		}
	}
	return false
}

func Compare(value float64, comparator string, threshold float64) bool {
	const eps = 1e-9
	switch strings.ToLower(strings.TrimSpace(comparator)) {
	case "gt":
		return value > threshold
	case "gte":
		return value >= threshold-eps
	case "lt":
		return value < threshold
	case "lte":
		return value <= threshold+eps
	case "eq":
		return math.Abs(value-threshold) <= eps
	case "neq":
		return math.Abs(value-threshold) > eps
	case "always":
		return true
	default:
		return false
	}
}

func ComparatorLabel(comp string) string {
	switch strings.ToLower(strings.TrimSpace(comp)) {
	case "gt":
		return ">"
	case "gte":
		return ">="
	case "lt":
		return "<"
	case "lte":
		return "<="
	case "eq":
		return "=="
	case "neq":
		return "!="
	case "always":
		return "定时触发"
	default:
		return comp
	}
}

func badReq(msg string) error {
	return fmt.Errorf("%w: %s", ErrBadRequest, msg)
}

// DataScope 只绑定最具体的节点。服组所属的大区仅用于校验，不能作为并集授权。
func (r MonitorRule) DataScope() auth.DataScope {
	scope := auth.DataScope{GameID: r.GameID}
	if r.ServerGroupID > 0 {
		scope.ServerGroupIDs = []int64{r.ServerGroupID}
	} else if r.RegionID > 0 {
		scope.RegionIDs = []int64{r.RegionID}
	}
	return scope
}

func (r MonitorRule) validateBinding() error {
	if r.GameID <= 0 {
		return badReq("game_id 必须为正整数")
	}
	if r.RegionID < 0 || r.ServerGroupID < 0 || (r.ServerGroupID != 0 && r.RegionID == 0) {
		return badReq("region_id 和 server_group_id 不能为负，指定服组必须同时指定大区")
	}
	return nil
}

// ValidateNode 在保存和执行前校验祖先链；元数据不可用时不能降级成整个游戏。
func (r MonitorRule) ValidateNode(cache *meta.Cache) error {
	if err := r.validateBinding(); err != nil {
		return err
	}
	if r.RegionID > 0 && (cache == nil || !cache.ValidNode(r.GameID, r.RegionID, r.ServerGroupID)) {
		return badReq("大区或服组不属于所选游戏或大区")
	}
	f := query.Filter{GameID: r.GameID, Env: r.Env, Scope: r.DataScope(), ServerIDs: r.ServerIDs}
	if err := f.ValidateServers(cache); err != nil {
		return badReq("具体区服与规则范围不匹配")
	}
	return nil
}

func (r MonitorRule) sqlScope(now time.Time) sqlguard.Scope {
	minDate, _, _ := auth.MinQueryDateForDays(r.MaxLookbackDays, now)
	return sqlguard.Scope{
		GameID: r.GameID, DataScope: r.DataScope(), MinDate: minDate, Env: r.Env,
		ChannelAppIDs: r.ChannelAppIDs, ServerIDs: r.ServerIDs,
	}
}

func ValidateRule(r *MonitorRule, minIntervalSec int, allowedViews []string) error {
	if r == nil {
		return badReq("规则不能为空")
	}
	r.Name = strings.TrimSpace(r.Name)
	r.Description = strings.TrimSpace(r.Description)
	r.Env = strings.TrimSpace(r.Env)
	r.RuleType = strings.ToLower(strings.TrimSpace(r.RuleType))
	r.TemplateCode = strings.ToLower(strings.TrimSpace(r.TemplateCode))
	r.Comparator = strings.ToLower(strings.TrimSpace(r.Comparator))
	r.Severity = strings.ToLower(strings.TrimSpace(r.Severity))
	r.CustomSQL = strings.TrimSpace(r.CustomSQL)

	if r.Name == "" || len([]rune(r.Name)) > 160 {
		return badReq("规则名称不能为空且不超过 160 字")
	}
	if err := r.validateBinding(); err != nil {
		return err
	}
	if r.Env != "" && r.Env != "prod" && r.Env != "all" && r.Env != "test" {
		return badReq("env 仅支持空、prod、all 或 test")
	}
	if r.Config == nil {
		r.Config = map[string]any{}
	}
	if r.ChannelAppIDs == nil {
		r.ChannelAppIDs = []int64{}
	}
	if r.ServerIDs == nil {
		r.ServerIDs = []string{}
	}
	ssoIDs, err := NormalizeNotifySSOUserIDs(r.NotifySSOUserIDs)
	if err != nil {
		return err
	}
	r.NotifySSOUserIDs = ssoIDs
	mobiles, err := NormalizeNotifyExtraMobiles(r.NotifyExtraMobiles)
	if err != nil {
		return err
	}
	r.NotifyExtraMobiles = mobiles
	r.NotifyExtraMobileCount = len(r.NotifyExtraMobiles)

	switch r.RuleType {
	case RuleTypeTemplate:
		if !IsValidTemplate(r.TemplateCode) {
			return badReq(fmt.Sprintf("不支持的监控模板: %q", r.TemplateCode))
		}
		if r.TemplateCode == TplDailyDigest {
			r.Comparator = "always"
			if st := cfgString(r.Config, "schedule_time", "09:30"); !validHHMM(st) {
				return badReq("schedule_time 必须为 HH:MM（如 09:30）")
			}
		}
	case RuleTypeSemanticSQL:
		if r.CustomSQL == "" {
			return badReq("semantic_sql 规则必须提供 custom_sql")
		}
		if len(allowedViews) == 0 {
			allowedViews = append(append([]string(nil), sqlguard.AllowedViews...), sqlguard.OptionalViews...)
		}
		if _, _, err := sqlguard.ValidateAndRewriteWithViews(r.CustomSQL, r.sqlScope(time.Now()), 100, allowedViews); err != nil {
			return badReq("custom_sql 未通过只读安全校验: " + err.Error())
		}
	default:
		return badReq("rule_type 仅支持 template 或 semantic_sql")
	}

	switch r.Comparator {
	case "gt", "gte", "lt", "lte", "eq", "neq", "always":
	default:
		return badReq("comparator 仅支持 gt/gte/lt/lte/eq/neq/always")
	}

	if r.Severity == "" {
		r.Severity = SeverityWarning
	}
	switch r.Severity {
	case SeverityInfo, SeverityWarning, SeverityCritical:
	default:
		return badReq("severity 仅支持 info/warning/critical")
	}

	if minIntervalSec < 30 {
		minIntervalSec = 60
	}
	if r.IntervalSeconds == 0 {
		r.IntervalSeconds = 300
	}
	if r.IntervalSeconds < minIntervalSec || r.IntervalSeconds > 86400 {
		return badReq(fmt.Sprintf("interval_seconds 必须在 %d 到 86400 秒之间", minIntervalSec))
	}
	if r.ConsecutiveHits <= 0 {
		r.ConsecutiveHits = 1
	}
	if r.ConsecutiveHits > 10 {
		return badReq("consecutive_hits 必须在 1 到 10 之间")
	}
	if r.CooldownMinutes < 0 {
		r.CooldownMinutes = 0
	}
	if r.CooldownMinutes == 0 && r.TemplateCode != TplDailyDigest {
		r.CooldownMinutes = 30
	}
	if r.CooldownMinutes > 1440 {
		return badReq("cooldown_minutes 必须在 0 到 1440 之间")
	}
	return nil
}

func validHHMM(s string) bool {
	if len(s) != 5 || s[2] != ':' {
		return false
	}
	var h, m int
	if _, err := fmt.Sscanf(s, "%02d:%02d", &h, &m); err != nil {
		return false
	}
	return h >= 0 && h <= 23 && m >= 0 && m <= 59
}

func cfgInt(cfg map[string]any, key string, def, minV, maxV int) int {
	if cfg == nil {
		return def
	}
	raw, ok := cfg[key]
	if !ok || raw == nil {
		return def
	}
	var val int
	switch v := raw.(type) {
	case int:
		val = v
	case int64:
		val = int(v)
	case float64:
		val = int(v)
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return def
		}
		val = int(n)
	default:
		return def
	}
	if val < minV {
		return minV
	}
	if val > maxV {
		return maxV
	}
	return val
}

func cfgString(cfg map[string]any, key, def string) string {
	if cfg == nil {
		return def
	}
	raw, ok := cfg[key]
	if !ok || raw == nil {
		return def
	}
	s, ok := raw.(string)
	if !ok {
		return def
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return def
	}
	return s
}

func truncate(s string, maxRunes int) string {
	rs := []rune(strings.TrimSpace(s))
	if len(rs) <= maxRunes {
		return string(rs)
	}
	return string(rs[:maxRunes])
}
