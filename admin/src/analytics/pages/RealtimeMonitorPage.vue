<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { analyticsErrorMessage } from '../api/client'
import { useAnalyticsApi } from '../composables/useAnalyticsContext'
import type { ECOption } from '../echarts'
import type {
  ChannelAppOption,
  EnvOption,
  GameOption,
  RealtimeCompareType,
  RealtimeOverviewPayload,
  RealtimeTrendPayload,
  ServerOption
} from '../types/analytics'
import {
  formatDelta,
  formatInt,
  formatPercent,
  formatYuanFromCent,
  shanghaiDateString
} from '../utils/format'
import AnalyticsChart from '../components/AnalyticsChart.vue'
import AnalyticsFilterBar from '../components/AnalyticsFilterBar.vue'
import MetricLabel from '../components/MetricLabel.vue'

const props = defineProps<{ hostGameId?: number | null }>()

const api = useAnalyticsApi()

const games = ref<GameOption[]>([])
const envs = ref<EnvOption[]>([
  { value: '', label: '全部环境' },
  { value: 'prod', label: '正式服 (prod)' },
  { value: 'test', label: '测试服 (test)' },
  { value: 'review', label: '提审服 (review)' }
])
const channelApps = ref<ChannelAppOption[]>([])
const servers = ref<ServerOption[]>([])

const gameId = ref<number | null>(null)
const env = ref('')
const channelAppIds = ref<number[]>([])
const serverIds = ref<string[]>([])
const date = ref(shanghaiDateString(0))
const compareType = ref<RealtimeCompareType>('yesterday')
const autoRefresh = ref(false)
const hourlyMetric = ref<'new_reg' | 'revenue' | 'paying_users'>('new_reg')
const chartTab = ref<'ccu' | 'hourly'>('ccu')

const filtersLoading = ref(false)
const loading = ref(false)
const overview = ref<RealtimeOverviewPayload | null>(null)
const trend = ref<RealtimeTrendPayload | null>(null)

let reqSeq = 0
let filterSeq = 0
let refreshTimer: number | null = null

const isToday = computed(() => date.value === shanghaiDateString(0))

const osSegments = computed(() => {
  const b = overview.value?.os_breakdown
  if (!b || b.total <= 0) return []
  const items = [
    { key: 'ios', label: 'iOS', value: b.ios, color: '#1d4ed8' },
    { key: 'android', label: 'Android', value: b.android, color: '#0d9488' },
    { key: 'pc', label: 'PC', value: b.pc, color: '#d97706' },
    { key: 'h5', label: 'H5', value: b.h5, color: '#6366f1' },
    { key: 'other', label: '其他', value: b.other, color: '#94a3b8' }
  ]
  return items
    .filter(item => item.value > 0)
    .map(item => ({
      ...item,
      pct: Math.round((item.value * 1000) / b.total) / 10
    }))
})

const ccuChartEmpty = computed(() => {
  const series = trend.value?.ccu_series ?? []
  return !series.some(p => (p.current ?? 0) > 0 || (p.compare ?? 0) > 0)
})

const ccuChartOption = computed<ECOption | null>(() => {
  const t = trend.value
  if (!t || !t.ccu_series.length) return null
  const labels = t.ccu_series.map(p => p.slot)
  const currData = t.ccu_series.map(p => p.current)
  const cmpData = t.ccu_series.map(p => p.compare)
  const cmpName = t.compare_type === '7d_ago'
    ? `7日前 (${t.compare_date})`
    : t.compare_type === 'yesterday'
      ? `昨日 (${t.compare_date})`
      : ''

  const series: ECOption['series'] = [
    {
      name: `当前 (${t.date})`,
      type: 'line',
      showSymbol: false,
      smooth: 0.2,
      lineStyle: { width: 2.2, color: '#1d4ed8' },
      itemStyle: { color: '#1d4ed8' },
      areaStyle: { color: 'rgba(29, 78, 216, 0.09)' },
      data: currData
    }
  ]
  if (t.compare_type !== 'none' && t.compare_date) {
    series.push({
      name: cmpName,
      type: 'line',
      showSymbol: false,
      smooth: 0.2,
      lineStyle: { width: 1.5, type: 'dashed', color: '#64748b' },
      itemStyle: { color: '#64748b' },
      data: cmpData
    })
  }

  return {
    tooltip: {
      trigger: 'axis',
      axisPointer: { type: 'cross', lineStyle: { color: '#94a3b8' } }
    },
    legend: {
      top: 0,
      left: 'center',
      itemWidth: 14,
      itemHeight: 8,
      textStyle: { color: '#475569', fontSize: 11.5 }
    },
    grid: { left: 14, right: 16, top: 34, bottom: 10, containLabel: true },
    xAxis: {
      type: 'category',
      boundaryGap: false,
      data: labels,
      axisLine: { lineStyle: { color: '#dce3ee' } },
      axisLabel: {
        color: '#64748b',
        fontSize: 11,
        interval: 23
      }
    },
    yAxis: {
      type: 'value',
      minInterval: 1,
      splitLine: { lineStyle: { color: '#eef2f6' } },
      axisLabel: { color: '#64748b', fontSize: 11 }
    },
    series
  }
})

