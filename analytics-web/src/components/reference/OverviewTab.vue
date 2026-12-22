<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { analyticsApi, extractErrorMessage } from '../../api/client'
import type { ECOption } from '../../echarts'
import type {
  GlobalContextState,
  OverviewDailyPayload,
  OverviewRow,
  OverviewSummaryPayload
} from '../../types/analytics'
import { formatDelta, formatInt, formatPercent, formatYuan, formatYuanFromCent, saveBlob } from '../../utils/format'
import AnalyticsChart from '../AnalyticsChart.vue'

const props = defineProps<{
  ctx: GlobalContextState
  authenticated: boolean
}>()

const loading = ref(false)
const exporting = ref(false)
const summaryData = ref<OverviewSummaryPayload | null>(null)
const dailyData = ref<OverviewDailyPayload | null>(null)
let seq = 0

const rows = computed<OverviewRow[]>(() => dailyData.value?.rows ?? [])
const summaryRow = computed<OverviewRow | null>(() => dailyData.value?.summary ?? summaryData.value?.current ?? null)

const kpiCards = computed(() => {
  const c = summaryData.value?.current
  const d = summaryData.value?.deltas
  return [
    { label: '周期总充值 (元)', value: `¥${formatYuanFromCent(c?.revenue_cent)}`, delta: formatDelta(d?.revenue_cent), sub: `${formatInt(c?.paid_orders)} 笔成功订单` },
    { label: '新增注册账号', value: formatInt(c?.new_reg), delta: formatDelta(d?.new_reg), sub: `DAU ${formatInt(c?.dau)} · PCU ${formatInt(c?.pcu)}` },
    { label: '新用户付费率', value: formatPercent(c?.new_reg_pay_rate), delta: formatDelta(d?.new_reg_pay_rate), sub: `新户付费 ${formatInt(c?.new_reg_paying_users)} 人` },
    { label: '新用户 ARPU (元)', value: `¥${formatYuan(c?.new_reg_arpu)}`, delta: formatDelta(d?.new_reg_arpu), sub: `新户充值 ¥${formatYuanFromCent(c?.new_reg_revenue_cent)}` },
    { label: '新用户 ARPPU (元)', value: `¥${formatYuan(c?.new_reg_arppu)}`, delta: formatDelta(d?.new_reg_arppu), sub: `大盘 ARPPU ¥${formatYuan(c?.arppu)}` },
    { label: '10 分钟留存率', value: formatPercent(c?.ret_10m_rate), delta: formatDelta(d?.ret_10m_rate), sub: `达标 ${formatInt(c?.ret_10m_users)} 人` },
    { label: '30 分钟留存率', value: formatPercent(c?.ret_30m_rate), delta: formatDelta(d?.ret_30m_rate), sub: `达标 ${formatInt(c?.ret_30m_users)} 人` }
  ]
})

const tableRows = computed<OverviewRow[]>(() => {
  if (!summaryRow.value) return rows.value
  return [{ ...summaryRow.value, stat_date: '汇总(精确去重)' }, ...rows.value]
})

