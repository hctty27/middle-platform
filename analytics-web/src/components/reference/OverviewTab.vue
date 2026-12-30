<script setup lang="ts">
import { datedFilter, serverScopeNote } from '../../utils/filters'
import { can } from '../../auth/authStore'
import { computed, ref } from 'vue'
import { useReferenceQuery } from './useReferenceQuery'
import { ElMessage } from 'element-plus'
import { analyticsApi, extractErrorMessage } from '../../api/client'
import type { ECOption } from '../../echarts'
import type { EntityType, GlobalContextState, OverviewRow } from '../../types/analytics'
import { formatDelta, formatInt, formatPercent, formatYuan, formatYuanFromCent, saveBlob } from '../../utils/format'
import AnalyticsChart from '../AnalyticsChart.vue'

const props = defineProps<{
  ctx: GlobalContextState
  authenticated: boolean
}>()

const entityType = ref<EntityType>('open_id')
const exporting = ref(false)
const { data, loading, error, reload } = useReferenceQuery(
  props,
  () => ({ entity_type: entityType.value }),
  (filter, signal) => Promise.all([
    analyticsApi.getOverviewSummary(filter, { signal }),
    analyticsApi.getOverviewDaily({ ...filter, include_summary: false }, { signal })
  ]),
  err => extractErrorMessage(err, '加载核心大盘失败')
)
const summaryData = computed(() => data.value?.[0])
const dailyData = computed(() => data.value?.[1])

const isRoleMode = computed(() => entityType.value === 'role_id')
const entityName = computed(() => (isRoleMode.value ? '角色' : '账号'))

const rows = computed<OverviewRow[]>(() => dailyData.value?.rows ?? [])
const summaryRow = computed<OverviewRow | null>(() =>
  summaryData.value?.current ?? (dailyData.value?.summary?.stat_date ? dailyData.value.summary : null)
)

