// 宿主适配契约：保证 src/analytics/** 与特定后台的认证/状态完全解耦，便于阶段 5 独立抽取接入公司 SSO。
export interface AnalyticsHostAdapter {
  /** 分析 API 基址，例如 '/api/analytics' 或独立域名 */
  baseUrl: string
  /** 为单次请求返回鉴权头（当前为 HITALK-HMAC-SHA256，未来可替换为 Authorization: Bearer <JWT>） */
  getAuthHeaders: (request: {
    method: string
    path: string
    query: string
    body: string
  }) => Promise<Record<string, string>> | Record<string, string>
  /** 鉴权失效（401）时的宿主回调 */
  onUnauthorized?: () => void
}
