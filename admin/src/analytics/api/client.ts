import axios, { type AxiosInstance } from 'axios'
import type { AnalyticsHostAdapter } from '../types/adapter'
import type {
  AnalyticsApiResponse,
  CommonQueryFilter,
  FilterOptionsPayload,
  MetricCatalogPayload,
  OverviewDailyPayload,
  OverviewSummaryPayload,
  RealtimeCompareType,
  RealtimeOverviewPayload,
  RealtimeTrendPayload
} from '../types/analytics'

const encoder = new TextEncoder()

function byteOrder(a: string, b: string): number {
  const left = encoder.encode(a)
  const right = encoder.encode(b)
  for (let i = 0; i < Math.min(left.length, right.length); i++) {
    if (left[i] !== right[i]) return left[i] - right[i]
  }
  return left.length - right.length
}

function escapeQuery(value: string): string {
  return encodeURIComponent(value)
    .replace(/[!'()*]/g, char => '%' + char.charCodeAt(0).toString(16).toUpperCase())
    .replace(/%20/g, '+')
}

function canonicalQuery(url: URL): string {
  const values = new Map<string, string[]>()
  url.searchParams.forEach((value, key) => {
    const existing = values.get(key) ?? []
    existing.push(value)
    values.set(key, existing)
  })
  return Array.from(values.keys()).sort(byteOrder)
    .flatMap(key => values.get(key)!.map(value => escapeQuery(key) + '=' + escapeQuery(value)))
    .join('&')
}

function buildFilterParams(filter: CommonQueryFilter): Record<string, string | number> {
  const params: Record<string, string | number> = { game_id: filter.game_id }
  if (filter.env) params.env = filter.env
  if (filter.channel_app_ids && filter.channel_app_ids.length > 0) {
    params.channel_app_ids = filter.channel_app_ids.join(',')
  }
  if (filter.server_ids && filter.server_ids.length > 0) {
    params.server_ids = filter.server_ids.join(',')
  }
  return params
}

export interface AnalyticsApiClient {
  getMetrics: () => Promise<MetricCatalogPayload>
  getFilters: (params: { game_id?: number; env?: string }) => Promise<FilterOptionsPayload>
  getRealtimeOverview: (filter: CommonQueryFilter & { date: string }) => Promise<RealtimeOverviewPayload>
  getRealtimeTrend: (filter: CommonQueryFilter & { date: string; compare: RealtimeCompareType }) => Promise<RealtimeTrendPayload>
  getOverviewSummary: (filter: CommonQueryFilter & { start_date: string; end_date: string }) => Promise<OverviewSummaryPayload>
  getOverviewDaily: (filter: CommonQueryFilter & { start_date: string; end_date: string }) => Promise<OverviewDailyPayload>
}

export function createAnalyticsApi(adapter: AnalyticsHostAdapter): AnalyticsApiClient {
  const client: AxiosInstance = axios.create({
    baseURL: (adapter.baseUrl || '/api/analytics').replace(/\/+$/, ''),
    timeout: 20000
  })

  client.interceptors.request.use(async config => {
    const fullURL = new URL(client.getUri(config), window.location.href)
    const match = fullURL.pathname.match(/\/api\/analytics\/v1(?:\/|$)/)
    const signPath = match && match.index !== undefined
      ? fullURL.pathname.slice(match.index)
      : fullURL.pathname
    const data = config.data
    const body = typeof data === 'string' ? data : data == null ? '' : JSON.stringify(data)
    const headers = await adapter.getAuthHeaders({
      method: (config.method || 'get').toUpperCase(),
      path: signPath,
      query: canonicalQuery(fullURL),
      body
    })
    if (body) {
      config.data = body
      config.headers.set('Content-Type', 'application/json')
      config.transformRequest = [(value: unknown) => value]
    }
    for (const [key, value] of Object.entries(headers)) {
      config.headers.set(key, value)
    }
    return config
  })

  client.interceptors.response.use(
    response => response,
    error => {
      if (axios.isAxiosError(error) && error.response?.status === 401) {
        adapter.onUnauthorized?.()
      }
      return Promise.reject(error)
    }
  )

  async function unwrap<T>(promise: Promise<{ data: AnalyticsApiResponse<T> }>): Promise<T> {
    const res = await promise
    if (res.data && typeof res.data.code === 'number' && res.data.code !== 0) {
      throw new Error(res.data.message || '分析查询失败')
    }
    return res.data.data
  }

  return {
    getMetrics: () => unwrap(client.get('/v1/meta/metrics')),
    getFilters: ({ game_id, env }) => {
      const params: Record<string, string | number> = {}
      if (game_id && game_id > 0) params.game_id = game_id
      if (env) params.env = env
      return unwrap(client.get('/v1/meta/filters', { params }))
    },
    getRealtimeOverview: filter => unwrap(client.get('/v1/realtime/overview', {
      params: { ...buildFilterParams(filter), date: filter.date }
    })),
    getRealtimeTrend: filter => unwrap(client.get('/v1/realtime/trend', {
      params: { ...buildFilterParams(filter), date: filter.date, compare: filter.compare }
    })),
    getOverviewSummary: filter => unwrap(client.get('/v1/overview/summary', {
      params: { ...buildFilterParams(filter), start_date: filter.start_date, end_date: filter.end_date }
    })),
    getOverviewDaily: filter => unwrap(client.get('/v1/overview/daily', {
      params: { ...buildFilterParams(filter), start_date: filter.start_date, end_date: filter.end_date }
    }))
  }
}

export function analyticsErrorMessage(error: unknown, fallback: string): string {
  if (axios.isAxiosError(error)) {
    const payload = error.response?.data as { message?: unknown; error?: unknown } | undefined
    const detail = typeof payload?.message === 'string' ? payload.message
      : typeof payload?.error === 'string' ? payload.error : ''
    if (detail.trim()) return detail.trim()
    if (error.code === 'ECONNABORTED' || error.code === 'ETIMEDOUT') {
      return `${fallback}：请求超时`
    }
    if (!error.response) return `${fallback}：无法连接分析服务，请确认服务已启动`
    return `${fallback}（HTTP ${error.response.status}）`
  }
  if (error instanceof Error && error.message.trim()) {
    return error.message
  }
  return fallback
}