const hourlyChartEmpty = computed(() => {
  const list = trend.value?.hourly_series ?? []
  return !list.some(p => {
    if (hourlyMetric.value === 'new_reg') return (p.current_new_reg ?? 0) > 0 || (p.compare_new_reg ?? 0) > 0
    if (hourlyMetric.value === 'revenue') return (p.current_revenue_cent ?? 0) > 0 || (p.compare_revenue_cent ?? 0) > 0
    return (p.current_paying_users ?? 0) > 0 || (p.compare_paying_users ?? 0) > 0
  })
})

const hourlyChartOption = computed<ECOption | null>(() => {
  const t = trend.value
  if (!t || !t.hourly_series.length) return null
  const labels = t.hourly_series.map(p => p.hour)
  const isRev = hourlyMetric.value === 'revenue'
  const barColor = isRev ? '#0d9488' : hourlyMetric.value === 'paying_users' ? '#d97706' : '#1d4ed8'
  const metricLabel = isRev ? '充值金额(元)' : hourlyMetric.value === 'paying_users' ? '付费账号' : '新增注册'

  const currVals = t.hourly_series.map(p => {
    if (hourlyMetric.value === 'new_reg') return p.current_new_reg
    if (hourlyMetric.value === 'revenue') return p.current_revenue_cent === null ? null : Math.round(p.current_revenue_cent) / 100
    return p.current_paying_users
  })
  const cmpVals = t.hourly_series.map(p => {
    if (hourlyMetric.value === 'new_reg') return p.compare_new_reg
    if (hourlyMetric.value === 'revenue') return p.compare_revenue_cent === null ? null : Math.round(p.compare_revenue_cent) / 100
    return p.compare_paying_users
  })

  const series: ECOption['series'] = [
    {
      name: `${metricLabel} (${t.date})`,
      type: 'bar',
      barMaxWidth: 18,
      itemStyle: { color: barColor, borderRadius: [3, 3, 0, 0] },
      data: currVals
    }
  ]
  if (t.compare_type !== 'none' && t.compare_date) {
    series.push({
      name: `对比 (${t.compare_date})`,
      type: 'line',
      showSymbol: false,
      lineStyle: { width: 1.5, type: 'dashed', color: '#64748b' },
      itemStyle: { color: '#64748b' },
      data: cmpVals
    })
  }

  return {
    tooltip: { trigger: 'axis' },
    legend: {
      top: 0,
      left: 'center',
      itemWidth: 14,
      itemHeight: 8,
      textStyle: { color: '#475569', fontSize: 11.5 }
    },
    grid: { left: 14, right: 16, top: 34, bottom: 10, containLabel: true },
    xAxis: {
      type: 'category',
      data: labels,
      axisLine: { lineStyle: { color: '#dce3ee' } },
      axisLabel: { color: '#64748b', fontSize: 11, interval: 1 }
    },
    yAxis: {
      type: 'value',
      minInterval: isRev ? undefined : 1,
      splitLine: { lineStyle: { color: '#eef2f6' } },
      axisLabel: { color: '#64748b', fontSize: 11 }
    },
    series
  }
})

const compareLabel = computed(() => overview.value?.compare_mode === 'same_time' ? '较昨日同期' : '较昨日全天')
const ccuDelta = computed(() => formatDelta(overview.value?.deltas.ccu))
const revDelta = computed(() => formatDelta(overview.value?.deltas.revenue_cent))
const regDelta = computed(() => formatDelta(overview.value?.deltas.new_reg))
const dauDelta = computed(() => formatDelta(overview.value?.deltas.dau))
const payDelta = computed(() => formatDelta(overview.value?.deltas.paying_users))

