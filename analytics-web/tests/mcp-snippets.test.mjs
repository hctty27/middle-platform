import test from 'node:test'
import assert from 'node:assert/strict'
import { buildMcpEndpoint, buildMcpSnippets, EXAMPLE_MONITOR_PROMPTS, EXAMPLE_QUERY_PROMPTS, formatComparatorLabel, ruleSourceLabel } from '../src/utils/mcpSnippets.ts'

test('buildMcpEndpoint trims trailing slash', () => {
  assert.equal(buildMcpEndpoint('http://10.10.10.4:8200/'), 'http://10.10.10.4:8200/api/analytics/mcp')
  assert.equal(buildMcpEndpoint('http://10.10.10.4:8200'), 'http://10.10.10.4:8200/api/analytics/mcp')
})

test('buildMcpSnippets renders all 4 client formats with endpoint and key', () => {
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
  assert.ok(claude.content.includes(`claude mcp add --transport http ops-analytics "${endpoint}" --header "Authorization: Bearer ${key}"`))
  assert.ok(!claude.content.includes('\\\n'))

  const codex = snippets.find(s => s.id === 'codex')
  assert.ok(codex.content.includes('[mcp_servers.ops_analytics]'))
  assert.ok(codex.content.includes('bearer_token_env_var = "OPS_ANALYTICS_MCP_TOKEN"'))
})

test('formatComparatorLabel and ruleSourceLabel', () => {
  assert.equal(formatComparatorLabel('gte'), '>=')
  assert.equal(formatComparatorLabel('always'), '定时触发')
  assert.equal(ruleSourceLabel('mcp:ops-bot'), 'MCP (ops-bot)')
  assert.equal(ruleSourceLabel('admin:middle-platform-admin'), '管理台')
})

test('example prompts include both query and monitor categories', () => {
  assert.ok(EXAMPLE_QUERY_PROMPTS.length >= 4)
  assert.ok(EXAMPLE_MONITOR_PROMPTS.length >= 4)
  assert.ok(EXAMPLE_QUERY_PROMPTS.every(p => p.trim().length > 0))
  assert.ok(EXAMPLE_MONITOR_PROMPTS.every(p => p.trim().length > 0))
})
