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

export function buildExamplePrompts(category: 'query' | 'monitor', gameName?: string): string[] {
  const target = (gameName || '').trim() || '当前游戏'
  if (category === 'monitor') {
    return [
      `帮我查下「${target}」的筛选范围和飞书告警群，然后监控测试服 5 分钟内瞬时批量注册超过 50 个，先回测最近 24 小时会不会炸群，再创建规则。`,
      `监控「${target}」微信大区在线人数降到 0（或连续 15 分钟没有在线快照上报），推到飞书告警群，恢复后发绿卡通知。`,
      `监控「${target}」正式服近 1 小时充值较昨日同窗下跌超 50%，连续命中 2 次再告警，冷却 30 分钟。`,
      `每天早上 09:30 自动向飞书运营群推送「${target}」昨日核心大盘日报和 Top 5 商品/礼包。`
    ]
  }
  return [
    `帮我查「${target}」近 7 天核心大盘数据，对比上一周期分析充值、新增注册、新用户付费率和 10m/30m 留存变化。`,
    `对比「${target}」近 14 天各付费区间（0元至 1000+）的留存与累计 LTV 差异，顺便看按账号和按角色的留存差距。`,
    `统计「${target}」近 14 天 Top 10 商品/礼包、付费档位分布和各渠道营收结构，并补充近 6 个月月度营收趋势。`,
    `排查「${target}」近 7 天的等级流失高峰和关卡推进卡点，找出流失率最高的等级段和卡点关卡。`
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
