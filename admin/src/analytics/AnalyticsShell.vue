<script setup lang="ts">
import { computed, onMounted, provide, ref } from 'vue'
import './styles/analytics.css'
import { createAnalyticsApi } from './api/client'
import { ANALYTICS_API_KEY, ANALYTICS_HOST_MANAGED_GAME_KEY, ANALYTICS_METRICS_KEY } from './composables/useAnalyticsContext'
import type { AnalyticsHostAdapter } from './types/adapter'
import type { MetricDefinition } from './types/analytics'
import AnalyticsDictionaryPage from './pages/AnalyticsDictionaryPage.vue'
import BehaviorChurnPage from './pages/BehaviorChurnPage.vue'
import ChannelRevenuePage from './pages/ChannelRevenuePage.vue'
import CoreDashboardPage from './pages/CoreDashboardPage.vue'
import RealtimeMonitorPage from './pages/RealtimeMonitorPage.vue'
import RetentionLtvPage from './pages/RetentionLtvPage.vue'

const props = defineProps<{
  adapter: AnalyticsHostAdapter
  page: 'realtime' | 'dashboard' | 'retention' | 'ltv' | 'revenue' | 'behavior' | 'dictionary'
  hostGameId?: number | null
  hideGameSelector?: boolean
}>()

const api = createAnalyticsApi(props.adapter)
const metricsMap = ref<Record<string, MetricDefinition>>({})

provide(ANALYTICS_API_KEY, api)
provide(ANALYTICS_METRICS_KEY, metricsMap)
provide(ANALYTICS_HOST_MANAGED_GAME_KEY, computed(() => Boolean(props.hideGameSelector)))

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
  <CoreDashboardPage v-else-if="page === 'dashboard'" :host-game-id="hostGameId" />
  <RetentionLtvPage v-else-if="page === 'retention'" key="retention" mode="retention" :host-game-id="hostGameId" />
  <RetentionLtvPage v-else-if="page === 'ltv'" key="ltv" mode="ltv" :host-game-id="hostGameId" />
  <ChannelRevenuePage v-else-if="page === 'revenue'" :host-game-id="hostGameId" />
  <BehaviorChurnPage v-else-if="page === 'behavior'" :host-game-id="hostGameId" />
  <AnalyticsDictionaryPage v-else :host-game-id="hostGameId" />
</template>
