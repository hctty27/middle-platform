import assert from 'node:assert/strict'
import { test } from 'node:test'
import { scopeTree, checkedScopes, selectedScopes, toggleScope, canTargetScope } from '../src/auth/dataScopes.ts'
import {
  groupOptions, channelOptions, regionOptions, buildFilterParams, datedFilter,
  serverLabel, savedServerLabel, serverName, serverOptions, clearedRuleFilters,
  groupServers, sortServersNatural, compressServerSelection, mergeServerRange, formatServerRangeTag
} from '../src/utils/filters.ts'

const games = [{ id: 1, name: '游戏一' }, { id: 2, name: '游戏二' }]
const regions = [
  { id: 11, game_id: 1, name: '微信大区', env_type: 'prod' },
  { id: 12, game_id: 1, name: '测试大区', env_type: 'test' },
  { id: 21, game_id: 2, name: '其他游戏', env_type: 'prod' }
]
const serverGroups = [
  { id: 111, game_id: 1, region_id: 11, name: '一区组' },
  { id: 112, game_id: 1, region_id: 11, name: '二区组' },
  { id: 121, game_id: 1, region_id: 12, name: '测试组' }
]
const apps = [
  { id: 51, prod_server_group_id: 111, test_server_group_id: 121 },
  { id: 52, prod_server_group_id: 112, test_server_group_id: 0 },
  { id: 53, prod_server_group_id: 0, test_server_group_id: 121 }
]

test('逐个勾满子组不会自动获得未来新增节点；显式授权大区与整款游戏可以混选', () => {
  const tree = scopeTree({ games, regions, serverGroups })
  const selected = new Set()
  const area = tree[0].children[0]
  for (const group of area.children) toggleScope(selected, group)
  toggleScope(selected, tree[1])
  const { gameIds, dataScopes } = selectedScopes(tree, selected)
  assert.deepEqual(gameIds, [1, 2])
  assert.deepEqual(dataScopes, [{ game_id: 1, region_ids: [], server_group_ids: [111, 112] }])
  const grant = { all_games: false, allowed_game_ids: gameIds, data_scopes: dataScopes }
  assert.deepEqual(checkedScopes(grant), selected)
  assert.equal(canTargetScope(grant, 1, 11, 0), false)
  assert.equal(canTargetScope(grant, 1, 11, 113), false)
  assert.equal(canTargetScope(grant, 2, 0, 0), true)
  toggleScope(selected, area)
  grant.data_scopes = selectedScopes(tree, selected).dataScopes
  assert.deepEqual(grant.data_scopes, [{ game_id: 1, region_ids: [11], server_group_ids: [] }])
  assert.equal(canTargetScope(grant, 1, 11, 113), true)
  assert.equal(canTargetScope(grant, 1, 12, 121), false)
  selected.add('s:1:999')
  assert.equal(selectedScopes(tree, selected).missing.size, 1)
})

test('默认正式服，包含测试服按各自绑定联动，不跨游戏、不重复渠道包', () => {
  const prod = regionOptions(regions, 1, 'prod')
  assert.deepEqual(prod.map(r => r.id), [11])
  const both = regionOptions(regions, 1, 'all')
  assert.deepEqual(both.map(r => r.id), [11, 12])
  const ids = list => list.map(a => a.id)
  assert.deepEqual(ids(channelOptions(apps, groupOptions(serverGroups, prod, []), [], 'prod')), [51, 52])
  assert.deepEqual(ids(channelOptions(apps, groupOptions(serverGroups, both, [12]), [], 'all')), [51, 53])
  assert.deepEqual(ids(channelOptions(apps, groupOptions(serverGroups, both, []), [111, 121], 'all')), [51, 53])
  const ctx = { gameId: 1, regionIds: [11], serverGroupIds: [111, 112], channelAppIds: [51, 52], dateRange: ['2026-01-01', '2026-01-03'] }
  const snapshot = datedFilter(ctx)
  ctx.channelAppIds.pop()
  assert.deepEqual(buildFilterParams(snapshot), { game_id: 1, env: 'prod', region_ids: '11', server_group_ids: '111,112', channel_app_ids: '51,52' })
})

const prod = { env: 'prod', region_id: 11, server_group_id: 111, server_id: '1', server_name: '长安', server_key: '@srv:prod:11:111:31' }
const sameNumber = { ...prod, server_group_id: 112, server_key: '@srv:prod:11:112:31' }
const trial = { ...prod, env: 'test', region_id: 12, server_group_id: 121, server_key: '@srv:test:12:121:31' }
const servers = [prod, sameNumber, trial]

