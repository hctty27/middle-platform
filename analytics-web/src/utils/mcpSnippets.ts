export interface McpClientSnippet {
  id: 'opencode' | 'claude-code' | 'codex' | 'generic'
  label: string
  filenameHint: string
  content: string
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

  const claudeCode = [
    `claude mcp add --transport http ops-analytics "${endpoint}" --header "Authorization: Bearer ${key}"`,
    '',
    '# 或写入项目根目录 .mcp.json：',
    JSON.stringify({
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
  ].join('\n')

  const codex = [
    '# ~/.codex/config.toml',
    '[mcp_servers.ops_analytics]',
    `url = "${endpoint}"`,
    'bearer_token_env_var = "OPS_ANALYTICS_MCP_TOKEN"',
    '',
    '# 启动前在终端设置环境变量（勿提交至仓库）：',
    `export OPS_ANALYTICS_MCP_TOKEN="${key}"`
  ].join('\n')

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
    { id: 'claude-code', label: 'Claude Code', filenameHint: 'CLI / .mcp.json', content: claudeCode },
    { id: 'codex', label: 'Codex', filenameHint: '~/.codex/config.toml', content: codex },
    { id: 'generic', label: '通用 HTTP MCP（Workbuddy / ChatGPT 等）', filenameHint: 'mcp.json', content: generic }
  ]
}

export const EXAMPLE_QUERY_PROMPTS = [
  '帮我查测试游戏近 7 天核心大盘数据，对比上一周期分析充值、新增注册、新用户付费率和 10m/30m 留存变化。',
  '对比测试游戏近 14 天各付费区间（0元至 1000+）的留存差异，顺便看按账号和按角色的留存差距。',
  '统计测试游戏本月 Top 10 商品/礼包的充值金额、订单数和占比结构，并拆解各渠道营收与付费率。',
  '排查测试游戏近 7 天的等级流失高峰和关卡推进卡点，找出流失率最高的等级段和卡点关卡。'
]

export const EXAMPLE_MONITOR_PROMPTS = [
  '帮我查下目前有哪些游戏和飞书告警群，然后帮我监控测试服 5 分钟内瞬时批量注册超过 50 个，先回测最近 24 小时会不会炸群，再创建规则。',
  '监控微信大区在线人数降到 0（或连续 15 分钟没有在线快照上报），推到飞书告警群，恢复后发绿卡通知。',
  '监控正式服近 1 小时充值较昨日同窗下跌超 50%，连续命中 2 次再告警，冷却 30 分钟。',
  '每天早上 09:30 自动向飞书运营群推送昨日核心大盘日报和 Top 5 商品/礼包。'
]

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
