import { computed, ref } from 'vue'
import { signHmacRequest } from './signature'
import type { DataGrant, DataScope } from './dataScopes'

export type Role = 'super_admin' | 'operator' | 'viewer'
export type Feature = 'query' | 'monitor' | 'chat'
export type Permission = 'dashboard.read' | 'monitor.read' | 'monitor.manage' | 'report.export'
  | 'ai.use' | 'users.manage' | 'mcp.manage' | 'raw.export' | 'chat.read'

export const ALL_FEATURES: Feature[] = ['query', 'monitor', 'chat']
export const featureLabels: Record<Feature, string> = {
  query: '查询',
  monitor: '监控',
  chat: '聊天'
}

export const DEFAULT_MAX_LOOKBACK_DAYS = 45
export const MAX_ALLOWED_LOOKBACK_DAYS = 3650

export interface User extends DataGrant {
  id: number
  sso_user_id: number
  username: string
  name: string
  avatar: string
  role: Role | ''
  features?: Feature[]
  status: 'pending' | 'active' | 'disabled'
  sso_status: 'normal' | 'banned' | 'resigned'
  max_lookback_days?: number | null
  expires_at?: string | null
  expired?: boolean
  permissions: string[]
  mcp_key_status: 'none' | 'enabled' | 'disabled'
  last_login_at: string
}

export const roleLabels: Record<Role, string> = { super_admin: '超级管理员', operator: '查询+监控', viewer: '查询' }

export function legacyFeaturesForRole(role: Role | '' | undefined): Feature[] {
  if (role === 'super_admin') return [...ALL_FEATURES]
  if (role === 'operator') return ['query', 'monitor']
  if (role === 'viewer') return ['query']
  return []
}

export function effectiveFeatures(user: Pick<User, 'role' | 'features'> | null | undefined): Feature[] {
  if (!user) return []
  if (user.role === 'super_admin') return [...ALL_FEATURES]
  if (Array.isArray(user.features) && user.features.length > 0) {
    return ALL_FEATURES.filter(f => user.features!.includes(f))
  }
  return legacyFeaturesForRole(user.role)
}

export function formatUserAccess(user: Pick<User, 'role' | 'features'> | null | undefined): string {
  if (!user || !user.role) return '未分配'
  if (user.role === 'super_admin') return roleLabels.super_admin
  const list = effectiveFeatures(user)
  return list.length ? list.map(f => featureLabels[f]).join('+') : '未分配'
}

export type PermissionGrant = Required<DataGrant> & {
  role: Role
  features: Feature[]
  max_lookback_days: number | null
  expires_at: string | null
}

export function isValidDateString(dateStr: string | null | undefined): boolean {
  if (!dateStr || !/^\d{4}-\d{2}-\d{2}$/.test(dateStr)) return false
  const [y, m, d] = dateStr.split('-').map(Number)
  if (!y || !m || !d) return false
  const dt = new Date(Date.UTC(y, m - 1, d))
  return dt.getUTCFullYear() === y && dt.getUTCMonth() === m - 1 && dt.getUTCDate() === d
}

export function permissionGrant(form: {
  superAdmin: boolean
  query?: boolean
  monitor: boolean
  chat?: boolean
  allGames: boolean
  gameIds: number[]
  dataScopes: DataScope[]
  maxLookbackDays?: number | null
  expiresAt?: string | null
}): PermissionGrant | null {
  const features: Feature[] = form.superAdmin
    ? [...ALL_FEATURES]
    : ALL_FEATURES.filter(f => (f === 'query' ? (form.query ?? true) : f === 'monitor' ? form.monitor : Boolean(form.chat)))
  if (!form.superAdmin && !features.length) return null
  const role: Role = form.superAdmin ? 'super_admin' : features.includes('monitor') ? 'operator' : 'viewer'
  const all_games = form.superAdmin || form.allGames
  if (!all_games && !form.gameIds.length) return null
  let max_lookback_days: number | null = null
  if (!form.superAdmin) {
    const raw = form.maxLookbackDays === undefined ? DEFAULT_MAX_LOOKBACK_DAYS : form.maxLookbackDays
    if (raw !== null) {
      if (!Number.isInteger(raw) || raw < 1 || raw > MAX_ALLOWED_LOOKBACK_DAYS) return null
      max_lookback_days = raw
    }
  }
  let expires_at: string | null = null
  if (!form.superAdmin && form.expiresAt !== undefined && form.expiresAt !== null) {
    if (!isValidDateString(form.expiresAt)) return null
    expires_at = form.expiresAt
  }
  return {
    role,
    features,
    all_games,
    allowed_game_ids: all_games ? [] : [...form.gameIds],
    data_scopes: all_games ? [] : form.dataScopes,
    max_lookback_days,
    expires_at
  }
}

