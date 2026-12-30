package monitor

import (
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/notify"
)

func intPtr(v int) *int { return &v }

func formatIntComma(v uint64) string {
	s := strconv.FormatUint(v, 10)
	return insertCommas(s)
}

func formatFloatComma(v float64, decimals int) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	s := fmt.Sprintf("%.*f", decimals, v)
	parts := strings.SplitN(s, ".", 2)
	out := insertCommas(parts[0])
	if len(parts) == 2 {
		out += "." + parts[1]
	}
	if neg {
		return "-" + out
	}
	return out
}

func insertCommas(digits string) string {
	n := len(digits)
	if n <= 3 {
		return digits
	}
	var b strings.Builder
	rem := n % 3
	if rem > 0 {
		b.WriteString(digits[:rem])
		if n > rem {
			b.WriteByte(',')
		}
	}
	for i := rem; i < n; i += 3 {
		b.WriteString(digits[i : i+3])
		if i+3 < n {
			b.WriteByte(',')
		}
	}
	return b.String()
}

func formatYuan(v float64) string {
	if v < 0 {
		return "-¥" + formatFloatComma(-v, 2)
	}
	return "¥" + formatFloatComma(v, 2)
}

func formatMetricValue(val float64, unit string) string {
	switch unit {
	case "元":
		return formatYuan(val)
	case "%":
		return fmt.Sprintf("%.2f%%", val)
	case "人", "个", "服":
		if math.Abs(val-math.Round(val)) < 1e-6 && val >= 0 {
			return formatIntComma(uint64(math.Round(val))) + " " + unit
		}
		return formatFloatComma(val, 2) + " " + unit
	case "":
		return fmt.Sprintf("%.4g", val)
	default:
		return fmt.Sprintf("%.4g %s", val, unit)
	}
}

func formatDeltaMD(delta *float64) string {
	if delta == nil || math.IsNaN(*delta) || math.IsInf(*delta, 0) {
		return "<font color='grey'>无前日基期</font>"
	}
	if math.Abs(*delta) < 0.01 {
		return "<font color='grey'>持平 0.00%</font>"
	}
	if *delta > 0 {
		return fmt.Sprintf("<font color='green'>↑ +%.2f%%</font>", *delta)
	}
	return fmt.Sprintf("<font color='red'>↓ %.2f%%</font>", *delta)
}

func envDisplayName(env string) string {
	switch env {
	case "prod":
		return "正式服"
	case "test":
		return "测试服"
	case "all":
		return "正式+测试"
	default:
		return "全部环境"
	}
}

func envTagColor(env string) string {
	if env == "prod" {
		return "green"
	}
	return "orange"
}

func envQueryParam(env string) string {
	if env == "prod" {
		return "prod"
	}
	return "all"
}

func templateDisplayName(r MonitorRule) string {
	if r.RuleType == RuleTypeSemanticSQL {
		return "自定义 SQL"
	}
	switch r.TemplateCode {
	case TplBurstRegistration:
		return "注册/创角突发"
	case TplOnlineZeroOrDrop:
		return "在线归零或骤降"
	case TplRevenueStallOrDrop:
		return "充值停滞或骤降"
	case TplBigOrder:
		return "大额订单监控"
	case TplIngestHealth:
		return "数据上报健康"
	case TplDailyDigest:
		return "运营日报"
	default:
		return r.TemplateCode
	}
}

func (e *Engine) gameDisplayName(gameID int64) string {
	if e.meta != nil {
		if g, ok := e.meta.Game(gameID); ok && strings.TrimSpace(g.Name) != "" {
			return strings.TrimSpace(g.Name)
		}
	}
	return fmt.Sprintf("游戏#%d", gameID)
}

