import assert from 'node:assert/strict'
import { test } from 'node:test'
import { consumePendingDeepLink, parseDeepLink, savePendingDeepLink } from '../src/utils/deeplink.ts'

function createMockStorage() {
  const map = new Map()
  return {
    getItem: key => map.get(key) ?? null,
    setItem: (key, val) => map.set(key, String(val)),
    removeItem: key => map.delete(key),
    clear: () => map.clear(),
    key: index => Array.from(map.keys())[index] ?? null,
    get length() { return map.size }
  }
}

test('解析日报深链接参数', () => {
  const target = parseDeepLink('?nav=reference&tab=overview&game_id=532&env=prod&start=2026-12-29&end=2026-12-29&region_id=10')
  assert.deepEqual(target, {
    nav: 'reference',
    refTab: 'overview',
    gameId: 532,
    env: 'prod',
    regionId: 10,
    dateRange: ['2026-12-29', '2026-12-29']
  })
})

test('解析告警深链接参数', () => {
  const target = parseDeepLink('?nav=monitor&tab=events&game_id=532&env=all&rule_id=7&server_group_id=3')
  assert.deepEqual(target, {
    nav: 'monitor',
    monitorTab: 'events',
    gameId: 532,
    env: 'all',
    ruleId: 7,
    serverGroupId: 3
  })
})

test('非法参数安全忽略且空链接返回 null', () => {
  assert.equal(parseDeepLink(''), null)
  assert.equal(parseDeepLink('?sso=ok'), null)
  assert.equal(parseDeepLink('?nav=invalid&tab=bad&game_id=-1&env=staging&start=2026-12-30&end=2026-12-29&rule_id=abc'), null)
  assert.deepEqual(
    parseDeepLink('?nav=monitor&tab=overview&start=2026-02-30&end=2026-03-01&game_id=532'),
    { nav: 'monitor', gameId: 532 }
  )
  assert.deepEqual(
    parseDeepLink('?start=2026-12-29'),
    null
  )
})

test('SSO 重定向前后深链接存取且仅消费一次', () => {
  const storage = createMockStorage()
  savePendingDeepLink('?sso=ok&nav=monitor&tab=events&game_id=532&rule_id=7', storage)
  const first = consumePendingDeepLink(storage)
  assert.equal(first, '?nav=monitor&tab=events&game_id=532&rule_id=7')
  assert.equal(consumePendingDeepLink(storage), '')

  savePendingDeepLink('?foo=bar', storage)
  assert.equal(consumePendingDeepLink(storage), '')
})
