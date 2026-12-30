import assert from 'node:assert/strict'
import { registerHooks } from 'node:module'
import { test } from 'node:test'
import { effectScope, ref } from 'vue'

// 跟随 Vite 的相对路径解析，使用真实请求拦截器，但不发送网络请求。
globalThis.window = {
  location: new URL('https://example.invalid/analytics/'),
  __ANALYTICS_CONFIG__: { authMode: 'sso', apiBase: 'https://other.invalid' }
}
const hooks = registerHooks({
  resolve(specifier, context, next) {
    if (specifier.startsWith('.') && context.parentURL?.endsWith('.ts') && !specifier.endsWith('.ts')) {
      return next(`${specifier}.ts`, context)
    }
    return next(specifier, context)
  }
})
const auth = await import('../src/auth/authStore.ts')
const { apiClient, analyticsApi } = await import('../src/api/client.ts')
const { checkSession, logout, userApi } = await import('../src/api/authClient.ts')
const { mcpMonitorApi } = await import('../src/api/mcpMonitorClient.ts')
const { usePersonalMcp } = await import('../src/pages/usePersonalMcp.ts')
const { buildMcpSnippets } = await import('../src/utils/mcpSnippets.ts')
hooks.deregister()

const viewer = ['dashboard.read', 'monitor.read', 'report.export', 'ai.use']
const operator = [...viewer, 'monitor.manage', 'raw.export']
const admin = [...operator, 'users.manage', 'mcp.manage']
const account = { id: 4, sso_user_id: 31, role: 'viewer', status: 'active', sso_status: 'normal', permissions: viewer, all_games: false, allowed_game_ids: [8], mcp_key_status: 'none' }
const filter = { game_id: 8, report: 'overview_daily' }
const me = '/v1/auth/me'
const userHeader = 'X-Analytics-User'
const writeHeader = 'X-Analytics-Request'

function mockApi(user = account, respond = () => ({})) {
  const requests = []
  apiClient.defaults.adapter = async config => {
    requests.push(config)
    const data = config.url === me ? user : await respond(config)
    return { config, status: 200, headers: {}, data: { code: 0, data } }
  }
  return requests
}
function mockError(status) {
  apiClient.defaults.adapter = async config => {
    throw Object.assign(new Error('HTTP error'), { isAxiosError: true, config, response: { status } })
  }
}

function assertHeaders(headers, write = false) {
  assert.equal(headers[userHeader], '31')
  assert.equal(headers[writeHeader], write ? '1' : undefined)
  for (const key of ['Authorization', 'X-Signature', 'Origin']) assert.equal(headers[key], undefined)
}

test('SSO 回调失败和拒绝只显示提示，不重试；会话接口区分未登录、无权和服务异常', async () => {
  const calls = mockApi()
  for (const state of ['denied', 'failed']) {
    await checkSession(state)
    assert.equal(auth.ssoState.value, state)
  }
  assert.equal(calls.length, 0)
  for (const [status, state] of [[401, 'anonymous'], [403, 'denied'], [500, 'failed']]) {
    mockError(status)
    await checkSession()
    assert.equal(auth.isAuthenticated.value, false)
    assert.equal(auth.ssoState.value, state)
    assert.equal(auth.currentUser.value, null)
  }
})

test('待授权、禁用、封禁和离职账号不能发业务请求，即使返回全部权限；待授权可以退出', async () => {
  for (const [status, sso_status] of [['pending', 'normal'], ['disabled', 'normal'], ['active', 'banned'], ['active', 'resigned']]) {
    const calls = mockApi({ ...account, status, sso_status, permissions: admin })
    await checkSession()
    assert.equal(auth.ssoState.value, status === 'pending' ? 'pending' : 'denied')
    assert.equal(auth.can('dashboard.read'), false)
    await assert.rejects(analyticsApi.getFilters({}), /无权/)
    await assert.rejects(userApi.list(), /无权/)
    assert.deepEqual(calls.map(c => c.url), [me])
    assert.equal(calls[0].headers[userHeader], undefined)
    assert.equal(calls[0].headers[writeHeader], undefined)
    await logout()
    assert.equal(calls[1].url, '/v1/auth/logout')
    assertHeaders(calls[1].headers, true)
    assert.equal(auth.currentUser.value, null)
  }
})

