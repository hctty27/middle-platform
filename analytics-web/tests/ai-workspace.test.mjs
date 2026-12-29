import assert from 'node:assert/strict'
import { registerHooks } from 'node:module'
import { test } from 'node:test'

// 隔离浏览器凭证和网络；记录签名输入以便与实际 URL 比对。
const authStub = `
  export const apiBaseUrl = () => '/api/analytics'
  export const authError = () => undefined
  export const buildAuthHeaders = async ({query}) => ({'x-test-query': query})
`
const hooks = registerHooks({
  resolve(specifier, context, nextResolve) {
    if (specifier === '../auth/authStore') {
      return { shortCircuit: true, url: 'data:text/javascript,' + encodeURIComponent(authStub) }
    }
    return nextResolve(specifier, context)
  }
})
const { getAiStatus, streamAiChat } = await import('../src/api/aiClient.ts')
const { workspaceApi } = await import('../src/api/workspaceClient.ts')
hooks.deregister()

const ctx = { gameId: 7, env: 'prod', regionIds: [11], serverGroupIds: [111], channelAppIds: [2], serverIds: ['s1'], dateRange: ['2026-01-01', '2026-01-02'] }
const params = { ctx, history: [], message: '测试' }
const delta = 'event: delta\r\ndata: {"content":"测试"}\r\n\r\n'
const done = 'event: done\ndata: {"duration_ms":2,"total_steps":1}\n\n'
const ok = data => Response.json({ code: 0, data })

test('工作区仅在服务端明确声明共享或个人模式时启用', async t => {
  let mode
  t.mock.method(globalThis, 'fetch', async () => ok({ enabled: true, workspace_mode: mode }))
  for (mode of [undefined, 'unknown', 'disabled', 'shared', 'personal']) {
    const status = await getAiStatus()
    assert.equal(status.enabled, true)
    assert.equal(status.workspace_mode, ['personal', 'shared'].includes(mode) ? mode : 'disabled')
  }
})

test('会话与钉选按 ID 读删的签名和 URL 都带 game_id；重跑发送全部筛选', async t => {
  const fetch = t.mock.method(globalThis, 'fetch', async () => ok({}))
  const { signal } = new AbortController()
  await workspaceApi.getSession('s', 7, signal)
  await workspaceApi.deleteSession('s', 7, signal)
  await workspaceApi.deletePinned(42, 7, signal)
  await workspaceApi.runPinned(42, ctx, signal)
  const calls = fetch.mock.calls.map(c => c.arguments)
  assert.deepEqual(calls.map(([url, init]) => [init.method, url.split('/workspace/')[1]]), [
    ['GET', 'sessions/s?game_id=7'], ['DELETE', 'sessions/s?game_id=7'],
    ['DELETE', 'pinned/42?game_id=7'], ['POST', 'pinned/42/run']
  ])
  for (const [url, init] of calls) {
    assert.equal(init.headers['x-test-query'], url.split('?')[1] ?? '')
    assert.equal(init.signal, signal)
  }
  assert.deepEqual(JSON.parse(calls[3][1].body), {
    game_id: 7, env: 'prod', region_ids: [11], server_group_ids: [111], channel_app_ids: [2], server_ids: ['s1'], start_date: '2026-01-01', end_date: '2026-01-02'
  })
})

test('完整证据可保存到恰好 1 MiB，超限一个 UTF-8 字节即在发送前拒绝', async t => {
  const fetch = t.mock.method(globalThis, 'fetch', async () => ok({ saved: true, id: 's' }))
  const rows = Array.from({ length: 80 }, (_, i) => ({ i }))
  const body = { game_id: 7, title: '会话', context: {}, messages: [{ content: '中文', evidences: [{ rows }] }] }
  body.messages[0].content += 'a'.repeat(1024 * 1024 - Buffer.byteLength(JSON.stringify(body)))
  await workspaceApi.saveSession('s', body)
  const [url, init] = fetch.mock.calls[0].arguments
  assert.equal(init.method, 'PUT')
  assert.equal(url, '/api/analytics/v1/workspace/sessions/s')
  assert.deepEqual(JSON.parse(init.body).messages[0].evidences[0].rows, rows)
  body.messages[0].content += 'a'
  await assert.rejects(workspaceApi.saveSession('s', body), /1 MiB/)
  assert.equal(fetch.mock.calls.length, 1)
})

test('分片 SSE 保留跨字节的中文，并只接受第一个有效 done', async t => {
  const bytes = new TextEncoder().encode(delta + done + delta + done)
  const body = new ReadableStream({
    start(controller) {
      for (const byte of bytes) controller.enqueue(Uint8Array.of(byte))
      controller.close()
    }
  })
  t.mock.method(globalThis, 'fetch', async () => new Response(body))
  const events = []
  await streamAiChat(params, { onDelta: d => events.push(d.content), onDone: d => events.push(d.duration_ms) })
  assert.deepEqual(events, ['测试', 2])
})

test('空流、提前断流、损坏的事件和错误后追加 done 都不能报告成功', async t => {
  let body
  t.mock.method(globalThis, 'fetch', async () => new Response(body))
  let completed = false
  for (body of ['', delta, delta + done.trim(), 'event: done\ndata: {}\n\n',
    'event: delta\ndata: {\n\n' + done, 'event: error\ndata: {"message":"模型失败"}\n\n' + done]) {
    await assert.rejects(streamAiChat(params, { onDone: () => { completed = true } }), /未完成|模型失败/)
  }
  assert.equal(completed, false)
})

test('取消后忽略同一分片的迟到事件，不调用完成回调', async t => {
  t.mock.method(globalThis, 'fetch', async () => new Response(delta + done))
  const ctrl = new AbortController()
  await assert.rejects(streamAiChat(params, {
    onDelta: () => ctrl.abort(), onDone: () => assert.fail('不应收到 done')
  }, ctrl.signal), { name: 'AbortError' })
})
