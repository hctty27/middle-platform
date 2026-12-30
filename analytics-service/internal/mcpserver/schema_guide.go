package mcpserver

import (
	"fmt"
	"strings"
)

// BuildSchemaGuideMarkdown 生成运营分析语义视图字段说明、口径规范与 MCP 使用指南。
func BuildSchemaGuideMarkdown(allowedViews []string) string {
	hasOnline := false
	for _, v := range allowedViews {
		if v == "v_server_online" {
			hasOnline = true
		}
	}
	var sb strings.Builder
	sb.WriteString("# 游戏运营分析 MCP 语义视图与口径指南\n\n")
	sb.WriteString("## 1. 通用口径与避坑规范\n")
	sb.WriteString("- **数据范围**：查询默认正式服，`env=all` 包含测试服。用 `region_ids` 和 `server_group_ids` 进一步缩小范围。每个视图均强制按授权过滤；角色、订单和活跃按游戏及环境下的渠道包当前绑定归属。开服、在线按原生大区和组统计，不按渠道包拆分。具体服请将 get_filters 返回的 server_key 原样传入 server_ids，裸服号会匹配授权范围内所有同号服。限定大区或区服组时无归属数据不计入。监控使用单个 `region_id` 和可选的 `server_group_id`。\n")
	sb.WriteString("- **可查数据期限**：受限个人账号仅可查询最近 N 天（默认 45 天，含今日，`Asia/Shanghai`）的数据；具体上限和最早日期可从 `get_filters` 返回的 `max_lookback_days` / `min_query_date` 查看。语义 SQL 会自动对 `v_daily_activity`、`v_orders`、`v_server_online` 与 `v_roles`（按 `created_date`）注入最早日期过滤。\n")
	sb.WriteString("- **时区**：全部时间字段统一使用 `Asia/Shanghai`。\n")
	sb.WriteString("- **账号 vs 角色**：`open_id` 代表玩家账号（跨服/滚服去重）；`role_id` 代表具体角色。\n")
	sb.WriteString("- **合服区服语义**：`original_server_id` 为创角/订单发生时的原始区服（合服不变，归因/留存统计首选）；`current_server_id` 为合服后的当前所在区服。\n")
	sb.WriteString("- **充值口径**：`v_orders` 已自动去重且仅包含 `payment_status = 1 AND paid_at IS NOT NULL` 的成功支付订单；`paid_amount_yuan` 与 `order_amount_yuan` 单位均为 **元**。\n")
	sb.WriteString("- **标准工具优先**：大盘、留存、LTV、渠道、商品/礼包、行为流失与实时数据请优先调用对应标准聚合工具，确保与参考看板 100% 同源无偏差；仅长尾需求使用 `query_semantic_sql`。\n\n")

	sb.WriteString("## 2. 可用只读语义视图\n")
	sb.WriteString("当前已启用视图：`" + strings.Join(allowedViews, "`, `") + "`\n\n")

	sb.WriteString("### `v_roles`（角色宽表视图，主键 `(env, role_id)`）\n")
	sb.WriteString("| 字段 | 说明 |\n|---|---|\n")
	sb.WriteString("| `game_id` | 游戏 ID（服务端强制注入隔离） |\n")
	sb.WriteString("| `env` | 环境：`prod` / `test` |\n")
	sb.WriteString("| `role_id` | 角色 ID |\n")
	sb.WriteString("| `open_id` | 账号 ID |\n")
	sb.WriteString("| `channel_app_id` | 渠道包 ID（可经 `get_filters` 映射名称） |\n")
	sb.WriteString("| `original_server_id` | 创角原始区服 ID |\n")
	sb.WriteString("| `current_server_id` | 合服后当前区服 ID |\n")
	sb.WriteString("| `role_name` / `profession_id` / `last_stage_id` | 角色名 / 职业 ID / 最新关卡 ID |\n")
	sb.WriteString("| `created_at` / `created_date` | 创角时间 / 创角日期 |\n")
	sb.WriteString("| `last_active_at` / `last_active_date` | 最后活跃时间 / 日期 |\n")
	sb.WriteString("| `max_role_level` / `max_vip_level` / `max_stage_num` | 历史最高等级 / VIP / 关卡编号 |\n")
	sb.WriteString("| `recharge_total_yuan` | 累计充值金额（元） |\n\n")

	sb.WriteString("### `v_orders`（成功充值订单明细视图，主键 `order_id`）\n")
	sb.WriteString("| 字段 | 说明 |\n|---|---|\n")
	sb.WriteString("| `order_id` / `game_order_id` / `platform_order_no` | 中台 / 游戏 / 平台订单号 |\n")
	sb.WriteString("| `game_id` / `channel_app_id` / `appid` / `env` | 归属维度 |\n")
	sb.WriteString("| `open_id` / `role_id` | 付费账号 / 角色 |\n")
	sb.WriteString("| `original_server_id` / `current_server_id` | 原始区服 / 当前区服 |\n")
	sb.WriteString("| `product_id` / `product_name` | 商品/礼包 ID 与名称 |\n")
	sb.WriteString("| `order_amount_yuan` / `paid_amount_yuan` / `currency` | 订单金额（元）/ 实付金额（元）/ 币种 |\n")
	sb.WriteString("| `created_at` / `created_date` / `paid_at` / `paid_date` | 下单与支付时间/日期 |\n\n")

	sb.WriteString("### `v_daily_activity`（每日活跃汇总视图，粒度：日期×渠道×原始服×open_id）\n")
	sb.WriteString("| 字段 | 说明 |\n|---|---|\n")
	sb.WriteString("| `stat_date` | 统计日期 |\n")
	sb.WriteString("| `game_id` / `env` / `channel_app_id` / `original_server_id` / `open_id` | 维度键 |\n")
	sb.WriteString("| `has_create` / `has_effective_create` / `has_login` / `has_active` | 当日是否创角/有效创角/登录/活跃（0/1） |\n")
	sb.WriteString("| `login_count` | 当日登录次数 |\n")
	sb.WriteString("| `online_duration_sec` / `online_minutes` | 当日在线时长（秒/分钟） |\n")
	sb.WriteString("| `max_role_level` / `max_stage_num` / `active_role_count` | 最高等级 / 最高关卡 / 活跃角色数 |\n\n")

	sb.WriteString("### `v_server_open`（开服记录视图，主键 `(game_id, env, region_id, server_group_id, server_id)`）\n")
	sb.WriteString("| 字段 | 说明 |\n|---|---|\n")
	sb.WriteString("| `game_id` / `region_id` / `server_group_id` / `env` | 游戏/大区/服组/环境 |\n")
	sb.WriteString("| `server_id` / `server_name` / `server_open_type` | 区服 ID / 区服名 / 开服类型 |\n")
	sb.WriteString("| `open_time` / `open_date` | 开服时间 / 日期 |\n\n")

	if hasOnline {
		sb.WriteString("### `v_server_online`（5 分钟区服在线快照视图）\n")
		sb.WriteString("| 字段 | 说明 |\n|---|---|\n")
		sb.WriteString("| `game_id` / `region_id` / `server_group_id` / `env` | 游戏/大区/服组/环境 |\n")
		sb.WriteString("| `server_id` / `server_name` | 区服 ID / 区服名 |\n")
		sb.WriteString("| `stat_time_5m` / `stat_date` | 5 分钟时间槽 / 日期 |\n")
		sb.WriteString("| `online_count` | 总在线人数 |\n")
		sb.WriteString("| `ios_online_count` / `android_online_count` / `pc_online_count` / `h5_online_count` / `other_online_count` | 分端在线人数 |\n\n")
	}

	sb.WriteString("## 3. 指令式监控规则创建标准流程\n")
	sb.WriteString("当用户通过自然语言要求创建监控告警（如“监控测试服瞬时批量注册”“监控微信大区在线降 0 并推飞书”）时，请严格按以下 4 步执行：\n")
	sb.WriteString("1. **范围消歧**：依次调用 `list_games`、`get_filters`（查 `regions` / `server_groups` / `channel_apps` / `servers` / `envs`）与 `list_monitor_recipients`（获取可接收该规则飞书应用私聊通知的同事 `sso_user_id` 及飞书可达状态），绝不臆测 ID。个人 Key 创建规则时未指定通知人默认通知本人。\n")
	sb.WriteString("2. **模板匹配**：优先调用 `list_monitor_templates` 选用内置模板（`burst_registration` / `online_zero_or_drop` / `revenue_stall_or_drop` / `big_order` / `ingest_health` / `daily_digest`）；模板不覆盖时才使用 `rule_type: \"semantic_sql\"`。\n")
	sb.WriteString("3. **强制试跑回测**：先调用 `preview_monitor_rule` 检查当前实测值及过去 24 小时模拟命中次数，向用户汇报是否容易误报或刷屏。\n")
	sb.WriteString("4. **创建并回显摘要**：调用 `create_monitor_rule` 保存规则，清晰回显规则 ID、范围、阈值、检测周期、连续命中防抖次数、冷却时间及推送群名。\n\n")
	sb.WriteString(fmt.Sprintf("> 提示：自定义 SQL 仅支持单条 SELECT/WITH，单次返回上限 500 行（监控评估上限 100 行），强制 `WHERE game_id = <目标游戏>`。\n"))
	return sb.String()
}