async function loadFilters(targetGameId: number | null, targetEnv: string) {
  const seq = ++filterSeq
  filtersLoading.value = true
  try {
    const res = await api.getFilters({ game_id: targetGameId ?? undefined, env: targetEnv || undefined })
    if (seq !== filterSeq) return
    games.value = res.games ?? []
    envs.value = res.envs?.length ? res.envs : envs.value
    channelApps.value = res.channel_apps ?? []
    servers.value = res.servers ?? []
    if (!gameId.value) {
      if (targetGameId) {
        gameId.value = targetGameId
      } else if (props.hostGameId) {
        gameId.value = props.hostGameId
      } else if (games.value.length > 0) {
        gameId.value = games.value[0].id
      }
    }
  } catch (error) {
    if (seq === filterSeq) {
      ElMessage.error(analyticsErrorMessage(error, '加载筛选选项失败'))
    }
  } finally {
    if (seq === filterSeq) filtersLoading.value = false
  }
}

async function loadData() {
  if (!gameId.value) return
  const seq = ++reqSeq
  loading.value = true
  try {
    const common = {
      game_id: gameId.value,
      env: env.value || undefined,
      channel_app_ids: channelAppIds.value.length ? channelAppIds.value : undefined,
      server_ids: serverIds.value.length ? serverIds.value : undefined,
      date: date.value
    }
    const [ov, tr] = await Promise.all([
      api.getRealtimeOverview(common),
      api.getRealtimeTrend({ ...common, compare: compareType.value })
    ])
    if (seq !== reqSeq) return
    overview.value = ov
    trend.value = tr
  } catch (error) {
    if (seq === reqSeq) {
      ElMessage.error(analyticsErrorMessage(error, '加载实时监控数据失败'))
    }
  } finally {
    if (seq === reqSeq) loading.value = false
  }
}

function handleGameChange(nextId: number | null) {
  gameId.value = nextId
  channelAppIds.value = []
  serverIds.value = []
}

function syncAutoRefresh() {
  if (refreshTimer !== null) {
    window.clearInterval(refreshTimer)
    refreshTimer = null
  }
  if (autoRefresh.value) {
    refreshTimer = window.setInterval(() => {
      if (isToday.value && !loading.value) {
        void loadData()
      }
    }, 60_000)
  }
}

watch(() => props.hostGameId, next => {
  if (next && next !== gameId.value) {
    handleGameChange(next)
  }
})

watch([gameId, env], ([gid, e], [prevGid, prevEnv]) => {
  if (!mountedReady) return
  if (gid !== prevGid || e !== prevEnv) {
    if (gid) {
      void loadFilters(gid, e).then(() => loadData())
    }
  }
})

watch([channelAppIds, serverIds, date, compareType], () => {
  if (mountedReady && gameId.value) void loadData()
}, { deep: true })

watch(autoRefresh, syncAutoRefresh)

let mountedReady = false

onMounted(async () => {
  await loadFilters(props.hostGameId ?? null, env.value)
  if (props.hostGameId && gameId.value !== props.hostGameId) {
    gameId.value = props.hostGameId
    await loadFilters(gameId.value, env.value)
  } else if (gameId.value && props.hostGameId !== gameId.value) {
    await loadFilters(gameId.value, env.value)
  }
  if (gameId.value) {
    await loadData()
  }
  mountedReady = true
})

onBeforeUnmount(() => {
  if (refreshTimer !== null) {
    window.clearInterval(refreshTimer)
    refreshTimer = null
  }
})
</script>

