<script setup lang="ts">
import { onMounted, provide, ref } from 'vue'
import './styles/analytics.css'
import { createAnalyticsApi } from './api/client'
import { ANALYTICS_API_KEY, ANALYTICS_METRICS_KEY } from './composables/useAnalyticsContext'
import type { AnalyticsHostAdapter } from './types/adapter'
import type { MetricDefinition } from './types/analytics'
import CoreDashboardPage from './pages/CoreDashboardPage.vue'
import RealtimeMonitorPage from './pages/RealtimeMonitorPage.vue'

const props = defineProps<{
  adapter: AnalyticsHostAdapter
  page: 'realtime' | 'dashboard'
  hostGameId?: number | null
}>()

const api = createAnalyticsApi(props.adapter)
const metricsMap = ref<Record<string, MetricDefinition>>({})

provide(ANALYTICS_API_KEY, api)
provide(ANALYTICS_METRICS_KEY, metricsMap)

onMounted(async () => {
  try {
    const res = await api.getMetrics()
    const next: Record<string, MetricDefinition> = {}
    for (const item of res.metrics ?? []) {
      next[item.key] = item
    }
    metricsMap.value = next
  } catch {
    // 指标字典加载失败不阻塞主图表，Tooltip 会自动降级为纯文本标题
  }
})
</script>

<template>
  <RealtimeMonitorPage v-if="page === 'realtime'" :host-game-id="hostGameId" />
  <CoreDashboardPage v-else :host-game-id="hostGameId" />
</template>