export function formatExpiresAt(expiresAt: string | null | undefined, role?: Role | ''): string {
  if (role === 'super_admin' || !expiresAt) return '永久'
  return expiresAt
}

export function daysUntilExpiry(expiresAt: string | null | undefined, today: string): number | null {
  if (!isValidDateString(expiresAt) || !isValidDateString(today)) return null
  const [ey, em, ed] = expiresAt!.split('-').map(Number)
  const [ty, tm, td] = today.split('-').map(Number)
  return Math.round((Date.UTC(ey, em - 1, ed) - Date.UTC(ty, tm - 1, td)) / 86_400_000)
}

export function userMaxLookbackDays(user: User | null | undefined = currentUser.value): number | null {
  if (authMode() !== 'sso' || !user || user.role === 'super_admin') return null
  const days = user.max_lookback_days
  return typeof days === 'number' && Number.isInteger(days) && days > 0 ? days : null
}

const serverLookback = ref<{ days: number | null; minDate: string | null } | null>(null)

export function syncLookbackWindow(days?: number | null, minDate?: string | null): void {
  if (authMode() !== 'sso' || currentUser.value?.role === 'super_admin') {
    serverLookback.value = null
    return
  }
  const normalizedDays = typeof days === 'number' && Number.isInteger(days) && days > 0 ? days : null
  const normalizedMinDate = typeof minDate === 'string' && /^\d{4}-\d{2}-\d{2}$/.test(minDate) ? minDate : null
  serverLookback.value = { days: normalizedDays, minDate: normalizedMinDate }
}

export function clearLookbackWindow(): void {
  serverLookback.value = null
}

export function effectiveLookbackDays(user: User | null | undefined = currentUser.value): number | null {
  if (authMode() !== 'sso' || !user || user.role === 'super_admin') return null
  if (serverLookback.value) return serverLookback.value.days
  return userMaxLookbackDays(user)
}

export function effectiveMinQueryDate(today: string, user: User | null | undefined = currentUser.value): string | null {
  if (authMode() !== 'sso' || !user || user.role === 'super_admin') return null
  if (serverLookback.value) {
    if (serverLookback.value.minDate) return serverLookback.value.minDate
    return minAllowedDateString(serverLookback.value.days, today)
  }
  return minAllowedDateString(userMaxLookbackDays(user), today)
}

export function formatLookbackDays(days: number | null | undefined, role?: Role | ''): string {
  if (role === 'super_admin' || !days || days <= 0) return '不限'
  return `最近 ${days} 天`
}

export function shiftDateString(dateStr: string, offsetDays: number): string {
  const [y, m, d] = dateStr.split('-').map(Number)
  if (!y || !m || !d) return dateStr
  const dt = new Date(Date.UTC(y, m - 1, d + offsetDays))
  const yy = dt.getUTCFullYear()
  const mm = String(dt.getUTCMonth() + 1).padStart(2, '0')
  const dd = String(dt.getUTCDate()).padStart(2, '0')
  return `${yy}-${mm}-${dd}`
}

export function minAllowedDateString(days: number | null | undefined, today: string): string | null {
  if (!days || !Number.isInteger(days) || days <= 0) return null
  return shiftDateString(today, -(days - 1))
}

export function clampDateRange(range: [string, string], minDate: string | null, today: string): [string, string] {
  if (!minDate) return range
  const [start, end] = range
  if (!start || !end || end < minDate) return [minDate, today]
  if (start < minDate) return [minDate, end]
  return range
}

export function isDateBeforeMin(date: Date, minDate: string | null): boolean {
  if (!minDate) return false
  const y = date.getFullYear()
  const m = String(date.getMonth() + 1).padStart(2, '0')
  const d = String(date.getDate()).padStart(2, '0')
  return `${y}-${m}-${d}` < minDate
}

export function authMode(): 'hmac' | 'sso' {
  return window.__ANALYTICS_CONFIG__?.authMode === 'sso' ? 'sso' : 'hmac'
}

export function apiBaseUrl(): string {
  // SSO 始终使用同源 Cookie，不能把账号标识发送给自定义的跨域服务。
  if (authMode() === 'sso') return '/api/analytics'
  const custom = window.__ANALYTICS_CONFIG__?.apiBase?.trim()
  return (custom || '/api/analytics').replace(/\/+$/, '')
}

