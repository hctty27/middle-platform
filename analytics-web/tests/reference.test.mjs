import assert from 'node:assert/strict'
import { test } from 'node:test'
import { effectScope, nextTick, reactive, ref } from 'vue'
import { useReferenceQuery } from '../src/components/reference/useReferenceQuery.ts'

function setupQuery(t) {
  const props = reactive({
    authenticated: true,
    ctx: { gameId: 1, env: '', channelAppIds: [], serverIds: [], dateRange: ['2026-01-01', '2026-01-31'] }
  })
  const tab = ref('channels')
  const page = ref(1)
  const calls = []
  const scope = effectScope()
  t.after(() => scope.stop())
  const query = scope.run(() => useReferenceQuery(
    props,
    () => tab.value === 'products' ? null : { tab: tab.value },
    (filter, signal) => new Promise((resolve, reject) => calls.push({ filter, signal, page: page.value, resolve, reject })),
    err => err.message,
    page
  ))
  return { ...query, props, tab, page, calls, scope }
}

test('更换游戏、筛选和刷新均清除旧数据，过期请求不能覆盖当前错误或结果', async t => {
  const { data, error, loading, reload, calls, props } = setupQuery(t)
  calls[0].resolve('游戏 A')
  await nextTick()
  assert.equal(data.value, '游戏 A')
  props.ctx.gameId = 2
  await nextTick()
  assert.equal(data.value, null)
  assert.equal(loading.value, true)
  props.ctx.channelAppIds.push(99)
  await nextTick()
  assert.deepEqual(calls[1].filter.channel_app_ids, [])
  assert.deepEqual(calls[2].filter.channel_app_ids, [99])
  calls[2].reject(new Error('当前筛选查询失败'))
  await nextTick()
  calls[1].resolve('过期结果')
  await nextTick()
  assert.equal(data.value, null)
  assert.equal(error.value, '当前筛选查询失败')
  assert.equal(loading.value, false)
  reload()
  await nextTick()
  reload()
  await nextTick()
  calls[4].resolve('新结果')
  await nextTick()
  calls[3].reject(new Error('过期错误'))
  await nextTick()
  assert.equal(error.value, '')
  assert.equal(data.value, '新结果')
  reload()
  await nextTick()
  assert.equal(data.value, null)
  calls[5].reject(new Error('刷新失败'))
  await nextTick()
  assert.equal(error.value, '刷新失败')
  assert.equal(data.value, null)
})

test('切换同号服按完整区服键重新查询，旧服响应不能覆盖新服', async t => {
  const { data, props, calls } = setupQuery(t)
  props.ctx.serverIds = ['@srv:prod:11:111:31']
  await nextTick()
  props.ctx.serverIds[0] = '@srv:prod:11:112:31'
  await nextTick()
  assert.deepEqual(calls.map(c => c.filter.server_ids), [[], ['@srv:prod:11:111:31'], ['@srv:prod:11:112:31']])
  calls[2].resolve('二区组')
  calls[1].resolve('一区组')
  await nextTick()
  assert.equal(data.value, '二区组')
})

test('清空游戏、切换至子看板、退出登录和卸载都使在途请求失效', async t => {
  const { data, error, loading, calls, props, tab, scope } = setupQuery(t)
  props.ctx.gameId = null
  await nextTick()
  calls[0].resolve('旧游戏')
  await nextTick()
  assert.equal(data.value, null)
  assert.equal(loading.value, false)
  props.ctx.gameId = 2
  await nextTick()
  tab.value = 'products'
  await nextTick()
  calls[1].reject(new Error('旧标签页'))
  await nextTick()
  assert.equal(error.value, '')
  assert.equal(loading.value, false)
  tab.value = 'tiers'
  await nextTick()
  props.authenticated = false
  await nextTick()
  calls[2].resolve('旧账号')
  await nextTick()
  assert.equal(data.value, null)
  props.authenticated = true
  await nextTick()
  scope.stop()
  calls[3].resolve('已卸载')
  await nextTick()
  assert.equal(data.value, null)
})

test('翻页保留页码，筛选变更只查询一次第一页，旧请求不能提前结束加载', async t => {
  const { page, calls, props, loading } = setupQuery(t)
  page.value = 3
  await nextTick()
  props.ctx.env = 'prod'
  props.ctx.dateRange[1] = '2026-02-01'
  await nextTick()
  assert.deepEqual(calls.map(c => c.page), [1, 3, 1])
  calls[1].resolve('过期分页')
  await nextTick()
  assert.equal(loading.value, true)
})

test('筛选变更、清空游戏与卸载均主动 abort 在途请求的 AbortSignal', async t => {
  const { props, calls, scope } = setupQuery(t)
  assert.equal(calls[0].signal.aborted, false)
  props.ctx.gameId = 2
  await nextTick()
  assert.equal(calls[0].signal.aborted, true)
  assert.equal(calls[1].signal.aborted, false)
  props.ctx.gameId = null
  await nextTick()
  assert.equal(calls[1].signal.aborted, true)
  props.ctx.gameId = 3
  await nextTick()
  assert.equal(calls[2].signal.aborted, false)
  scope.stop()
  assert.equal(calls[2].signal.aborted, true)
})
