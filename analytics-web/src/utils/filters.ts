import type { ChannelAppOption, CommonFilter, GlobalContextState, RegionOption, ServerGroupOption, ServerIdentity, ServerOption } from '../types/analytics'

export const serverScopeNote = '开服和在线人数按区服统计，不按渠道包拆分。'

// 查询、导出、AI 与钉选使用同一份筛选快照，不保留可变的 UI 数组引用。
export function contextFilter(ctx: GlobalContextState) {
  if (!ctx.gameId) throw new Error('请先选择游戏')
  return {
    game_id: ctx.gameId,
    env: ctx.env || 'prod',
    region_ids: [...(ctx.regionIds ?? [])],
    server_group_ids: [...(ctx.serverGroupIds ?? [])],
    channel_app_ids: [...(ctx.channelAppIds ?? [])],
    server_ids: [...(ctx.serverIds ?? [])]
  }
}

export function datedFilter(ctx: GlobalContextState) {
  return { ...contextFilter(ctx), start_date: ctx.dateRange[0], end_date: ctx.dateRange[1] }
}

export function buildFilterParams(filter: Partial<CommonFilter>) {
  const params: Record<string, string | number> = { env: filter.env || 'prod' }
  if (filter.game_id && filter.game_id > 0) params.game_id = filter.game_id
  for (const key of ['region_ids', 'server_group_ids', 'channel_app_ids', 'server_ids'] as const) {
    if (filter[key]?.length) params[key] = filter[key].join(',')
  }
  return params
}

export function regionOptions(regions: RegionOption[], gameId: number | null, env: CommonFilter['env']) {
  return regions.filter(r => r.game_id === gameId && (env === 'all' || r.env_type === env))
}

export function groupOptions(groups: ServerGroupOption[], regions: RegionOption[], regionIds: number[]) {
  const visible = new Map(regions.filter(r => !regionIds.length || regionIds.includes(r.id)).map(r => [r.id, r.env_type]))
  return groups.filter(g => visible.has(g.region_id)).map(g => ({ ...g, env_type: visible.get(g.region_id) }))
}

export function channelOptions(apps: ChannelAppOption[], groups: ReturnType<typeof groupOptions>, groupIds: number[], env: CommonFilter['env']) {
  const visible = new Map(groups.filter(g => !groupIds.length || groupIds.includes(g.id)).map(g => [g.id, g.env_type]))
  return apps.filter(app =>
    (env !== 'test' && visible.get(app.prod_server_group_id) === 'prod') || (env !== 'prod' && visible.get(app.test_server_group_id) === 'test'))
}

export function serverOptions(servers: ServerOption[], apps: ChannelAppOption[], filter: Partial<CommonFilter>) {
  const { env = 'prod', region_ids = [], server_group_ids = [], channel_app_ids = [] } = filter
  const selected = apps.filter(a => channel_app_ids.includes(a.id))
  return servers.filter(s => s.server_key && (env === 'all' || s.env === env)
    && (!region_ids.length || region_ids.includes(s.region_id))
    && (!server_group_ids.length || server_group_ids.includes(s.server_group_id))
    && (!channel_app_ids.length || selected.some(app => {
      const group = s.env === 'test' ? app.test_server_group_id : app.prod_server_group_id
      return group > 0 && group === s.server_group_id
    })))
}

export function serverLabel(s: ServerIdentity, regions: RegionOption[] = [], groups: ServerGroupOption[] = []) {
  const region = regions.find(r => r.id === s.region_id)
  const group = groups.find(g => g.id === s.server_group_id)
  const area = `${region?.name || region?.code || '大区'} #${s.region_id}`
  const cluster = `${group?.name || group?.code || '组'} #${s.server_group_id}`
  const id = `区服 #${s.server_id}`
  const name = s.server_name?.trim()
  return `${s.env === 'test' ? '测试' : '正式'} · ${area} / ${cluster} / ${id}${name && name !== id ? ` · ${name}` : ''}`
}

// 历史规则可能只有裸服号，也可能已不在候选列表内。只解码用于展示，绝不据此改写筛选值。
export function savedServerLabel(value: string) {
  if (!value.startsWith('@srv:')) return `旧服号 #${value}（范围内所有同号服）`
  const parts = /^@srv:(prod|test):(\d+):(\d+):((?:[\da-fA-F]{2})+)$/.exec(value)
  if (!parts) return value
  try {
    return serverLabel({
      server_key: value, env: parts[1] === 'test' ? 'test' : 'prod', region_id: Number(parts[2]), server_group_id: Number(parts[3]),
      server_id: decodeURIComponent(parts[4].replace(/../g, '%$&')), server_name: ''
    })
  } catch { return value }
}

type RuleFilters = Pick<CommonFilter, 'channel_app_ids' | 'server_ids'>

export function clearedRuleFilters(original: RuleFilters | null, draft: RuleFilters) {
  const cleared = []
  if (original?.channel_app_ids?.length && !draft.channel_app_ids?.length) cleared.push('渠道包')
  if (original?.server_ids?.length && !draft.server_ids?.length) cleared.push('具体区服')
  return cleared.join('、')
}

export function regionLabel(region: RegionOption) {
  return `${region.name || region.code}${region.env_type === 'test' ? '（测试）' : ''}`
}

export function groupLabel(group: ServerGroupOption, regions: RegionOption[]) {
  const region = regions.find(r => r.id === group.region_id)
  return `${group.name || group.code} / ${region ? regionLabel(region) : `大区 #${group.region_id}`}`
}