const chartOption = computed<ECOption | null>(() => {
  if (!rows.value.length) return null
  return {
    tooltip: { trigger: 'axis' },
    legend: { top: 4, left: 'center', type: 'scroll', itemWidth: 14, itemHeight: 8, textStyle: { color: '#475569', fontSize: 11.5 } },
    grid: { left: 16, right: 16, top: 44, bottom: 10, containLabel: true },
    xAxis: {
      type: 'category',
      data: rows.value.map(r => r.stat_date.slice(5)),
      axisLine: { lineStyle: { color: '#e2e8f0' } },
      axisLabel: { color: '#64748b', fontSize: 11 }
    },
    yAxis: [
      {
        type: 'value',
        name: '金额(元)',
        nameGap: 10,
        nameTextStyle: { color: '#64748b', fontSize: 11, align: 'left' },
        splitLine: { lineStyle: { color: '#f1f5f9' } },
        axisLabel: { color: '#64748b', fontSize: 11 }
      },
      {
        type: 'value',
        name: '留存/付费率(%)',
        nameGap: 10,
        nameTextStyle: { color: '#64748b', fontSize: 11, align: 'right' },
        splitLine: { show: false },
        axisLabel: { color: '#64748b', fontSize: 11, formatter: '{value}%' }
      }
    ],
    series: [
      {
        name: '总充值(元)',
        type: 'bar',
        barMaxWidth: 20,
        itemStyle: { color: 'rgba(29, 78, 216, 0.25)', borderColor: '#1d4ed8', borderWidth: 1, borderRadius: [3, 3, 0, 0] },
        data: rows.value.map(r => Number((r.revenue_cent / 100).toFixed(2)))
      },
      {
        name: '新用户付费率(%)',
        type: 'line',
        yAxisIndex: 1,
        smooth: 0.2,
        symbolSize: 5,
        lineStyle: { width: 2, color: '#0d9488' },
        itemStyle: { color: '#0d9488' },
        data: rows.value.map(r => r.new_reg_pay_rate)
      },
      {
        name: '10m留存(%)',
        type: 'line',
        yAxisIndex: 1,
        smooth: 0.2,
        symbolSize: 5,
        lineStyle: { width: 1.8, color: '#1d4ed8' },
        itemStyle: { color: '#1d4ed8' },
        data: rows.value.map(r => r.ret_10m_rate)
      },
      {
        name: '30m留存(%)',
        type: 'line',
        yAxisIndex: 1,
        smooth: 0.2,
        symbolSize: 5,
        lineStyle: { width: 1.8, type: 'dashed', color: '#d97706' },
        itemStyle: { color: '#d97706' },
        data: rows.value.map(r => r.ret_30m_rate)
      }
    ]
  }
})

async function load() {
  if (!props.authenticated || !props.ctx.gameId) return
  const curSeq = ++seq
  loading.value = true
  try {
    const filter = {
      game_id: props.ctx.gameId,
      env: props.ctx.env || undefined,
      channel_app_ids: props.ctx.channelAppIds,
      server_ids: props.ctx.serverIds,
      start_date: props.ctx.dateRange[0],
      end_date: props.ctx.dateRange[1]
    }
    const [sum, daily] = await Promise.all([
      analyticsApi.getOverviewSummary(filter),
      analyticsApi.getOverviewDaily(filter)
    ])
    if (curSeq !== seq) return
    summaryData.value = sum
    dailyData.value = daily
  } catch (err) {
    if (curSeq !== seq) return
    ElMessage.error(extractErrorMessage(err, '加载核心大盘失败'))
  } finally {
    if (curSeq === seq) loading.value = false
  }
}

async function handleExport() {
  if (!props.ctx.gameId) return
  exporting.value = true
  try {
    const res = await analyticsApi.downloadExportCSV({
      game_id: props.ctx.gameId,
      env: props.ctx.env || undefined,
      channel_app_ids: props.ctx.channelAppIds,
      server_ids: props.ctx.serverIds,
      report: 'overview_daily',
      start_date: props.ctx.dateRange[0],
      end_date: props.ctx.dateRange[1]
    })
    saveBlob(res.blob, res.filename)
    ElMessage.success(`已导出 ${res.filename}`)
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '导出核心大盘失败'))
  } finally {
    exporting.value = false
  }
}

watch(
  () => [props.authenticated, props.ctx.gameId, props.ctx.env, props.ctx.channelAppIds.join(','), props.ctx.serverIds.join(','), props.ctx.dateRange[0], props.ctx.dateRange[1]],
  () => { void load() },
  { immediate: true }
)

defineExpose({ reload: load })
</script>

