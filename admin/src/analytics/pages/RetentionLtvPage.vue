<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { analyticsErrorMessage } from '../api/client'
import { useAnalyticsApi } from '../composables/useAnalyticsContext'
import type { ECOption } from '../echarts'
import type {
  ChannelAppOption,
  CohortType,
  EnvOption,
  GameOption,
  LTVCell,
  LTVCohortPayload,
  LTVCohortRow,
  RetentionCell,
  RetentionCohortPayload,
  RetentionCohortRow,
  ServerOption
} from '../types/analytics'
import {
  exportCSV,
  formatInt,
  formatPercent,
  formatYuan,
  shanghaiDateString
} from '../utils/format'
import AnalyticsChart from '../components/AnalyticsChart.vue'
import AnalyticsFilterBar from '../components/AnalyticsFilterBar.vue'
import MetricLabel from '../components/MetricLabel.vue'

const props = withDefaults(defineProps<{ mode?: 'retention' | 'ltv'; hostGameId?: number | null }>(), {
  mode: 'retention'
})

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
const dateRange = ref<[string, string]>([shanghaiDateString(-13), shanghaiDateString(0)])
const cohortType = ref<CohortType>('new_reg')
const viewMode = ref<'table' | 'split' | 'chart'>('table')
const isRetention = computed(() => props.mode === 'retention')
const selectedCohortDate = ref<string | null>(null)

const filtersLoading = ref(false)
const loading = ref(false)
const retentionData = ref<RetentionCohortPayload | null>(null)
const ltvData = ref<LTVCohortPayload | null>(null)

let filterSeq = 0
let reqSeq = 0
let mountedReady = false

const cohortOptions: Array<{ value: CohortType; label: string; desc: string }> = [
  { value: 'new_reg', label: '新增注册', desc: '游戏内 open_id 首次 role_create' },
  { value: 'rolling_reg', label: '滚服创角', desc: '老账号在非首服新建角色' },
  { value: 'all_create', label: '全部创角', desc: '包含新增与滚服的全部当日创角账号' }
]

const cohortTypeLabel = computed(() =>
  cohortOptions.find(o => o.value === cohortType.value)?.label ?? '新增注册'
)

const retHorizons = computed<number[]>(() => retentionData.value?.horizons ?? [1, 2, 3, 4, 5, 6, 7, 14, 30])
const ltvHorizons = computed<number[]>(() => ltvData.value?.horizons ?? [1, 2, 3, 4, 5, 6, 7, 14, 30])
const retRows = computed<RetentionCohortRow[]>(() => retentionData.value?.rows ?? [])
const ltvRows = computed<LTVCohortRow[]>(() => ltvData.value?.rows ?? [])
const retSummary = computed<RetentionCohortRow | null>(() => retentionData.value?.summary ?? null)
const ltvSummary = computed<LTVCohortRow | null>(() => ltvData.value?.summary ?? null)

function findRetCell(row: RetentionCohortRow | null, day: number): RetentionCell | undefined {
  return row?.cells.find(c => c.day === day)
}

function findLtvCell(row: LTVCohortRow | null, day: number): LTVCell | undefined {
  return row?.cells.find(c => c.day === day)
}