func (e *Engine) scopeDisplayParts(r MonitorRule) []string {
	parts := make([]string, 0, 4)
	if r.RegionID > 0 {
		label := fmt.Sprintf("大区#%d", r.RegionID)
		if e.meta != nil {
			if reg, ok := e.meta.Region(r.RegionID); ok && strings.TrimSpace(reg.Name) != "" {
				label = strings.TrimSpace(reg.Name)
			}
		}
		parts = append(parts, label)
	}
	if r.ServerGroupID > 0 {
		label := fmt.Sprintf("服组#%d", r.ServerGroupID)
		if e.meta != nil {
			if sg, ok := e.meta.ServerGroup(r.ServerGroupID); ok && strings.TrimSpace(sg.Name) != "" {
				label = strings.TrimSpace(sg.Name)
			}
		}
		parts = append(parts, label)
	}
	if len(r.ServerIDs) > 0 {
		parts = append(parts, fmt.Sprintf("%d个区服", len(r.ServerIDs)))
	}
	if len(r.ChannelAppIDs) > 0 {
		parts = append(parts, fmt.Sprintf("%d个渠道", len(r.ChannelAppIDs)))
	}
	return parts
}

func buildDashboardURL(base string, params map[string]string) string {
	trimmed := strings.TrimSpace(base)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	q := u.Query()
	for k, v := range params {
		if strings.TrimSpace(v) != "" {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func (e *Engine) baseScopeParams(r MonitorRule) map[string]string {
	params := map[string]string{
		"game_id": strconv.FormatInt(r.GameID, 10),
		"env":     envQueryParam(r.Env),
	}
	if r.RegionID > 0 {
		params["region_id"] = strconv.FormatInt(r.RegionID, 10)
	}
	if r.ServerGroupID > 0 {
		params["server_group_id"] = strconv.FormatInt(r.ServerGroupID, 10)
	}
	return params
}

func (e *Engine) buildCard(r MonitorRule, ev MonitorEvent, out EvalOutput, now time.Time) notify.CardMessage {
	if r.TemplateCode == TplDailyDigest && out.Digest != nil {
		return e.buildDigestCard(r, ev, out.Digest, now)
	}
	return e.buildAlertCard(r, ev, out, now)
}

func (e *Engine) buildDigestCard(r MonitorRule, ev MonitorEvent, d *DailyDigestSnapshot, now time.Time) notify.CardMessage {
	gameName := e.gameDisplayName(r.GameID)
	scopeParts := e.scopeDisplayParts(r)
	scopeText := "全部大区/服组"
	if len(scopeParts) > 0 {
		scopeText = strings.Join(scopeParts, " · ")
	}
	subtitle := fmt.Sprintf("%s · 环比 %s", scopeText, d.PrevDate)
	if ev.EventType == EventTest {
		subtitle = "手动试跑 · " + subtitle
	}

	c := d.Current
	revYuan := float64(c.RevenueCent) / 100.0
	metrics := []notify.CardMetric{
		{
			Label:   "总充值",
			Value:   formatYuan(revYuan),
			Subtext: fmt.Sprintf("%s <font color='grey'>· %s单 / %s人</font>", formatDeltaMD(d.Deltas.RevenueCent), formatIntComma(c.PaidOrders), formatIntComma(c.PayingUsers)),
		},
		{
			Label:   "DAU",
			Value:   formatIntComma(c.DAU),
			Subtext: fmt.Sprintf("%s <font color='grey'>· 前日 %s</font>", formatDeltaMD(d.Deltas.DAU), formatIntComma(d.Previous.DAU)),
		},
		{
			Label:   "新增注册 / 创角",
			Value:   fmt.Sprintf("%s / %s", formatIntComma(c.NewReg), formatIntComma(c.NewRoles)),
			Subtext: fmt.Sprintf("%s <font color='grey'>· 新户付费 %.2f%%</font>", formatDeltaMD(d.Deltas.NewReg), c.NewRegPayRate),
		},
		{
			Label:   "大盘付费率",
			Value:   fmt.Sprintf("%.2f%%", c.PayRate),
			Subtext: fmt.Sprintf("%s <font color='grey'>· ARPU ¥%.2f · ARPPU ¥%.2f</font>", formatDeltaMD(d.Deltas.PayRate), c.ARPU, c.ARPPU),
		},
	}

	summary := fmt.Sprintf(
		"<font color='grey'>留存表现</font>　10m 留存 **%.2f%%**（%s） · 30m 留存 **%.2f%%**（%s）",
		c.Ret10mRate, formatDeltaMD(d.Deltas.Ret10mRate),
		c.Ret30mRate, formatDeltaMD(d.Deltas.Ret30mRate),
	)

	var table *notify.CardTable
	if len(d.TopProducts) > 0 {
		rows := make([]map[string]any, 0, len(d.TopProducts))
		for _, p := range d.TopProducts {
			rows = append(rows, map[string]any{
				"product":      fmt.Sprintf("%d. %s", p.Rank, p.ProductName),
				"revenue_yuan": p.RevenueYuan,
				"orders":       p.PaidOrders,
				"share":        fmt.Sprintf("%.1f%%", p.RevenueSharePct),
			})
		}
		table = &notify.CardTable{
			Title: fmt.Sprintf("**Top %d 商品/礼包**", len(d.TopProducts)),
			Columns: []notify.CardTableColumn{
				{Name: "product", DisplayName: "商品/礼包", DataType: "text", Align: "left", Width: "auto"},
				{Name: "revenue_yuan", DisplayName: "金额", DataType: "number", Align: "right", Width: "auto", Symbol: "¥", Precision: intPtr(2), Separator: true},
				{Name: "orders", DisplayName: "单数", DataType: "number", Align: "right", Width: "auto", Precision: intPtr(0), Separator: true},
				{Name: "share", DisplayName: "占比", DataType: "text", Align: "right", Width: "auto"},
			},
			Rows:     rows,
			PageSize: 5,
		}
	}

	var actions []notify.CardAction
	if strings.TrimSpace(e.cfg.DashboardURL) != "" {
		ovParams := e.baseScopeParams(r)
		ovParams["nav"] = "reference"
		ovParams["tab"] = "overview"
		ovParams["start"] = d.StatDate
		ovParams["end"] = d.StatDate

		ruleParams := e.baseScopeParams(r)
		ruleParams["nav"] = "monitor"
		ruleParams["tab"] = "rules"
		ruleParams["rule_id"] = strconv.FormatUint(r.ID, 10)

		actions = []notify.CardAction{
			{Text: "查看昨日大盘", URL: buildDashboardURL(e.cfg.DashboardURL, ovParams), Type: "primary_filled"},
			{Text: "管理监控规则", URL: buildDashboardURL(e.cfg.DashboardURL, ruleParams), Type: "default"},
		}
	}

	return notify.CardMessage{
		Title:    fmt.Sprintf("📊 运营日报：%s", r.Name),
		Subtitle: subtitle,
		Template: notify.TemplateForSeverity(ev.EventType, r.Severity),
		Tags: []notify.CardTag{
			{Text: gameName, Color: "blue"},
			{Text: envDisplayName(r.Env), Color: envTagColor(r.Env)},
			{Text: d.StatDate, Color: "wathet"},
		},
		Metrics:    metrics,
		SummaryMD:  summary,
		Table:      table,
		Actions:    actions,
		FooterNote: fmt.Sprintf("规则 #%d · %s · Asia/Shanghai", r.ID, now.In(ch.ShanghaiLoc).Format("2006-01-02 15:04:05")),
	}
}

func (e *Engine) buildAlertCard(r MonitorRule, ev MonitorEvent, out EvalOutput, now time.Time) notify.CardMessage {
	gameName := e.gameDisplayName(r.GameID)
	scopeParts := e.scopeDisplayParts(r)
	subtitle := "全部大区/服组"
	if len(scopeParts) > 0 {
		subtitle = strings.Join(scopeParts, " · ")
	}

	prefix := "🔔 监控告警"
	statusText := "监控告警"
	statusColor := "orange"
	switch ev.EventType {
	case EventRecovered:
		prefix = "✅ 告警已恢复"
		statusText = "已恢复"
		statusColor = "green"
	case EventDigest:
		prefix = "📊 运营日报"
		statusText = "运营日报"
		statusColor = "wathet"
	case EventTest:
		prefix = "🧪 规则手动试跑"
		statusText = "手动试跑"
		statusColor = "wathet"
	default:
		if r.Severity == SeverityCritical {
			prefix = "🚨 严重告警"
			statusText = "严重告警"
			statusColor = "red"
		} else if r.Severity != SeverityWarning {
			statusText = "监控通知"
			statusColor = "neutral"
		}
	}

	metrics := []notify.CardMetric{
		{
			Label:   "当前指标值",
			Value:   formatMetricValue(out.MetricValue, out.Unit),
			Subtext: fmt.Sprintf("<font color='grey'>%s</font>", templateDisplayName(r)),
		},
		{
			Label:   "触发阈值",
			Value:   fmt.Sprintf("%s %s", ComparatorLabel(r.Comparator), formatMetricValue(r.Threshold, out.Unit)),
			Subtext: fmt.Sprintf("<font color='grey'>连击 %d 次 · 冷却 %d 分</font>", r.ConsecutiveHits, r.CooldownMinutes),
		},
	}

	var table *notify.CardTable
	if r.TemplateCode != TplDailyDigest && len(out.Details) > 0 {
		table = buildAlertTable(r, out.Details)
	}

	var actions []notify.CardAction
	if strings.TrimSpace(e.cfg.DashboardURL) != "" {
		evParams := e.baseScopeParams(r)
		evParams["nav"] = "monitor"
		evParams["tab"] = "events"
		evParams["rule_id"] = strconv.FormatUint(r.ID, 10)
		actions = append(actions, notify.CardAction{
			Text: "查看告警记录",
			URL:  buildDashboardURL(e.cfg.DashboardURL, evParams),
			Type: "primary_filled",
		})

		switch r.TemplateCode {
		case TplOnlineZeroOrDrop, TplBurstRegistration, TplRevenueStallOrDrop, TplBigOrder:
			rtParams := e.baseScopeParams(r)
			rtParams["nav"] = "reference"
			rtParams["tab"] = "realtime"
			actions = append(actions, notify.CardAction{
				Text: "查看实时盯盘",
				URL:  buildDashboardURL(e.cfg.DashboardURL, rtParams),
				Type: "default",
			})
		default:
			ruleParams := e.baseScopeParams(r)
			ruleParams["nav"] = "monitor"
			ruleParams["tab"] = "rules"
			ruleParams["rule_id"] = strconv.FormatUint(r.ID, 10)
			actions = append(actions, notify.CardAction{
				Text: "管理监控规则",
				URL:  buildDashboardURL(e.cfg.DashboardURL, ruleParams),
				Type: "default",
			})
		}
	}

	return notify.CardMessage{
		Title:    fmt.Sprintf("%s：%s", prefix, r.Name),
		Subtitle: subtitle,
		Template: notify.TemplateForSeverity(ev.EventType, r.Severity),
		Tags: []notify.CardTag{
			{Text: gameName, Color: "blue"},
			{Text: envDisplayName(r.Env), Color: envTagColor(r.Env)},
			{Text: statusText, Color: statusColor},
		},
		Metrics:    metrics,
		SummaryMD:  strings.TrimSpace(out.Summary),
		Table:      table,
		Actions:    actions,
		FooterNote: fmt.Sprintf("规则 #%d · %s · Asia/Shanghai", r.ID, now.In(ch.ShanghaiLoc).Format("2006-01-02 15:04:05")),
	}
}

func buildAlertTable(r MonitorRule, details []map[string]any) *notify.CardTable {
	if len(details) == 0 {
		return nil
	}
	if len(details) > 5 {
		details = details[:5]
	}

	if r.RuleType == RuleTypeTemplate {
		switch r.TemplateCode {
		case TplBurstRegistration:
			rows := make([]map[string]any, 0, len(details))
			for _, row := range details {
				rows = append(rows, map[string]any{
					"server_id": strVal(row["server_id"]),
					"channel":   strVal(row["channel"]),
					"ip":        strVal(row["ip"]),
					"creates":   numOrZero(row["creates"]),
					"open_ids":  numOrZero(row["open_ids"]),
				})
			}
			return &notify.CardTable{
				Title: fmt.Sprintf("**异常来源明细（Top %d）**", len(rows)),
				Columns: []notify.CardTableColumn{
					{Name: "server_id", DisplayName: "区服", DataType: "text"},
					{Name: "channel", DisplayName: "渠道", DataType: "text"},
					{Name: "ip", DisplayName: "IP", DataType: "text"},
					{Name: "creates", DisplayName: "创角数", DataType: "number", Align: "right", Precision: intPtr(0), Separator: true},
					{Name: "open_ids", DisplayName: "账号数", DataType: "number", Align: "right", Precision: intPtr(0), Separator: true},
				},
				Rows:     rows,
				PageSize: 5,
			}

		case TplOnlineZeroOrDrop:
			rows := make([]map[string]any, 0, len(details))
			for _, row := range details {
				srvID := strVal(row["server_id"])
				srvName := strVal(row["server_name"])
				if srvName == "" {
					srvName = srvID
				}
				rows = append(rows, map[string]any{
					"server_name":  srvName,
					"server_id":    srvID,
					"online_count": numOrZero(row["online_count"]),
				})
			}
			return &notify.CardTable{
				Title: "**区服在线明细**",
				Columns: []notify.CardTableColumn{
					{Name: "server_name", DisplayName: "区服", DataType: "text"},
					{Name: "server_id", DisplayName: "服ID", DataType: "text"},
					{Name: "online_count", DisplayName: "在线人数", DataType: "number", Align: "right", Precision: intPtr(0), Separator: true},
				},
				Rows:     rows,
				PageSize: 5,
			}

		case TplBigOrder:
			rows := make([]map[string]any, 0, len(details))
			for _, row := range details {
				rows = append(rows, map[string]any{
					"product_name": strVal(row["product_name"]),
					"amount_yuan":  numOrZero(row["amount_yuan"]),
					"server_id":    strVal(row["server_id"]),
					"role_id":      strVal(row["role_id"]),
				})
			}
			return &notify.CardTable{
				Title: fmt.Sprintf("**大额订单明细（Top %d）**", len(rows)),
				Columns: []notify.CardTableColumn{
					{Name: "product_name", DisplayName: "商品/礼包", DataType: "text"},
					{Name: "amount_yuan", DisplayName: "金额", DataType: "number", Align: "right", Symbol: "¥", Precision: intPtr(2), Separator: true},
					{Name: "server_id", DisplayName: "区服", DataType: "text"},
					{Name: "role_id", DisplayName: "角色ID", DataType: "text"},
				},
				Rows:     rows,
				PageSize: 5,
			}
		}
	}

	// 兜底 / 自定义 SQL：按固定排序挑选最多 5 列，避免 map 随机顺序。
	keySet := make(map[string]struct{})
	for _, row := range details {
		for k := range row {
			if k == "summary" {
				continue
			}
			keySet[k] = struct{}{}
		}
	}
	if len(keySet) == 0 {
		return nil
	}
	keys := make([]string, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > 5 {
		keys = keys[:5]
	}

	cols := make([]notify.CardTableColumn, 0, len(keys))
	for _, k := range keys {
		cols = append(cols, notify.CardTableColumn{
			Name:        k,
			DisplayName: k,
			DataType:    "text",
			Align:       "left",
		})
	}
	rows := make([]map[string]any, 0, len(details))
	for _, row := range details {
		m := make(map[string]any, len(keys))
		for _, k := range keys {
			m[k] = strVal(row[k])
		}
		rows = append(rows, m)
	}
	return &notify.CardTable{
		Title:    fmt.Sprintf("**查询明细（Top %d）**", len(rows)),
		Columns:  cols,
		Rows:     rows,
		PageSize: 5,
	}
}

func strVal(v any) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprintf("%v", v))
}

func numOrZero(v any) float64 {
	f, err := toFloat(v)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return f
}
