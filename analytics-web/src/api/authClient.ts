import axios from 'axios'
import { apiClient, unwrap } from './client'
import { authMode, clearAuth, clearLookbackWindow, currentUser, ssoState, type PermissionGrant, type User } from '../auth/authStore'

export interface AuditLog {
  id: number
  actor: string
  action: string
  target_sso_id: number
  detail: string
  created_at: string
}

export type PreauthPayload = PermissionGrant & {
  sso_user_id: number
  display_name?: string
}

export async function checkSession(callback?: string | null) {
  if (authMode() !== 'sso') return
  currentUser.value = null
  clearLookbackWindow()
  if (callback === 'denied' || callback === 'expired' || callback === 'failed') {
    ssoState.value = callback
    return
  }
  ssoState.value = 'checking'
  try {
    const user = await unwrap<User>(apiClient.get('/v1/auth/me'))
    if (!user?.sso_user_id) throw new Error('无效的登录信息')
    currentUser.value = user
    if (user.sso_status !== 'normal' || user.status === 'disabled') ssoState.value = 'denied'
    else if (user.expired) ssoState.value = 'expired'
    else if (user.status === 'pending') ssoState.value = 'pending'
    else {
      const hasAny = ['dashboard.read', 'monitor.read', 'chat.read'].some(p => user.permissions?.includes(p))
      ssoState.value = user.status === 'active' && user.role && hasAny ? 'active' : 'denied'
    }
  } catch (error) {
    const status = axios.isAxiosError(error) ? error.response?.status : undefined
    const msg = axios.isAxiosError(error) ? String((error.response?.data as { message?: string } | undefined)?.message ?? '') : ''
    if (status === 401) ssoState.value = 'anonymous'
    else if (status === 403) ssoState.value = msg.includes('过期') ? 'expired' : 'denied'
    else ssoState.value = 'failed'
  }
}

export async function logout() {
  if (authMode() === 'sso') await unwrap(apiClient.post('/v1/auth/logout'))
  clearAuth()
}

export const userApi = {
  list: () => unwrap<{ users: User[] }>(apiClient.get('/v1/users')),
  audits: () => unwrap<{ logs: AuditLog[] }>(apiClient.get('/v1/auth/audits')),
  preauthorize: (payload: PreauthPayload) => unwrap<User>(apiClient.post('/v1/users/preauthorize', payload)),
  revokePreauth: (id: number) => unwrap(apiClient.delete(`/v1/users/${id}/preauth`)),
  permissions: (id: number, payload: PermissionGrant) =>
    unwrap(apiClient.put(`/v1/users/${id}/permissions`, payload)),
  status: (id: number, status: 'active' | 'disabled') => unwrap(apiClient.put(`/v1/users/${id}/status`, { status })),
  setMcpKeyEnabled: (id: number, enabled: boolean) => unwrap(apiClient.put(`/v1/users/${id}/mcp-key`, { enabled })),
  revoke: (id: number) => unwrap(apiClient.post(`/v1/users/${id}/revoke`))
}
