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
    server_ids: [...(ctx.serverIds ?? [])],
    server_ranges: [...(ctx.serverRanges ?? [])]
  }
}

export function datedFilter(ctx: GlobalContextState) {
  return { ...contextFilter(ctx), start_date: ctx.dateRange[0], end_date: ctx.dateRange[1] }
}

export function buildFilterParams(filter: Partial<CommonFilter>) {
  const params: Record<string, string | number> = { env: filter.env || 'prod' }
  if (filter.game_id && filter.game_id > 0) params.game_id = filter.game_id
  for (const key of ['region_ids', 'server_group_ids', 'channel_app_ids', 'server_ids', 'server_ranges'] as const) {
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

const DIGITS_ONLY_RE = /^\d{1,18}$/

export function serverName(s: Pick<ServerIdentity, 'server_id' | 'server_name'>) {
  const raw = s.server_name?.trim()
  if (raw && !/^区服\s*#\s*/.test(raw)) return raw
  return DIGITS_ONLY_RE.test(s.server_id) ? `${s.server_id}服` : s.server_id
}

export function serverGroupHeading(
  env: ServerIdentity['env'],
  regionId: number,
  groupId: number,
  regions: RegionOption[] = [],
  groups: ServerGroupOption[] = [],
  includeEnv = false
) {
  const region = regions.find(r => r.id === regionId)
  const group = groups.find(g => g.id === groupId)
  const area = region?.name || region?.code || '大区'
  const cluster = group?.name || group?.code || '区服组'
  const prefix = includeEnv ? (env === 'test' ? '测试 · ' : '正式 · ') : (env === 'test' ? '测试 · ' : '')
  return `${prefix}${area} / ${cluster}`
}

export function serverLabel(s: ServerIdentity, regions: RegionOption[] = [], groups: ServerGroupOption[] = [], opts?: { includeEnv?: boolean }) {
  const name = serverName(s)
  const showScope = regions.length > 0 || groups.length > 0
  if (!showScope) {
    const prefix = s.env === 'test' ? '测试 · ' : (opts?.includeEnv ? '正式 · ' : '')
    return `${prefix}${name}`
  }
  const heading = serverGroupHeading(s.env, s.region_id, s.server_group_id, regions, groups, Boolean(opts?.includeEnv))
  return `${name}（${heading}）`
}

// 历史规则可能只有裸服号，也可能已不在候选列表内。只解码用于展示，绝不据此改写筛选值。
export function savedServerLabel(value: string, regions: RegionOption[] = [], groups: ServerGroupOption[] = []) {
  if (!value.startsWith('@srv:')) return `旧服号 ${value}（范围内所有同号服）`
  const parts = /^@srv:(prod|test):(\d+):(\d+):((?:[\da-fA-F]{2})+)$/.exec(value)
  if (!parts) return value
  try {
    return serverLabel({
      server_key: value, env: parts[1] === 'test' ? 'test' : 'prod', region_id: Number(parts[2]), server_group_id: Number(parts[3]),
      server_id: decodeURIComponent(parts[4].replace(/../g, '%$&')), server_name: ''
    }, regions, groups, { includeEnv: true })
  } catch { return value }
}

export function compareServerIdNatural(a: string, b: string) {
  const aNum = DIGITS_ONLY_RE.test(a)
  const bNum = DIGITS_ONLY_RE.test(b)
  if (aNum && bNum) {
    const diff = BigInt(a) - BigInt(b)
    if (diff !== 0n) return diff < 0n ? -1 : 1
  } else if (aNum !== bNum) {
    return aNum ? -1 : 1
  }
  return a.localeCompare(b, 'zh-CN', { numeric: true, sensitivity: 'base' })
}

export function sortServersNatural<T extends ServerIdentity>(list: T[]) {
  return [...list].sort((a, b) => {
    if (a.env !== b.env) return a.env === 'prod' ? -1 : 1
    if (a.region_id !== b.region_id) return a.region_id - b.region_id
    if (a.server_group_id !== b.server_group_id) return a.server_group_id - b.server_group_id
    const cmp = compareServerIdNatural(a.server_id, b.server_id)
    if (cmp !== 0) return cmp
    return a.server_key.localeCompare(b.server_key)
  })
}

export interface ServerOptionGroup {
  key: string
  label: string
  env: 'prod' | 'test'
  region_id: number
  server_group_id: number
  servers: ServerOption[]
}

export function groupServers(
  servers: ServerOption[],
  regions: RegionOption[] = [],
  groups: ServerGroupOption[] = [],
  includeEnv = false,
  preserveOrder = false
): ServerOptionGroup[] {
  const sorted = preserveOrder ? servers : sortServersNatural(servers)
  const map = new Map<string, ServerOptionGroup>()
  for (const s of sorted) {
    const key = `${s.env}:${s.region_id}:${s.server_group_id}`
    let g = map.get(key)
    if (!g) {
      g = {
        key,
        label: serverGroupHeading(s.env, s.region_id, s.server_group_id, regions, groups, includeEnv),
        env: s.env,
        region_id: s.region_id,
        server_group_id: s.server_group_id,
        servers: []
      }
      map.set(key, g)
    }
    g.servers.push(s)
  }
  return Array.from(map.values())
}

export interface CompressedServerTag {
  key: string
  label: string
  serverKeys: string[]
}

export function compressServerSelection(selectedKeys: Iterable<string>, allServers: ServerOption[]) {
  const selected = new Set(selectedKeys)
  const sorted = sortServersNatural(allServers)
  const byGroup = new Map<string, ServerOption[]>()
  for (const s of sorted) {
    const key = `${s.env}:${s.region_id}:${s.server_group_id}`
    let list = byGroup.get(key)
    if (!list) {
      list = []
      byGroup.set(key, list)
    }
    list.push(s)
  }
  const serverIds: string[] = []
  const serverRanges: string[] = []
  const tags: CompressedServerTag[] = []

  const flushRun = (run: ServerOption[]) => {
    if (!run.length) return
    const allDigits = run.every(s => DIGITS_ONLY_RE.test(s.server_id))
    const keys = run.map(s => s.server_key)
    if (run.length >= 2 && allDigits) {
      const first = run[0]
      const last = run[run.length - 1]
      const from = BigInt(first.server_id).toString()
      const to = BigInt(last.server_id).toString()
      const rangeStr = `${first.env}:${first.region_id}:${first.server_group_id}:${from}~${to}`
      serverRanges.push(rangeStr)
      tags.push({ key: `r:${rangeStr}`, label: `${serverName(first)} ~ ${serverName(last)}`, serverKeys: keys })
      return
    }
    for (const s of run) {
      serverIds.push(s.server_key)
      tags.push({ key: `s:${s.server_key}`, label: serverName(s), serverKeys: [s.server_key] })
    }
  }

  for (const list of byGroup.values()) {
    let run: ServerOption[] = []
    let prevIdx = -1
    list.forEach((s, idx) => {
      if (!selected.has(s.server_key)) return
      if (!run.length) {
        run = [s]
        prevIdx = idx
        return
      }
      const prev = run[run.length - 1]
      const contiguousDigits = DIGITS_ONLY_RE.test(prev.server_id) && DIGITS_ONLY_RE.test(s.server_id) && idx === prevIdx + 1
      if (contiguousDigits) {
        run.push(s)
        prevIdx = idx
      } else {
        flushRun(run)
        run = [s]
        prevIdx = idx
      }
    })
    flushRun(run)
  }

  return { serverIds, serverRanges, tags }
}

export interface ParsedServerRange {
  env: 'prod' | 'test'
  region_id: number
  server_group_id: number
  from: bigint
  to: bigint
}

export function parseServerRange(value: string): ParsedServerRange | null {
  const m = /^(prod|test):(\d+):(\d+):(\d{1,18})~(\d{1,18})$/.exec(value.trim())
  if (!m) return null
  const region_id = Number(m[2])
  const server_group_id = Number(m[3])
  const from = BigInt(m[4])
  const to = BigInt(m[5])
  if (region_id <= 0 || server_group_id <= 0 || from > to) return null
  return { env: m[1] === 'test' ? 'test' : 'prod', region_id, server_group_id, from, to }
}

export function mergeServerRange(existing: string[], incoming: ParsedServerRange): string[] {
  const items: ParsedServerRange[] = []
  for (const raw of existing) {
    const parsed = parseServerRange(raw)
    if (parsed) items.push(parsed)
  }
  const lo = incoming.from <= incoming.to ? incoming.from : incoming.to
  const hi = incoming.from <= incoming.to ? incoming.to : incoming.from
  items.push({ ...incoming, from: lo, to: hi })

  const byGroup = new Map<string, ParsedServerRange[]>()
  for (const it of items) {
    const key = `${it.env}:${it.region_id}:${it.server_group_id}`
    const list = byGroup.get(key)
    if (list) list.push(it)
    else byGroup.set(key, [it])
  }
  const out: string[] = []
  for (const list of byGroup.values()) {
    list.sort((a, b) => (a.from < b.from ? -1 : a.from > b.from ? 1 : (a.to < b.to ? -1 : a.to > b.to ? 1 : 0)))
    const merged: ParsedServerRange[] = []
    for (const it of list) {
      const last = merged[merged.length - 1]
      if (!last || it.from > last.to + 1n) {
        merged.push({ ...it })
      } else if (it.to > last.to) {
        last.to = it.to
      }
    }
    for (const m of merged) {
      out.push(`${m.env}:${m.region_id}:${m.server_group_id}:${m.from}~${m.to}`)
    }
  }
  return out
}

export function formatServerRangeTag(
  value: string,
  regions: RegionOption[] = [],
  groups: ServerGroupOption[] = [],
  includeGroup = false,
  includeEnv = false
) {
  const r = parseServerRange(value)
  if (!r) return value
  const span = r.from === r.to ? `${r.from}服` : `${r.from}服 ~ ${r.to}服`
  if (!includeGroup) return span
  return `${span}（${serverGroupHeading(r.env, r.region_id, r.server_group_id, regions, groups, includeEnv)}）`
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
