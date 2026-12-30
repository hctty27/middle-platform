<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useReferenceQuery } from './useReferenceQuery'
import { analyticsApi, extractErrorMessage } from '../../api/client'
import { currentUser, effectiveLookbackDays, effectiveMinQueryDate, isDateBeforeMin, shiftDateString } from '../../auth/authStore'
import type { ECOption } from '../../echarts'
import type { GlobalContextState } from '../../types/analytics'
import { serverLabel, serverScopeNote } from '../../utils/filters'
import { formatDelta, formatInt, formatYuan, formatYuanFromCent, shanghaiDateString } from '../../utils/format'
import AnalyticsChart from '../AnalyticsChart.vue'

const props = defineProps<{ ctx: GlobalContextState; authenticated: boolean }>()

type RealtimeMetricMode = 'ccu' | 'revenue' | 'new_reg'

const maxLookbackDays = computed(() => effectiveLookbackDays(currentUser.value))
const minQueryDate = computed(() => effectiveMinQueryDate(shanghaiDateString(0), currentUser.value))
const lookbackHint = computed(() =>
  maxLookbackDays.value && minQueryDate.value
    ? `当前账号仅可查询最近 ${maxLookbackDays.value} 天（${minQueryDate.value} 起）的数据`
    : ''
)
function isDateDisabled(d: Date): boolean {
  return isDateBeforeMin(d, minQueryDate.value)
}
function isPresetAllowed(offsetDays: number): boolean {
  if (!minQueryDate.value) return true
  return shiftDateString(date.value, offsetDays) >= minQueryDate.value
}

const date = ref(shanghaiDateString(0))
const compareDate = ref<string>(shanghaiDateString(-1))
const presetOffset = ref<number | null>(-1)
const metricMode = ref<RealtimeMetricMode>('ccu')

watch([date, minQueryDate], ([newDate, minDate]) => {
  if (minDate && newDate && newDate < minDate) {
    date.value = minDate
    return
  }
  if (presetOffset.value !== null && newDate) {
    const shifted = shiftDateString(newDate, presetOffset.value)
    if (minDate && shifted < minDate) {
      compareDate.value = ''
      presetOffset.value = null
    } else {
      compareDate.value = shifted
    }
    return
  }
  if (minDate && compareDate.value && compareDate.value < minDate) {
    compareDate.value = ''
  }
}, { immediate: true })

function handleCompareDateChange(val: string | null) {
  compareDate.value = val || ''
  presetOffset.value = null
}

function applyComparePreset(offsetDays: number | null) {
  if (offsetDays !== null && !isPresetAllowed(offsetDays)) return
  presetOffset.value = offsetDays
  compareDate.value = offsetDays === null ? '' : shiftDateString(date.value, offsetDays)
}

const compareParam = computed(() => (compareDate.value ? compareDate.value : 'none'))
const hasCompare = computed(() => Boolean(compareDate.value))
const activePreset = computed(() => {
  if (!compareDate.value) return 'none'
  if (compareDate.value === shiftDateString(date.value, -1)) return 'yesterday'
  if (compareDate.value === shiftDateString(date.value, -7)) return '7d_ago'
  return 'custom'
})

const { data, loading, error, reload } = useReferenceQuery(
  props,
  () => ({ date: date.value, compare: compareParam.value }),
  (filter, signal) => Promise.all([analyticsApi.getRealtimeOverview(filter, { signal }), analyticsApi.getRealtimeTrend(filter, { signal })]),
  err => extractErrorMessage(err, '加载实时监控失败')
)
const overview = computed(() => data.value?.[0])
const trend = computed(() => data.value?.[1])

const kpis = computed(() => {
  const t = overview.value?.today
  const d = overview.value?.deltas
  return [
    { label: '当前在线 (CCU)', value: formatInt(t?.ccu), delta: formatDelta(d?.ccu), sub: `PCU ${formatInt(t?.pcu)} · ACU ${formatInt(t?.acu)}` },
    { label: '当日充值 (元)', value: `¥${formatYuanFromCent(t?.revenue_cent)}`, delta: formatDelta(d?.revenue_cent), sub: `${formatInt(t?.paid_orders)} 笔成功订单` },
    { label: '当日新增注册', value: formatInt(t?.new_reg), delta: formatDelta(d?.new_reg), sub: `有效创角 ${formatInt(t?.effective_create)}` },
    { label: '当日活跃 (DAU)', value: formatInt(t?.dau), delta: formatDelta(d?.dau), sub: `人均 ${(t?.avg_online_minutes ?? 0).toFixed(1)}m` },
    { label: '当日付费账号', value: formatInt(t?.paying_users), delta: formatDelta(d?.paying_users), sub: `ARPPU ¥${formatYuan(t?.arppu)} · ARPU ¥${formatYuan(t?.arpu)}` }
  ]
})