const kpiItems = computed(() => {
  if (isRetention.value) {
    const rs = retSummary.value
    const d1 = findRetCell(rs, 1)
    const d3 = findRetCell(rs, 3)
    const d7 = findRetCell(rs, 7)
    const d30 = findRetCell(rs, 30)
    return [
      {
        key: 'new_reg',
        label: `${cohortTypeLabel.value}分群`,
        value: formatInt(rs?.cohort_size ?? 0),
        sub: `${dateRange.value[0]} ~ ${dateRange.value[1]}`,
        revenue: false
      },
      {
        key: 'retention_d1',
        label: '加权次留 (D1)',
        value: d1?.matured && d1.rate !== null ? formatPercent(d1.rate) : '—',
        sub: d1?.matured ? `${formatInt(d1.retained)} / ${formatInt(d1.base)}` : '暂无成熟分群',
        revenue: false
      },
      {
        key: 'retention_d3',
        label: '加权 3 日留存 (D3)',
        value: d3?.matured && d3.rate !== null ? formatPercent(d3.rate) : '—',
        sub: d3?.matured ? `${formatInt(d3.retained)} / ${formatInt(d3.base)}` : '暂无成熟分群',
        revenue: false
      },
      {
        key: 'retention_d7',
        label: '加权 7 日留存 (D7)',
        value: d7?.matured && d7.rate !== null ? formatPercent(d7.rate) : '—',
        sub: d7?.matured ? `${formatInt(d7.retained)} / ${formatInt(d7.base)}` : '暂无成熟分群',
        revenue: false
      },
      {
        key: 'retention_d30',
        label: '加权 30 日留存 (D30)',
        value: d30?.matured && d30.rate !== null ? formatPercent(d30.rate) : '—',
        sub: d30?.matured ? `${formatInt(d30.retained)} / ${formatInt(d30.base)}` : '暂无成熟分群',
        revenue: false
      }
    ]
  }

  const ls = ltvSummary.value
  const l1 = findLtvCell(ls, 1)
  const l7 = findLtvCell(ls, 7)
  const l30 = findLtvCell(ls, 30)
  const tot = ls?.total
  return [
    {
      key: 'new_reg',
      label: `${cohortTypeLabel.value}分群`,
      value: formatInt(ls?.cohort_size ?? 0),
      sub: `付费转化 ${formatPercent(ls?.pay_rate)}（${formatInt(ls?.paying_users)} 人）`,
      revenue: false
    },
    {
      key: 'ltv_d1',
      label: '加权 LTV1 (元)',
      value: l1?.matured && l1.ltv_yuan !== null ? `¥${formatYuan(l1.ltv_yuan)}` : '—',
      sub: l1?.matured ? `¥${formatYuan(l1.revenue_cent / 100)} / ${formatInt(l1.base)}` : '暂无成熟分群',
      revenue: true
    },
    {
      key: 'ltv_d7',
      label: '加权 LTV7 (元)',
      value: l7?.matured && l7.ltv_yuan !== null ? `¥${formatYuan(l7.ltv_yuan)}` : '—',
      sub: l7?.matured ? `¥${formatYuan(l7.revenue_cent / 100)} / ${formatInt(l7.base)}` : '暂无成熟分群',
      revenue: true
    },
    {
      key: 'ltv_d30',
      label: '加权 LTV30 (元)',
      value: l30?.matured && l30.ltv_yuan !== null ? `¥${formatYuan(l30.ltv_yuan)}` : '—',
      sub: l30?.matured ? `¥${formatYuan(l30.revenue_cent / 100)} / ${formatInt(l30.base)}` : '暂无成熟分群',
      revenue: true
    },
    {
      key: 'ltv_total',
      label: '累计 LTV (至今)',
      value: tot?.matured && tot.ltv_yuan !== null ? `¥${formatYuan(tot.ltv_yuan)}` : '—',
      sub: tot?.matured ? `累计 ¥${formatYuan(tot.revenue_cent / 100)}` : '暂无成熟分群',
      revenue: true
    }
  ]
})

const selectedRetRow = computed(() =>
  selectedCohortDate.value ? retRows.value.find(r => r.cohort_date === selectedCohortDate.value) ?? null : null
)

const selectedLtvRow = computed(() =>
  selectedCohortDate.value ? ltvRows.value.find(r => r.cohort_date === selectedCohortDate.value) ?? null : null
)

const retentionChartEmpty = computed(() => !retSummary.value || retSummary.value.cohort_size === 0)
const ltvChartEmpty = computed(() => !ltvSummary.value || ltvSummary.value.cohort_size === 0)

