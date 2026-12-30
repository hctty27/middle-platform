export interface McpClientSecondarySnippet {
  label: string
  filenameHint: string
  content: string
}

export interface McpClientSnippet {
  id: 'opencode' | 'claude-code' | 'codex' | 'generic'
  label: string
  filenameHint: string
  content: string
  secondary?: McpClientSecondarySnippet
}

export function buildMcpEndpoint(origin: string): string {
  const clean = (origin || '').replace(/\/+$/, '')
  return `${clean}/api/analytics/mcp`
}

export function buildMcpSnippets(endpoint: string, apiKey: string): McpClientSnippet[] {
  const key = apiKey.trim() || '<YOUR_MCP_API_KEY>'
  const opencode = JSON.stringify({
    $schema: 'https://opencode.ai/config.json',
    mcp: {
      'ops-analytics': {
        type: 'remote',
        url: endpoint,
        enabled: true,
        headers: {
          Authorization: `Bearer ${key}`
        }
      }
    }
  }, null, 2)

  const claudeCli = `claude mcp add --transport http ops-analytics "${endpoint}" --header "Authorization: Bearer ${key}"`
  const claudeJson = JSON.stringify({
    mcpServers: {
      'ops-analytics': {
        type: 'http',
        url: endpoint,
        headers: {
          Authorization: `Bearer ${key}`
        }
      }
    }
  }, null, 2)

  const codexToml = [
    '[mcp_servers.ops_analytics]',
    `url = "${endpoint}"`,
    'bearer_token_env_var = "OPS_ANALYTICS_MCP_TOKEN"'
  ].join('\n')
  const codexEnv = `export OPS_ANALYTICS_MCP_TOKEN="${key}"`

  const generic = JSON.stringify({
    mcpServers: {
      'ops-analytics': {
        url: endpoint,
        headers: {
          Authorization: `Bearer ${key}`
        }
      }
    }
  }, null, 2)

  return [
    { id: 'opencode', label: 'OpenCode', filenameHint: 'opencode.json', content: opencode },
    {
      id: 'claude-code',
      label: 'Claude Code',
      filenameHint: 'CLI 命令',
      content: claudeCli,
      secondary: {
        label: '或写入项目根目录',
        filenameHint: '.mcp.json',
        content: claudeJson
      }
    },
    {
      id: 'codex',
      label: 'Codex',
      filenameHint: '~/.codex/config.toml',
      content: codexToml,
      secondary: {
        label: '启动前在终端设置环境变量（勿提交至仓库）',
        filenameHint: '环境变量',
        content: codexEnv
      }
    },
    { id: 'generic', label: '通用 HTTP MCP（Cursor / Antigravity / Workbuddy 等）', filenameHint: 'mcp.json', content: generic }
  ]
}

export type McpPromptCategory = 'query' | 'monitor' | 'monitor-read'

export function buildExamplePrompts(category: McpPromptCategory, gameName?: string): string[] {
  const target = (gameName || '').trim() || '当前游戏'
  if (category === 'monitor') {
    return [
      `帮我查下「${target}」的筛选范围和可通知同事，然后监控测试服 5 分钟内瞬时批量注册超过 50 个，先回测最近 24 小时会不会误报，再创建规则并通知我本人。`,
      `监控「${target}」微信大区在线人数降到 0（或连续 15 分钟没有在线快照上报），飞书私聊通知我，恢复后发绿卡通知。`,
      `监控「${target}」正式服近 1 小时充值较昨日同窗下跌超 50%，连续命中 2 次再告警，冷却 30 分钟。`,
      `每天早上 09:30 自动通过飞书应用私聊向我推送「${target}」昨日核心大盘日报和 Top 5 商品/礼包。`
    ]
  }
  if (category === 'monitor-read') {
    return [
      `列出「${target}」当前所有监控规则，按启用状态整理阈值、通知人和最近一次检测结果。`,
      `排查「${target}」最近触发过的监控告警和恢复记录，结合大盘数据分析可能的原因。`,
      `检查「${target}」近期是否有重复触发或检测报错的监控规则，帮我汇总需要关注的异常项。`,
      `对比「${target}」最近告警发生时段与实时在线/充值趋势，判断是业务波动还是数据延迟。`
    ]
  }
  return [
    `帮我查「${target}」近 7 天核心大盘数据，对比上一周期分析充值、新增注册、新用户付费率和 10m/30m 留存变化。`,
    `对比「${target}」近 14 天各付费区间（0元至 1000+）的留存与累计 LTV 差异，顺便看按账号和按角色的留存差距。`,
    `统计「${target}」近 14 天 Top 10 商品/礼包、付费档位分布和各渠道营收结构，并补充近 6 个月月度营收趋势。`,
    `排查「${target}」近 7 天的等级流失高峰和关卡推进卡点，找出流失率最高的等级段和卡点关卡。`
  ]
}

