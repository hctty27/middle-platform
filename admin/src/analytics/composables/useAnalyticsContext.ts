import { inject, type InjectionKey, type Ref } from 'vue'
import type { AnalyticsApiClient } from '../api/client'
import type { MetricDefinition } from '../types/analytics'

export const ANALYTICS_API_KEY: InjectionKey<AnalyticsApiClient> = Symbol('analytics-api')
export const ANALYTICS_METRICS_KEY: InjectionKey<Ref<Record<string, MetricDefinition>>> = Symbol('analytics-metrics')

export function useAnalyticsApi(): AnalyticsApiClient {
  const api = inject(ANALYTICS_API_KEY)
  if (!api) {
    throw new Error('useAnalyticsApi 必须在 AnalyticsShell 内调用')
  }
  return api
}

export function useMetricMap(): Ref<Record<string, MetricDefinition>> {
  const map = inject(ANALYTICS_METRICS_KEY)
  if (!map) {
    throw new Error('useMetricMap 必须在 AnalyticsShell 内调用')
  }
  return map
}