const retentionChartOption = computed<ECOption | null>(() => {
  const sum = retSummary.value
  if (!sum) return null
  const labels = retHorizons.value.map(d => `D${d}`)
  const series: NonNullable<ECOption['series']> = [
    {
      name: `加权汇总 (${cohortTypeLabel.value})`,
      type: 'line',
      smooth: 0.25,
      symbolSize: 7,
      lineStyle: { width: 2.5, color: '#1d4ed8' },
      itemStyle: { color: '#1d4ed8' },
      areaStyle: { color: 'rgba(29, 78, 216, 0.08)' },
      data: retHorizons.value.map(d => {
        const c = findRetCell(sum, d)
        return c?.matured && c.rate !== null ? c.rate : null
      })
    }
  ]
  if (selectedRetRow.value) {
    series.push({
      name: `分群 ${selectedRetRow.value.cohort_date}`,
      type: 'line',
      smooth: 0.25,
      symbolSize: 6,
      lineStyle: { width: 2, type: 'dashed', color: '#0d9488' },
      itemStyle: { color: '#0d9488' },
      data: retHorizons.value.map(d => {
        const c = findRetCell(selectedRetRow.value, d)
        return c?.matured && c.rate !== null ? c.rate : null
      })
    })
  }
  return {
    tooltip: {
      trigger: 'axis',
      valueFormatter: (v: unknown) => typeof v === 'number' ? `${v.toFixed(2)}%` : '未成熟'
    },
    legend: { top: 0, left: 'center', itemWidth: 14, itemHeight: 8, textStyle: { color: '#475569', fontSize: 11.5 } },
    grid: { left: 14, right: 16, top: 34, bottom: 10, containLabel: true },
    xAxis: {
      type: 'category',
      data: labels,
      axisLine: { lineStyle: { color: '#dce3ee' } },
      axisLabel: { color: '#64748b', fontSize: 11 }
    },
    yAxis: {
      type: 'value',
      max: 100,
      splitLine: { lineStyle: { color: '#eef2f6' } },
      axisLabel: { color: '#64748b', fontSize: 11, formatter: '{value}%' }
    },
    series
  }
})

const ltvChartOption = computed<ECOption | null>(() => {
  const sum = ltvSummary.value
  if (!sum) return null
  const labels = ltvHorizons.value.map(d => `LTV${d}`)
  const series: NonNullable<ECOption['series']> = [
    {
      name: `加权汇总 (${cohortTypeLabel.value})`,
      type: 'line',
      smooth: 0.25,
      symbolSize: 7,
      lineStyle: { width: 2.5, color: '#0f766e' },
      itemStyle: { color: '#0f766e' },
      areaStyle: { color: 'rgba(15, 118, 110, 0.08)' },
      data: ltvHorizons.value.map(d => {
        const c = findLtvCell(sum, d)
        return c?.matured && c.ltv_yuan !== null ? c.ltv_yuan : null
      })
    }
  ]
  if (selectedLtvRow.value) {
    series.push({
      name: `分群 ${selectedLtvRow.value.cohort_date}`,
      type: 'line',
      smooth: 0.25,
      symbolSize: 6,
      lineStyle: { width: 2, type: 'dashed', color: '#d97706' },
      itemStyle: { color: '#d97706' },
      data: ltvHorizons.value.map(d => {
        const c = findLtvCell(selectedLtvRow.value, d)
        return c?.matured && c.ltv_yuan !== null ? c.ltv_yuan : null
      })
    })
  }
  return {
    tooltip: {
      trigger: 'axis',
      valueFormatter: (v: unknown) => typeof v === 'number' ? `¥${v.toFixed(2)}` : '未成熟'
    },
    legend: { top: 0, left: 'center', itemWidth: 14, itemHeight: 8, textStyle: { color: '#475569', fontSize: 11.5 } },
    grid: { left: 14, right: 16, top: 34, bottom: 10, containLabel: true },
    xAxis: {
      type: 'category',
      data: labels,
      axisLine: { lineStyle: { color: '#dce3ee' } },
      axisLabel: { color: '#64748b', fontSize: 11 }
    },
    yAxis: {
      type: 'value',
      splitLine: { lineStyle: { color: '#eef2f6' } },
      axisLabel: { color: '#64748b', fontSize: 11, formatter: '¥{value}' }
    },
    series
  }
})

const maxLtvVal = computed(() => {
  let max = 0
  for (const r of ltvRows.value) {
    for (const c of r.cells) {
      if (c.matured && c.ltv_yuan !== null && c.ltv_yuan > max) max = c.ltv_yuan
    }
  }
  return max > 0 ? max : 1
})