test('授权按独立查询、监控、聊天和超管映射到兼容角色；非超管至少选一项且指定游戏非空，超管始终全部游戏与不限天数', () => {
  assert.deepEqual(auth.roleLabels, { viewer: '查询', operator: '查询+监控', super_admin: '超级管理员' })
  assert.deepEqual(auth.featureLabels, { query: '查询', monitor: '监控', chat: '聊天' })
  const form = { superAdmin: false, query: true, monitor: false, chat: false, allGames: false, gameIds: [], dataScopes: [] }
  assert.equal(auth.permissionGrant(form), null)
  form.gameIds = [8, 10]
  assert.equal(auth.permissionGrant({ ...form, query: false }), null)
  assert.deepEqual(auth.permissionGrant(form), { role: 'viewer', features: ['query'], all_games: false, allowed_game_ids: [8, 10], data_scopes: [], max_lookback_days: 45 })
  assert.deepEqual(auth.permissionGrant({ ...form, query: false, chat: true }), { role: 'viewer', features: ['chat'], all_games: false, allowed_game_ids: [8, 10], data_scopes: [], max_lookback_days: 45 })
  assert.deepEqual(auth.permissionGrant({ ...form, query: true, chat: true }), { role: 'viewer', features: ['query', 'chat'], all_games: false, allowed_game_ids: [8, 10], data_scopes: [], max_lookback_days: 45 })
  assert.deepEqual(auth.permissionGrant({ ...form, maxLookbackDays: 30 }), { role: 'viewer', features: ['query'], all_games: false, allowed_game_ids: [8, 10], data_scopes: [], max_lookback_days: 30 })
  assert.deepEqual(auth.permissionGrant({ ...form, maxLookbackDays: null }), { role: 'viewer', features: ['query'], all_games: false, allowed_game_ids: [8, 10], data_scopes: [], max_lookback_days: null })
  assert.equal(auth.permissionGrant({ ...form, maxLookbackDays: 0 }), null)
  assert.equal(auth.permissionGrant({ ...form, maxLookbackDays: 3651 }), null)
  form.monitor = true
  assert.deepEqual(auth.permissionGrant(form), { role: 'operator', features: ['query', 'monitor'], all_games: false, allowed_game_ids: [8, 10], data_scopes: [], max_lookback_days: 45 })
  assert.deepEqual(auth.permissionGrant({ ...form, allGames: true, chat: true }), { role: 'operator', features: ['query', 'monitor', 'chat'], all_games: true, allowed_game_ids: [], data_scopes: [], max_lookback_days: 45 })
  for (const monitor of [true, false]) {
    assert.deepEqual(auth.permissionGrant({ ...form, monitor, superAdmin: true, maxLookbackDays: 7 }), { role: 'super_admin', features: ['query', 'monitor', 'chat'], all_games: true, allowed_game_ids: [], data_scopes: [], max_lookback_days: null })
  }
})

test('仅聊天权限账号可登录并拉取维度与聊天接口，不能访问看板或监控', async () => {
  const calls = mockApi({ ...account, role: 'viewer', features: ['chat'], permissions: ['chat.read'] })
  await checkSession()
  assert.equal(auth.ssoState.value, 'active')
  assert.equal(auth.can('chat.read'), true)
  assert.equal(auth.can('dashboard.read'), false)
  assert.equal(auth.can('monitor.read'), false)
  await analyticsApi.getFilters({})
  await apiClient.get('/v1/chat/status')
  await apiClient.get('/v1/chat/records', { params: { gameId: 8, env: 'prod' } })
  await assert.rejects(analyticsApi.getOverviewDaily({ game_id: 8, env: 'prod', start_date: '2026-12-01', end_date: '2026-12-29' }), /无权/)
  await assert.rejects(mcpMonitorApi.listRules(8), /无权/)
  assert.deepEqual(calls.map(c => c.url), [me, '/v1/meta/filters', '/v1/chat/status', '/v1/chat/records'])
})