const SECRET_KEY = 'analytics_web_hmac_secret'
if (authMode() === 'sso' && typeof sessionStorage !== 'undefined') {
  sessionStorage.removeItem(SECRET_KEY)
  sessionStorage.removeItem('analytics_web_sso_token')
}
const secretRef = ref(authMode() === 'hmac' ? sessionStorage.getItem(SECRET_KEY) ?? '' : '')
export const currentUser = ref<User | null>(null)
export const ssoState = ref<'checking' | 'anonymous' | 'pending' | 'denied' | 'expired' | 'failed' | 'active'>('checking')

export const isAuthenticated = computed(() => authMode() === 'sso'
  ? ssoState.value === 'active' && currentUser.value?.status === 'active' && currentUser.value.sso_status === 'normal' && !currentUser.value.expired
  : new TextEncoder().encode(secretRef.value).length >= 32)

export function can(permission: Permission): boolean {
  if (authMode() === 'hmac') return permission !== 'users.manage'
  return isAuthenticated.value && currentUser.value?.permissions?.includes(permission) === true
}

export function setAccessSecret(secret: string): void {
  const trimmed = secret.trim()
  if (new TextEncoder().encode(trimmed).length < 32) {
    throw new Error('访问密钥长度至少需要 32 字节')
  }
  secretRef.value = trimmed
  sessionStorage.setItem(SECRET_KEY, trimmed)
}

export function clearAuth(): void {
  serverLookback.value = null
  if (authMode() === 'sso') {
    currentUser.value = null
    ssoState.value = 'anonymous'
    return
  }
  secretRef.value = ''
  sessionStorage.removeItem(SECRET_KEY)
}

export function authError(status: number, detail?: string): Error | undefined {
  const sso = authMode() === 'sso'
  if (status === 401) {
    clearAuth()
    return new Error(sso ? '登录已失效，请重新登录' : '鉴权失败，请重新输入访问密钥')
  }
  if (sso && status === 403) return new Error(detail?.trim() || '无权执行此操作，请联系管理员确认权限')
}

// 在真正发送请求前再校验一次，包括隐藏页的异步任务、流式对话和文件下载。
function canAccessRoute(path: string, method: string): boolean {
  const route = path.slice('/api/analytics/v1/'.length)
  const read = method === 'GET' || method === 'HEAD'
  if (read && route === 'meta/filters') {
    return can('dashboard.read') || can('monitor.read') || can('chat.read') || can('users.manage')
  }
  return can(requiredPermission(path, method))
}

function requiredPermission(path: string, method: string): Permission {
  const route = path.slice('/api/analytics/v1/'.length)
  const read = method === 'GET' || method === 'HEAD'
  if (route === 'users' || route.startsWith('users/') || route === 'auth/audits' || route.startsWith('ingest/')) return 'users.manage'
  if (route === 'meta/schema-guide' || (read && route === 'mcp/me/audit') || (method === 'POST' && (route === 'mcp/me' || route === 'mcp/me/reset'))) return 'dashboard.read'
  if (route === 'mcp/audit' && read) return 'mcp.manage'
  if (route.startsWith('mcp/')) throw new Error('无权执行此操作')
  if (route === 'monitor/recipients/check-mobiles') return 'users.manage'
  if (route === 'monitor/recipients' && read) return 'monitor.manage'
  if (route.startsWith('monitor/')) return read ? 'monitor.read' : 'monitor.manage'
  if (route.startsWith('chat/')) return 'chat.read'
  if (route.startsWith('export/')) return route === 'export/csv' ? 'report.export' : 'raw.export'
  return 'dashboard.read'
}

export async function buildAuthHeaders(params: {
  method: string
  path: string
  query: string
  body: string
}): Promise<Record<string, string>> {
  if (authMode() === 'sso') {
    const method = params.method.toUpperCase()
    const read = ['GET', 'HEAD', 'OPTIONS'].includes(method)
    if (read && params.path === '/api/analytics/v1/auth/me') return {}
    const user = currentUser.value
    if (!user?.sso_user_id) throw new Error('请先登录')
    const logout = params.path === '/api/analytics/v1/auth/logout'
    if (!logout && !canAccessRoute(params.path, method)) throw new Error('无权执行此操作')
    const headers: Record<string, string> = { 'X-Analytics-User': String(user.sso_user_id) }
    if (!read) headers['X-Analytics-Request'] = '1'
    return headers
  }
  if (!secretRef.value) throw new Error('请先输入访问密钥以连接分析服务')
  return signHmacRequest(secretRef.value, params.method, params.path, params.query, params.body)
}