function retentionHeatStyle(cell: RetentionCell): Record<string, string> {
  if (!cell.matured || cell.rate === null || cell.base === 0) return {}
  const ratio = Math.max(0, Math.min(1, cell.rate / 60))
  const alpha = 0.06 + ratio * 0.56
  return {
    backgroundColor: `rgba(29, 78, 216, ${alpha.toFixed(3)})`,
    color: ratio > 0.58 ? '#ffffff' : '#0f172a'
  }
}

function ltvHeatStyle(cell: LTVCell): Record<string, string> {
  if (!cell.matured || cell.ltv_yuan === null || cell.base === 0) return {}
  const ratio = Math.max(0, Math.min(1, cell.ltv_yuan / maxLtvVal.value))
  const alpha = 0.05 + ratio * 0.55
  return {
    backgroundColor: `rgba(15, 118, 110, ${alpha.toFixed(3)})`,
    color: ratio > 0.62 ? '#ffffff' : '#0f172a'
  }
}

function toggleSelectCohort(dateStr: string) {
  selectedCohortDate.value = selectedCohortDate.value === dateStr ? null : dateStr
}

async function loadFilters(targetGameId?: number) {
  const seq = ++filterSeq
  filtersLoading.value = true
  try {
    const res = await api.getFilters({ game_id: targetGameId, env: env.value || undefined })
    if (seq !== filterSeq) return
    games.value = res.games ?? []
    if (res.envs?.length) envs.value = res.envs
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
    const validCh = new Set(channelApps.value.map(c => c.id))
    channelAppIds.value = channelAppIds.value.filter(id => validCh.has(id))
    const validSrv = new Set(servers.value.map(s => s.server_id))
    serverIds.value = serverIds.value.filter(id => validSrv.has(id))
  } catch (err) {
    if (seq === filterSeq) ElMessage.error(analyticsErrorMessage(err, '加载筛选选项失败'))
  } finally {
    if (seq === filterSeq) filtersLoading.value = false
  }
}

async function loadData() {
  if (!gameId.value) return
  const seq = ++reqSeq
  loading.value = true
  try {
    const baseFilter = {
      game_id: gameId.value,
      env: env.value || undefined,
      channel_app_ids: channelAppIds.value,
      server_ids: serverIds.value,
      start_date: dateRange.value[0],
      end_date: dateRange.value[1],
      cohort_type: cohortType.value
    }
    if (isRetention.value) {
      const ret = await api.getRetentionCohort(baseFilter)
      if (seq !== reqSeq) return
      retentionData.value = ret
      if (selectedCohortDate.value && !ret.rows.some(r => r.cohort_date === selectedCohortDate.value)) {
        selectedCohortDate.value = null
      }
    } else {
      const ltv = await api.getLtvCohort(baseFilter)
      if (seq !== reqSeq) return
      ltvData.value = ltv
      if (selectedCohortDate.value && !ltv.rows.some(r => r.cohort_date === selectedCohortDate.value)) {
        selectedCohortDate.value = null
      }
    }
  } catch (err) {
    if (seq === reqSeq) ElMessage.error(analyticsErrorMessage(err, '加载留存与 LTV 数据失败'))
  } finally {
    if (seq === reqSeq) loading.value = false
  }
}

async function handleGameChange(val: number | null) {
  gameId.value = val
  channelAppIds.value = []
  serverIds.value = []
  selectedCohortDate.value = null
  if (val) {
    await loadFilters(val)
    await loadData()
  }
}

async function handleEnvChange(val: string) {
  env.value = val
  serverIds.value = []
  await loadFilters(gameId.value ?? undefined)
  await loadData()
}

function handleCohortTypeChange(val: CohortType) {
  if (cohortType.value === val) return
  cohortType.value = val
  selectedCohortDate.value = null
  void loadData()
}

function handleExportRetention() {
  if (!retSummary.value) return
  const headers = ['分群日期', '口径', '分群人数']
  for (const d of retHorizons.value) {
    headers.push(`D${d}留存率(%)`, `D${d}留存人数`, `D${d}成熟基数`)
  }
  const toRow = (row: RetentionCohortRow) => {
    const arr: Array<string | number | null> = [row.cohort_date, cohortTypeLabel.value, row.cohort_size]
    for (const d of retHorizons.value) {
      const c = findRetCell(row, d)
      if (c?.matured && c.rate !== null) {
        arr.push(c.rate.toFixed(2), c.retained, c.base)
      } else {
        arr.push('', '', '')
      }
    }
    return arr
  }
  const dataRows = [toRow(retSummary.value), ...retRows.value.map(toRow)]
  exportCSV(`留存分析_${cohortType.value}_${dateRange.value[0]}_${dateRange.value[1]}.csv`, headers, dataRows)
}