const activeSeries = computed(() => {
  if (metricMode.value === 'revenue') return trend.value?.revenue_5m_series ?? []
  if (metricMode.value === 'new_reg') return trend.value?.new_reg_5m_series ?? []
  return trend.value?.ccu_series ?? []
})

const trendChartOption = computed<ECOption | null>(() => {
  const series = activeSeries.value
  if (!series.length) return null
  const isRev = metricMode.value === 'revenue'
  const color = metricMode.value === 'revenue' ? '#0d9488' : metricMode.value === 'new_reg' ? '#d97706' : '#1d4ed8'
  const area = metricMode.value === 'revenue'
    ? 'rgba(13,148,136,0.10)'
    : metricMode.value === 'new_reg'
      ? 'rgba(217,119,6,0.10)'
      : 'rgba(29,78,216,0.08)'
  const toVal = (v: number | null) => (v === null ? null : isRev ? Number((v / 100).toFixed(2)) : v)
  return {
    tooltip: {
      trigger: 'axis',
      valueFormatter: (value: unknown) => {
        if (value === null || value === undefined || value === '') return '—'
        const num = Number(value)
        if (!Number.isFinite(num)) return '—'
        return isRev ? `¥${formatYuan(num)}` : formatInt(num)
      }
    },
    legend: { top: 4, left: 'center', itemWidth: 14, itemHeight: 8, textStyle: { color: '#475569', fontSize: 11.5 } },
    grid: { left: 16, right: 16, top: 38, bottom: 10, containLabel: true },
    xAxis: { type: 'category', data: series.map(s => s.slot), axisLabel: { color: '#64748b', fontSize: 11 } },
    yAxis: {
      type: 'value',
      name: isRev ? '金额(元)' : '人数',
      nameTextStyle: { color: '#64748b', fontSize: 11, align: 'left' },
      minInterval: isRev ? undefined : 1,
      splitLine: { lineStyle: { color: '#f1f5f9' } },
      axisLabel: { color: '#64748b', fontSize: 11 }
    },
    series: [
      {
        name: `当前 (${date.value})`,
        type: 'line',
        smooth: 0.2,
        showSymbol: false,
        lineStyle: { width: 2, color },
        itemStyle: { color },
        areaStyle: { color: area },
        data: series.map(s => toVal(s.current))
      },
      ...(hasCompare.value
        ? [{
            name: `对比 (${trend.value?.compare_date || compareDate.value})`,
            type: 'line' as const,
            smooth: 0.2,
            showSymbol: false,
            lineStyle: { width: 1.5, type: 'dashed' as const, color: '#94a3b8' },
            itemStyle: { color: '#94a3b8' },
            data: series.map(s => toVal(s.compare))
          }]
        : [])
    ]
  }
})

defineExpose({ reload })
</script>

