import { computed, ref } from 'vue'
import { signHmacRequest } from './signature'

const SECRET_KEY = 'analytics_web_hmac_secret'
const TOKEN_KEY = 'analytics_web_sso_token'

const secretRef = ref<string>(sessionStorage.getItem(SECRET_KEY) ?? '')
const tokenRef = ref<string>(sessionStorage.getItem(TOKEN_KEY) ?? '')

export function authMode(): 'hmac' | 'sso_jwt' {
  return window.__ANALYTICS_CONFIG__?.authMode === 'sso_jwt' ? 'sso_jwt' : 'hmac'
}

export function apiBaseUrl(): string {
  const custom = window.__ANALYTICS_CONFIG__?.apiBase?.trim()
  return (custom || '/api/analytics').replace(/\/+$/, '')
}

export const isAuthenticated = computed<boolean>(() => {
  if (authMode() === 'sso_jwt') {
    return tokenRef.value.trim().length > 0
  }
  return new TextEncoder().encode(secretRef.value).length >= 32
})

export function setAccessSecret(secret: string): void {
  const trimmed = secret.trim()
  if (new TextEncoder().encode(trimmed).length < 32) {
    throw new Error('访问密钥长度至少需要 32 字节')
  }
  secretRef.value = trimmed
  sessionStorage.setItem(SECRET_KEY, trimmed)
}

export function setSsoToken(token: string): void {
  const trimmed = token.trim()
  tokenRef.value = trimmed
  if (trimmed) sessionStorage.setItem(TOKEN_KEY, trimmed)
  else sessionStorage.removeItem(TOKEN_KEY)
}

export function clearAuth(): void {
  secretRef.value = ''
  tokenRef.value = ''
  sessionStorage.removeItem(SECRET_KEY)
  sessionStorage.removeItem(TOKEN_KEY)
}

export async function buildAuthHeaders(params: {
  method: string
  path: string
  query: string
  body: string
}): Promise<Record<string, string>> {
  if (authMode() === 'sso_jwt') {
    if (!tokenRef.value) throw new Error('SSO 登录凭证缺失，请先登录')
    return { Authorization: `Bearer ${tokenRef.value}` }
  }
  if (!secretRef.value) throw new Error('请先输入访问密钥以连接分析服务')
  return signHmacRequest(secretRef.value, params.method, params.path, params.query, params.body)
}
