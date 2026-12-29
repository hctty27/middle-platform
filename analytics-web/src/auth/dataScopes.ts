import type { ScopeOptions } from '../types/analytics'
import { groupLabel, regionLabel } from '../utils/filters.ts'

export interface DataScope {
  game_id: number
  region_ids: number[]
  server_group_ids: number[]
}

export interface DataGrant {
  all_games: boolean
  allowed_game_ids: number[]
  data_scopes?: DataScope[]
}

export function describeGrant(grant: DataGrant, options: ScopeOptions) {
  if (grant.all_games) return '全部游戏（含未来新增）'
  return grant.allowed_game_ids?.map(id => {
    const name = options.games.find(g => g.id === id)?.name || `游戏 #${id}`
    const partial = grant.data_scopes?.find(s => s.game_id === id)
    if (!partial) return `${name}（整款游戏）`
    const regions = (partial.region_ids ?? []).map(rid => {
      const r = options.regions.find(r => r.id === rid && r.game_id === id)
      return `${r ? regionLabel(r) : `大区 #${rid}`}全区`
    })
    const groups = (partial.server_group_ids ?? []).map(gid => {
      const g = options.serverGroups.find(g => g.id === gid && g.game_id === id)
      return g ? groupLabel(g, options.regions) : `区服组 #${gid}`
    })
    return `${name}（${[...regions, ...groups].join('、') || '未分配范围'}）`
  }).join('；') || '未分配游戏'
}

export interface ScopeNode {
  key: string
  id: number
  label: string
  search: string
  parents: string[]
  children: ScopeNode[]
}

export function scopeTree({ games, regions, serverGroups }: ScopeOptions): ScopeNode[] {
  function node(key: string, id: number, name: string, code: string, parent?: ScopeNode): ScopeNode {
    const label = `${name} (#${id})`
    const parents = parent ? [...parent.parents, parent.key] : []
    return { key, id, label, parents, search: `${parent?.search ?? ''} ${label} ${code}`.toLowerCase(), children: [] }
  }
  return games.map(game => {
    const root = node(`g:${game.id}`, game.id, game.name || game.code, game.code)
    for (const region of regions.filter(r => r.game_id === game.id)) {
      const area = node(`r:${game.id}:${region.id}`, region.id, regionLabel(region), region.code, root)
      for (const group of serverGroups.filter(g => g.game_id === game.id && g.region_id === region.id)) {
        area.children.push(node(`s:${game.id}:${group.id}`, group.id, group.name || group.code, group.code, area))
      }
      root.children.push(area)
    }
    return root
  })
}

export function checkedScopes(grant: DataGrant): Set<string> {
  const keys = new Set<string>()
  for (const id of grant.allowed_game_ids ?? []) {
    const partial = grant.data_scopes?.find(s => s.game_id === id)
    if (!partial) keys.add(`g:${id}`)
    else {
      for (const rid of partial.region_ids ?? []) keys.add(`r:${id}:${rid}`)
      for (const gid of partial.server_group_ids ?? []) keys.add(`s:${id}:${gid}`)
    }
  }
  return keys
}

// 只有主动勾选父节点才覆盖其子树。逐项勾满子节点不包含将来新增的范围。
export function toggleScope(keys: Set<string>, node: ScopeNode) {
  if (node.parents.some(k => keys.has(k)) || keys.delete(node.key)) return
  keys.add(node.key)
  for (const child of node.children) {
    keys.delete(child.key)
    for (const group of child.children) keys.delete(group.key)
  }
}

export function selectedScopes(tree: ScopeNode[], keys: Set<string>) {
  const gameIds: number[] = []
  const dataScopes: DataScope[] = []
  const missing = new Set(keys)
  for (const game of tree) {
    if (missing.delete(game.key)) {
      gameIds.push(game.id)
      continue
    }
    const scope: DataScope = { game_id: game.id, region_ids: [], server_group_ids: [] }
    for (const region of game.children) {
      if (missing.delete(region.key)) scope.region_ids.push(region.id)
      else for (const group of region.children) {
        if (missing.delete(group.key)) scope.server_group_ids.push(group.id)
      }
    }
    if (scope.region_ids.length || scope.server_group_ids.length) {
      gameIds.push(game.id)
      dataScopes.push(scope)
    }
  }
  return { gameIds, dataScopes, missing }
}

export function canTargetScope(grant: DataGrant | null, gameId: number, regionId: number, groupId: number) {
  if (!gameId || (groupId && !regionId)) return false
  if (!grant || grant.all_games) return true
  if (!grant.allowed_game_ids?.includes(gameId)) return false
  const partial = grant.data_scopes?.find(s => s.game_id === gameId)
  return !partial || !!partial.region_ids?.includes(regionId) || !!partial.server_group_ids?.includes(groupId)
}