<template>
  <div style="display: flex; flex-direction: column; gap: 12px;">
    <div class="aw-ledger">
      <div v-for="card in kpiCards" :key="card.label" class="aw-ledger-cell">
        <div class="aw-ledger-label">{{ card.label }}</div>
        <div class="aw-ledger-value">{{ card.value }}</div>
        <div class="aw-ledger-meta">
          <span>{{ card.sub }}</span>
          <span class="aw-delta" :class="`is-${card.delta.tone}`">{{ card.delta.text }}</span>
        </div>
      </div>
    </div>

    <section class="aw-panel">
      <div class="aw-panel-head">
        <div>
          <div class="aw-panel-title">营收与新用户质量趋势</div>
          <div class="aw-panel-sub">10m / 30m 留存按创角当日累计在线时长 ≥ 600s / 1800s 计算</div>
        </div>
        <el-button size="small" :loading="exporting" @click="handleExport">导出 CSV</el-button>
      </div>
      <div class="aw-panel-body">
        <AnalyticsChart :option="chartOption" height="250px" :loading="loading" :empty="!rows.length" />
      </div>
    </section>

    <section class="aw-panel">
      <div class="aw-panel-head">
        <div class="aw-panel-title">核心大盘每日明细（首行置顶精确去重汇总）</div>
        <div class="aw-panel-sub">{{ summaryData?.prev_start_date ? `环比周期：${summaryData.prev_start_date} ~ ${summaryData.prev_end_date}` : '' }}</div>
      </div>
      <div class="aw-panel-body" style="padding: 0;">
        <el-table :data="tableRows" v-loading="loading" size="small" border style="width: 100%;" max-height="420">
          <el-table-column prop="stat_date" label="日期" width="128" fixed="left" />
          <el-table-column prop="dau" label="DAU" align="right" min-width="82">
            <template #default="{ row }"><span class="aw-num">{{ formatInt(row.dau) }}</span></template>
          </el-table-column>
          <el-table-column prop="new_reg" label="新增注册" align="right" min-width="88">
            <template #default="{ row }"><span class="aw-num">{{ formatInt(row.new_reg) }}</span></template>
          </el-table-column>
          <el-table-column prop="ret_10m_rate" label="10m留存" align="right" min-width="88">
            <template #default="{ row }"><span class="aw-num">{{ formatPercent(row.ret_10m_rate) }}</span></template>
          </el-table-column>
          <el-table-column prop="ret_30m_rate" label="30m留存" align="right" min-width="88">
            <template #default="{ row }"><span class="aw-num">{{ formatPercent(row.ret_30m_rate) }}</span></template>
          </el-table-column>
          <el-table-column prop="new_reg_pay_rate" label="新户付费率" align="right" min-width="96">
            <template #default="{ row }"><span class="aw-num">{{ formatPercent(row.new_reg_pay_rate) }}</span></template>
          </el-table-column>
          <el-table-column prop="new_reg_arpu" label="新户ARPU" align="right" min-width="94">
            <template #default="{ row }"><span class="aw-num">¥{{ formatYuan(row.new_reg_arpu) }}</span></template>
          </el-table-column>
          <el-table-column prop="new_reg_arppu" label="新户ARPPU" align="right" min-width="98">
            <template #default="{ row }"><span class="aw-num">¥{{ formatYuan(row.new_reg_arppu) }}</span></template>
          </el-table-column>
          <el-table-column prop="revenue_cent" label="总充值(元)" align="right" min-width="106">
            <template #default="{ row }"><span class="aw-num">¥{{ formatYuanFromCent(row.revenue_cent) }}</span></template>
          </el-table-column>
          <el-table-column prop="pay_rate" label="活跃付费率" align="right" min-width="94">
            <template #default="{ row }"><span class="aw-num">{{ formatPercent(row.pay_rate) }}</span></template>
          </el-table-column>
          <el-table-column prop="arpu" label="ARPU" align="right" min-width="86">
            <template #default="{ row }"><span class="aw-num">¥{{ formatYuan(row.arpu) }}</span></template>
          </el-table-column>
          <el-table-column prop="arppu" label="ARPPU" align="right" min-width="88">
            <template #default="{ row }"><span class="aw-num">¥{{ formatYuan(row.arppu) }}</span></template>
          </el-table-column>
        </el-table>
      </div>
    </section>
  </div>
</template>
