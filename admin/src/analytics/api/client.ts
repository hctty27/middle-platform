import axios, { type AxiosInstance } from 'axios'
import type { AnalyticsHostAdapter } from '../types/adapter'
import type {
  AnalyticsApiResponse,
  BehaviorScope,
  ChannelRevenuePayload,
  CohortType,
  CommonQueryFilter,
  ExportDownloadResult,
  ExportReportType,
  FilterOptionsPayload,
  IngestStatusPayload,
  LevelDistributionPayload,
  LTVCohortPayload,
  MetricCatalogPayload,
  MonthlyRevenuePayload,
  OnlineDurationPayload,
  OverviewDailyPayload,
  OverviewSummaryPayload,
  PayTierMode,
  PayTiersPayload,
  ProfessionStatsPayload,
  RealtimeCompareType,
  RetentionCohortPayload,
  RealtimeOverviewPayload,
  RealtimeTrendPayload,
  StageFunnelPayload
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
  getRetentionCohort: (filter: CommonQueryFilter & { start_date: string; end_date: string; cohort_type: CohortType }) => Promise<RetentionCohortPayload>
  getLtvCohort: (filter: CommonQueryFilter & { start_date: string; end_date: string; cohort_type: CohortType }) => Promise<LTVCohortPayload>
  getChannelRevenue: (filter: CommonQueryFilter & { start_date: string; end_date: string }) => Promise<ChannelRevenuePayload>
  getPayTiers: (filter: CommonQueryFilter & { start_date: string; end_date: string; mode: PayTierMode }) => Promise<PayTiersPayload>
  getMonthlyRevenue: (filter: CommonQueryFilter & { months?: number; start_month?: string; end_month?: string }) => Promise<MonthlyRevenuePayload>
  getOnlineDuration: (filter: CommonQueryFilter & { start_date: string; end_date: string }) => Promise<OnlineDurationPayload>
  getLevelDistribution: (filter: CommonQueryFilter & {
    start_date: string
    end_date: string
    scope: BehaviorScope
    churn_days: number
    bucket_size: number
    page: number
    page_size: number
  }) => Promise<LevelDistributionPayload>
  getStageFunnel: (filter: CommonQueryFilter & {
    start_date: string
    end_date: string
    scope: BehaviorScope
    churn_days: number
    search?: string
    page: number
    page_size: number
  }) => Promise<StageFunnelPayload>
  getProfessionStats: (filter: CommonQueryFilter & {
    start_date: string
    end_date: string
    scope: BehaviorScope
    churn_days: number
  }) => Promise<ProfessionStatsPayload>
  getIngestStatus: () => Promise<IngestStatusPayload>
  downloadExportCSV: (filter: CommonQueryFilter & {
    report: ExportReportType
    start_date?: string
    end_date?: string
    cohort_type?: CohortType
    months?: number
    start_month?: string
    end_month?: string
    scope?: BehaviorScope
    churn_days?: number
    bucket_size?: number
    search?: string
  }) => Promise<ExportDownloadResult>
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
    })),
    getRetentionCohort: filter => unwrap(client.get('/v1/retention/cohort', {
      params: { ...buildFilterParams(filter), start_date: filter.start_date, end_date: filter.end_date, cohort_type: filter.cohort_type }
    })),
    getLtvCohort: filter => unwrap(client.get('/v1/ltv/cohort', {
      params: { ...buildFilterParams(filter), start_date: filter.start_date, end_date: filter.end_date, cohort_type: filter.cohort_type }
    })),
    getChannelRevenue: filter => unwrap(client.get('/v1/revenue/channels', {
      params: { ...buildFilterParams(filter), start_date: filter.start_date, end_date: filter.end_date }
    })),
    getPayTiers: filter => unwrap(client.get('/v1/revenue/tiers', {
      params: { ...buildFilterParams(filter), start_date: filter.start_date, end_date: filter.end_date, mode: filter.mode }
    })),
    getMonthlyRevenue: filter => {
      const params: Record<string, string | number> = { ...buildFilterParams(filter) }
      if (filter.months) params.months = filter.months
      if (filter.start_month) params.start_month = filter.start_month
      if (filter.end_month) params.end_month = filter.end_month
      return unwrap(client.get('/v1/revenue/monthly', { params }))
    },
    getOnlineDuration: filter => unwrap(client.get('/v1/behavior/online-duration', {
      params: { ...buildFilterParams(filter), start_date: filter.start_date, end_date: filter.end_date }
    })),
    getLevelDistribution: filter => unwrap(client.get('/v1/behavior/levels', {
      params: {
        ...buildFilterParams(filter),
        start_date: filter.start_date,
        end_date: filter.end_date,
        scope: filter.scope,
        churn_days: filter.churn_days,
        bucket_size: filter.bucket_size,
        page: filter.page,
        page_size: filter.page_size
      }
    })),
    getStageFunnel: filter => {
      const params: Record<string, string | number> = {
        ...buildFilterParams(filter),
        start_date: filter.start_date,
        end_date: filter.end_date,
        scope: filter.scope,
        churn_days: filter.churn_days,
        page: filter.page,
        page_size: filter.page_size
      }
      if (filter.search && filter.search.trim()) params.search = filter.search.trim()
      return unwrap(client.get('/v1/behavior/stages', { params }))
    },
    getProfessionStats: filter => unwrap(client.get('/v1/behavior/professions', {
      params: {
        ...buildFilterParams(filter),
        start_date: filter.start_date,
        end_date: filter.end_date,
        scope: filter.scope,
        churn_days: filter.churn_days
      }
    })),
    getIngestStatus: () => unwrap(client.get('/v1/ingest/status')),
    downloadExportCSV: async filter => {
      const params: Record<string, string | number> = {
        ...buildFilterParams(filter),
        report: filter.report
      }
      if (filter.start_date) params.start_date = filter.start_date
      if (filter.end_date) params.end_date = filter.end_date
      if (filter.cohort_type) params.cohort_type = filter.cohort_type
      if (filter.months) params.months = filter.months
      if (filter.start_month) params.start_month = filter.start_month
      if (filter.end_month) params.end_month = filter.end_month
      if (filter.scope) params.scope = filter.scope
      if (filter.churn_days) params.churn_days = filter.churn_days
      if (filter.bucket_size) params.bucket_size = filter.bucket_size
      if (filter.search && filter.search.trim()) params.search = filter.search.trim()
      const res = await client.get<Blob>('/v1/export/csv', {
        params,
        responseType: 'blob',
        timeout: 60000
      })
      const contentType = String(res.headers['content-type'] || '')
      if (contentType.includes('application/json')) {
        const text = await res.data.text()
        try {
          const parsed = JSON.parse(text) as { message?: string }
          throw new Error(parsed.message || '导出报表失败')
        } catch (err) {
          if (err instanceof Error && err.message !== 'Unexpected token') throw err
          throw new Error('导出报表失败')
        }
      }
      const disposition = String(res.headers['content-disposition'] || '')
      const match = disposition.match(/filename="?([^";]+)"?/i)
      const filename = match?.[1] || `${filter.report}.csv`
      const rowCount = Number(res.headers['x-export-row-count'] || 0)
      return { blob: res.data, filename, rowCount: Number.isFinite(rowCount) ? rowCount : 0 }
    }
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