const kpiCards = computed(() => {
  const c = summaryData.value?.current
  const d = summaryData.value?.deltas
  const newRegShare = c && c.revenue_cent > 0 ? (c.new_reg_revenue_cent * 100) / c.revenue_cent : 0
  return [
    {
      label: '周期总充值 (元)',
      value: `¥${formatYuanFromCent(c?.revenue_cent)}`,
      delta: formatDelta(d?.revenue_cent),
      sub: `${formatInt(c?.paid_orders)} 笔订单 · 付费${entityName.value} ${formatInt(c?.paying_users)}`
    },
    {
      label: `新用户首日充值 (元)`,
      value: `¥${formatYuanFromCent(c?.new_reg_revenue_cent)}`,
      delta: formatDelta(d?.new_reg_revenue_cent),
      sub: `新户付费 ${formatInt(c?.new_reg_paying_users)} · 占总充 ${formatPercent(newRegShare)}`
    },
    {
      label: isRoleMode.value ? '新增角色数' : '新增注册账号',
      value: formatInt(c?.new_reg),
      delta: formatDelta(d?.new_reg),
      sub: isRoleMode.value
        ? `活跃角色 ${formatInt(c?.dau)} · PCU ${formatInt(c?.pcu)}`
        : `DAU ${formatInt(c?.dau)} · 新增角色 ${formatInt(c?.new_roles)}`
    },
    {
      label: '新用户付费率',
      value: formatPercent(c?.new_reg_pay_rate),
      delta: formatDelta(d?.new_reg_pay_rate),
      sub: `大盘付费率 ${formatPercent(c?.pay_rate)}`
    },
    {
      label: '新用户 ARPU (元)',
      value: `¥${formatYuan(c?.new_reg_arpu)}`,
      delta: formatDelta(d?.new_reg_arpu),
      sub: `大盘 ARPU ¥${formatYuan(c?.arpu)}`
    },
    {
      label: '新用户 ARPPU (元)',
      value: `¥${formatYuan(c?.new_reg_arppu)}`,
      delta: formatDelta(d?.new_reg_arppu),
      sub: `大盘 ARPPU ¥${formatYuan(c?.arppu)}`
    },
    {
      label: '10 分钟留存率',
      value: formatPercent(c?.ret_10m_rate),
      delta: formatDelta(d?.ret_10m_rate),
      sub: `达标 ${formatInt(c?.ret_10m_users)} ${entityName.value}`
    },
    {
      label: '30 分钟留存率',
      value: formatPercent(c?.ret_30m_rate),
      delta: formatDelta(d?.ret_30m_rate),
      sub: `达标 ${formatInt(c?.ret_30m_users)} ${entityName.value}`
    }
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
    grid: { left: 14, right: 14, top: 32, bottom: 6, containLabel: true },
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
        barMaxWidth: 18,
        itemStyle: { color: 'rgba(29, 78, 216, 0.22)', borderColor: '#1d4ed8', borderWidth: 1, borderRadius: [3, 3, 0, 0] },
        data: rows.value.map(r => Number((r.revenue_cent / 100).toFixed(2)))
      },
      {
        name: '新户首日充值(元)',
        type: 'bar',
        barMaxWidth: 18,
        itemStyle: { color: 'rgba(13, 148, 136, 0.32)', borderColor: '#0d9488', borderWidth: 1, borderRadius: [3, 3, 0, 0] },
        data: rows.value.map(r => Number((r.new_reg_revenue_cent / 100).toFixed(2)))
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

async function handleExport() {
  if (!props.ctx.gameId) return
  exporting.value = true
  try {
    const res = await analyticsApi.downloadExportCSV({
      ...datedFilter(props.ctx),
      report: 'overview_daily',
      entity_type: entityType.value
    })
    saveBlob(res.blob, res.filename)
    ElMessage.success(`已导出 ${res.filename}`)
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '导出核心大盘失败'))
  } finally {
    exporting.value = false
  }
}

defineExpose({ reload })
</script>

<template>
  <div class="aw-fill-col">
    <div v-if="error" class="aw-reference-error" role="alert" style="flex-shrink: 0;">{{ error }}</div>

    <div class="aw-toolbar" style="justify-content: space-between; flex-shrink: 0;">
      <div class="aw-toolbar" style="gap: 10px;">
        <el-radio-group v-model="entityType" size="small">
          <el-radio-button value="open_id">按账号 (open_id)</el-radio-button>
          <el-radio-button value="role_id">按角色 (role_id)</el-radio-button>
        </el-radio-group>
        <span style="font-size: 12px; color: var(--aw-ink-3);">
          {{ isRoleMode
            ? '当前按角色维度统计 · 新户充值与 ARPU 统一按角色创角当日（D0）支付口径'
            : '当前默认按账号注册维度统计（与留存/LTV一致）· 明细表同步展示新增角色便于对照' }}
        </span>
      </div>
      <el-button v-if="can('report.export')" size="small" :loading="exporting" @click="handleExport">导出 CSV</el-button>
    </div>

    <div v-if="summaryData" class="aw-ledger aw-ledger--4 aw-ledger--compact" style="flex-shrink: 0;">
      <div v-for="card in kpiCards" :key="card.label" class="aw-ledger-cell">
        <div class="aw-ledger-label">{{ card.label }}</div>
        <div class="aw-ledger-value">{{ card.value }}</div>
        <div class="aw-ledger-meta">
          <span>{{ card.sub }}</span>
          <span v-if="!summaryData?.compare_restricted_note" class="aw-delta" :class="`is-${card.delta.tone}`">{{ card.delta.text }}</span>
        </div>
      </div>
    </div>

    <section class="aw-panel aw-panel--compact" style="flex-shrink: 0;">
      <div class="aw-panel-head" style="flex-wrap: wrap;">
        <div class="aw-toolbar" style="gap: 10px;">
          <span class="aw-panel-title">营收与新用户质量趋势</span>
          <span class="aw-panel-sub" style="margin-top: 0;">10m / 30m 留存按创角当日累计在线 ≥ 600s / 1800s</span>
        </div>
      </div>
      <div class="aw-panel-body">
        <AnalyticsChart
          :option="chartOption"
          height="175px"
          :loading="loading"
          :empty="!rows.length"
        />
      </div>
    </section>

    <section
      class="aw-panel aw-panel--compact"
      style="flex: 1; min-height: 220px; display: flex; flex-direction: column;"
    >
      <div class="aw-panel-head" style="flex-wrap: wrap;">
        <div class="aw-toolbar" style="gap: 10px;">
          <span class="aw-panel-title">核心大盘每日明细（首行置顶精确去重汇总）</span>
          <span v-if="ctx.channelAppIds.length" class="aw-panel-sub">{{ serverScopeNote }}</span>
          <span v-if="summaryData?.prev_start_date" class="aw-panel-sub" style="margin-top: 0;">
            环比周期：{{ summaryData.prev_start_date }} ~ {{ summaryData.prev_end_date }}
          </span>
          <span v-else-if="summaryData?.compare_restricted_note" class="aw-panel-sub" style="margin-top: 0; color: var(--aw-warn);">
            {{ summaryData.compare_restricted_note }}
          </span>
        </div>
      </div>
      <div class="aw-panel-body" style="flex: 1; min-height: 0; padding: 0; overflow: hidden;">
        <el-table
          :data="tableRows"
          :row-class-name="({ rowIndex }: { rowIndex: number }) => (rowIndex === 0 ? 'aw-row-summary' : '')"
          v-loading="loading"
          size="small"
          border
          height="100%"
          style="width: 100%;"
        >
          <el-table-column prop="stat_date" label="日期" width="128" fixed="left" />
          <el-table-column prop="dau" :label="isRoleMode ? '总活跃角色' : '总活跃(DAU)'" align="right" min-width="96">
            <template #default="{ row }"><span class="aw-num">{{ formatInt(row.dau) }}</span></template>
          </el-table-column>
          <el-table-column prop="new_reg" :label="isRoleMode ? '新增角色' : '新增注册'" align="right" min-width="88">
            <template #default="{ row }"><span class="aw-num">{{ formatInt(row.new_reg) }}</span></template>
          </el-table-column>
          <el-table-column prop="old_active" label="去新活跃" align="right" min-width="88">
            <template #default="{ row }"><span class="aw-num">{{ formatInt(row.old_active) }}</span></template>
          </el-table-column>
          <el-table-column v-if="!isRoleMode" prop="new_roles" label="新增角色" align="right" min-width="86">
            <template #default="{ row }"><span class="aw-num">{{ formatInt(row.new_roles) }}</span></template>
          </el-table-column>
          <el-table-column prop="new_reg_revenue_cent" label="新户充值(元)" align="right" min-width="106">
            <template #default="{ row }"><span class="aw-num">¥{{ formatYuanFromCent(row.new_reg_revenue_cent) }}</span></template>
          </el-table-column>
          <el-table-column prop="old_revenue_cent" label="去新付费(元)" align="right" min-width="106">
            <template #default="{ row }"><span class="aw-num">¥{{ formatYuanFromCent(row.old_revenue_cent) }}</span></template>
          </el-table-column>
          <el-table-column prop="new_reg_paying_users" :label="isRoleMode ? '新户付费角色' : '新户付费人数'" align="right" min-width="102">
            <template #default="{ row }"><span class="aw-num">{{ formatInt(row.new_reg_paying_users) }}</span></template>
          </el-table-column>
          <el-table-column prop="new_reg_pay_rate" label="新户付费率" align="right" min-width="94">
            <template #default="{ row }"><span class="aw-num">{{ formatPercent(row.new_reg_pay_rate) }}</span></template>
          </el-table-column>
          <el-table-column prop="new_reg_arpu" label="新户ARPU" align="right" min-width="92">
            <template #default="{ row }"><span class="aw-num">¥{{ formatYuan(row.new_reg_arpu) }}</span></template>
          </el-table-column>
          <el-table-column prop="new_reg_arppu" label="新户ARPPU" align="right" min-width="96">
            <template #default="{ row }"><span class="aw-num">¥{{ formatYuan(row.new_reg_arppu) }}</span></template>
          </el-table-column>
          <el-table-column prop="ret_10m_rate" label="10m留存" align="right" min-width="86">
            <template #default="{ row }"><span class="aw-num">{{ formatPercent(row.ret_10m_rate) }}</span></template>
          </el-table-column>
          <el-table-column prop="ret_30m_rate" label="30m留存" align="right" min-width="86">
            <template #default="{ row }"><span class="aw-num">{{ formatPercent(row.ret_30m_rate) }}</span></template>
          </el-table-column>
          <el-table-column prop="revenue_cent" label="总充值(元)" align="right" min-width="106">
            <template #default="{ row }"><span class="aw-num">¥{{ formatYuanFromCent(row.revenue_cent) }}</span></template>
          </el-table-column>
          <el-table-column prop="paying_users" :label="isRoleMode ? '总付费角色' : '总付费人数'" align="right" min-width="92">
            <template #default="{ row }"><span class="aw-num">{{ formatInt(row.paying_users) }}</span></template>
          </el-table-column>
          <el-table-column prop="pay_rate" label="活跃付费率" align="right" min-width="92">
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