test('数据期限日期计算、区间钳位与 403 后端说明保留', async () => {
  assert.equal(auth.minAllowedDateString(45, '2026-12-29'), '2026-11-15')
  assert.equal(auth.minAllowedDateString(1, '2026-12-29'), '2026-12-29')
  assert.equal(auth.minAllowedDateString(null, '2026-12-29'), null)
  assert.deepEqual(auth.clampDateRange(['2026-12-16', '2026-12-29'], '2026-12-23', '2026-12-29'), ['2026-12-23', '2026-12-29'])
  assert.deepEqual(auth.clampDateRange(['2026-11-01', '2026-11-10'], '2026-11-15', '2026-12-29'), ['2026-11-15', '2026-12-29'])
  assert.equal(auth.formatLookbackDays(45, 'viewer'), '最近 45 天')
  assert.equal(auth.formatLookbackDays(45, 'super_admin'), '不限')
  assert.equal(auth.formatLookbackDays(null, 'viewer'), '不限')

  mockApi({ ...account, max_lookback_days: 45 })
  await checkSession()
  assert.equal(auth.userMaxLookbackDays(), 45)
  assert.equal(auth.effectiveLookbackDays(), 45)
  assert.equal(auth.effectiveMinQueryDate('2026-12-29'), '2026-11-15')
  auth.syncLookbackWindow(30, '2026-11-30')
  assert.equal(auth.effectiveLookbackDays(), 30)
  assert.equal(auth.effectiveMinQueryDate('2026-12-29'), '2026-11-30')
  auth.clearLookbackWindow()
  assert.equal(auth.effectiveLookbackDays(), 45)
  apiClient.defaults.adapter = async config => {
    throw Object.assign(new Error('HTTP error'), {
      isAxiosError: true,
      config,
      response: { status: 403, data: { code: 403, message: '当前账号仅可查询最近 45 天（2026-11-15 起）的数据，如需查看更早数据请联系管理员调整权限' } }
    })
  }
  await assert.rejects(analyticsApi.getOverviewDaily({ game_id: 8, env: 'prod', start_date: '2026-10-01', end_date: '2026-12-29' }), /最近 45 天/)
  apiClient.defaults.adapter = async config => {
    throw Object.assign(new Error('HTTP error'), {
      isAxiosError: true,
      config,
      response: {
        status: 403,
        data: new Blob([JSON.stringify({ code: 403, message: '当前账号仅可查询最近 45 天（2026-11-15 起）的数据，如需查看更早数据请联系管理员调整权限' })], { type: 'application/json' })
      }
    })
  }
  await assert.rejects(analyticsApi.downloadExportCSV({ ...filter, start_date: '2026-10-01', end_date: '2026-12-29' }), /最近 45 天/)
})

test('查询可读看板、监控、字段指南，可用 AI 和汇总导出；不能管理规则、渠道、用户或 MCP', async () => {
  const calls = mockApi()
  await checkSession()
  await analyticsApi.getFilters({})
  await mcpMonitorApi.listRules(8)
  await mcpMonitorApi.listEvents({ game_id: 8 })
  await mcpMonitorApi.getSchemaGuide()
  await analyticsApi.downloadExportCSV(filter)
  await assert.rejects(mcpMonitorApi.listRecipients(), /无权/)
  await assert.rejects(mcpMonitorApi.checkExtraMobiles(['13800001234']), /无权/)
  await assert.rejects(mcpMonitorApi.testNotifySelf(), /无权/)
  await assert.rejects(mcpMonitorApi.runRule(8), /无权/)
  await assert.rejects(mcpMonitorApi.listKeys(), /无权/)
  await assert.rejects(mcpMonitorApi.listAudit(), /无权/)
  await assert.rejects(userApi.setMcpKeyEnabled(42, true), /无权/)
  await assert.rejects(analyticsApi.downloadRawCSV(filter), /无权/)
  await assert.rejects(apiClient.get('https://other.invalid/v1/users'), /同源/)
  assert.deepEqual(calls.map(c => c.url), [me, '/v1/meta/filters', '/v1/monitor/rules', '/v1/monitor/events', '/v1/meta/schema-guide', '/v1/export/csv'])
  for (const call of calls.slice(1)) assertHeaders(call.headers)
})

