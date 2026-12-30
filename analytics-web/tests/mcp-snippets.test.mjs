import test from 'node:test'
import assert from 'node:assert/strict'
import { buildExamplePrompts, buildMcpCapabilities, buildMcpEndpoint, buildMcpSnippets, EXAMPLE_MONITOR_PROMPTS, EXAMPLE_QUERY_PROMPTS, formatComparatorLabel, ruleSourceLabel } from '../src/utils/mcpSnippets.ts'

test('buildMcpEndpoint trims trailing slash', () => {
  assert.equal(buildMcpEndpoint('http://10.10.10.4:8200/'), 'http://10.10.10.4:8200/api/analytics/mcp')
  assert.equal(buildMcpEndpoint('http://10.10.10.4:8200'), 'http://10.10.10.4:8200/api/analytics/mcp')
})

test('buildMcpSnippets renders all 4 client formats with pure copyable primary and secondary blocks', () => {
  const endpoint = 'http://10.10.10.4:8200/api/analytics/mcp'
  const key = 'oam_test_secret_123'
  const snippets = buildMcpSnippets(endpoint, key)
  assert.equal(snippets.length, 4)

  const opencode = snippets.find(s => s.id === 'opencode')
  assert.ok(opencode)
  const parsed = JSON.parse(opencode.content)
  assert.equal(parsed.mcp['ops-analytics'].type, 'remote')
  assert.equal(parsed.mcp['ops-analytics'].url, endpoint)
  assert.equal(parsed.mcp['ops-analytics'].headers.Authorization, `Bearer ${key}`)

  const claude = snippets.find(s => s.id === 'claude-code')
  assert.ok(claude)
  assert.equal(claude.content, `claude mcp add --transport http ops-analytics "${endpoint}" --header "Authorization: Bearer ${key}"`)
  assert.ok(claude.secondary)
  const claudeParsed = JSON.parse(claude.secondary.content)
  assert.equal(claudeParsed.mcpServers['ops-analytics'].type, 'http')
  assert.equal(claudeParsed.mcpServers['ops-analytics'].url, endpoint)

  const codex = snippets.find(s => s.id === 'codex')
  assert.ok(codex)
  assert.ok(codex.content.startsWith('[mcp_servers.ops_analytics]'))
  assert.ok(!codex.content.includes('export '))
  assert.ok(codex.secondary)
  assert.equal(codex.secondary.content, `export OPS_ANALYTICS_MCP_TOKEN="${key}"`)

  const generic = snippets.find(s => s.id === 'generic')
  assert.ok(generic)
  const genericParsed = JSON.parse(generic.content)
  assert.equal(genericParsed.mcpServers['ops-analytics'].url, endpoint)
})

test('formatComparatorLabel and ruleSourceLabel', () => {
  assert.equal(formatComparatorLabel('gte'), '>=')
  assert.equal(formatComparatorLabel('always'), '定时触发')
  assert.equal(ruleSourceLabel('mcp:ops-bot'), 'MCP (ops-bot)')
  assert.equal(ruleSourceLabel('admin:middle-platform-admin'), '管理台')
})

test('example prompts include both query and monitor categories and substitute game name', () => {
  assert.ok(EXAMPLE_QUERY_PROMPTS.length >= 4)
  assert.ok(EXAMPLE_MONITOR_PROMPTS.length >= 4)
  assert.ok(EXAMPLE_QUERY_PROMPTS.every(p => p.trim().length > 0))
  assert.ok(EXAMPLE_MONITOR_PROMPTS.every(p => p.trim().length > 0))

  const customQuery = buildExamplePrompts('query', '神仙道')
  assert.ok(customQuery.every(p => p.includes('神仙道') && !p.includes('测试游戏')))
  const customMonitor = buildExamplePrompts('monitor', '神仙道')
  assert.ok(customMonitor.every(p => p.includes('神仙道') && !p.includes('测试游戏')))
  const customMonitorRead = buildExamplePrompts('monitor-read', '神仙道')
  assert.ok(customMonitorRead.length >= 4)
  assert.ok(customMonitorRead.every(p => p.includes('神仙道') && !p.includes('测试游戏')))
})

test('buildMcpCapabilities matches viewer vs operator permissions', () => {
  const viewerCaps = buildMcpCapabilities({ canMonitorManage: false, canViewIngest: false, semanticSqlEnabled: true })
  const opCaps = buildMcpCapabilities({ canMonitorManage: true, canViewIngest: true, semanticSqlEnabled: true })
  const noSqlCaps = buildMcpCapabilities({ canMonitorManage: false, canViewIngest: false, semanticSqlEnabled: false })

  assert.equal(viewerCaps.find(c => c.name === 'get_overview')?.enabled, true)
  assert.equal(viewerCaps.find(c => c.name === 'query_semantic_sql')?.enabled, true)
  assert.equal(viewerCaps.find(c => c.name === 'list_monitor_rules')?.enabled, true)
  assert.equal(viewerCaps.find(c => c.name === 'create_monitor_rule')?.enabled, false)
  assert.equal(viewerCaps.find(c => c.name === 'get_ingest_status')?.enabled, false)

  assert.ok(opCaps.every(c => c.enabled))
  assert.equal(noSqlCaps.find(c => c.name === 'query_semantic_sql')?.enabled, false)
})