<template>
  <div class="aw-fill-col">
    <div v-if="error" class="aw-reference-error" role="alert" style="flex-shrink: 0;">{{ error }}</div>
    <div class="aw-toolbar" style="justify-content: space-between; flex-shrink: 0;">
      <div class="aw-toolbar" style="gap: 8px;">
        <span style="font-size: 12px; color: var(--aw-ink-3);">基准日期</span>
        <el-date-picker v-model="date" type="date" size="small" value-format="YYYY-MM-DD" :disabled-date="isDateDisabled" :editable="false" :clearable="false" style="width: 136px;" />
        <span style="font-size: 12px; color: var(--aw-ink-3); margin-left: 4px;">对比日期</span>
        <el-date-picker
          :model-value="compareDate"
          type="date"
          size="small"
          value-format="YYYY-MM-DD"
          :disabled-date="isDateDisabled"
          :editable="false"
          clearable
          placeholder="不对比"
          style="width: 136px;"
          @update:model-value="handleCompareDateChange"
        />
        <span v-if="lookbackHint" style="font-size: 11.5px; color: var(--aw-warn);" :title="lookbackHint">
          仅查近 {{ maxLookbackDays }} 天
        </span>
        <el-button-group size="small">
          <el-button :type="activePreset === 'yesterday' ? 'primary' : 'default'" :disabled="!isPresetAllowed(-1)" plain @click="applyComparePreset(-1)">昨日</el-button>
          <el-button :type="activePreset === '7d_ago' ? 'primary' : 'default'" :disabled="!isPresetAllowed(-7)" plain @click="applyComparePreset(-7)">上周同期</el-button>
          <el-button :type="activePreset === 'none' ? 'primary' : 'default'" plain @click="applyComparePreset(null)">不对比</el-button>
        </el-button-group>
      </div>
      <div class="aw-toolbar" style="gap: 10px;">
        <span v-if="overview?.compare_restricted_note" style="font-size: 12px; color: var(--aw-warn);">
          {{ overview.compare_restricted_note }}
        </span>
        <span v-if="overview?.latest_online_slot" style="font-size: 12px; color: var(--aw-ink-3);">
          最新在线槽位：{{ overview.latest_online_slot }}
        </span>
      </div>
    </div>

    <div v-if="overview" class="aw-ledger aw-ledger--5 aw-ledger--compact" style="flex-shrink: 0;">
      <div v-for="k in kpis" :key="k.label" class="aw-ledger-cell">
        <div class="aw-ledger-label">{{ k.label }}</div>
        <div class="aw-ledger-value">{{ k.value }}</div>
        <div class="aw-ledger-meta">
          <span>{{ k.sub }}</span>
          <span v-if="hasCompare" class="aw-delta" :class="`is-${k.delta.tone}`">{{ k.delta.text }}</span>
        </div>
      </div>
    </div>

    <div class="aw-split" style="flex: 1; min-height: 260px;">
      <section class="aw-panel aw-panel--compact aw-panel-fill">
        <div class="aw-panel-head" style="flex-wrap: wrap;">
          <div class="aw-tabs">
            <button type="button" class="aw-tab-btn" :class="{ 'is-active': metricMode === 'ccu' }" @click="metricMode = 'ccu'">五分钟在线</button>
            <button type="button" class="aw-tab-btn" :class="{ 'is-active': metricMode === 'revenue' }" @click="metricMode = 'revenue'">五分钟充值</button>
            <button type="button" class="aw-tab-btn" :class="{ 'is-active': metricMode === 'new_reg' }" @click="metricMode = 'new_reg'">五分钟注册</button>
          </div>
          <span style="font-size: 11.5px; color: var(--aw-ink-3);">
            {{ metricMode === 'revenue' ? '每 5 分钟实付金额（元）' : metricMode === 'new_reg' ? '每 5 分钟新增注册账号数' : '所选区服每 5 分钟同时在线（CCU）' }}
          </span>
        </div>
        <div class="aw-panel-body" style="flex: 1; min-height: 0; display: flex;">
          <AnalyticsChart :option="trendChartOption" height="100%" :loading="loading" :empty="!activeSeries.length" />
        </div>
      </section>
      <section class="aw-panel aw-panel--compact aw-panel-fill">
        <div class="aw-panel-head" style="flex-wrap: wrap;">
          <div class="aw-panel-title">活跃区服榜 (Top 15)</div>
          <span class="aw-panel-sub">{{ serverScopeNote }}</span>
        </div>
        <div class="aw-panel-body aw-table-fill">
          <el-table :data="overview?.top_servers ?? []" row-key="server_key" v-loading="loading" size="small" height="100%" style="width: 100%;">
            <el-table-column label="区服" min-width="185">
              <template #default="{ row }">{{ serverLabel(row) }}</template>
            </el-table-column>
            <el-table-column prop="ccu" label="在线" align="right" width="76"><template #default="{ row }"><span class="aw-num">{{ formatInt(row.ccu) }}</span></template></el-table-column>
            <el-table-column prop="pcu" label="峰值" align="right" width="76"><template #default="{ row }"><span class="aw-num">{{ formatInt(row.pcu) }}</span></template></el-table-column>
            <el-table-column prop="revenue_cent" label="当日充值" align="right" width="102"><template #default="{ row }"><span class="aw-num">¥{{ formatYuanFromCent(row.revenue_cent) }}</span></template></el-table-column>
          </el-table>
        </div>
      </section>
    </div>
  </div>
</template>