test('同名同号服保留各自身份，查询快照通过 server_ids 原样传递精确键', () => {
  const options = serverOptions(servers, apps, { env: 'all' })
  assert.deepEqual(options, servers)
  assert.equal(new Set(options.map(s => serverLabel(s, regions, serverGroups))).size, 3)
  assert.equal(serverLabel(prod, regions, serverGroups), '长安（微信大区 / 一区组）')
  assert.equal(serverLabel(prod, regions, serverGroups, { includeEnv: true }), '长安（正式 · 微信大区 / 一区组）')
  assert.equal(serverLabel(trial), '测试 · 长安')
  assert.doesNotMatch(serverLabel(prod, regions, serverGroups), /#/)
  assert.equal(serverName({ server_id: '17', server_name: '区服 #17' }), '17服')
  const serverIds = options.map(s => s.server_key)
  const snapshot = datedFilter({ gameId: 1, env: 'all', serverIds, dateRange: ['2026-01-01', '2026-01-02'] })
  serverIds.length = 0
  assert.equal(buildFilterParams(snapshot).server_ids, '@srv:prod:11:111:31,@srv:prod:11:112:31,@srv:test:12:121:31')
})

test('具体服联动大区、组和渠道；混合环境逐服使用对应绑定，未绑定不匹配', () => {
  assert.deepEqual(serverOptions(servers, apps, {}), [prod, sameNumber])
  assert.deepEqual(serverOptions(servers, apps, { env: 'all', region_ids: [12] }), [trial])
  assert.deepEqual(serverOptions(servers, apps, { server_group_ids: [112] }), [sameNumber])
  const filter = { env: 'all', channel_app_ids: [51] }
  assert.deepEqual(serverOptions(servers, apps, filter), [prod, trial])
  assert.deepEqual(serverOptions(servers, apps, { ...filter, env: 'test' }), [trial])
  assert.deepEqual(serverOptions(servers, apps, { ...filter, channel_app_ids: [99] }), [])
  const swapped = [{ id: 51, prod_server_group_id: 121, test_server_group_id: 111 }]
  assert.deepEqual(channelOptions(swapped, groupOptions(serverGroups, regions, []), [], 'all'), [])
  assert.deepEqual(serverOptions(servers, swapped, filter), [])
  assert.deepEqual(serverOptions([{ ...prod, server_group_id: 0 }], apps, { channel_app_ids: [53] }), [])
})

test('历史规则保留裸服号含义，缺失的精确键只解码展示；联动清空限制需确认', () => {
  assert.match(savedServerLabel('1'), /旧服号 1.*所有同号服/)
  assert.equal(savedServerLabel(prod.server_key, regions, serverGroups), '1服（正式 · 微信大区 / 一区组）')
  assert.equal(savedServerLabel('@srv:test:12:121:30312ce58cba', regions, serverGroups), '01,区（测试 · 测试大区 / 测试组）')
  assert.equal(savedServerLabel('@srv:test:12:121:ff'), '@srv:test:12:121:ff')
  const rule = { channel_app_ids: [51], server_ids: ['1', trial.server_key] }
  assert.equal(clearedRuleFilters(rule, rule), '')
  assert.equal(clearedRuleFilters(rule, { channel_app_ids: [52], server_ids: [] }), '具体区服')
  assert.equal(clearedRuleFilters(rule, { channel_app_ids: [], server_ids: [] }), '渠道包、具体区服')
  assert.equal(clearedRuleFilters(rule, { server_ids: [prod.server_key] }), '渠道包')
  assert.equal(clearedRuleFilters(null, {}), '')
})

test('区服按自然序分组，并将连续数字区服压缩为 server_ranges', () => {
  const mk = (id, name = `宸霄${id}服`) => ({
    env: 'prod', region_id: 11, server_group_id: 111,
    server_id: String(id), server_name: name,
    server_key: `@srv:prod:11:111:${Buffer.from(String(id)).toString('hex')}`
  })
  const raw = [mk(10), mk(2), mk(1), mk(3), mk(5), mk('alpha', '先锋服')]
  assert.deepEqual(sortServersNatural(raw).map(s => s.server_id), ['1', '2', '3', '5', '10', 'alpha'])
  const grouped = groupServers(raw, regions, serverGroups, false)
  assert.equal(grouped.length, 1)
  assert.equal(grouped[0].label, '微信大区 / 一区组')
  assert.deepEqual(grouped[0].servers.map(s => s.server_id), ['1', '2', '3', '5', '10', 'alpha'])

  const picked = [mk(1).server_key, mk(2).server_key, mk(3).server_key, mk(10).server_key, mk('alpha', '先锋服').server_key]
  const res = compressServerSelection(picked, raw)
  assert.deepEqual(res.serverRanges, ['prod:11:111:1~3'])
  assert.deepEqual(res.serverIds, [mk(10).server_key, mk('alpha', '先锋服').server_key])
  assert.deepEqual(res.tags.map(t => t.label), ['宸霄1服 ~ 宸霄3服', '宸霄10服', '先锋服'])
  assert.equal(buildFilterParams({ game_id: 1, env: 'prod', server_ids: res.serverIds, server_ranges: res.serverRanges }).server_ranges, 'prod:11:111:1~3')
})

test('大区服数量下区间直接合并，支持 1~50000 且不同区服组互不串区', () => {
  let ranges = mergeServerRange([], { env: 'prod', region_id: 11, server_group_id: 111, from: 1n, to: 100n })
  ranges = mergeServerRange(ranges, { env: 'prod', region_id: 11, server_group_id: 111, from: 50n, to: 200n })
  ranges = mergeServerRange(ranges, { env: 'prod', region_id: 11, server_group_id: 111, from: 201n, to: 50000n })
  ranges = mergeServerRange(ranges, { env: 'prod', region_id: 11, server_group_id: 112, from: 1n, to: 500n })
  assert.deepEqual(ranges, ['prod:11:111:1~50000', 'prod:11:112:1~500'])
  assert.equal(formatServerRangeTag(ranges[0], regions, serverGroups, false), '1服 ~ 50000服')
  assert.equal(formatServerRangeTag(ranges[0], regions, serverGroups, true), '1服 ~ 50000服（微信大区 / 一区组）')
})