function handleExportLTV() {
  if (!ltvSummary.value) return
  const headers = ['分群日期', '口径', '分群人数', '付费人数', '付费率(%)', '累计LTV(元)', '累计营收(元)']
  for (const d of ltvHorizons.value) {
    headers.push(`LTV${d}(元)`, `LTV${d}营收(元)`, `LTV${d}成熟基数`)
  }
  const toRow = (row: LTVCohortRow) => {
    const arr: Array<string | number | null> = [
      row.cohort_date,
      cohortTypeLabel.value,
      row.cohort_size,
      row.paying_users,
      row.pay_rate.toFixed(2),
      row.total.matured && row.total.ltv_yuan !== null ? row.total.ltv_yuan.toFixed(2) : '',
      row.total.matured ? (row.total.revenue_cent / 100).toFixed(2) : ''
    ]
    for (const d of ltvHorizons.value) {
      const c = findLtvCell(row, d)
      if (c?.matured && c.ltv_yuan !== null) {
        arr.push(c.ltv_yuan.toFixed(2), (c.revenue_cent / 100).toFixed(2), c.base)
      } else {
        arr.push('', '', '')
      }
    }
    return arr
  }
  const dataRows = [toRow(ltvSummary.value), ...ltvRows.value.map(toRow)]
  exportCSV(`LTV分析_${cohortType.value}_${dateRange.value[0]}_${dateRange.value[1]}.csv`, headers, dataRows)
}

watch(() => props.hostGameId, async newVal => {
  if (!mountedReady || !newVal || newVal === gameId.value) return
  await handleGameChange(newVal)
})

onMounted(async () => {
  await loadFilters(props.hostGameId ?? undefined)
  mountedReady = true
  if (gameId.value) await loadData()
})
</script>

