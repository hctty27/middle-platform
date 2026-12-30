export type DeepLinkNav = 'reference' | 'chat' | 'monitor' | 'data' | 'system'
export type DeepLinkRefTab = 'realtime' | 'overview' | 'retention' | 'ltv' | 'revenue' | 'behavior'
export type DeepLinkMonitorTab = 'rules' | 'events'

export interface DeepLinkTarget {
  nav?: DeepLinkNav
  refTab?: DeepLinkRefTab
  monitorTab?: DeepLinkMonitorTab
  gameId?: number
  env?: 'prod' | 'all'
  regionId?: number
  serverGroupId?: number
  dateRange?: [string, string]
  ruleId?: number
}

const STORAGE_KEY = 'analytics_pending_deeplink'
const NAV_SET = new Set<string>(['reference', 'chat', 'monitor', 'data', 'system'])
const REF_TAB_SET = new Set<string>(['realtime', 'overview', 'retention', 'ltv', 'revenue', 'behavior'])
const MONITOR_TAB_SET = new Set<string>(['rules', 'events'])
const DATE_RE = /^\d{4}-\d{2}-\d{2}$/

function parsePositiveInt(raw: string | null): number | undefined {
  if (!raw || !/^\d+$/.test(raw)) return undefined
  const n = Number(raw)
  return Number.isSafeInteger(n) && n > 0 ? n : undefined
}

function isValidDateString(raw: string | null): raw is string {
  if (!raw || !DATE_RE.test(raw)) return false
  const [y, m, d] = raw.split('-').map(Number)
  const dt = new Date(Date.UTC(y, m - 1, d))
  return dt.getUTCFullYear() === y && dt.getUTCMonth() === m - 1 && dt.getUTCDate() === d
}

export function parseDeepLink(search: string): DeepLinkTarget | null {
  const params = new URLSearchParams(search.startsWith('?') ? search.slice(1) : search)
  const target: DeepLinkTarget = {}

  const rawNav = params.get('nav')
  if (rawNav && NAV_SET.has(rawNav)) {
    target.nav = rawNav as DeepLinkNav
  }

  const rawTab = params.get('tab')
  if (rawTab) {
    if (target.nav === 'monitor' && MONITOR_TAB_SET.has(rawTab)) {
      target.monitorTab = rawTab as DeepLinkMonitorTab
    } else if ((!target.nav || target.nav === 'reference') && REF_TAB_SET.has(rawTab)) {
      target.refTab = rawTab as DeepLinkRefTab
    }
  }

  const gameId = parsePositiveInt(params.get('game_id'))
  if (gameId !== undefined) target.gameId = gameId

  const rawEnv = params.get('env')
  if (rawEnv === 'prod' || rawEnv === 'all') {
    target.env = rawEnv
  }

  const regionId = parsePositiveInt(params.get('region_id'))
  if (regionId !== undefined) target.regionId = regionId

  const serverGroupId = parsePositiveInt(params.get('server_group_id'))
  if (serverGroupId !== undefined) target.serverGroupId = serverGroupId

  const ruleId = parsePositiveInt(params.get('rule_id'))
  if (ruleId !== undefined) target.ruleId = ruleId

  const start = params.get('start')
  const end = params.get('end')
  if (isValidDateString(start) && isValidDateString(end) && start <= end) {
    target.dateRange = [start, end]
  }

  return Object.keys(target).length > 0 ? target : null
}

function defaultSessionStorage(): Storage | undefined {
  try {
    return typeof window !== 'undefined' ? window.sessionStorage : undefined
  } catch {
    return undefined
  }
}

export function savePendingDeepLink(search: string, storage: Storage | undefined = defaultSessionStorage()): void {
  if (!storage) return
  if (!parseDeepLink(search)) return
  const params = new URLSearchParams(search.startsWith('?') ? search.slice(1) : search)
  params.delete('sso')
  const qs = params.toString()
  if (!qs) return
  try {
    storage.setItem(STORAGE_KEY, '?' + qs)
  } catch {
    // 禁用存储时忽略
  }
}

export function consumePendingDeepLink(storage: Storage | undefined = defaultSessionStorage()): string {
  if (!storage) return ''
  try {
    const raw = storage.getItem(STORAGE_KEY) || ''
    if (raw) storage.removeItem(STORAGE_KEY)
    return raw
  } catch {
    return ''
  }
}
