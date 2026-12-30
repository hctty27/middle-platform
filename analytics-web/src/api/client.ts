import { buildFilterParams } from '../utils/filters'
import axios from 'axios'
import { apiBaseUrl, buildAuthHeaders, authError, authMode } from '../auth/authStore'
import { canonicalQuery } from '../auth/signature'
import type {
  ApiEnvelope,
  BehaviorScope,
  ChannelRevenuePayload,
  CohortType,
  CommonFilter,
  EntityType,
  ExportDownloadResult,
  ExportReportType,
  FilterOptionsPayload,
  IngestStatusPayload,
  LevelDistributionPayload,
  LTVCohortPayload,
  LTVPayBucketPayload,
  MetricCatalogPayload,
  MonthlyRevenuePayload,
  OnlineDurationPayload,
  OverviewDailyPayload,
  OverviewSummaryPayload,
  PayTierMode,
  PayTiersPayload,
  ProductGranularity,
  ProductRevenuePayload,
  ProductSortBy,
  ProfessionStatsPayload,
  RawTableType,
  RealtimeCompareType,
  RealtimeOverviewPayload,
  RealtimeTrendPayload,
  RetentionCohortPayload,
  RetentionPayBucketPayload,
  RetentionType,
  SortOrder,
  StageFunnelPayload
} from '../types/analytics'

export const apiClient = axios.create({
  timeout: 20000
})

const client = apiClient

client.interceptors.request.use(async config => {
  config.baseURL = apiBaseUrl()
  const fullURL = new URL(client.getUri(config), window.location.href)
  if (authMode() === 'sso' && fullURL.origin !== window.location.origin) throw new Error('SSO 仅支持同源请求')
  const match = fullURL.pathname.match(/\/api\/analytics\/v1(?:\/|$)/)
  const signPath = match && match.index !== undefined
    ? fullURL.pathname.slice(match.index)
    : fullURL.pathname
  const data = config.data
  const body = typeof data === 'string' ? data : data == null ? '' : JSON.stringify(data)
  const headers = await buildAuthHeaders({
    method: (config.method || 'get').toUpperCase(),
    path: signPath,
    query: canonicalQuery(fullURL),
    body
  })
  if (body) {
    config.data = body
    config.headers.set('Content-Type', 'application/json')
    config.transformRequest = [(v: unknown) => v]
  }
  for (const [k, v] of Object.entries(headers)) {
    config.headers.set(k, v)
  }
  return config
})

async function extractResponseDetail(data: unknown): Promise<string> {
  let payload: unknown = data
  if (typeof Blob !== 'undefined' && payload instanceof Blob) {
    try {
      payload = JSON.parse(await payload.text())
    } catch {
      return ''
    }
  } else if (typeof payload === 'string') {
    const trimmed = payload.trim()
    if (trimmed.startsWith('{')) {
      try {
        payload = JSON.parse(trimmed)
      } catch {
        return ''
      }
    } else {
      return ''
    }
  }
  if (!payload || typeof payload !== 'object') return ''
  const obj = payload as { message?: unknown; error?: unknown }
  if (typeof obj.message === 'string' && obj.message.trim()) return obj.message.trim()
  if (typeof obj.error === 'string' && obj.error.trim()) return obj.error.trim()
  return ''
}

client.interceptors.response.use(
  res => res,
  async err => {
    if (axios.isAxiosError(err) && err.response && err.config?.url !== '/v1/auth/me') {
      const detail = await extractResponseDetail(err.response.data)
      const failure = authError(err.response.status, detail)
      if (failure && authMode() === 'sso') return Promise.reject(failure)
      if (detail && typeof Blob !== 'undefined' && err.response.data instanceof Blob) {
        return Promise.reject(new Error(detail))
      }
    }
    return Promise.reject(err)
  }
)

export async function unwrap<T>(promise: Promise<{ data: ApiEnvelope<T> }>): Promise<T> {
  const res = await promise
  if (res.data && typeof res.data.code === 'number' && res.data.code !== 0) {
    throw new Error(res.data.message || '分析查询失败')
  }
  return res.data.data
}

function parseFilename(disposition: string, fallback: string): string {
  const match = disposition.match(/filename="?([^";]+)"?/i)
  return match?.[1] || fallback
}

export interface RequestOptions {
  signal?: AbortSignal
}