test('查询+监控可以选择通知人、自测私聊、编辑 SQL 规则和下载汇总/明细底表与分析包，不能校验系统外手机号、管 MCP 或管理用户', async () => {
  const calls = mockApi({ ...account, role: 'operator', permissions: operator })
  await checkSession()
  await mcpMonitorApi.listRecipients({ game_id: 8 })
  await mcpMonitorApi.updateRule(8, { rule_type: 'semantic_sql', enabled: true })
  await mcpMonitorApi.testNotifySelf()
  await analyticsApi.downloadExportCSV(filter)
  await analyticsApi.downloadRawCSV(filter)
  await analyticsApi.downloadAiBundle(filter)
  await assert.rejects(mcpMonitorApi.checkExtraMobiles(['13800001234']), /无权/)
  await assert.rejects(analyticsApi.getIngestStatus(), /无权/)
  await assert.rejects(mcpMonitorApi.listKeys(), /无权/)
  await assert.rejects(mcpMonitorApi.listAudit(), /无权/)
  await assert.rejects(userApi.list(), /无权/)
  assert.equal(calls.length, 7)
  assertHeaders(calls[1].headers)
  assertHeaders(calls[2].headers, true)
  assertHeaders(calls[3].headers, true)
  for (const call of calls.slice(4)) {
    assert.equal(call.responseType, 'blob')
    assertHeaders(call.headers)
  }
})

test('超管用户接口使用本地用户 ID，所有写操作都携带当前 SSO ID 和请求标记', async () => {
  const calls = mockApi({ ...account, role: 'super_admin', permissions: admin })
  await checkSession()
  await userApi.list()
  const preauthPayload = {
    sso_user_id: 260,
    display_name: '玩心-王东成',
    role: 'viewer',
    all_games: false,
    allowed_game_ids: [3],
    data_scopes: [{ game_id: 3, region_ids: [31], server_group_ids: [] }],
    max_lookback_days: 45
  }
  await userApi.preauthorize(preauthPayload)
  await userApi.revokePreauth(42)
  const payload = { role: 'viewer', all_games: false, allowed_game_ids: [3] }
  await userApi.permissions(42, payload)
  await userApi.status(42, 'disabled')
  await userApi.revoke(42)
  await userApi.audits()
  await mcpMonitorApi.checkExtraMobiles(['13800001234'])
  await logout()
  assert.deepEqual(calls.map(c => [c.method, c.url]), [
    ['get', me], ['get', '/v1/users'], ['post', '/v1/users/preauthorize'], ['delete', '/v1/users/42/preauth'],
    ['put', '/v1/users/42/permissions'], ['put', '/v1/users/42/status'],
    ['post', '/v1/users/42/revoke'], ['get', '/v1/auth/audits'], ['post', '/v1/monitor/recipients/check-mobiles'], ['post', '/v1/auth/logout']
  ])
  assert.deepEqual(JSON.parse(calls[2].data), preauthPayload)
  assert.deepEqual(JSON.parse(calls[4].data), payload)
  assert.deepEqual(JSON.parse(calls[5].data), { status: 'disabled' })
  for (const call of calls) assert.equal(call.baseURL, '/api/analytics')
  for (const call of calls.slice(1)) assertHeaders(call.headers, call.method !== 'get')
})

test('非超管不能调用预授权或撤销预授权接口', async () => {
  const calls = mockApi({ ...account, role: 'operator', permissions: operator })
  await checkSession()
  await assert.rejects(userApi.preauthorize({
    sso_user_id: 260,
    role: 'viewer',
    all_games: true,
    allowed_game_ids: [],
    data_scopes: [],
    max_lookback_days: 45
  }), /无权/)
  await assert.rejects(userApi.revokePreauth(42), /无权/)
  assert.deepEqual(calls.map(c => c.url), [me])
})

test('SSO 超管可切换个人 Key、查审计，不能访问手动 MCP Key 接口', async () => {
  const calls = mockApi({ ...account, role: 'super_admin', permissions: admin })
  await checkSession()
  await userApi.setMcpKeyEnabled(42, false)
  await userApi.setMcpKeyEnabled(42, true)
  await mcpMonitorApi.listAudit()
  await assert.rejects(mcpMonitorApi.listKeys(), /无权/)
  await assert.rejects(mcpMonitorApi.createKey({}), /无权/)
  await assert.rejects(mcpMonitorApi.updateKey(7, {}), /无权/)
  await assert.rejects(mcpMonitorApi.deleteKey(7), /无权/)
  assert.deepEqual(calls.slice(1).map(c => [c.method, c.url]), [
    ['put', '/v1/users/42/mcp-key'], ['put', '/v1/users/42/mcp-key'], ['get', '/v1/mcp/audit']
  ])
  assert.deepEqual(calls.slice(1, 3).map(c => JSON.parse(c.data)), [{ enabled: false }, { enabled: true }])
  for (const call of calls.slice(1)) assertHeaders(call.headers, call.method !== 'get')
})