export type McpCapabilityTab = 'query' | 'monitor' | 'extras'

export interface McpCapabilityItem {
  name: string
  tab: McpCapabilityTab
  kind: 'tool' | 'prompt' | 'resource'
  accessLabel: string
  summary: string
  enabled: boolean
  lockedReason?: string
}

export function buildMcpCapabilities(opts: {
  canMonitorManage: boolean
  canViewIngest: boolean
  semanticSqlEnabled: boolean
}): McpCapabilityItem[] {
  const { canMonitorManage, canViewIngest, semanticSqlEnabled } = opts
  return [
    // 数据查询与元数据（与看板 100% 同源）
    { name: 'list_games', tab: 'query', kind: 'tool', accessLabel: '只读', summary: '列出已授权游戏、大区/区服组范围限制与可查回看期限', enabled: true },
    { name: 'get_filters', tab: 'query', kind: 'tool', accessLabel: '只读', summary: '查询指定游戏的大区、区服组、环境、渠道包与区服清单', enabled: true },
    { name: 'get_metric_definitions', tab: 'query', kind: 'tool', accessLabel: '只读', summary: '获取官方指标计算公式与口径说明', enabled: true },
    { name: 'get_schema_guide', tab: 'query', kind: 'tool', accessLabel: '只读', summary: '获取 5 张只读语义视图字段字典与 SQL 避坑指南', enabled: true },
    { name: 'get_realtime', tab: 'query', kind: 'tool', accessLabel: '只读', summary: '实时在线/充值/新增总览、活跃区服榜与分时趋势', enabled: true },
    { name: 'get_overview', tab: 'query', kind: 'tool', accessLabel: '只读', summary: '核心大盘汇总、环比与每日明细（支持账号/角色切换）', enabled: true },
    { name: 'get_retention', tab: 'query', kind: 'tool', accessLabel: '只读', summary: 'D1–D30 分群留存矩阵（活跃/付费/复购，账号/角色）', enabled: true },
    { name: 'get_retention_pay_buckets', tab: 'query', kind: 'tool', accessLabel: '只读', summary: '按首日充值 8 档分层的 D1–D30 留存率', enabled: true },
    { name: 'get_ltv', tab: 'query', kind: 'tool', accessLabel: '只读', summary: '分群累计 LTV（LTV1–LTV600 与倍数）及付费率', enabled: true },
    { name: 'get_ltv_pay_buckets', tab: 'query', kind: 'tool', accessLabel: '只读', summary: '按首日充值 8 档分层的累计 LTV 与首日倍数', enabled: true },
    { name: 'get_channel_revenue', tab: 'query', kind: 'tool', accessLabel: '只读', summary: '渠道包维度 DAU、新增、充值、营收占比与 ARPU/ARPPU', enabled: true },
    { name: 'get_pay_tiers', tab: 'query', kind: 'tool', accessLabel: '只读', summary: '付费档位分布（按单笔订单或按玩家周期累计充值）', enabled: true },
    { name: 'get_monthly_revenue', tab: 'query', kind: 'tool', accessLabel: '只读', summary: '月度渠道营收趋势、订单数与付费人数结构', enabled: true },
    { name: 'get_product_revenue', tab: 'query', kind: 'tool', accessLabel: '只读', summary: '商品/礼包（SKU）营收排行与按日明细（支持搜索排序）', enabled: true },
    { name: 'get_behavior_analysis', tab: 'query', kind: 'tool', accessLabel: '只读', summary: '在线时长分布、等级流失、关卡推进漏斗与职业分布', enabled: true },
    {
      name: 'query_semantic_sql',
      tab: 'query',
      kind: 'tool',
      accessLabel: '只读 SQL',
      summary: '在语义视图上执行长尾分析 SQL（强制隔离、15s 超时、500 行上限）',
      enabled: semanticSqlEnabled,
      lockedReason: semanticSqlEnabled ? undefined : '服务端未启用语义 SQL'
    },

    // 监控与采集诊断
    { name: 'list_monitor_rules', tab: 'monitor', kind: 'tool', accessLabel: '监控只读', summary: '查询当前生效或已暂停的监控规则、阈值与最近检测值', enabled: true },
    { name: 'get_alert_history', tab: 'monitor', kind: 'tool', accessLabel: '监控只读', summary: '查询监控触发、恢复、定时简报与异常历史记录', enabled: true },
    {
      name: 'list_monitor_templates',
      tab: 'monitor',
      kind: 'tool',
      accessLabel: '监控管理',
      summary: '查看 6 种内置监控规则模板编码、默认阈值与参数说明',
      enabled: canMonitorManage,
      lockedReason: canMonitorManage ? undefined : '需「查询+监控」权限'
    },
    {
      name: 'list_monitor_recipients',
      tab: 'monitor',
      kind: 'tool',
      accessLabel: '监控管理',
      summary: '查看该规则范围内可接收飞书应用私聊通知的同事及可达状态（不含手机号）',
      enabled: canMonitorManage,
      lockedReason: canMonitorManage ? undefined : '需「查询+监控」权限'
    },
    {
      name: 'preview_monitor_rule',
      tab: 'monitor',
      kind: 'tool',
      accessLabel: '监控管理',
      summary: '24 小时历史回测试跑监控规则，验证命中频次防炸群',
      enabled: canMonitorManage,
      lockedReason: canMonitorManage ? undefined : '需「查询+监控」权限'
    },
    {
      name: 'create_monitor_rule',
      tab: 'monitor',
      kind: 'tool',
      accessLabel: '监控写入',
      summary: '创建监控规则并由服务端周期巡检与飞书推送',
      enabled: canMonitorManage,
      lockedReason: canMonitorManage ? undefined : '需「查询+监控」权限'
    },
    {
      name: 'update_monitor_rule',
      tab: 'monitor',
      kind: 'tool',
      accessLabel: '监控写入',
      summary: '更新已有监控规则的阈值、周期、筛选范围或通知人',
      enabled: canMonitorManage,
      lockedReason: canMonitorManage ? undefined : '需「查询+监控」权限'
    },
    {
      name: 'toggle_monitor_rule',
      tab: 'monitor',
      kind: 'tool',
      accessLabel: '监控写入',
      summary: '启用、暂停或静默指定监控规则',
      enabled: canMonitorManage,
      lockedReason: canMonitorManage ? undefined : '需「查询+监控」权限'
    },
    {
      name: 'delete_monitor_rule',
      tab: 'monitor',
      kind: 'tool',
      accessLabel: '监控删除',
      summary: '删除不再需要的监控规则',
      enabled: canMonitorManage,
      lockedReason: canMonitorManage ? undefined : '需「查询+监控」权限'
    },
    {
      name: 'get_ingest_status',
      tab: 'monitor',
      kind: 'tool',
      accessLabel: '采集诊断',
      summary: '查看 NATS 埋点消费、订单同步水位与元数据缓存健康状态',
      enabled: canViewIngest,
      lockedReason: canViewIngest ? undefined : '需「查询+监控」权限'
    },

    // 内置 Prompt 与口径资源
    { name: 'daily_overview_diagnosis', tab: 'extras', kind: 'prompt', accessLabel: 'Prompt', summary: '核心大盘日报诊断工作流（自动拉大盘、环比、渠道与实时）', enabled: true },
    { name: 'retention_and_ltv_check', tab: 'extras', kind: 'prompt', accessLabel: 'Prompt', summary: '留存与 LTV 健康度复盘（含付费分层与账号/角色对比）', enabled: true },
    { name: 'revenue_structure_analysis', tab: 'extras', kind: 'prompt', accessLabel: 'Prompt', summary: '营收结构、付费档位、月度趋势与 Top 商品分析', enabled: true },
    { name: 'behavior_churn_audit', tab: 'extras', kind: 'prompt', accessLabel: 'Prompt', summary: '在线时长、等级流失高峰与关卡推进卡点排查', enabled: true },
    {
      name: 'create_monitor_rule_guide',
      tab: 'extras',
      kind: 'prompt',
      accessLabel: 'Prompt',
      summary: '按“查范围→查通知人→24h回测→确认创建”标准流程配置监控',
      enabled: canMonitorManage,
      lockedReason: canMonitorManage ? undefined : '需「查询+监控」权限'
    },
    { name: 'analytics://schema-guide', tab: 'extras', kind: 'resource', accessLabel: 'Resource', summary: '语义视图字段字典与口径避坑指南（Markdown）', enabled: true },
    { name: 'analytics://metrics-catalog', tab: 'extras', kind: 'resource', accessLabel: 'Resource', summary: '运营分析官方指标口径手册（JSON）', enabled: true }
  ]
}

export const EXAMPLE_QUERY_PROMPTS = buildExamplePrompts('query')

export const EXAMPLE_MONITOR_PROMPTS = buildExamplePrompts('monitor')

export function formatComparatorLabel(comp: string): string {
  switch (comp) {
    case 'gt': return '>'
    case 'gte': return '>='
    case 'lt': return '<'
    case 'lte': return '<='
    case 'eq': return '=='
    case 'neq': return '!='
    case 'always': return '定时触发'
    default: return comp
  }
}

export function ruleSourceLabel(createdBy: string): string {
  if (!createdBy) return '未知'
  if (createdBy.startsWith('mcp:')) return `MCP (${createdBy.slice(4)})`
  if (createdBy.startsWith('admin:')) return '管理台'
  return createdBy
}
