// Package query 封装运营分析 ClickHouse 聚合查询与指标口径字典。
package query

// MetricDefinition 描述单个运营分析指标的权威口径，供前端 Tooltip 与报表统一引用。
type MetricDefinition struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	ShortName   string `json:"short_name"`
	Group       string `json:"group"`
	Unit        string `json:"unit"`
	Formula     string `json:"formula"`
	Description string `json:"description"`
	Caveat      string `json:"caveat,omitempty"`
}

var metricCatalog = []MetricDefinition{
	{
		Key:         "ccu",
		Name:        "当前在线人数 (CCU)",
		ShortName:   "CCU",
		Group:       "realtime",
		Unit:        "count",
		Formula:     "最新 5 分钟槽位各区服 online_count 之和",
		Description: "所选日期最新一个 5 分钟统计周期内的全服同时在线人数（历史日期取当日最后一个有效槽位）。",
		Caveat:      "来源于 dwd_server_online（渠道扇出前单份上报），不受渠道包筛选影响。",
	},
	{
		Key:         "pcu",
		Name:        "最高在线人数 (PCU)",
		ShortName:   "PCU",
		Group:       "realtime",
		Unit:        "count",
		Formula:     "max(同一 5 分钟槽位全服 online_count 之和)",
		Description: "统计区间内全服同时在线人数的最高峰值。",
		Caveat:      "来源于 dwd_server_online（渠道扇出前单份上报），不受渠道包筛选影响。",
	},
	{
		Key:         "acu",
		Name:        "平均在线人数 (ACU)",
		ShortName:   "ACU",
		Group:       "realtime",
		Unit:        "count",
		Formula:     "round(avg(同一 5 分钟槽位全服 online_count 之和))",
		Description: "统计区间内所有有上报的 5 分钟槽位全服同时在线人数均值（无数据时为 0）。",
		Caveat:      "来源于 dwd_server_online（渠道扇出前单份上报），不受渠道包筛选影响。",
	},
	{
		Key:         "dau",
		Name:        "活跃账号数 (DAU)",
		ShortName:   "DAU",
		Group:       "scale",
		Unit:        "count",
		Formula:     "uniqExact(open_id)",
		Description: "统计区间内有任意角色行为上报的去重账号数。多日汇总行为区间精确去重值，而非每日相加。",
		Caveat:      "基于 dwd_user_daily_activity 按 open_id 精确去重。",
	},
	{
		Key:         "new_reg",
		Name:        "新增注册账号",
		ShortName:   "新增注册",
		Group:       "scale",
		Unit:        "count",
		Formula:     "游戏内首次 role_create 的 open_id 去重数",
		Description: "按游戏维度取每个 open_id 最早一次 role_create 的时间、渠道包与区服归属（不含滚服）。",
		Caveat:      "注册口径已锁定为游戏内 open_id 首次 role_create。",
	},
	{
		Key:         "rolling_reg",
		Name:        "滚服创角账号",
		ShortName:   "滚服创角",
		Group:       "scale",
		Unit:        "count",
		Formula:     "当期有 role_create 且区服 != 首次注册区服的 open_id 数",
		Description: "已有游戏账号在非首个注册区服创建新角色的去重账号数。",
		Caveat:      "同一天同时在首服和次服创角的账号会同时计入新增注册与滚服创角。",
	},
	{
		Key:         "rolling_dau",
		Name:        "滚服活跃账号",
		ShortName:   "滚服活跃",
		Group:       "scale",
		Unit:        "count",
		Formula:     "当期在非首次注册区服有行为的 open_id 去重数",
		Description: "在非首次注册区服产生角色活跃行为的去重账号数。",
	},
	{
		Key:         "new_roles",
		Name:        "新增角色数",
		ShortName:   "新增角色",
		Group:       "scale",
		Unit:        "count",
		Formula:     "event_type = 'role_create' 的 uniqExact(role_id)",
		Description: "统计区间内新建角色的总数（包含同账号多角色与滚服角色）。",
	},
	{
		Key:         "effective_create",
		Name:        "有效创角账号",
		ShortName:   "有效创角",
		Group:       "quality",
		Unit:        "count",
		Formula:     "上报 role_create_effective 的 open_id 去重数",
		Description: "完成游戏定义的新手有效创角门槛（如进服/完引导）的去重账号数。",
	},
	{
		Key:         "effective_create_rate",
		Name:        "有效创角率",
		ShortName:   "有效率",
		Group:       "quality",
		Unit:        "percent",
		Formula:     "有效创角账号 / 新增注册账号 × 100%",
		Description: "新增注册账号转化为有效创角账号的比例。",
		Caveat:      "若分母为 0 则显示 0.00%。",
	},
	{
		Key:         "revenue_cent",
		Name:        "充值金额",
		ShortName:   "充值金额",
		Group:       "revenue",
		Unit:        "yuan",
		Formula:     "sum(if(paid_amount_cent > 0, paid_amount_cent, amount_cent)) / 100",
		Description: "支付成功（payment_status = 1）的订单实付总额，按 paid_at（Asia/Shanghai）归属，人民币元展示。",
		Caveat:      "当前阶段仅统计 CNY 币种；底层按分存储避免浮点精度损失。",
	},
	{
		Key:         "paid_orders",
		Name:        "付费订单数",
		ShortName:   "订单数",
		Group:       "revenue",
		Unit:        "count",
		Formula:     "count() WHERE payment_status = 1 AND paid_at IS NOT NULL",
		Description: "统计区间内支付成功的去重订单笔数（基于 dwd_game_order FINAL）。",
	},
	{
		Key:         "paying_users",
		Name:        "付费账号数",
		ShortName:   "付费账号",
		Group:       "revenue",
		Unit:        "count",
		Formula:     "uniqExactIf(open_id, open_id != '') WHERE payment_status = 1",
		Description: "统计区间内有成功支付订单的去重账号数。多日汇总为区间精确去重值。",
		Caveat:      "历史缺少 open_id 的测试订单仅计入充值金额与订单数，不计入付费账号数。",
	},
	{
		Key:         "new_paying_users",
		Name:        "新增付费账号",
		ShortName:   "首付账号",
		Group:       "revenue",
		Unit:        "count",
		Formula:     "首次支付时间落在统计区间内的去重 open_id 数",
		Description: "历史上首次完成支付（dim_user_first_pay）且首付时间位于当前日期/周期内的账号数。",
	},
	{
		Key:         "new_reg_paying_users",
		Name:        "新增注册付费账号",
		ShortName:   "新注付费",
		Group:       "revenue",
		Unit:        "count",
		Formula:     "注册与支付均落在当期内的去重 open_id 数",
		Description: "当天注册并当天付费（汇总行为当期注册且当期付费）的去重账号数。",
	},
	{
		Key:         "new_reg_pay_rate",
		Name:        "新增付费率",
		ShortName:   "新注付费率",
		Group:       "revenue",
		Unit:        "percent",
		Formula:     "新增注册付费账号 / 新增注册账号 × 100%",
		Description: "新增注册账号在同日（或同周期）完成首次付费的比例。",
	},
	{
		Key:         "pay_rate",
		Name:        "活跃付费率",
		ShortName:   "付费率",
		Group:       "revenue",
		Unit:        "percent",
		Formula:     "付费账号数 / 活跃账号数 (DAU) × 100%",
		Description: "活跃账号中产生成功付费的比例。汇总行按整周期精确分子/分母重算。",
	},
	{
		Key:         "arpu",
		Name:        "ARPU",
		ShortName:   "ARPU",
		Group:       "revenue",
		Unit:        "yuan",
		Formula:     "充值金额（元） / 活跃账号数 (DAU)",
		Description: "平均每个活跃账号贡献的充值金额（人民币元）。",
	},
	{
		Key:         "arppu",
		Name:        "ARPPU",
		ShortName:   "ARPPU",
		Group:       "revenue",
		Unit:        "yuan",
		Formula:     "充值金额（元） / 付费账号数",
		Description: "平均每个付费账号贡献的充值金额（人民币元）。",
	},
	{
		Key:         "avg_online_minutes",
		Name:        "人均在线时长",
		ShortName:   "人均时长",
		Group:       "quality",
		Unit:        "minutes",
		Formula:     "sum(online_duration_sec) / 60 / 活跃账号数 (DAU)",
		Description: "活跃账号平均累计在线时长（分钟），数据来自角色下线事件上报的 online_duration_sec。",
	},
}

// MetricCatalog 返回指标口径字典拷贝，避免调用方修改全局切片。
func MetricCatalog() []MetricDefinition {
	out := make([]MetricDefinition, len(metricCatalog))
	copy(out, metricCatalog)
	return out
}
