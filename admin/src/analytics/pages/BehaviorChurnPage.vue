<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { analyticsErrorMessage } from '../api/client'
import { useAnalyticsApi } from '../composables/useAnalyticsContext'
import type { ECOption } from '../echarts'
import type {
  BehaviorScope,
  ChannelAppOption,
  EnvOption,
  GameOption,
  LevelDistributionPayload,
  OnlineDurationPayload,
  ProfessionRow,
  ProfessionStatsPayload,
  ServerOption,
  StageFunnelPayload
} from '../types/analytics'
import {
  exportCSV,
  formatInt,
  formatMinutes,
  formatPercent,
  formatYuan,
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
const dateRange = ref<[string, string]>([shanghaiDateString(-29), shanghaiDateString(0)])

const activeTab = ref<'duration' | 'levels' | 'stages' | 'professions'>('duration')
const durationChartTab = ref<'bucket' | 'daily'>('bucket')
const profChartTab = ref<'revenue' | 'pie'>('revenue')
const splitViewMode = ref<'split' | 'table' | 'chart'>('split')
const scope = ref<BehaviorScope>('created')
const churnDays = ref<number>(7)
const bucketSize = ref<number>(10)
const levelPage = ref(1)
const levelPageSize = ref(20)
const stageSearch = ref('')
const stageAppliedSearch = ref('')
const stagePage = ref(1)
const stagePageSize = ref(20)

const filtersLoading = ref(false)
const loading = ref(false)
const exporting = ref(false)

const durationData = ref<OnlineDurationPayload | null>(null)
const levelData = ref<LevelDistributionPayload | null>(null)
const stageData = ref<StageFunnelPayload | null>(null)
const profData = ref<ProfessionStatsPayload | null>(null)

let filterSeq = 0
let reqSeq = 0
let mountedReady = false

function churnTone(rate: number): string {
  if (rate >= 50) return 'is-high'
  if (rate >= 25) return 'is-mid'
  return 'is-low'
}

function triggerBlobDownload(blob: Blob, filename: string): void {
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = filename
  document.body.appendChild(link)
  link.click()
  document.body.removeChild(link)
  URL.revokeObjectURL(url)
}

const commonFilter = computed(() => {
  if (!gameId.value) return null
  return {
    game_id: gameId.value,
    env: env.value || undefined,
    channel_app_ids: channelAppIds.value.length ? channelAppIds.value : undefined,
    server_ids: serverIds.value.length ? serverIds.value : undefined
  }
})

// ==================== KPI 账本 ====================
const kpiItems = computed(() => {
  if (activeTab.value === 'duration') {
    const s = durationData.value?.summary
    return [
      { key: 'dau', label: '活跃账号人次', value: formatInt(s?.total_active_user_days), sub: `${dateRange.value[0]} ~ ${dateRange.value[1]}`, accent: false },
      { key: 'online_duration_bucket_share', label: '已记录时长人次', value: formatInt(s?.recorded_user_days), sub: `未产生离线事件 ${formatInt(s?.unrecorded_user_days)}`, accent: false },
      { key: 'avg_online_minutes', label: '人均在线时长', value: formatMinutes(s?.avg_online_minutes), sub: `有记录样本均长 ${formatMinutes(s?.recorded_avg_minutes)}`, accent: true },
      { key: 'median_online_minutes', label: '中位数在线时长', value: formatMinutes(s?.median_online_minutes), sub: `P90 ${formatMinutes(s?.p90_online_minutes)}`, accent: true },
      { key: '', label: '日均登录次数', value: (s?.avg_daily_logins ?? 0).toFixed(2), sub: `总计 ${formatMinutes((s?.total_online_sec ?? 0) / 60)}`, accent: false }
    ]
  }
  if (activeTab.value === 'levels') {
    const s = levelData.value?.summary
    return [
      { key: 'new_roles', label: '口径角色总数', value: formatInt(s?.total_roles), sub: scope.value === 'created' ? '按创角日期筛选' : '按最近活跃筛选', accent: false },
      { key: 'role_churn_rate', label: `流失角色数 (${churnDays.value}天未活)`, value: formatInt(s?.churned_roles), sub: `仍活跃 ${formatInt(s?.active_roles)}`, accent: false },
      { key: 'role_churn_rate', label: '整体流失率', value: formatPercent(s?.overall_churn_rate), sub: `连续 ${churnDays.value} 天无事件`, accent: true },
      { key: '', label: '平均等级 / 最高等级', value: (s?.avg_level ?? 0).toFixed(1), sub: `最高 Lv.${formatInt(s?.max_level)}`, accent: false },
      { key: 'level_churn_share', label: '最高流失等级段', value: s?.peak_churn_bucket || '—', sub: `步长 ${bucketSize.value} 级`, accent: true }
    ]
  }
  if (activeTab.value === 'stages') {
    const s = stageData.value?.summary
    return [
      { key: 'new_roles', label: '口径角色总数', value: formatInt(s?.total_roles), sub: scope.value === 'created' ? '按创角日期筛选' : '按最近活跃筛选', accent: false },
      { key: 'stage_reach_rate', label: '已通关角色数', value: formatInt(s?.progressed_roles), sub: `通关率 ${formatPercent(s?.progress_rate)}`, accent: true },
      { key: '', label: '未通关角色数', value: formatInt(s?.no_stage_roles), sub: '暂无 role_stage_pass 记录', accent: false },
      { key: 'stage_reach_rate', label: '最高进度关卡', value: s?.max_stage_label || '—', sub: `共 ${formatInt(stageData.value?.total_stages)} 个关卡`, accent: false },
      { key: 'stage_dropoff_rate', label: '核心流失卡点', value: s?.peak_dropoff_stage || '—', sub: `按 ${churnDays.value} 天未活判定`, accent: true }
    ]
  }
  const s = profData.value?.summary
  return [
    { key: '', label: '职业种类数', value: formatInt(profData.value?.rows.length), sub: scope.value === 'created' ? '按创角日期筛选' : '按最近活跃筛选', accent: false },
    { key: 'new_roles', label: '口径角色总数', value: formatInt(s?.role_count), sub: `流失率 ${formatPercent(s?.churn_rate)}`, accent: false },
    { key: 'paying_users', label: '付费角色数', value: formatInt(s?.paying_roles), sub: `付费订单 ${formatInt(s?.paid_orders)}`, accent: false },
    { key: 'pay_rate', label: '整体角色付费率', value: formatPercent(s?.pay_rate), sub: `ARPU ¥${formatYuan(s?.arpu)}`, accent: true },
    { key: 'revenue_cent', label: '职业关联营收 (元)', value: `¥${formatYuanFromCent(s?.revenue_cent)}`, sub: `ARPPU ¥${formatYuan(s?.arppu)}`, accent: true }
  ]
})

// ==================== 图表配置 ====================
const durationBucketOption = computed<ECOption | null>(() => {
  const buckets = durationData.value?.buckets ?? []
  if (!buckets.some(b => b.user_days > 0)) return null
  return {
    tooltip: { trigger: 'axis', axisPointer: { type: 'shadow' } },
    legend: { type: 'scroll', top: 0, left: 'center', itemWidth: 14, itemHeight: 8, itemGap: 14, textStyle: { color: '#475569', fontSize: 11.5 } },
    grid: { left: 16, right: 16, top: 46, bottom: 10, containLabel: true },
    xAxis: { type: 'category', data: buckets.map(b => b.label), axisLabel: { fontSize: 11.5, color: '#475569' } },
    yAxis: [
      { type: 'value', name: '人次', nameGap: 10, nameTextStyle: { color: '#64748b', fontSize: 11, align: 'left' }, axisLabel: { color: '#64748b', fontSize: 11 }, splitLine: { lineStyle: { color: '#f1f5f9' } } },
      { type: 'value', name: '占比%', max: 100, nameGap: 10, nameTextStyle: { color: '#64748b', fontSize: 11, align: 'right' }, axisLabel: { color: '#64748b', fontSize: 11 }, splitLine: { show: false } }
    ],
    series: [
      {
        name: '活跃人次',
        type: 'bar',
        barMaxWidth: 36,
        itemStyle: { color: '#1d4ed8', borderRadius: [4, 4, 0, 0] },
        data: buckets.map(b => b.user_days)
      },
      {
        name: '占比 (%)',
        type: 'line',
        yAxisIndex: 1,
        smooth: true,
        symbolSize: 6,
        itemStyle: { color: '#0d9488' },
        data: buckets.map(b => b.share)
      }
    ]
  }
})

const durationDailyOption = computed<ECOption | null>(() => {
  const daily = durationData.value?.daily ?? []
  if (!daily.length) return null
  return {
    tooltip: { trigger: 'axis' },
    legend: { type: 'scroll', top: 0, left: 'center', itemWidth: 14, itemHeight: 8, itemGap: 14, textStyle: { color: '#475569', fontSize: 11.5 } },
    grid: { left: 16, right: 16, top: 46, bottom: 10, containLabel: true },
    xAxis: { type: 'category', data: daily.map(d => d.stat_date.slice(5)), axisLabel: { fontSize: 11.5, color: '#475569' } },
    yAxis: [
      { type: 'value', name: '分钟', nameGap: 10, nameTextStyle: { color: '#64748b', fontSize: 11, align: 'left' }, axisLabel: { color: '#64748b', fontSize: 11 }, splitLine: { lineStyle: { color: '#f1f5f9' } } },
      { type: 'value', name: '登录次', nameGap: 10, nameTextStyle: { color: '#64748b', fontSize: 11, align: 'right' }, axisLabel: { color: '#64748b', fontSize: 11 }, splitLine: { show: false } }
    ],
    series: [
      { name: '人均在线(分)', type: 'line', smooth: true, itemStyle: { color: '#1d4ed8' }, data: daily.map(d => d.avg_online_minutes) },
      { name: '有记录均长(分)', type: 'line', smooth: true, lineStyle: { type: 'dashed' }, itemStyle: { color: '#0d9488' }, data: daily.map(d => d.recorded_avg_minutes) },
      { name: '日均登录次数', type: 'bar', yAxisIndex: 1, barMaxWidth: 16, itemStyle: { color: 'rgba(148,163,184,0.45)', borderRadius: [3, 3, 0, 0] }, data: daily.map(d => d.avg_logins) }
    ]
  }
})

const levelChartOption = computed<ECOption | null>(() => {
  const rows = levelData.value?.chart_rows ?? []
  if (!rows.length) return null
  return {
    tooltip: { trigger: 'axis', axisPointer: { type: 'shadow' } },
    legend: { type: 'scroll', top: 0, left: 'center', itemWidth: 14, itemHeight: 8, itemGap: 14, textStyle: { color: '#475569', fontSize: 11.5 } },
    grid: { left: 16, right: 16, top: 46, bottom: 10, containLabel: true },
    xAxis: {
      type: 'category',
      data: rows.map(r => r.bucket_label),
      axisLabel: { fontSize: 11, color: '#475569', rotate: rows.length > 12 ? 32 : 0 }
    },
    yAxis: [
      { type: 'value', name: '角色数', nameGap: 10, nameTextStyle: { color: '#64748b', fontSize: 11, align: 'left' }, axisLabel: { color: '#64748b', fontSize: 11 }, splitLine: { lineStyle: { color: '#f1f5f9' } } },
      { type: 'value', name: '流失率%', max: 100, nameGap: 10, nameTextStyle: { color: '#64748b', fontSize: 11, align: 'right' }, axisLabel: { color: '#64748b', fontSize: 11 }, splitLine: { show: false } }
    ],
    series: [
      { name: '仍活跃', type: 'bar', stack: 'roles', barMaxWidth: 28, itemStyle: { color: '#3b82f6' }, data: rows.map(r => r.active_roles) },
      { name: '已流失', type: 'bar', stack: 'roles', barMaxWidth: 28, itemStyle: { color: '#f97316', borderRadius: [4, 4, 0, 0] }, data: rows.map(r => r.churned_roles) },
      { name: '段内流失率(%)', type: 'line', yAxisIndex: 1, smooth: true, symbolSize: 6, itemStyle: { color: '#dc2626' }, data: rows.map(r => r.churn_rate) }
    ]
  }
})

const stageChartOption = computed<ECOption | null>(() => {
  const rows = stageData.value?.funnel_chart ?? []
  if (!rows.length) return null
  return {
    tooltip: { trigger: 'axis', axisPointer: { type: 'shadow' } },
    legend: { type: 'scroll', top: 0, left: 'center', itemWidth: 14, itemHeight: 8, itemGap: 14, textStyle: { color: '#475569', fontSize: 11.5 } },
    grid: { left: 16, right: 16, top: 46, bottom: 10, containLabel: true },
    xAxis: {
      type: 'category',
      data: rows.map(r => r.stage_label),
      axisLabel: { fontSize: 11, color: '#475569', rotate: rows.length > 10 ? 32 : 0 }
    },
    yAxis: [
      { type: 'value', name: '角色数', nameGap: 10, nameTextStyle: { color: '#64748b', fontSize: 11, align: 'left' }, axisLabel: { color: '#64748b', fontSize: 11 }, splitLine: { lineStyle: { color: '#f1f5f9' } } },
      { type: 'value', name: '比率%', max: 100, nameGap: 10, nameTextStyle: { color: '#64748b', fontSize: 11, align: 'right' }, axisLabel: { color: '#64748b', fontSize: 11 }, splitLine: { show: false } }
    ],
    series: [
      { name: '到达角色数', type: 'bar', barMaxWidth: 24, itemStyle: { color: '#0d9488', borderRadius: [4, 4, 0, 0] }, data: rows.map(r => r.reached_roles) },
      { name: '停留角色数', type: 'bar', barMaxWidth: 24, itemStyle: { color: '#f59e0b', borderRadius: [4, 4, 0, 0] }, data: rows.map(r => r.stopped_roles) },
      { name: '总体到达率(%)', type: 'line', yAxisIndex: 1, smooth: true, itemStyle: { color: '#1d4ed8' }, data: rows.map(r => r.reach_rate) },
      { name: '本关滞留率(%)', type: 'line', yAxisIndex: 1, smooth: true, lineStyle: { type: 'dashed' }, itemStyle: { color: '#dc2626' }, data: rows.map(r => r.dropoff_rate) }
    ]
  }
})

const profPieOption = computed<ECOption | null>(() => {
  const rows = profData.value?.rows ?? []
  if (!rows.length) return null
  return {
    tooltip: { trigger: 'item', formatter: '{b}: {c} ({d}%)' },
    legend: { type: 'scroll', bottom: 2, textStyle: { fontSize: 11.5, color: '#475569' } },
    series: [
      {
        name: '职业角色占比',
        type: 'pie',
        radius: ['42%', '66%'],
        center: ['50%', '45%'],
        itemStyle: { borderColor: '#ffffff', borderWidth: 2, borderRadius: 4 },
        label: { formatter: '{b}\n{d}%', fontSize: 11.5 },
        data: rows.map(r => ({ name: r.profession_name, value: r.role_count }))
      }
    ]
  }
})

const profRevenueOption = computed<ECOption | null>(() => {
  const rows = profData.value?.rows ?? []
  if (!rows.length) return null
  return {
    tooltip: { trigger: 'axis', axisPointer: { type: 'shadow' } },
    legend: { type: 'scroll', top: 0, left: 'center', itemWidth: 14, itemHeight: 8, itemGap: 14, textStyle: { color: '#475569', fontSize: 11.5 } },
    grid: { left: 16, right: 16, top: 46, bottom: 10, containLabel: true },
    xAxis: { type: 'category', data: rows.map(r => r.profession_name), axisLabel: { fontSize: 11.5, color: '#475569' } },
    yAxis: [
      { type: 'value', name: '营收(元)', nameGap: 10, nameTextStyle: { color: '#64748b', fontSize: 11, align: 'left' }, axisLabel: { color: '#64748b', fontSize: 11 }, splitLine: { lineStyle: { color: '#f1f5f9' } } },
      { type: 'value', name: 'ARPU(元)', nameGap: 10, nameTextStyle: { color: '#64748b', fontSize: 11, align: 'right' }, axisLabel: { color: '#64748b', fontSize: 11 }, splitLine: { show: false } }
    ],
    series: [
      {
        name: '充值金额(元)',
        type: 'bar',
        barMaxWidth: 34,
        itemStyle: { color: '#1d4ed8', borderRadius: [4, 4, 0, 0] },
        data: rows.map(r => Number((r.revenue_cent / 100).toFixed(2)))
      },
      {
        name: 'ARPU(元)',
        type: 'line',
        yAxisIndex: 1,
        smooth: true,
        symbolSize: 7,
        itemStyle: { color: '#0d9488' },
        data: rows.map(r => r.arpu)
      }
    ]
  }
})

function profSummaryMethod(): string[] {
  const s: ProfessionRow | undefined = profData.value?.summary
  if (!s) return []
  return [
    s.profession_name,
    formatInt(s.role_count),
    formatPercent(s.role_share),
    formatPercent(s.churn_rate),
    s.avg_level.toFixed(1),
    formatInt(s.paying_roles),
    formatPercent(s.pay_rate),
    `¥${formatYuanFromCent(s.revenue_cent)}`,
    formatPercent(s.revenue_share),
    `¥${formatYuan(s.arpu)}`,
    `¥${formatYuan(s.arppu)}`
  ]
}

// ==================== 数据加载 ====================
async function loadFilters(targetGameId: number | null, targetEnv: string): Promise<void> {
  const seq = ++filterSeq
  filtersLoading.value = true
  try {
    const data = await api.getFilters({ game_id: targetGameId ?? undefined, env: targetEnv || undefined })
    if (seq !== filterSeq) return
    games.value = data.games ?? []
    envs.value = data.envs ?? envs.value
    channelApps.value = data.channel_apps ?? []
    servers.value = data.servers ?? []
    if (targetGameId) {
      gameId.value = targetGameId
    } else if (props.hostGameId) {
      gameId.value = props.hostGameId
      await loadFilters(props.hostGameId, targetEnv)
      return
    } else if (games.value.length > 0) {
      const preferred = games.value[0].id
      gameId.value = preferred
      await loadFilters(preferred, targetEnv)
      return
    }
    const validCh = new Set(channelApps.value.map(c => c.id))
    channelAppIds.value = channelAppIds.value.filter(id => validCh.has(id))
    const validSrv = new Set(servers.value.map(s => s.server_id))
    serverIds.value = serverIds.value.filter(id => validSrv.has(id))
  } catch (err) {
    if (seq === filterSeq) {
      ElMessage.error(analyticsErrorMessage(err, '加载筛选维度失败'))
    }
  } finally {
    if (seq === filterSeq) filtersLoading.value = false
  }
}

async function fetchData(): Promise<void> {
  const f = commonFilter.value
  const [startDate, endDate] = dateRange.value
  if (!f || !startDate || !endDate) return
  const seq = ++reqSeq
  loading.value = true
  try {
    if (activeTab.value === 'duration') {
      const res = await api.getOnlineDuration({ ...f, start_date: startDate, end_date: endDate })
      if (seq === reqSeq) durationData.value = res
    } else if (activeTab.value === 'levels') {
      const res = await api.getLevelDistribution({
        ...f,
        start_date: startDate,
        end_date: endDate,
        scope: scope.value,
        churn_days: churnDays.value,
        bucket_size: bucketSize.value,
        page: levelPage.value,
        page_size: levelPageSize.value
      })
      if (seq === reqSeq) levelData.value = res
    } else if (activeTab.value === 'stages') {
      const res = await api.getStageFunnel({
        ...f,
        start_date: startDate,
        end_date: endDate,
        scope: scope.value,
        churn_days: churnDays.value,
        search: stageAppliedSearch.value,
        page: stagePage.value,
        page_size: stagePageSize.value
      })
      if (seq === reqSeq) stageData.value = res
    } else {
      const res = await api.getProfessionStats({
        ...f,
        start_date: startDate,
        end_date: endDate,
        scope: scope.value,
        churn_days: churnDays.value
      })
      if (seq === reqSeq) profData.value = res
    }
  } catch (err) {
    if (seq === reqSeq) {
      ElMessage.error(analyticsErrorMessage(err, '加载行为与流失数据失败'))
    }
  } finally {
    if (seq === reqSeq) loading.value = false
  }
}

function handleStageSearch(): void {
  stageAppliedSearch.value = stageSearch.value.trim()
  stagePage.value = 1
  void fetchData()
}

async function handleExport(): Promise<void> {
  const f = commonFilter.value
  const [startDate, endDate] = dateRange.value
  if (!f || !startDate || !endDate) return

  if (activeTab.value === 'duration') {
    const buckets = durationData.value?.buckets ?? []
    exportCSV(
      `online_duration_g${f.game_id}_${startDate}_${endDate}.csv`,
      ['时长分桶', '活跃账号人次', '占已记录比例(%)', '累计在线(分钟)', '桶内均长(分钟)', '桶内日均登录'],
      buckets.map(b => [b.label, b.user_days, b.share.toFixed(2), (b.total_online_sec / 60).toFixed(1), b.avg_minutes.toFixed(2), b.avg_logins.toFixed(2)])
    )
    return
  }

  exporting.value = true
  try {
    const report = activeTab.value === 'levels'
      ? 'behavior_levels'
      : activeTab.value === 'stages'
        ? 'behavior_stages'
        : 'behavior_professions'
    const res = await api.downloadExportCSV({
      ...f,
      report,
      start_date: startDate,
      end_date: endDate,
      scope: scope.value,
      churn_days: churnDays.value,
      bucket_size: bucketSize.value,
      search: activeTab.value === 'stages' ? stageAppliedSearch.value : undefined
    })
    triggerBlobDownload(res.blob, res.filename)
    ElMessage.success(`已导出 ${res.rowCount} 行`)
  } catch (err) {
    ElMessage.error(analyticsErrorMessage(err, '导出 CSV 失败'))
  } finally {
    exporting.value = false
  }
}

watch(() => props.hostGameId, next => {
  if (mountedReady && next && next !== gameId.value) {
    gameId.value = next
  }
})

watch(gameId, async next => {
  if (!mountedReady || !next) return
  channelAppIds.value = []
  serverIds.value = []
  levelPage.value = 1
  stagePage.value = 1
  await loadFilters(next, env.value)
  await fetchData()
})

watch(env, async next => {
  if (!mountedReady || !gameId.value) return
  serverIds.value = []
  levelPage.value = 1
  stagePage.value = 1
  await loadFilters(gameId.value, next)
  await fetchData()
})

watch([channelAppIds, serverIds, dateRange], () => {
  if (!mountedReady) return
  levelPage.value = 1
  stagePage.value = 1
  void fetchData()
}, { deep: true })

watch([activeTab, scope, churnDays, bucketSize], () => {
  if (!mountedReady) return
  levelPage.value = 1
  stagePage.value = 1
  void fetchData()
})

onMounted(async () => {
  await loadFilters(props.hostGameId ?? null, env.value)
  mountedReady = true
  if (gameId.value) {
    await fetchData()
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
      v-model:game-id="gameId"
      v-model:env="env"
      v-model:channel-app-ids="channelAppIds"
      v-model:server-ids="serverIds"
      v-model:date-range="dateRange"
      mode="date-range"
      :loading="loading"
      :filters-loading="filtersLoading"
      @refresh="fetchData"
    >
      <template #actions>
        <span class="oa-live-pill">实时画像 · Asia/Shanghai</span>
      </template>
    </AnalyticsFilterBar>

    <div class="oa-subtoolbar">
      <div class="oa-seg-tabs" role="tablist" aria-label="行为与流失维度">
        <button class="oa-seg-btn" :class="{ 'is-active': activeTab === 'duration' }" @click="activeTab = 'duration'">在线时长</button>
        <button class="oa-seg-btn" :class="{ 'is-active': activeTab === 'levels' }" @click="activeTab = 'levels'">等级分布</button>
        <button class="oa-seg-btn" :class="{ 'is-active': activeTab === 'stages' }" @click="activeTab = 'stages'">关卡漏斗</button>
        <button class="oa-seg-btn" :class="{ 'is-active': activeTab === 'professions' }" @click="activeTab = 'professions'">职业分布</button>
      </div>

      <div class="oa-inline-controls">
        <template v-if="activeTab !== 'duration'">
          <el-select v-model="scope" style="width: 102px" size="small">
            <el-option value="created" label="创角角色" />
            <el-option value="active" label="活跃角色" />
          </el-select>
          <el-select v-model="churnDays" style="width: 112px" size="small">
            <el-option :value="3" label="3 天未活流失" />
            <el-option :value="7" label="7 天未活流失" />
            <el-option :value="14" label="14 天未活流失" />
            <el-option :value="30" label="30 天未活流失" />
          </el-select>
        </template>
        <el-select v-if="activeTab === 'levels'" v-model="bucketSize" style="width: 92px" size="small">
          <el-option :value="1" label="每 1 级" />
          <el-option :value="5" label="每 5 级" />
          <el-option :value="10" label="每 10 级" />
          <el-option :value="20" label="每 20 级" />
          <el-option :value="50" label="每 50 级" />
        </el-select>
        <template v-if="activeTab === 'stages'">
          <el-input
            v-model="stageSearch"
            size="small"
            clearable
            placeholder="搜索关卡 ID"
            style="width: 128px"
            @keyup.enter="handleStageSearch"
            @clear="handleStageSearch"
          />
          <el-button size="small" @click="handleStageSearch">搜索</el-button>
        </template>
        <div v-if="activeTab === 'levels' || activeTab === 'stages'" class="oa-seg-tabs oa-seg-tabs--xs" role="tablist" aria-label="视图模式">
          <button class="oa-seg-btn" :class="{ 'is-active': splitViewMode === 'split' }" @click="splitViewMode = 'split'">分屏</button>
          <button class="oa-seg-btn" :class="{ 'is-active': splitViewMode === 'table' }" @click="splitViewMode = 'table'">明细表</button>
          <button class="oa-seg-btn" :class="{ 'is-active': splitViewMode === 'chart' }" @click="splitViewMode = 'chart'">图表</button>
        </div>
        <el-button size="small" :loading="exporting" @click="handleExport">
          {{ activeTab === 'duration' ? '导出 CSV' : '服务端全量导出' }}
        </el-button>
      </div>
    </div>

    <section class="oa-kpi-strip" v-loading="loading">
      <div v-for="(item, idx) in kpiItems" :key="`${activeTab}-${idx}`" class="oa-kpi-cell">
        <div class="oa-kpi-top">
          <MetricLabel :metric-key="item.key" :label="item.label" />
        </div>
        <div class="oa-kpi-val" :class="{ 'oa-kpi-val--revenue': item.accent }">{{ item.value }}</div>
        <div class="oa-kpi-sub oa-num">{{ item.sub }}</div>
      </div>
    </section>

    <section class="oa-stage">
      <!-- Tab 1: 在线时长分布（左图右表） -->
      <div v-if="activeTab === 'duration'" class="oa-stage-grid oa-stage-grid--50-50">
        <div class="oa-fill-card">
          <div class="oa-compact-head">
            <div class="oa-seg-tabs oa-seg-tabs--xs" role="tablist">
              <button class="oa-seg-btn" :class="{ 'is-active': durationChartTab === 'bucket' }" @click="durationChartTab = 'bucket'">7 档时长分布</button>
              <button class="oa-seg-btn" :class="{ 'is-active': durationChartTab === 'daily' }" @click="durationChartTab = 'daily'">每日时长趋势</button>
            </div>
            <span class="oa-compact-sub">{{ durationChartTab === 'bucket' ? '仅统计有 role_offline 样本' : '对比全活跃与有记录均长' }}</span>
          </div>
          <div style="flex: 1 1 0; min-height: 0">
            <AnalyticsChart
              v-if="durationChartTab === 'bucket'"
              key="dur-bucket"
              :option="durationBucketOption"
              :loading="loading"
              :empty="!durationBucketOption"
              height="100%"
            />
            <AnalyticsChart
              v-else
              key="dur-daily"
              :option="durationDailyOption"
              :loading="loading"
              :empty="!durationDailyOption"
              height="100%"
            />
          </div>
        </div>

        <div class="oa-fill-card" v-loading="loading">
          <div class="oa-compact-head">
            <h2>时长分桶明细</h2>
            <span class="oa-compact-sub">未记录离线时长人次：{{ formatInt(durationData?.summary.unrecorded_user_days) }}</span>
          </div>
          <div class="oa-table-fill">
            <el-table :data="durationData?.buckets ?? []" size="small" border stripe height="100%">
              <el-table-column prop="label" label="时长区间" min-width="102" />
              <el-table-column label="账号人次" align="right" width="90">
                <template #default="{ row }">{{ formatInt(row.user_days) }}</template>
              </el-table-column>
              <el-table-column label="占比" align="right" min-width="138">
                <template #default="{ row }">
                  <div class="oa-share-bar">
                    <div class="oa-share-track"><div class="oa-share-fill" :style="{ width: `${Math.min(100, row.share)}%` }" /></div>
                    <span>{{ formatPercent(row.share) }}</span>
                  </div>
                </template>
              </el-table-column>
              <el-table-column label="累计时长" align="right" width="94">
                <template #default="{ row }">{{ formatMinutes(row.total_online_sec / 60) }}</template>
              </el-table-column>
              <el-table-column label="桶内均长" align="right" width="88">
                <template #default="{ row }">{{ formatMinutes(row.avg_minutes) }}</template>
              </el-table-column>
              <el-table-column label="日均登录" align="right" width="80">
                <template #default="{ row }">{{ row.avg_logins.toFixed(2) }}</template>
              </el-table-column>
            </el-table>
          </div>
          <div class="oa-inline-foot">
            <span>未收到 role_offline 的人次不计入「≤5 分钟」档，避免低估停留深度。</span>
          </div>
        </div>
      </div>

      <!-- Tab 2: 等级分布与流失（分屏/表/图） -->
      <template v-else-if="activeTab === 'levels'">
        <div
          v-if="splitViewMode !== 'table'"
          class="oa-fill-card"
          :class="splitViewMode === 'split' ? 'oa-split-chart-slot' : ''"
          :style="splitViewMode === 'chart' ? 'flex: 1 1 0' : ''"
        >
          <div class="oa-compact-head">
            <h2><MetricLabel metric-key="level_churn_share" label="等级段活跃 / 流失分布与流失率" /></h2>
            <span class="oa-compact-sub">图表最多展示角色数 Top 40 等级段</span>
          </div>
          <div style="flex: 1 1 0; min-height: 0">
            <AnalyticsChart :option="levelChartOption" :loading="loading" :empty="!levelChartOption" height="100%" />
          </div>
        </div>

        <div v-if="splitViewMode !== 'chart'" class="oa-fill-card" style="flex: 1 1 0" v-loading="loading">
          <div class="oa-compact-head">
            <h2>等级分布明细（共 {{ formatInt(levelData?.total_buckets) }} 个等级段）</h2>
            <span class="oa-compact-sub">点击右上「服务端全量导出」下载完整数据</span>
          </div>
          <div class="oa-table-fill">
            <el-table :data="levelData?.rows ?? []" size="small" border stripe height="100%">
              <el-table-column prop="bucket_label" label="等级段" min-width="115" fixed />
              <el-table-column label="角色数" align="right" min-width="88">
                <template #default="{ row }">{{ formatInt(row.role_count) }}</template>
              </el-table-column>
              <el-table-column label="角色占比" align="right" min-width="142">
                <template #default="{ row }">
                  <div class="oa-share-bar">
                    <div class="oa-share-track"><div class="oa-share-fill" :style="{ width: `${Math.min(100, row.role_share)}%` }" /></div>
                    <span>{{ formatPercent(row.role_share) }}</span>
                  </div>
                </template>
              </el-table-column>
              <el-table-column label="仍活跃" align="right" min-width="84">
                <template #default="{ row }">{{ formatInt(row.active_roles) }}</template>
              </el-table-column>
              <el-table-column :label="`流失(${churnDays}天)`" align="right" min-width="96">
                <template #default="{ row }">{{ formatInt(row.churned_roles) }}</template>
              </el-table-column>
              <el-table-column label="段内流失率" align="right" min-width="102">
                <template #default="{ row }">
                  <span class="oa-churn-pill" :class="churnTone(row.churn_rate)">{{ formatPercent(row.churn_rate) }}</span>
                </template>
              </el-table-column>
              <el-table-column label="占总流失比" align="right" min-width="98">
                <template #default="{ row }">{{ formatPercent(row.churn_share) }}</template>
              </el-table-column>
              <el-table-column label="付费角色" align="right" min-width="86">
                <template #default="{ row }">{{ formatInt(row.paying_roles) }}</template>
              </el-table-column>
              <el-table-column label="付费占比" align="right" min-width="86">
                <template #default="{ row }">{{ formatPercent(row.paying_share) }}</template>
              </el-table-column>
            </el-table>
          </div>
          <div class="oa-inline-foot">
            <span>当前第 {{ levelPage }} 页</span>
            <el-pagination
              v-model:current-page="levelPage"
              v-model:page-size="levelPageSize"
              :page-sizes="[20, 50, 100]"
              :total="levelData?.total_buckets ?? 0"
              layout="total, sizes, prev, pager, next"
              size="small"
              @current-change="fetchData"
              @size-change="() => { levelPage = 1; fetchData() }"
            />
          </div>
        </div>
      </template>

      <!-- Tab 3: 关卡推进漏斗（分屏/表/图） -->
      <template v-else-if="activeTab === 'stages'">
        <div
          v-if="splitViewMode !== 'table'"
          class="oa-fill-card"
          :class="splitViewMode === 'split' ? 'oa-split-chart-slot' : ''"
          :style="splitViewMode === 'chart' ? 'flex: 1 1 0' : ''"
        >
          <div class="oa-compact-head">
            <h2><MetricLabel metric-key="stage_reach_rate" label="关卡推进漏斗与滞留卡点" /></h2>
            <span class="oa-compact-sub">默认展示「关卡 #&lt;stage_id&gt;」，超 24 关自动保留首末关及 Top 卡点</span>
          </div>
          <div style="flex: 1 1 0; min-height: 0">
            <AnalyticsChart :option="stageChartOption" :loading="loading" :empty="!stageChartOption" height="100%" />
          </div>
        </div>

        <div v-if="splitViewMode !== 'chart'" class="oa-fill-card" style="flex: 1 1 0" v-loading="loading">
          <div class="oa-compact-head">
            <h2>关卡明细（共 {{ formatInt(stageData?.total_stages) }} 个关卡）</h2>
            <span v-if="stageAppliedSearch" class="oa-compact-sub">筛选关键字：{{ stageAppliedSearch }}</span>
          </div>
          <div class="oa-table-fill">
            <el-table :data="stageData?.rows ?? []" size="small" border stripe height="100%">
              <el-table-column prop="stage_label" label="关卡" min-width="132" fixed />
              <el-table-column label="类型" width="76" align="center">
                <template #default="{ row }">
                  <el-tag size="small" :type="row.is_numeric ? 'primary' : 'info'" effect="plain">
                    {{ row.is_numeric ? '数值关' : '非数值' }}
                  </el-tag>
                </template>
              </el-table-column>
              <el-table-column label="到达角色" align="right" min-width="92">
                <template #default="{ row }">{{ formatInt(row.reached_roles) }}</template>
              </el-table-column>
              <el-table-column label="停留角色" align="right" min-width="92">
                <template #default="{ row }">{{ formatInt(row.stopped_roles) }}</template>
              </el-table-column>
              <el-table-column label="总体到达率" align="right" min-width="142">
                <template #default="{ row }">
                  <div class="oa-share-bar">
                    <div class="oa-share-track"><div class="oa-share-fill" :style="{ width: `${Math.min(100, row.reach_rate)}%` }" /></div>
                    <span>{{ formatPercent(row.reach_rate) }}</span>
                  </div>
                </template>
              </el-table-column>
              <el-table-column label="本关通过率" align="right" min-width="96">
                <template #default="{ row }">{{ row.is_numeric ? formatPercent(row.step_pass_rate) : '—' }}</template>
              </el-table-column>
              <el-table-column label="滞留率" align="right" min-width="88">
                <template #default="{ row }">{{ row.is_numeric ? formatPercent(row.dropoff_rate) : '—' }}</template>
              </el-table-column>
              <el-table-column :label="`流失(${churnDays}天)`" align="right" min-width="96">
                <template #default="{ row }">{{ formatInt(row.churned_roles) }}</template>
              </el-table-column>
              <el-table-column label="停留流失率" align="right" min-width="102">
                <template #default="{ row }">
                  <span class="oa-churn-pill" :class="churnTone(row.churn_rate)">{{ formatPercent(row.churn_rate) }}</span>
                </template>
              </el-table-column>
            </el-table>
          </div>
          <div class="oa-inline-foot">
            <span>数值关卡按 stage_num 后缀累加计算严格单调漏斗；非数值关卡列于末尾。</span>
            <el-pagination
              v-model:current-page="stagePage"
              v-model:page-size="stagePageSize"
              :page-sizes="[20, 50, 100]"
              :total="stageData?.total_stages ?? 0"
              layout="total, sizes, prev, pager, next"
              size="small"
              @current-change="fetchData"
              @size-change="() => { stagePage = 1; fetchData() }"
            />
          </div>
        </div>
      </template>

      <!-- Tab 4: 职业分布（左图右表） -->
      <div v-else class="oa-stage-grid oa-stage-grid--48-52">
        <div class="oa-fill-card">
          <div class="oa-compact-head">
            <div class="oa-seg-tabs oa-seg-tabs--xs" role="tablist">
              <button class="oa-seg-btn" :class="{ 'is-active': profChartTab === 'revenue' }" @click="profChartTab = 'revenue'">营收与 ARPU 对比</button>
              <button class="oa-seg-btn" :class="{ 'is-active': profChartTab === 'pie' }" @click="profChartTab = 'pie'">角色占比</button>
            </div>
            <span class="oa-compact-sub">{{ profChartTab === 'revenue' ? '关联真实已支付订单' : '按最新角色画像聚合' }}</span>
          </div>
          <div style="flex: 1 1 0; min-height: 0">
            <AnalyticsChart
              v-if="profChartTab === 'revenue'"
              key="prof-rev"
              :option="profRevenueOption"
              :loading="loading"
              :empty="!profRevenueOption"
              height="100%"
            />
            <AnalyticsChart
              v-else
              key="prof-pie"
              :option="profPieOption"
              :loading="loading"
              :empty="!profPieOption"
              height="100%"
            />
          </div>
        </div>

        <div class="oa-fill-card" v-loading="loading">
          <div class="oa-compact-head">
            <h2>职业分布与付费明细</h2>
            <span class="oa-compact-sub">含全部职业汇总行</span>
          </div>
          <div class="oa-table-fill">
            <el-table :data="profData?.rows ?? []" size="small" border stripe height="100%" show-summary :summary-method="profSummaryMethod">
              <el-table-column prop="profession_name" label="职业" min-width="96" fixed />
              <el-table-column label="角色数" align="right" width="76">
                <template #default="{ row }">{{ formatInt(row.role_count) }}</template>
              </el-table-column>
              <el-table-column label="占比" align="right" width="74">
                <template #default="{ row }">{{ formatPercent(row.role_share) }}</template>
              </el-table-column>
              <el-table-column label="流失率" align="right" width="84">
                <template #default="{ row }">
                  <span class="oa-churn-pill" :class="churnTone(row.churn_rate)">{{ formatPercent(row.churn_rate) }}</span>
                </template>
              </el-table-column>
              <el-table-column label="均级" align="right" width="66">
                <template #default="{ row }">{{ row.avg_level.toFixed(1) }}</template>
              </el-table-column>
              <el-table-column label="付费数" align="right" width="72">
                <template #default="{ row }">{{ formatInt(row.paying_roles) }}</template>
              </el-table-column>
              <el-table-column label="付费率" align="right" width="76">
                <template #default="{ row }">{{ formatPercent(row.pay_rate) }}</template>
              </el-table-column>
              <el-table-column label="累计营收" align="right" width="102">
                <template #default="{ row }">¥{{ formatYuanFromCent(row.revenue_cent) }}</template>
              </el-table-column>
              <el-table-column label="营收比" align="right" width="74">
                <template #default="{ row }">{{ formatPercent(row.revenue_share) }}</template>
              </el-table-column>
              <el-table-column label="ARPU" align="right" width="80">
                <template #default="{ row }">¥{{ formatYuan(row.arpu) }}</template>
              </el-table-column>
              <el-table-column label="ARPPU" align="right" width="84">
                <template #default="{ row }">¥{{ formatYuan(row.arppu) }}</template>
              </el-table-column>
            </el-table>
          </div>
        </div>
      </div>
    </section>
  </main>
</template>
