// 宿主适配层（位于 src/analytics/ 之外）：桥接当前管理后台的 HMAC 签名与运行时 API 基址。
import { clearAdminSecret, getAdminSecret } from '../api/adminAuth'
import { signAdminRequest } from '../api/adminSignature'
import type { AnalyticsHostAdapter } from '../analytics/types/adapter'

export const analyticsHostAdapter: AnalyticsHostAdapter = {
  baseUrl: window.__MIDDLE_PLATFORM_CONFIG__?.analyticsApiBaseUrl?.trim() || '/api/analytics',
  async getAuthHeaders({ method, path, query, body }) {
    const secret = getAdminSecret()
    if (!secret) throw new Error('请先输入管理密钥')
    return signAdminRequest(secret, method, path, query, body)
  },
  onUnauthorized() {
    clearAdminSecret()
  }
}