export const analyticsApi = {
  getMetrics: () => unwrap<MetricCatalogPayload>(client.get('/v1/meta/metrics')),
  getIngestStatus: () => unwrap<IngestStatusPayload>(client.get('/v1/ingest/status')),
  getFilters: (filter: Partial<CommonFilter> & { server_q?: string }, options?: RequestOptions) => {
    const params = buildFilterParams(filter)
    if (filter.server_q?.trim()) params.server_q = filter.server_q.trim()
    return unwrap<FilterOptionsPayload>(client.get('/v1/meta/filters', { params, signal: options?.signal }))
  },
  getRealtimeOverview: (filter: CommonFilter & { date: string; compare: RealtimeCompareType }, options?: RequestOptions) =>
    unwrap<RealtimeOverviewPayload>(client.get('/v1/realtime/overview', {
      params: { ...buildFilterParams(filter), date: filter.date, compare: filter.compare },
      signal: options?.signal
    })),
  getRealtimeTrend: (filter: CommonFilter & { date: string; compare: RealtimeCompareType }, options?: RequestOptions) =>
    unwrap<RealtimeTrendPayload>(client.get('/v1/realtime/trend', {
      params: { ...buildFilterParams(filter), date: filter.date, compare: filter.compare },
      signal: options?.signal
    })),
  getOverviewSummary: (filter: CommonFilter & { start_date: string; end_date: string; entity_type?: EntityType }, options?: RequestOptions) =>
    unwrap<OverviewSummaryPayload>(client.get('/v1/overview/summary', {
      params: {
        ...buildFilterParams(filter),
        start_date: filter.start_date,
        end_date: filter.end_date,
        ...(filter.entity_type ? { entity_type: filter.entity_type } : {})
      },
      signal: options?.signal
    })),
  getOverviewDaily: (filter: CommonFilter & { start_date: string; end_date: string; entity_type?: EntityType; include_summary?: boolean }, options?: RequestOptions) =>
    unwrap<OverviewDailyPayload>(client.get('/v1/overview/daily', {
      params: {
        ...buildFilterParams(filter),
        start_date: filter.start_date,
        end_date: filter.end_date,
        ...(filter.entity_type ? { entity_type: filter.entity_type } : {}),
        ...(filter.include_summary === false ? { include_summary: '0' } : {})
      },
      signal: options?.signal
    })),
  getRetentionCohort: (filter: CommonFilter & {
    start_date: string
    end_date: string
    cohort_type: CohortType
    entity_type: EntityType
    retention_type: RetentionType
  }, options?: RequestOptions) => unwrap<RetentionCohortPayload>(client.get('/v1/retention/cohort', {
    params: {
      ...buildFilterParams(filter),
      start_date: filter.start_date,
      end_date: filter.end_date,
      cohort_type: filter.cohort_type,
      entity_type: filter.entity_type,
      retention_type: filter.retention_type
    },
    signal: options?.signal
  })),
  getRetentionPayBuckets: (filter: CommonFilter & {
    start_date: string
    end_date: string
    cohort_type: CohortType
    entity_type: EntityType
    retention_type: RetentionType
  }, options?: RequestOptions) => unwrap<RetentionPayBucketPayload>(client.get('/v1/retention/pay-buckets', {
    params: {
      ...buildFilterParams(filter),
      start_date: filter.start_date,
      end_date: filter.end_date,
      cohort_type: filter.cohort_type,
      entity_type: filter.entity_type,
      retention_type: filter.retention_type
    },
    signal: options?.signal
  })),
  getLtvCohort: (filter: CommonFilter & { start_date: string; end_date: string; cohort_type: CohortType; entity_type?: EntityType }, options?: RequestOptions) =>
    unwrap<LTVCohortPayload>(client.get('/v1/ltv/cohort', {
      params: {
        ...buildFilterParams(filter),
        start_date: filter.start_date,
        end_date: filter.end_date,
        cohort_type: filter.cohort_type,
        ...(filter.entity_type ? { entity_type: filter.entity_type } : {})
      },
      signal: options?.signal
    })),
  getLtvPayBuckets: (filter: CommonFilter & { start_date: string; end_date: string; cohort_type: CohortType; entity_type: EntityType }, options?: RequestOptions) =>
    unwrap<LTVPayBucketPayload>(client.get('/v1/ltv/pay-buckets', {
      params: {
        ...buildFilterParams(filter),
        start_date: filter.start_date,
        end_date: filter.end_date,
        cohort_type: filter.cohort_type,
        entity_type: filter.entity_type
      },
      signal: options?.signal
    })),
  getChannelRevenue: (filter: CommonFilter & { start_date: string; end_date: string }, options?: RequestOptions) =>
    unwrap<ChannelRevenuePayload>(client.get('/v1/revenue/channels', {
      params: { ...buildFilterParams(filter), start_date: filter.start_date, end_date: filter.end_date },
      signal: options?.signal
    })),
  getPayTiers: (filter: CommonFilter & { start_date: string; end_date: string; mode: PayTierMode }, options?: RequestOptions) =>
    unwrap<PayTiersPayload>(client.get('/v1/revenue/tiers', {
      params: { ...buildFilterParams(filter), start_date: filter.start_date, end_date: filter.end_date, mode: filter.mode },
      signal: options?.signal
    })),
  getMonthlyRevenue: (filter: CommonFilter & { months?: number }, options?: RequestOptions) =>
    unwrap<MonthlyRevenuePayload>(client.get('/v1/revenue/monthly', {
      params: { ...buildFilterParams(filter), months: filter.months ?? 6 },
      signal: options?.signal
    })),
  getProductRevenue: (filter: CommonFilter & {
    start_date: string
    end_date: string
    granularity: ProductGranularity
    keyword?: string
    sort_by: ProductSortBy
    sort_order: SortOrder
    page: number
    page_size: number
  }, options?: RequestOptions) => {
    const params: Record<string, string | number> = {
      ...buildFilterParams(filter),
      start_date: filter.start_date,
      end_date: filter.end_date,
      granularity: filter.granularity,
      sort_by: filter.sort_by,
      sort_order: filter.sort_order,
      page: filter.page,
      page_size: filter.page_size
    }
    if (filter.keyword?.trim()) params.keyword = filter.keyword.trim()
    return unwrap<ProductRevenuePayload>(client.get('/v1/revenue/products', { params, signal: options?.signal }))
  },
  getOnlineDuration: (filter: CommonFilter & { start_date: string; end_date: string }, options?: RequestOptions) =>
    unwrap<OnlineDurationPayload>(client.get('/v1/behavior/online-duration', {
      params: { ...buildFilterParams(filter), start_date: filter.start_date, end_date: filter.end_date },
      signal: options?.signal
    })),
  getLevelDistribution: (filter: CommonFilter & {
    start_date: string
    end_date: string
    scope: BehaviorScope
    churn_days: number
    bucket_size: number
    page: number
    page_size: number
  }, options?: RequestOptions) => unwrap<LevelDistributionPayload>(client.get('/v1/behavior/levels', {
    params: {
      ...buildFilterParams(filter),
      start_date: filter.start_date,
      end_date: filter.end_date,
      scope: filter.scope,
      churn_days: filter.churn_days,
      bucket_size: filter.bucket_size,
      page: filter.page,
      page_size: filter.page_size
    },
    signal: options?.signal
  })),
  getStageFunnel: (filter: CommonFilter & {
    start_date: string
    end_date: string
    scope: BehaviorScope
    churn_days: number
    search?: string
    page: number
    page_size: number
  }, options?: RequestOptions) => {
    const params: Record<string, string | number> = {
      ...buildFilterParams(filter),
      start_date: filter.start_date,
      end_date: filter.end_date,
      scope: filter.scope,
      churn_days: filter.churn_days,
      page: filter.page,
      page_size: filter.page_size
    }
    if (filter.search?.trim()) params.search = filter.search.trim()
    return unwrap<StageFunnelPayload>(client.get('/v1/behavior/stages', { params, signal: options?.signal }))
  },
  getProfessionStats: (filter: CommonFilter & {
    start_date: string
    end_date: string
    scope: BehaviorScope
    churn_days: number
  }, options?: RequestOptions) => unwrap<ProfessionStatsPayload>(client.get('/v1/behavior/professions', {
    params: {
      ...buildFilterParams(filter),
      start_date: filter.start_date,
      end_date: filter.end_date,
      scope: filter.scope,
      churn_days: filter.churn_days
    },
    signal: options?.signal
  })),
  downloadExportCSV: async (filter: CommonFilter & {
    report: ExportReportType
    start_month?: string
    end_month?: string
    start_date?: string
    end_date?: string
    cohort_type?: CohortType
    entity_type?: EntityType
    retention_type?: RetentionType
    granularity?: ProductGranularity
    search?: string
    months?: number
    scope?: BehaviorScope
    churn_days?: number
    bucket_size?: number
  }): Promise<ExportDownloadResult> => {
    const params: Record<string, string | number> = {
      ...buildFilterParams(filter),
      report: filter.report
    }
    if (filter.start_month) params.start_month = filter.start_month
    if (filter.end_month) params.end_month = filter.end_month
    if (filter.start_date) params.start_date = filter.start_date
    if (filter.end_date) params.end_date = filter.end_date
    if (filter.cohort_type) params.cohort_type = filter.cohort_type
    if (filter.entity_type) params.entity_type = filter.entity_type
    if (filter.retention_type) params.retention_type = filter.retention_type
    if (filter.granularity) params.granularity = filter.granularity
    if (filter.months) params.months = filter.months
    if (filter.scope) params.scope = filter.scope
    if (filter.churn_days) params.churn_days = filter.churn_days
    if (filter.bucket_size) params.bucket_size = filter.bucket_size
    if (filter.search?.trim()) params.search = filter.search.trim()
    const res = await client.get<Blob>('/v1/export/csv', {
      params,
      responseType: 'blob',
      timeout: 60000
    })
    const ct = String(res.headers['content-type'] || '')
    if (ct.includes('application/json')) {
      const parsed = JSON.parse(await res.data.text()) as { message?: string }
      throw new Error(parsed.message || '导出报表失败')
    }
    return {
      blob: res.data,
      filename: parseFilename(String(res.headers['content-disposition'] || ''), `${filter.report}.csv`),
      rowCount: Number(res.headers['x-export-row-count'] || 0) || 0
    }
  },
  downloadRawCSV: async (filter: CommonFilter & { table: RawTableType; start_date: string; end_date: string }): Promise<ExportDownloadResult> => {
    const res = await client.get<Blob>('/v1/export/raw', {
      params: { ...buildFilterParams(filter), table: filter.table, start_date: filter.start_date, end_date: filter.end_date },
      responseType: 'blob',
      timeout: 120000
    })
    const ct = String(res.headers['content-type'] || '')
    if (ct.includes('application/json')) {
      const parsed = JSON.parse(await res.data.text()) as { message?: string }
      throw new Error(parsed.message || '导出明细底表失败')
    }
    return {
      blob: res.data,
      filename: parseFilename(String(res.headers['content-disposition'] || ''), `${filter.table}.csv`),
      rowCount: 0
    }
  },
  downloadAiBundle: async (filter: CommonFilter & { start_date: string; end_date: string }): Promise<ExportDownloadResult> => {
    const res = await client.get<Blob>('/v1/export/ai-bundle', {
      params: { ...buildFilterParams(filter), start_date: filter.start_date, end_date: filter.end_date },
      responseType: 'blob',
      timeout: 120000
    })
    const ct = String(res.headers['content-type'] || '')
    if (ct.includes('application/json')) {
      const parsed = JSON.parse(await res.data.text()) as { message?: string }
      throw new Error(parsed.message || '导出 AI 分析包失败')
    }
    return {
      blob: res.data,
      filename: parseFilename(String(res.headers['content-disposition'] || ''), `ai_bundle_g${filter.game_id}.zip`),
      rowCount: 0
    }
  }
}

export function extractErrorMessage(error: unknown, fallback: string): string {
  if (axios.isAxiosError(error)) {
    const payload = error.response?.data as { message?: unknown; error?: unknown } | undefined
    const detail = typeof payload?.message === 'string' ? payload.message
      : typeof payload?.error === 'string' ? payload.error : ''
    if (detail.trim()) return detail.trim()
    if (error.code === 'ECONNABORTED' || error.code === 'ETIMEDOUT') return `${fallback}：请求超时`
    if (!error.response) return `${fallback}：无法连接分析服务`
    return `${fallback}（HTTP ${error.response.status}）`
  }
  if (error instanceof Error && error.message.trim()) return error.message
  return fallback
}