<template>
  <main class="oa-root oa-root--viewport">
    <AnalyticsFilterBar
      mode="date-range"
      :games="games"
      :envs="envs"
      :channel-apps="channelApps"
      :servers="servers"
      :game-id="gameId"
      :env="env"
      :channel-app-ids="channelAppIds"
      :server-ids="serverIds"
      :date-range="dateRange"
      :loading="loading"
      :filters-loading="filtersLoading"
      @update:game-id="handleGameChange"
      @update:env="handleEnvChange"
      @update:channel-app-ids="val => { channelAppIds = val; loadData() }"
      @update:server-ids="val => { serverIds = val; loadData() }"
      @update:date-range="val => { dateRange = val; loadData() }"
      @refresh="loadData"
    >
      <template #actions>
        <div class="oa-seg-tabs oa-seg-tabs--xs" role="tablist" aria-label="分群口径">
          <button
            v-for="opt in cohortOptions"
            :key="opt.value"
            class="oa-seg-btn"
            :class="{ 'is-active': cohortType === opt.value }"
            :title="opt.desc"
            @click="handleCohortTypeChange(opt.value)"
          >
            {{ opt.label }}
          </button>
        </div>
        <div class="oa-seg-tabs oa-seg-tabs--xs" role="tablist" aria-label="视图模式">
          <button class="oa-seg-btn" :class="{ 'is-active': viewMode === 'table' }" @click="viewMode = 'table'">热力矩阵</button>
          <button class="oa-seg-btn" :class="{ 'is-active': viewMode === 'split' }" @click="viewMode = 'split'">分屏</button>
          <button class="oa-seg-btn" :class="{ 'is-active': viewMode === 'chart' }" @click="viewMode = 'chart'">趋势曲线</button>
        </div>
        <el-button size="small" @click="isRetention ? handleExportRetention() : handleExportLTV()">导出 CSV</el-button>
      </template>
    </AnalyticsFilterBar>

    <section class="oa-kpi-strip" v-loading="loading">
      <div v-for="item in kpiItems" :key="item.key" class="oa-kpi-cell">
        <div class="oa-kpi-top">
          <MetricLabel :metric-key="item.key" :label="item.label" />
        </div>
        <div class="oa-kpi-val" :class="{ 'oa-kpi-val--revenue': item.revenue }">
          {{ item.value }}
        </div>
        <div class="oa-kpi-sub oa-num">{{ item.sub }}</div>
      </div>
    </section>

    <section class="oa-stage">
      <div
        v-if="viewMode !== 'table'"
        class="oa-fill-card"
        :class="viewMode === 'split' ? 'oa-split-chart-slot' : ''"
        :style="viewMode === 'chart' ? 'flex: 1 1 0' : ''"
      >
        <div class="oa-compact-head">
          <div style="display: flex; align-items: center; gap: 10px; flex-wrap: wrap">
            <h2>{{ isRetention ? '留存衰减曲线' : '累计 LTV 增长曲线' }}</h2>
            <span class="oa-compact-sub">
              {{ selectedCohortDate ? `已叠加对比分群 ${selectedCohortDate}` : (isRetention ? '点击矩阵任意日期行可叠加对比单日分群' : 'LTV N = D0..D(N-1) 累计营收(元) / 分群规模') }}
            </span>
          </div>
          <el-button v-if="selectedCohortDate" text size="small" @click="selectedCohortDate = null">清除对比</el-button>
        </div>
        <div style="flex: 1 1 0; min-height: 0">
          <AnalyticsChart
            v-if="isRetention"
            key="ret-chart"
            :option="retentionChartOption"
            :loading="loading"
            :empty="retentionChartEmpty"
            empty-text="所选区间暂无分群留存数据"
            height="100%"
          />
          <AnalyticsChart
            v-else
            key="ltv-chart"
            :option="ltvChartOption"
            :loading="loading"
            :empty="ltvChartEmpty"
            empty-text="所选区间暂无分群付费数据"
            height="100%"
          />
        </div>
      </div>

      <div v-if="viewMode !== 'chart'" class="oa-fill-card" style="flex: 1 1 0" v-loading="loading">
        <div class="oa-compact-head">
          <div style="display: flex; align-items: center; gap: 10px; flex-wrap: wrap">
            <h2>{{ isRetention ? '留存热力矩阵' : '累计 LTV 矩阵' }}</h2>
            <span class="oa-compact-sub">点击日期行选中对比 · 悬停单元格查看精确分子/分母 · 未到期显示 —</span>
          </div>
          <div v-if="selectedCohortDate" class="oa-inline-controls">
            <button v-if="viewMode === 'table'" class="oa-btn-link-pill" @click="viewMode = 'split'">
              已选 {{ selectedCohortDate }} · 分屏看曲线
            </button>
            <el-button text size="small" @click="selectedCohortDate = null">清除</el-button>
          </div>
        </div>

        <div class="oa-fill-scroll">
          <table v-if="isRetention" class="oa-matrix">
            <thead>
              <tr>
                <th>分群日期</th>
                <th>分群规模</th>
                <th v-for="d in retHorizons" :key="d">D{{ d }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-if="retSummary" class="oa-summary-row">
                <td>汇总（加权）</td>
                <td>{{ formatInt(retSummary.cohort_size) }}</td>
                <td
                  v-for="cell in retSummary.cells"
                  :key="'sum-r-' + cell.day"
                  :class="{ 'oa-heat-muted': !cell.matured }"
                  :title="cell.matured ? `成熟基数 ${cell.base} / 留存 ${cell.retained}` : '尚未到期'"
                >
                  <template v-if="cell.matured && cell.rate !== null">
                    <span class="oa-heat-val">{{ formatPercent(cell.rate) }}</span>
                    <span class="oa-heat-sub">{{ formatInt(cell.retained) }}/{{ formatInt(cell.base) }}</span>
                  </template>
                  <template v-else>—</template>
                </td>
              </tr>
              <tr
                v-for="row in retRows"
                :key="row.cohort_date"
                class="oa-cohort-row"
                :class="{ 'is-selected': selectedCohortDate === row.cohort_date }"
                @click="toggleSelectCohort(row.cohort_date)"
              >
                <td>{{ row.cohort_date }}</td>
                <td>{{ formatInt(row.cohort_size) }}</td>
                <td
                  v-for="cell in row.cells"
                  :key="row.cohort_date + '-r-' + cell.day"
                  class="oa-heat-cell"
                  :class="{ 'oa-heat-muted': !cell.matured }"
                  :style="retentionHeatStyle(cell)"
                  :title="cell.matured ? `${row.cohort_date} D${cell.day}: ${cell.retained} / ${cell.base}` : '尚未到期'"
                >
                  <template v-if="cell.matured && cell.rate !== null">
                    <span class="oa-heat-val">{{ formatPercent(cell.rate) }}</span>
                    <span class="oa-heat-sub">{{ formatInt(cell.retained) }}</span>
                  </template>
                  <template v-else>—</template>
                </td>
              </tr>
            </tbody>
          </table>

          <table v-else class="oa-matrix">
            <thead>
              <tr>
                <th>分群日期</th>
                <th>分群规模</th>
                <th>付费率</th>
                <th>累计 LTV</th>
                <th v-for="d in ltvHorizons" :key="d">LTV{{ d }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-if="ltvSummary" class="oa-summary-row">
                <td>汇总（加权）</td>
                <td>{{ formatInt(ltvSummary.cohort_size) }}</td>
                <td>{{ formatPercent(ltvSummary.pay_rate) }}</td>
                <td>
                  <template v-if="ltvSummary.total.matured && ltvSummary.total.ltv_yuan !== null">
                    <span class="oa-heat-val">¥{{ formatYuan(ltvSummary.total.ltv_yuan) }}</span>
                    <span class="oa-heat-sub">¥{{ formatYuan(ltvSummary.total.revenue_cent / 100) }}</span>
                  </template>
                  <template v-else>—</template>
                </td>
                <td
                  v-for="cell in ltvSummary.cells"
                  :key="'sum-l-' + cell.day"
                  :class="{ 'oa-heat-muted': !cell.matured }"
                  :title="cell.matured ? `累计 ¥${formatYuan(cell.revenue_cent / 100)} / 成熟基数 ${cell.base}` : '尚未到期'"
                >
                  <template v-if="cell.matured && cell.ltv_yuan !== null">
                    <span class="oa-heat-val">¥{{ formatYuan(cell.ltv_yuan) }}</span>
                    <span class="oa-heat-sub">{{ formatInt(cell.base) }}</span>
                  </template>
                  <template v-else>—</template>
                </td>
              </tr>
              <tr
                v-for="row in ltvRows"
                :key="row.cohort_date"
                class="oa-cohort-row"
                :class="{ 'is-selected': selectedCohortDate === row.cohort_date }"
                @click="toggleSelectCohort(row.cohort_date)"
              >
                <td>{{ row.cohort_date }}</td>
                <td>{{ formatInt(row.cohort_size) }}</td>
                <td>{{ formatPercent(row.pay_rate) }}</td>
                <td :title="`¥${formatYuan(row.total.revenue_cent / 100)} / ${row.total.base}`">
                  <template v-if="row.total.matured && row.total.ltv_yuan !== null">
                    <span class="oa-heat-val">¥{{ formatYuan(row.total.ltv_yuan) }}</span>
                    <span class="oa-heat-sub">{{ formatInt(row.paying_users) }}人</span>
                  </template>
                  <template v-else>—</template>
                </td>
                <td
                  v-for="cell in row.cells"
                  :key="row.cohort_date + '-l-' + cell.day"
                  class="oa-heat-cell"
                  :class="{ 'oa-heat-muted': !cell.matured }"
                  :style="ltvHeatStyle(cell)"
                  :title="cell.matured ? `${row.cohort_date} LTV${cell.day}: ¥${formatYuan(cell.revenue_cent / 100)} / ${cell.base}` : '尚未到期'"
                >
                  <template v-if="cell.matured && cell.ltv_yuan !== null">
                    <span class="oa-heat-val">¥{{ formatYuan(cell.ltv_yuan) }}</span>
                  </template>
                  <template v-else>—</template>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </section>
  </main>
</template>