const guide = '/v1/meta/schema-guide'
const mine = '/v1/mcp/me'
const reset = '/v1/mcp/me/reset'
const key = { enabled: true, key_prefix: 'oap_' + 'a'.repeat(16), last_used_at: null }
const issued = { key, raw_key: key.key_prefix + 'b'.repeat(48) }

test('数据中心初始加载、刷新、看其他页不领取；切入我的 MCP 才自动领取，切走和卸载都清空', async () => {
  const calls = mockApi(account, c => c.url === guide ? { mcp_enabled: true } : issued)
  await checkSession()
  const tab = ref('reports')
  const scope = effectScope()
  const personal = scope.run(() => usePersonalMcp(() => tab.value === 'mine', () => true))
  for (const other of ['reports', 'metrics', 'audit']) {
    tab.value = other
    await personal.load()
  }
  assert.deepEqual(calls.map(c => c.url), [me])
  tab.value = 'mine'
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(calls.map(c => c.url), [me, guide, mine])
  assert.equal(personal.state.rawKey, issued.raw_key)
  tab.value = 'reports'
  assert.equal(personal.state.rawKey, '')
  tab.value = 'mine'
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(personal.state.rawKey, issued.raw_key)
  scope.stop()
  assert.equal(personal.state.rawKey, '')
})

test('默认停留在我的 MCP 时加载后切走也会立即清空明文，切回重新加载', async () => {
  const calls = mockApi(account, c => c.url === guide ? { mcp_enabled: true } : issued)
  await checkSession()
  const tab = ref('mine')
  const scope = effectScope()
  const personal = scope.run(() => usePersonalMcp(() => tab.value === 'mine', () => true))
  await personal.load()
  assert.equal(personal.state.rawKey, issued.raw_key)
  tab.value = 'reports'
  assert.equal(personal.state.rawKey, '')
  assert.equal(personal.state.key, null)
  tab.value = 'mine'
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(personal.state.rawKey, issued.raw_key)
  assert.deepEqual(calls.map(c => c.url), [me, guide, mine, guide, mine])
  scope.stop()
  assert.equal(personal.state.rawKey, '')
})

test('查询可领取个人 Key；重置须确认，且只发送当前前缀；离开清空，后续模板使用占位符', async () => {
  let result = issued
  const calls = mockApi({ ...account, permissions: ['dashboard.read'] }, c => c.url === guide ? { mcp_enabled: true } : result)
  await checkSession()
  const personal = usePersonalMcp(() => true, () => true)
  const state = personal.state
  const snippets = () => buildMcpSnippets('https://example.invalid/mcp', state.rawKey)
  await mcpMonitorApi.getSchemaGuide()
  assert.deepEqual(calls.map(c => c.url), [me, guide])
  await Promise.all([personal.load(), personal.load()])
  assert.deepEqual(calls.map(c => c.url), [me, guide, guide, mine])
  assert.equal(calls.at(-1).method, 'post')
  assertHeaders(calls.at(-1).headers, true)
  assert.equal(state.rawKey, issued.raw_key)
  assert.ok(snippets().every(s => (s.content + (s.secondary?.content ?? '')).includes(issued.raw_key)))
  assert.ok(!JSON.stringify(auth.currentUser.value).includes(issued.raw_key))
  await personal.load(async () => false)
  assert.equal(calls.length, 4)
  assert.equal(state.rawKey, issued.raw_key)
  result = { key: { ...key, key_prefix: 'oap_' + 'c'.repeat(16) }, raw_key: 'oap_' + 'c'.repeat(64) }
  await personal.load(async () => true)
  const request = calls.at(-1)
  assert.equal(request.url, reset)
  assert.equal(request.method, 'post')
  assertHeaders(request.headers, true)
  assert.deepEqual(JSON.parse(request.data), { key_prefix: key.key_prefix })
  assert.equal(state.rawKey, result.raw_key)
  personal.leave()
  assert.equal(state.rawKey, '')
  assert.equal(state.key, null)
  result = { key: result.key }
  await personal.load()
  assert.equal(state.key.key_prefix, result.key.key_prefix)
  assert.equal(state.rawKey, '')
  assert.ok(snippets().every(s => (s.content + (s.secondary?.content ?? '')).includes('<YOUR_MCP_API_KEY>') && !(s.content + (s.secondary?.content ?? '')).includes(issued.raw_key)))
})

