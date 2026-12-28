import assert from 'node:assert/strict'
import { registerHooks } from 'node:module'
import { test } from 'node:test'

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
const { workspaceApi } = await import('../src/api/workspaceClient.ts')
const { getAiStatus, streamAiChat } = await import('../src/api/aiClient.ts')
hooks.deregister()

const viewer = ['dashboard.read', 'monitor.read']
const operator = [...viewer, 'monitor.manage', 'report.export', 'ai.use']
const admin = [...operator, 'users.manage', 'channels.manage', 'mcp.manage', 'raw.export']
const account = { id: 4, sso_user_id: 31, role: 'viewer', status: 'active', sso_status: 'normal', permissions: viewer }
const filter = { game_id: 8, report: 'overview_daily' }
const me = '/v1/auth/me'
const userHeader = 'X-Analytics-User'
const writeHeader = 'X-Analytics-Request'

function mockApi(user = account) {
  const requests = []
  apiClient.defaults.adapter = async config => {
    requests.push(config)
    const data = config.url === me ? user : {}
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

test('只读仅查询看板、规则和历史，不请求渠道、导出、AI 和管理接口', async t => {
  const fetch = t.mock.method(globalThis, 'fetch', () => assert.fail('不可发出 AI 请求'))
  const calls = mockApi()
  await checkSession()
  await analyticsApi.getFilters({})
  await mcpMonitorApi.listRules(8)
  await mcpMonitorApi.listEvents({ game_id: 8 })
  await assert.rejects(mcpMonitorApi.listChannels(), /无权/)
  await assert.rejects(mcpMonitorApi.runRule(8), /无权/)
  await assert.rejects(analyticsApi.downloadExportCSV(filter), /无权/)
  await assert.rejects(workspaceApi.listSessions(8), /无权/)
  await assert.rejects(apiClient.post('/v1/ai/chat/stream'), /无权/)
  for (const route of ['ai/status', 'workspace/pinned']) {
    assertHeaders(await auth.buildAuthHeaders({ method: 'GET', path: `/api/analytics/v1/${route}` }))
  }
  await assert.rejects(apiClient.get('https://other.invalid/v1/users'), /同源/)
  assert.equal(fetch.mock.calls.length, 0)
  assert.deepEqual(calls.map(c => c.url), [me, '/v1/meta/filters', '/v1/monitor/rules', '/v1/monitor/events'])
  for (const call of calls.slice(1)) assertHeaders(call.headers)
})

test('运营可以选择渠道、编辑规则和下载汇总报表，不能写渠道、管 MCP、管理用户或下载底表', async () => {
  const calls = mockApi({ ...account, role: 'operator', permissions: operator })
  await checkSession()
  await mcpMonitorApi.listChannels()
  await mcpMonitorApi.updateRule(8, { enabled: true })
  await analyticsApi.downloadExportCSV(filter)
  await assert.rejects(mcpMonitorApi.testChannel(9), /无权/)
  await assert.rejects(analyticsApi.getIngestStatus(), /无权/)
  await assert.rejects(mcpMonitorApi.getSchemaGuide(), /无权/)
  await assert.rejects(mcpMonitorApi.listKeys(), /无权/)
  await assert.rejects(mcpMonitorApi.listAudit(), /无权/)
  await assert.rejects(userApi.list(), /无权/)
  await assert.rejects(analyticsApi.downloadRawCSV(filter), /无权/)
  await assert.rejects(analyticsApi.downloadAiBundle(filter), /无权/)
  assert.equal(calls.length, 4)
  assertHeaders(calls[1].headers)
  assertHeaders(calls[2].headers, true)
  assert.equal(calls[3].responseType, 'blob')
  assertHeaders(calls[3].headers)
})

test('超管用户接口使用本地用户 ID，所有写操作都携带当前 SSO ID 和请求标记', async () => {
  const calls = mockApi({ ...account, role: 'super_admin', permissions: admin })
  await checkSession()
  await userApi.list()
  const payload = { role: 'viewer', all_games: false, allowed_game_ids: [3] }
  await userApi.permissions(42, payload)
  await userApi.status(42, 'disabled')
  await userApi.revoke(42)
  await userApi.audits()
  await mcpMonitorApi.deleteChannel(5)
  await logout()
  assert.deepEqual(calls.map(c => [c.method, c.url]), [
    ['get', me], ['get', '/v1/users'], ['put', '/v1/users/42/permissions'], ['put', '/v1/users/42/status'],
    ['post', '/v1/users/42/revoke'], ['get', '/v1/auth/audits'], ['delete', '/v1/monitor/channels/5'], ['post', '/v1/auth/logout']
  ])
  assert.deepEqual(JSON.parse(calls[2].data), payload)
  assert.deepEqual(JSON.parse(calls[3].data), { status: 'disabled' })
  for (const call of calls) assert.equal(call.baseURL, '/api/analytics')
  for (const call of calls.slice(1)) assertHeaders(call.headers, call.method !== 'get')
})

test('fetch 和 SSE 使用同源 Cookie；403 不重定向，401 清空会话并阻止后续请求', async t => {
  mockApi({ ...account, role: 'operator', permissions: operator })
  await checkSession()
  let status = 200
  const fetch = t.mock.method(globalThis, 'fetch', async url => url.endsWith('/stream')
    ? new Response('event: done\ndata: {"duration_ms":1,"total_steps":1}\n\n')
    : Response.json({ code: 0, data: {} }, { status }))
  await getAiStatus()
  await streamAiChat({ ctx: { gameId: 8, dateRange: [] }, history: [], message: '测试' }, {})
  await workspaceApi.deleteSession('session', 8)
  for (const { arguments: [url, init] } of fetch.mock.calls) {
    assert.match(url, /^\/api\/analytics\/v1\//)
    assert.equal(init.credentials, 'same-origin')
    assertHeaders(init.headers, init.method !== 'GET')
  }
  status = 403
  await assert.rejects(getAiStatus(), /无权/)
  assert.equal(auth.isAuthenticated.value, true)
  status = 401
  await assert.rejects(workspaceApi.listSessions(8), /重新登录/)
  await assert.rejects(getAiStatus(), /请先登录/)
  assert.equal(auth.ssoState.value, 'anonymous')
  assert.equal(fetch.mock.calls.length, 5)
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
  await mcpMonitorApi.listChannels()
  await logout()
  assert.equal(calls.length, 1)
  assert.equal(calls[0].baseURL, 'https://other.invalid')
  assert.ok(calls[0].headers['X-Signature'])
  assert.equal(calls[0].headers[userHeader], undefined)
  assert.equal(calls[0].headers[writeHeader], undefined)
  assert.equal(store.size, 0)
})
