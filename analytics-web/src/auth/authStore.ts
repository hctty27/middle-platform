import { computed, ref } from 'vue'
import { signHmacRequest } from './signature'

export type Role = 'super_admin' | 'operator' | 'viewer'
export type Permission = 'dashboard.read' | 'monitor.read' | 'monitor.manage' | 'report.export'
  | 'ai.use' | 'users.manage' | 'mcp.manage' | 'channels.manage' | 'raw.export'

export interface User {
  id: number
  sso_user_id: number
  username: string
  name: string
  avatar: string
  role: Role | ''
  status: 'pending' | 'active' | 'disabled'
  sso_status: 'normal' | 'banned' | 'resigned'
  all_games: boolean
  allowed_game_ids: number[]
  permissions: string[]
  last_login_at: string
}

export const roleLabels: Record<Role, string> = { super_admin: '超级管理员', operator: '运营', viewer: '只读' }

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
export const ssoState = ref<'checking' | 'anonymous' | 'pending' | 'denied' | 'failed' | 'active'>('checking')

export const isAuthenticated = computed(() => authMode() === 'sso'
  ? ssoState.value === 'active' && currentUser.value?.status === 'active' && currentUser.value.sso_status === 'normal'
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
  if (authMode() === 'sso') {
    currentUser.value = null
    ssoState.value = 'anonymous'
    return
  }
  secretRef.value = ''
  sessionStorage.removeItem(SECRET_KEY)
}

export function authError(status: number): Error | undefined {
  const sso = authMode() === 'sso'
  if (status === 401) {
    clearAuth()
    return new Error(sso ? '登录已失效，请重新登录' : '鉴权失败，请重新输入访问密钥')
  }
  if (sso && status === 403) return new Error('无权执行此操作，请联系管理员确认权限')
}

// 在真正发送请求前再校验一次，包括隐藏页的异步任务、流式对话和文件下载。
function requiredPermission(path: string, read: boolean): Permission {
  const route = path.slice('/api/analytics/v1/'.length)
  if (route === 'users' || route.startsWith('users/') || route === 'auth/audits' || route.startsWith('ingest/')) return 'users.manage'
  if (route.startsWith('mcp/') || route === 'meta/schema-guide') return 'mcp.manage'
  if (route === 'monitor/channels' && read) return 'monitor.manage'
  if (route.startsWith('monitor/channels')) return 'channels.manage'
  if (route.startsWith('monitor/')) return read ? 'monitor.read' : 'monitor.manage'
  if (route === 'ai/status' || route.startsWith('workspace/pinned')) return 'dashboard.read'
  if (route.startsWith('ai/') || route.startsWith('workspace/')) return 'ai.use'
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
    const read = ['GET', 'HEAD', 'OPTIONS'].includes(params.method.toUpperCase())
    if (read && params.path === '/api/analytics/v1/auth/me') return {}
    const user = currentUser.value
    if (!user?.sso_user_id) throw new Error('请先登录')
    const logout = params.path === '/api/analytics/v1/auth/logout'
    if (!logout && !can(requiredPermission(params.path, read))) throw new Error('无权执行此操作')
    const headers: Record<string, string> = { 'X-Analytics-User': String(user.sso_user_id) }
    if (!read) headers['X-Analytics-Request'] = '1'
    return headers
  }
  if (!secretRef.value) throw new Error('请先输入访问密钥以连接分析服务')
  return signHmacRequest(secretRef.value, params.method, params.path, params.query, params.body)
}
