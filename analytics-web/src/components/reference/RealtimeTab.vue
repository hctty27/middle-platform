<script setup lang="ts">
import { computed, ref } from 'vue'
import { useReferenceQuery } from './useReferenceQuery'
import { analyticsApi, extractErrorMessage } from '../../api/client'
import type { ECOption } from '../../echarts'
import type { GlobalContextState, RealtimeCompareType } from '../../types/analytics'
import { formatDelta, formatInt, formatYuan, formatYuanFromCent, shanghaiDateString } from '../../utils/format'
import AnalyticsChart from '../AnalyticsChart.vue'

const props = defineProps<{ ctx: GlobalContextState; authenticated: boolean }>()

const date = ref(shanghaiDateString(0))
const compare = ref<RealtimeCompareType>('yesterday')
const { data, loading, error, reload } = useReferenceQuery(
  props,
  () => ({ date: date.value, compare: compare.value }),
  filter => Promise.all([analyticsApi.getRealtimeOverview(filter), analyticsApi.getRealtimeTrend(filter)]),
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

const ccuOption = computed<ECOption | null>(() => {
  const series = trend.value?.ccu_series ?? []
  if (!series.length) return null
  return {
    tooltip: { trigger: 'axis' },
    legend: { top: 4, left: 'center', itemWidth: 14, itemHeight: 8, textStyle: { color: '#475569', fontSize: 11.5 } },
    grid: { left: 16, right: 16, top: 38, bottom: 10, containLabel: true },
    xAxis: { type: 'category', data: series.map(s => s.slot), axisLabel: { color: '#64748b', fontSize: 11 } },
    yAxis: { type: 'value', minInterval: 1, splitLine: { lineStyle: { color: '#f1f5f9' } }, axisLabel: { color: '#64748b', fontSize: 11 } },
    series: [
      { name: `当前 (${date.value})`, type: 'line', smooth: 0.2, showSymbol: false, lineStyle: { width: 2, color: '#1d4ed8' }, areaStyle: { color: 'rgba(29,78,216,0.08)' }, data: series.map(s => s.current) },
      ...(compare.value !== 'none' ? [{ name: `对比 (${trend.value?.compare_date || ''})`, type: 'line' as const, smooth: 0.2, showSymbol: false, lineStyle: { width: 1.5, type: 'dashed' as const, color: '#94a3b8' }, data: series.map(s => s.compare) }] : [])
    ]
  }
})

defineExpose({ reload })
</script>

<template>
  <div class="aw-fill-col">
    <div v-if="error" class="aw-reference-error" role="alert" style="flex-shrink: 0;">{{ error }}</div>
    <div class="aw-toolbar" style="justify-content: space-between; flex-shrink: 0;">
      <div class="aw-toolbar">
        <el-date-picker v-model="date" type="date" size="small" value-format="YYYY-MM-DD" :clearable="false" style="width: 140px;" />
        <el-radio-group v-model="compare" size="small">
          <el-radio-button value="yesterday">对比昨日</el-radio-button>
          <el-radio-button value="7d_ago">上周同期</el-radio-button>
          <el-radio-button value="none">不对比</el-radio-button>
        </el-radio-group>
      </div>
      <span v-if="overview?.latest_online_slot" style="font-size: 12px; color: var(--aw-ink-3);">
        最新在线槽位：{{ overview.latest_online_slot }}
      </span>
    </div>

    <div v-if="overview" class="aw-ledger aw-ledger--5 aw-ledger--compact" style="flex-shrink: 0;">
      <div v-for="k in kpis" :key="k.label" class="aw-ledger-cell">
        <div class="aw-ledger-label">{{ k.label }}</div>
        <div class="aw-ledger-value">{{ k.value }}</div>
        <div class="aw-ledger-meta">
          <span>{{ k.sub }}</span>
          <span v-if="compare !== 'none'" class="aw-delta" :class="`is-${k.delta.tone}`">{{ k.delta.text }}</span>
        </div>
      </div>
    </div>

    <div class="aw-split" style="flex: 1; min-height: 260px;">
      <section class="aw-panel aw-panel--compact aw-panel-fill">
        <div class="aw-panel-head"><div class="aw-panel-title">5 分钟在线 (CCU) 分时趋势</div></div>
        <div class="aw-panel-body" style="flex: 1; min-height: 0; display: flex;">
          <AnalyticsChart :option="ccuOption" height="100%" :loading="loading" :empty="!trend?.ccu_series?.length" />
        </div>
      </section>
      <section class="aw-panel aw-panel--compact aw-panel-fill">
        <div class="aw-panel-head"><div class="aw-panel-title">活跃区服榜 (Top 15)</div></div>
        <div class="aw-panel-body aw-table-fill">
          <el-table :data="overview?.top_servers ?? []" v-loading="loading" size="small" height="100%" style="width: 100%;">
            <el-table-column prop="server_name" label="区服" min-width="130">
              <template #default="{ row }">{{ row.server_name || row.server_id }}</template>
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