<template>
  <main class="oa-root oa-root--viewport">
    <AnalyticsFilterBar
      :games="games"
      :envs="envs"
      :channel-apps="channelApps"
      :servers="servers"
      :game-id="gameId"
      :env="env"
      :channel-app-ids="channelAppIds"
      :server-ids="serverIds"
      mode="single-date"
      :date="date"
      :loading="loading"
      :filters-loading="filtersLoading"
      @update:game-id="handleGameChange"
      @update:env="val => env = val"
      @update:channel-app-ids="val => channelAppIds = val"
      @update:server-ids="val => serverIds = val"
      @update:date="val => date = val"
      @refresh="loadData"
    >
      <template #actions>
        <div class="oa-seg-tabs oa-seg-tabs--xs" role="tablist" aria-label="对比周期">
          <button class="oa-seg-btn" :class="{ 'is-active': compareType === 'yesterday' }" @click="compareType = 'yesterday'">昨日</button>
          <button class="oa-seg-btn" :class="{ 'is-active': compareType === '7d_ago' }" @click="compareType = '7d_ago'">上周同期</button>
          <button class="oa-seg-btn" :class="{ 'is-active': compareType === 'none' }" @click="compareType = 'none'">不对比</button>
        </div>
        <span class="oa-live-pill">
          <span class="oa-live-dot" :class="{ 'oa-live-dot--pulse': isToday && autoRefresh }" />
          <span>{{ overview?.latest_online_slot ? `槽位 ${overview.latest_online_slot.slice(11, 16)}` : '等待快照' }}</span>
          <span v-if="overview?.as_of">· 截至 {{ overview.as_of.slice(11, 16) }}</span>
        </span>
        <el-switch
          v-model="autoRefresh"
          size="small"
          :disabled="!isToday"
          inline-prompt
          active-text="60s"
          inactive-text="手动"
        />
      </template>
    </AnalyticsFilterBar>

    <div v-if="overview?.channel_filter_note" class="oa-note-banner">
      {{ overview.channel_filter_note }}
    </div>

    <section class="oa-kpi-strip" v-loading="loading && !overview">
      <div class="oa-kpi-cell">
        <div class="oa-kpi-top">
          <MetricLabel metric-key="ccu" label="当前在线 (CCU)" />
          <span class="oa-delta" :class="`oa-delta--${ccuDelta.tone}`">{{ ccuDelta.text }}</span>
        </div>
        <div class="oa-kpi-val oa-kpi-val--primary">{{ formatInt(overview?.today.ccu) }}</div>
        <div class="oa-kpi-sub">
          <span>PCU {{ formatInt(overview?.today.pcu) }}</span>
          <span>· ACU {{ formatInt(overview?.today.acu) }}</span>
        </div>
        <div v-if="osSegments.length" class="oa-os-mini" :title="osSegments.map(s => `${s.label} ${s.pct}%`).join(' / ')">
          <div
            v-for="seg in osSegments"
            :key="seg.key"
            class="oa-os-seg"
            :style="{ width: `${seg.pct}%`, background: seg.color }"
          />
        </div>
      </div>

      <div class="oa-kpi-cell">
        <div class="oa-kpi-top">
          <MetricLabel metric-key="revenue_cent" label="当日充值金额" />
          <span class="oa-delta" :class="`oa-delta--${revDelta.tone}`">{{ revDelta.text }}</span>
        </div>
        <div class="oa-kpi-val oa-kpi-val--revenue">¥{{ formatYuanFromCent(overview?.today.revenue_cent) }}</div>
        <div class="oa-kpi-sub">
          <span>{{ formatInt(overview?.today.paid_orders) }} 单</span>
          <span>· {{ compareLabel }} ¥{{ formatYuanFromCent(overview?.compare.revenue_cent) }}</span>
        </div>
      </div>

      <div class="oa-kpi-cell">
        <div class="oa-kpi-top">
          <MetricLabel metric-key="new_reg" label="当日新增注册" />
          <span class="oa-delta" :class="`oa-delta--${regDelta.tone}`">{{ regDelta.text }}</span>
        </div>
        <div class="oa-kpi-val">{{ formatInt(overview?.today.new_reg) }}</div>
        <div class="oa-kpi-sub">
          <span>有效创角 {{ formatInt(overview?.today.effective_create) }}</span>
          <span>· {{ compareLabel }} {{ formatInt(overview?.compare.new_reg) }}</span>
        </div>
      </div>

      <div class="oa-kpi-cell">
        <div class="oa-kpi-top">
          <MetricLabel metric-key="dau" label="当日活跃 (DAU)" />
          <span class="oa-delta" :class="`oa-delta--${dauDelta.tone}`">{{ dauDelta.text }}</span>
        </div>
        <div class="oa-kpi-val">{{ formatInt(overview?.today.dau) }}</div>
        <div class="oa-kpi-sub">
          <span>{{ overview?.compare_date ? '对比日全天' : '昨日全天' }} {{ formatInt(overview?.compare.dau) }}</span>
          <span>· 人均 {{ (overview?.today.avg_online_minutes ?? 0).toFixed(1) }}m</span>
        </div>
      </div>

      <div class="oa-kpi-cell">
        <div class="oa-kpi-top">
          <MetricLabel metric-key="paying_users" label="当日付费账号" />
          <span class="oa-delta" :class="`oa-delta--${payDelta.tone}`">{{ payDelta.text }}</span>
        </div>
        <div class="oa-kpi-val">{{ formatInt(overview?.today.paying_users) }}</div>
        <div class="oa-kpi-sub">
          <span>付费率 {{ formatPercent(overview?.today.pay_rate) }}</span>
          <span>· ARPPU ¥{{ (overview?.today.arppu ?? 0).toFixed(2) }}</span>
        </div>
      </div>
    </section>

    <section class="oa-stage-grid oa-stage-grid--62-38">
      <div class="oa-fill-card">
        <div class="oa-compact-head">
          <div class="oa-seg-tabs oa-seg-tabs--xs" role="tablist" aria-label="实时曲线切换">
            <button class="oa-seg-btn" :class="{ 'is-active': chartTab === 'ccu' }" @click="chartTab = 'ccu'">5 分钟在线 CCU</button>
            <button class="oa-seg-btn" :class="{ 'is-active': chartTab === 'hourly' }" @click="chartTab = 'hourly'">24 小时分时趋势</button>
          </div>
          <div v-if="chartTab === 'hourly'" class="oa-seg-tabs oa-seg-tabs--xs" role="tablist" aria-label="分时指标">
            <button class="oa-seg-btn" :class="{ 'is-active': hourlyMetric === 'new_reg' }" @click="hourlyMetric = 'new_reg'">新增注册</button>
            <button class="oa-seg-btn" :class="{ 'is-active': hourlyMetric === 'revenue' }" @click="hourlyMetric = 'revenue'">充值金额</button>
            <button class="oa-seg-btn" :class="{ 'is-active': hourlyMetric === 'paying_users' }" @click="hourlyMetric = 'paying_users'">付费账号</button>
          </div>
          <span v-else class="oa-compact-sub">今日未到达时段留空断裂</span>
        </div>

        <div style="flex: 1 1 0; min-height: 0">
          <AnalyticsChart
            v-if="chartTab === 'ccu'"
            key="ccu"
            :option="ccuChartOption"
            height="100%"
            :loading="loading"
            :empty="ccuChartEmpty"
            empty-text="所选日期暂无 5 分钟在线快照数据"
          />
          <AnalyticsChart
            v-else
            key="hourly"
            :option="hourlyChartOption"
            height="100%"
            :loading="loading"
            :empty="hourlyChartEmpty"
            empty-text="所选日期暂无分时业务数据"
          />
        </div>

        <div v-if="chartTab === 'ccu' && osSegments.length" class="oa-inline-foot">
          <div class="oa-os-legend" style="margin-top: 0">
            <span v-for="seg in osSegments" :key="seg.key" class="oa-os-legend-item">
              <i class="oa-os-swatch" :style="{ background: seg.color }" />
              {{ seg.label }} {{ formatInt(seg.value) }} ({{ seg.pct }}%)
            </span>
          </div>
        </div>
      </div>

      <div class="oa-fill-card">
        <div class="oa-compact-head">
          <h2>活跃区服榜 (Top 15)</h2>
          <span class="oa-compact-sub">按当前 CCU / 峰值 / 充值排序</span>
        </div>
        <div class="oa-table-fill">
          <el-table
            :data="overview?.top_servers ?? []"
            size="small"
            stripe
            height="100%"
            empty-text="暂无活跃区服数据"
          >
            <el-table-column prop="server_name" label="区服" min-width="116" show-overflow-tooltip />
            <el-table-column label="在线" align="right" width="70">
              <template #default="{ row }">
                <span class="oa-num">{{ formatInt(row.ccu) }}</span>
              </template>
            </el-table-column>
            <el-table-column label="峰值" align="right" width="66">
              <template #default="{ row }">
                <span class="oa-num">{{ formatInt(row.pcu) }}</span>
              </template>
            </el-table-column>
            <el-table-column label="当日充值(元)" align="right" width="102">
              <template #default="{ row }">
                <span class="oa-num">¥{{ formatYuanFromCent(row.revenue_cent) }}</span>
              </template>
            </el-table-column>
          </el-table>
        </div>
      </div>
    </section>
  </main>
</template>
