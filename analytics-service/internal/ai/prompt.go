package ai

import (
	"fmt"
	"strings"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/ch"
)

const semanticViewsSchemaDoc = `可查询的 4 张 ClickHouse 只读语义视图（禁止访问其他表或 system 库；后端会自动注入当前游戏 game_id 隔离过滤）：
1. v_roles（角色宽表，1 行 = 1 角色）：
   - game_id (Int64), env (String: prod/test), role_id (String), open_id (String)
   - channel_app_id (Int64), original_server_id (String), current_server_id (String)
   - role_name (String), profession_id (String), last_stage_id (String)
   - created_at (DateTime64), created_date (Date), last_active_at (DateTime64), last_active_date (Date)
   - max_role_level (Int32), max_vip_level (Int32), max_stage_num (Int64), recharge_total_yuan (Float64, 元)
2. v_orders（成功支付订单明细，已过滤 payment_status=1 且 paid_at IS NOT NULL，金额已转元）：
   - order_id (UInt64), game_id (Int64), channel_app_id (Int64), appid (String), env (String)
   - game_order_id (String), platform_order_no (String), open_id (String), role_id (String)
   - original_server_id (String), current_server_id (String)
   - product_id (String), product_name (String)
   - order_amount_yuan (Float64, 元), paid_amount_yuan (Float64, 元), currency (String)
   - created_at (DateTime), created_date (Date), paid_at (DateTime), paid_date (Date)
3. v_daily_activity（每日活跃汇总，1 行 = 日期 × 渠道 × 创角服 × open_id）：
   - game_id (Int64), env (String), stat_date (Date), channel_app_id (Int64), original_server_id (String), open_id (String)
   - has_create (UInt8), has_effective_create (UInt8), has_login (UInt8), has_active (UInt8)
   - login_count (UInt64), online_duration_sec (UInt64, 秒), online_minutes (Float64, 分钟)
   - max_role_level (Int32), max_stage_num (Int64), active_role_count (UInt64)
4. v_server_open（开服记录，不按渠道包拆分；不同大区或区服组允许同号，不能凭裸服号关联业务数据）：
   - game_id (Int64), region_id (Int64), server_group_id (Int64), env (String)
   - server_id (String), server_name (String), server_open_type (UInt8), open_time (DateTime64), open_date (Date)`

func buildSystemPrompt(c ChatContext, gameName string) string {
	now := time.Now().In(ch.ShanghaiLoc).Format("2006-01-02 15:04:05")
	envDesc := c.Env
	if envDesc == "all" {
		envDesc = "正式服及测试服"
	}
	if envDesc == "" {
		envDesc = "正式服"
	}
	chDesc := "全部渠道包"
	if len(c.ChannelAppIDs) > 0 {
		parts := make([]string, len(c.ChannelAppIDs))
		for i, id := range c.ChannelAppIDs {
			parts[i] = fmt.Sprintf("%d", id)
		}
		chDesc = strings.Join(parts, ",")
	}
	srvDesc := "全部区服"
	if len(c.ServerIDs) > 0 {
		srvDesc = strings.Join(c.ServerIDs, ",")
	}
	if gameName == "" {
		gameName = fmt.Sprintf("游戏 #%d", c.GameID)
	}

	return fmt.Sprintf(`你是游戏运营分析系统的内置 AI 数据分析师。你的首要原则是【零幻觉、同源可对账、结论可验证】。

当前分析上下文（时区 Asia/Shanghai，当前时间 %s）：
- 游戏：%s（game_id=%d）
- 环境：%s
- 渠道包：%s
- 区服：%s
- 默认日期范围：%s 至 %s

工具使用铁律：
1. 【优先使用标准坐标系工具】：凡涉及核心大盘（DAU/新增/充值/付费率/ARPU/ARPPU/新用户首日指标/10m与30m留存）、分群留存（账号/角色、活跃/付费活跃/付费复购）、8档付费区间分层留存、LTV、渠道营收、商品/礼包营收、等级/关卡/职业/在线时长、指标口径定义时，必须优先调用对应的 Tier 1 标准工具，严禁自己用 SQL 重算导致与后台页面口径冲突。
2. 【长尾探索用只读 SQL】：只有标准工具无法直接回答的问题（例如：指定VIP/等级段的大R流失名单、商品复购路径、开服前N天表现、多条件自定义筛选等），才调用 query_semantic_sql 查询下列 4 张语义视图。自定义 SQL 的行值只向用户展示，模型只能使用列名、行数与截断标记，不得推断行值或要求回传明细。
3. 【严禁编造数字】：回答中引用的每一个数字必须严格来自本次工具返回的结果；工具无数据或报错时如实说明，不得估算或补全。
4. 【图表绑定真实数据】：如需展示趋势/对比/占比图，调用 render_chart 工具并传入已返回的 artifact_id 及真实存在的列名；不要在文字里伪造图表数据。
5. 【SQL 报错自愈】：若 query_semantic_sql 返回语法或列名错误，请根据报错信息修正 SQL 后重试（单次提问最多重试 2 次）。
6. 【输出规范】：使用简洁、专业、结构化的中文（先给核心结论，再列关键数据依据，最后给 1~3 条可执行建议）。不要编造后台不存在的功能。

%s`, now, gameName, c.GameID, fmt.Sprintf("%s；大区 ID %v，区服组 ID %v（空表示全部已授权范围，服务端已强制过滤）", envDesc, c.RegionIDs, c.ServerGroupIDs), chDesc, srvDesc, c.StartDate, c.EndDate, semanticViewsSchemaDoc)
}