test('无授权游戏、游戏列表为空、服务关闭或指南请求失败时不发 Key；已停用不能自行重置', async () => {
  let enabled = false
  let hasGames = false
  const calls = mockApi(account, c => c.url === guide ? { mcp_enabled: enabled } : { key: { ...key, enabled: false } })
  await checkSession()
  const personal = usePersonalMcp(() => true, () => hasGames)
  await personal.load()
  hasGames = true
  auth.currentUser.value = { ...account, allowed_game_ids: [] }
  await personal.load()
  assert.equal(calls.length, 1)
  auth.currentUser.value = { ...account, all_games: true, allowed_game_ids: [] }
  await personal.load()
  assert.match(personal.state.notice, /未开启/)
  enabled = true
  await personal.load()
  assert.equal(personal.state.key.enabled, false)
  await personal.load(() => assert.fail('已停用，不能确认重置'))
  assert.deepEqual(calls.map(c => c.url), [me, guide, guide, mine])
  const failed = mockApi(account, () => { throw new Error('failed') })
  await personal.load()
  assert.deepEqual(failed.map(c => c.url), [guide])
  assert.match(personal.state.notice, /失败/)
})

test('离开后不再续发领取请求，旧响应不会将明文带回新页面', async () => {
  for (const blocked of [guide, mine]) {
    const started = Promise.withResolvers()
    const reply = Promise.withResolvers()
    const calls = mockApi(account, c => {
      if (c.url !== blocked) return { mcp_enabled: true }
      started.resolve()
      return reply.promise
    })
    await checkSession()
    const personal = usePersonalMcp(() => true, () => true)
    const old = personal.load()
    await started.promise
    personal.leave()
    reply.resolve(blocked === guide ? { mcp_enabled: true } : issued)
    await old
    assert.equal(calls.at(-1).url, blocked)
    assert.equal(personal.state.rawKey, '')
    assert.equal(personal.state.key, null)
  }
})

test('查询角色可拉取个人 MCP 最近调用记录，但仍不能访问全局审计', async () => {
  const calls = mockApi({ ...account, role: 'viewer', permissions: ['dashboard.read', 'monitor.read'] }, () => ({ logs: [] }))
  await checkSession()
  const res = await mcpMonitorApi.listMyAudit({ limit: 20 })
  assert.deepEqual(res.logs, [])
  await assert.rejects(mcpMonitorApi.listAudit(), /无权/)
  assert.deepEqual(calls.slice(1).map(c => [c.method, c.url]), [['get', '/v1/mcp/me/audit']])
  assertHeaders(calls[1].headers, false)
})

test('axios 下载和普通请求统一处理 403 和 401', async () => {
  mockApi({ ...account, role: 'operator', permissions: operator })
  await checkSession()
  mockError(403)
  await assert.rejects(analyticsApi.downloadExportCSV(filter), /无权/)
  assert.equal(auth.isAuthenticated.value, true)
  mockError(401)
  await assert.rejects(analyticsApi.getFilters({}), /重新登录/)
  assert.equal(auth.currentUser.value, null)
  assert.equal(auth.isAuthenticated.value, false)
})

test('HMAC 保持签名和自定义地址，不调用 SSO，不展示用户管理', async () => {
  window.__ANALYTICS_CONFIG__.authMode = 'hmac'
  const store = new Map()
  globalThis.sessionStorage = { setItem: store.set.bind(store), removeItem: store.delete.bind(store) }
  const calls = mockApi()
  auth.setAccessSecret('x'.repeat(32))
  await checkSession()
  assert.equal(auth.can('mcp.manage'), true)
  assert.equal(auth.can('users.manage'), false)
  await mcpMonitorApi.listRecipients()
  await usePersonalMcp(() => true, () => true).load()
  await mcpMonitorApi.createKey({ name: 'test' })
  await mcpMonitorApi.updateKey(8, { enabled: false })
  await mcpMonitorApi.deleteKey(8)
  await logout()
  assert.deepEqual(calls.map(c => [c.method, c.url]), [
    ['get', '/v1/monitor/recipients'], ['post', '/v1/mcp/keys'], ['put', '/v1/mcp/keys/8'], ['delete', '/v1/mcp/keys/8']
  ])
  assert.equal(calls[0].baseURL, 'https://other.invalid')
  assert.ok(calls[0].headers['X-Signature'])
  assert.equal(calls[0].headers[userHeader], undefined)
  assert.equal(calls[0].headers[writeHeader], undefined)
  assert.equal(store.size, 0)
})
