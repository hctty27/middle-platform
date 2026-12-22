<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { analyticsErrorMessage } from '../api/client'
import { useAnalyticsApi } from '../composables/useAnalyticsContext'
import type { ECOption } from '../echarts'
import type {
  ChannelAppOption,
  ChannelRevenuePayload,
  ChannelRevenueRow,
  EnvOption,
  GameOption,
  MonthlyChannelRow,
  MonthlyRevenuePayload,
  MonthlyTotalRow,
  PayTierMode,
  PayTiersPayload,
  ServerOption
} from '../types/analytics'
import {
  exportCSV,
  formatInt,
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
const dateRange = ref<[string, string]>([shanghaiDateString(-13), shanghaiDateString(0)])

const activeTab = ref<'channels' | 'tiers' | 'monthly'>('channels')
const tierMode = ref<PayTierMode>('order')
const monthWindow = ref<3 | 6 | 12>(6)
const monthlyView = ref<'detail' | 'summary'>('detail')
const tierChartTab = ref<'bar' | 'pie'>('bar')

const filtersLoading = ref(false)
const loading = ref(false)
const channelData = ref<ChannelRevenuePayload | null>(null)
const tierData = ref<PayTiersPayload | null>(null)
const monthlyData = ref<MonthlyRevenuePayload | null>(null)

let filterSeq = 0
let reqSeq = 0
let tierReqSeq = 0
let monthlyReqSeq = 0
let mountedReady = false

const channelRows = computed<ChannelRevenueRow[]>(() => channelData.value?.rows ?? [])
const channelSummary = computed<ChannelRevenueRow | null>(() => channelData.value?.summary ?? null)
const tierRows = computed(() => tierData.value?.rows ?? [])
const tierSummary = computed(() => tierData.value?.summary ?? null)
const monthlyTotals = computed<MonthlyTotalRow[]>(() => monthlyData.value?.monthly_totals ?? [])
const monthlyDetailRows = computed<MonthlyChannelRow[]>(() => monthlyData.value?.rows ?? [])

const kpiItems = computed(() => {
  if (activeTab.value === 'monthly') {
    const totals = monthlyTotals.value
    const sumRevenueCent = totals.reduce((acc, m) => acc + (m.revenue_cent || 0), 0)
    const sumOrders = totals.reduce((acc, m) => acc + (m.paid_orders || 0), 0)
    const sumNewReg = totals.reduce((acc, m) => acc + (m.new_reg || 0), 0)
    const latest = totals.length > 0 ? totals[totals.length - 1] : null
    const rangeSub = monthlyData.value ? `${monthlyData.value.start_month} ~ ${monthlyData.value.end_month}` : `近 ${monthWindow.value} 个自然月`
    return [
      {
        key: 'revenue_cent',
        label: `近 ${monthWindow.value} 月总充值 (元)`,
        value: `¥${formatYuanFromCent(sumRevenueCent)}`,
        sub: rangeSub,
        revenue: true
      },
      {
        key: 'paid_orders',
        label: `近 ${monthWindow.value} 月成功订单`,
        value: formatInt(sumOrders),
        sub: `共 ${totals.length} 个自然月`,
        revenue: false
      },
      {
        key: 'new_reg',
        label: `近 ${monthWindow.value} 月新增注册`,
        value: formatInt(sumNewReg),
        sub: `最新月新注 ${formatInt(latest?.new_reg)}`,
        revenue: false
      },
      {
        key: 'dau',
        label: `最新月活跃 (${latest?.month ?? '—'})`,
        value: formatInt(latest?.dau),
        sub: `付费账号 ${formatInt(latest?.paying_users)} · 付费率 ${formatPercent(latest?.pay_rate)}`,
        revenue: false
      },
      {
        key: 'arppu',
        label: `最新月 ARPPU (${latest?.month ?? '—'})`,
        value: `¥${formatYuan(latest?.arppu)}`,
        sub: `ARPU ¥${formatYuan(latest?.arpu)}`,
        revenue: true
      }
    ]
  }
  const s = channelSummary.value
  return [
    {
      key: 'revenue_cent',
      label: '周期总充值 (元)',
      value: `¥${formatYuanFromCent(s?.revenue_cent)}`,
      sub: `${dateRange.value[0]} ~ ${dateRange.value[1]}`,
      revenue: true
    },
    {
      key: 'paid_orders',
      label: '成功付费订单',
      value: formatInt(s?.paid_orders),
      sub: `均单 ¥${formatYuan(tierSummary.value?.avg_order_yuan)}`,
      revenue: false
    },
    {
      key: 'paying_users',
      label: '付费账号数 (去重)',
      value: formatInt(s?.paying_users),
      sub: `首付账号 ${formatInt(s?.new_paying_users)}`,
      revenue: false
    },
    {
      key: 'pay_rate',
      label: '整体活跃付费率',
      value: formatPercent(s?.pay_rate),
      sub: `活跃 ${formatInt(s?.dau)} · 新注付费率 ${formatPercent(s?.new_reg_pay_rate)}`,
      revenue: false
    },
    {
      key: 'arppu',
      label: '整体 ARPPU (元)',
      value: `¥${formatYuan(s?.arppu)}`,
      sub: `ARPU ¥${formatYuan(s?.arpu)}`,
      revenue: true
    }
  ]
})

// 1. 渠道对比 Top10 双轴图
const topChannelRows = computed(() => channelRows.value.slice(0, 10))
const channelChartEmpty = computed(() => topChannelRows.value.length === 0)
const channelChartOption = computed<ECOption | null>(() => {
  if (!topChannelRows.value.length) return null
  return {
    tooltip: { trigger: 'axis', axisPointer: { type: 'shadow' } },
    legend: { type: 'scroll', top: 0, left: 'center', itemWidth: 14, itemHeight: 8, itemGap: 14, textStyle: { color: '#475569', fontSize: 11.5 } },
    grid: { left: 16, right: 16, top: 46, bottom: 10, containLabel: true },
    xAxis: {
      type: 'category',
      data: topChannelRows.value.map(r => r.channel_app_name),
      axisLine: { lineStyle: { color: '#dce3ee' } },
      axisLabel: { color: '#64748b', fontSize: 11, interval: 0, rotate: topChannelRows.value.length > 6 ? 20 : 0 }
    },
    yAxis: [
      {
        type: 'value',
        name: '充值(元)',
        nameGap: 10,
        nameTextStyle: { color: '#64748b', fontSize: 11, align: 'left' },
        splitLine: { lineStyle: { color: '#eef2f6' } },
        axisLabel: { color: '#64748b', fontSize: 11, formatter: '¥{value}' }
      },
      {
        type: 'value',
        name: 'DAU',
        minInterval: 1,
        nameGap: 10,
        nameTextStyle: { color: '#64748b', fontSize: 11, align: 'right' },
        splitLine: { show: false },
        axisLabel: { color: '#64748b', fontSize: 11 }
      }
    ],
    series: [
      {
        name: '充值金额 (元)',
        type: 'bar',
        barMaxWidth: 28,
        yAxisIndex: 0,
        itemStyle: { color: '#0f766e', borderRadius: [4, 4, 0, 0] },
        data: topChannelRows.value.map(r => Number((r.revenue_cent / 100).toFixed(2)))
      },
      {
        name: '活跃账号 (DAU)',
        type: 'line',
        yAxisIndex: 1,
        smooth: 0.2,
        symbolSize: 7,
        lineStyle: { width: 2.2, color: '#1d4ed8' },
        itemStyle: { color: '#1d4ed8' },
        data: topChannelRows.value.map(r => r.dau)
      }
    ]
  }
})

// 2. 付费档位柱状图 + 环形饼图
const tierChartEmpty = computed(() => !tierSummary.value || tierSummary.value.total_orders === 0)
const tierBarOption = computed<ECOption | null>(() => {
  if (!tierRows.value.length) return null
  const isUser = tierMode.value === 'user'
  return {
    tooltip: { trigger: 'axis', axisPointer: { type: 'shadow' } },
    legend: { type: 'scroll', top: 0, left: 'center', itemWidth: 14, itemHeight: 8, itemGap: 14, textStyle: { color: '#475569', fontSize: 11.5 } },
    grid: { left: 16, right: 16, top: 46, bottom: 10, containLabel: true },
    xAxis: {
      type: 'category',
      data: tierRows.value.map(r => r.label),
      axisLine: { lineStyle: { color: '#dce3ee' } },
      axisLabel: { color: '#64748b', fontSize: 11 }
    },
    yAxis: [
      {
        type: 'value',
        name: '金额(元)',
        nameGap: 10,
        nameTextStyle: { color: '#64748b', fontSize: 11, align: 'left' },
        splitLine: { lineStyle: { color: '#eef2f6' } },
        axisLabel: { color: '#64748b', fontSize: 11, formatter: '¥{value}' }
      },
      {
        type: 'value',
        name: isUser ? '人数' : '订单数',
        minInterval: 1,
        nameGap: 10,
        nameTextStyle: { color: '#64748b', fontSize: 11, align: 'right' },
        splitLine: { show: false },
        axisLabel: { color: '#64748b', fontSize: 11 }
      }
    ],
    series: [
      {
        name: '充值金额 (元)',
        type: 'bar',
        barMaxWidth: 28,
        yAxisIndex: 0,
        itemStyle: { color: '#0d9488', borderRadius: [4, 4, 0, 0] },
        data: tierRows.value.map(r => Number((r.revenue_cent / 100).toFixed(2)))
      },
      {
        name: isUser ? '付费人数' : '订单笔数',
        type: 'line',
        yAxisIndex: 1,
        symbolSize: 7,
        lineStyle: { width: 2.2, color: '#d97706' },
        itemStyle: { color: '#d97706' },
        data: tierRows.value.map(r => (isUser ? r.paying_users : r.orders))
      }
    ]
  }
})

const tierColors = ['#0f766e', '#0d9488', '#1d4ed8', '#3b82f6', '#d97706', '#ea580c', '#7c3aed']
const tierPieOption = computed<ECOption | null>(() => {
  const nonZero = tierRows.value.filter(r => r.revenue_cent > 0)
  if (!nonZero.length) return null
  return {
    color: tierColors,
    tooltip: {
      trigger: 'item',
      formatter: '{b}<br/>充值：¥{c}（{d}%）'
    },
    legend: { type: 'scroll', bottom: 2, textStyle: { color: '#475569', fontSize: 11.5 } },
    series: [
      {
        name: '档位营收占比',
        type: 'pie',
        radius: ['42%', '66%'],
        center: ['50%', '45%'],
        avoidLabelOverlap: true,
        itemStyle: { borderColor: '#ffffff', borderWidth: 2 },
        label: { formatter: '{b}: {d}%', fontSize: 11, color: '#334155' },
        data: nonZero.map(r => ({
          name: r.label,
          value: Number((r.revenue_cent / 100).toFixed(2))
        }))
      }
    ]
  }
})

// 3. 月度趋势图
const monthlyChartEmpty = computed(() =>
  !monthlyTotals.value.some(m => m.revenue_cent > 0 || m.paying_users > 0 || m.dau > 0)
)
const monthlyChartOption = computed<ECOption | null>(() => {
  if (!monthlyTotals.value.length) return null
  return {
    tooltip: { trigger: 'axis', axisPointer: { type: 'shadow' } },
    legend: { type: 'scroll', top: 0, left: 'center', itemWidth: 14, itemHeight: 8, itemGap: 14, textStyle: { color: '#475569', fontSize: 11.5 } },
    grid: { left: 16, right: 16, top: 46, bottom: 10, containLabel: true },
    xAxis: {
      type: 'category',
      data: monthlyTotals.value.map(m => m.month),
      axisLine: { lineStyle: { color: '#dce3ee' } },
      axisLabel: { color: '#64748b', fontSize: 11 }
    },
    yAxis: [
      {
        type: 'value',
        name: '充值(元)',
        nameGap: 10,
        nameTextStyle: { color: '#64748b', fontSize: 11, align: 'left' },
        splitLine: { lineStyle: { color: '#eef2f6' } },
        axisLabel: { color: '#64748b', fontSize: 11, formatter: '¥{value}' }
      },
      {
        type: 'value',
        name: '付费账号',
        minInterval: 1,
        nameGap: 10,
        nameTextStyle: { color: '#64748b', fontSize: 11, align: 'right' },
        splitLine: { show: false },
        axisLabel: { color: '#64748b', fontSize: 11 }
      }
    ],
    series: [
      {
        name: '月总充值 (元)',
        type: 'bar',
        barMaxWidth: 32,
        yAxisIndex: 0,
        itemStyle: { color: '#0f766e', borderRadius: [4, 4, 0, 0] },
        data: monthlyTotals.value.map(m => Number((m.revenue_cent / 100).toFixed(2)))
      },
      {
        name: '付费账号数',
        type: 'line',
        yAxisIndex: 1,
        smooth: 0.2,
        symbolSize: 7,
        lineStyle: { width: 2.2, color: '#1d4ed8' },
        itemStyle: { color: '#1d4ed8' },
        data: monthlyTotals.value.map(m => m.paying_users)
      }
    ]
  }
})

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
    const common = {
      game_id: gameId.value,
      env: env.value || undefined,
      channel_app_ids: channelAppIds.value,
      server_ids: serverIds.value
    }
    const [chRes, tierRes, monRes] = await Promise.all([
      api.getChannelRevenue({ ...common, start_date: dateRange.value[0], end_date: dateRange.value[1] }),
      api.getPayTiers({ ...common, start_date: dateRange.value[0], end_date: dateRange.value[1], mode: tierMode.value }),
      api.getMonthlyRevenue({ ...common, months: monthWindow.value })
    ])
    if (seq !== reqSeq) return
    channelData.value = chRes
    tierData.value = tierRes
    monthlyData.value = monRes
  } catch (err) {
    if (seq === reqSeq) ElMessage.error(analyticsErrorMessage(err, '加载渠道与营收数据失败'))
  } finally {
    if (seq === reqSeq) loading.value = false
  }
}

async function loadTiersOnly() {
  if (!gameId.value) return
  const seq = ++tierReqSeq
  loading.value = true
  try {
    const res = await api.getPayTiers({
      game_id: gameId.value,
      env: env.value || undefined,
      channel_app_ids: channelAppIds.value,
      server_ids: serverIds.value,
      start_date: dateRange.value[0],
      end_date: dateRange.value[1],
      mode: tierMode.value
    })
    if (seq === tierReqSeq) tierData.value = res
  } catch (err) {
    if (seq === tierReqSeq) ElMessage.error(analyticsErrorMessage(err, '加载付费档位失败'))
  } finally {
    if (seq === tierReqSeq) loading.value = false
  }
}

async function loadMonthlyOnly() {
  if (!gameId.value) return
  const seq = ++monthlyReqSeq
  loading.value = true
  try {
    const res = await api.getMonthlyRevenue({
      game_id: gameId.value,
      env: env.value || undefined,
      channel_app_ids: channelAppIds.value,
      server_ids: serverIds.value,
      months: monthWindow.value
    })
    if (seq === monthlyReqSeq) monthlyData.value = res
  } catch (err) {
    if (seq === monthlyReqSeq) ElMessage.error(analyticsErrorMessage(err, '加载月度渠道报表失败'))
  } finally {
    if (seq === monthlyReqSeq) loading.value = false
  }
}

async function handleGameChange(val: number | null) {
  gameId.value = val
  channelAppIds.value = []
  serverIds.value = []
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

function handleTierModeChange(mode: PayTierMode) {
  if (tierMode.value === mode) return
  tierMode.value = mode
  void loadTiersOnly()
}

function handleMonthWindowChange(months: 3 | 6 | 12) {
  if (monthWindow.value === months) return
  monthWindow.value = months
  void loadMonthlyOnly()
}

function handleExportChannels() {
  if (!channelSummary.value) return
  const headers = [
    '渠道ID', '渠道名称', '活跃账号(DAU)', '新增注册', '滚服创角',
    '充值金额(元)', '营收占比(%)', '成功订单数', '付费账号数',
    '首付账号数', '新注付费率(%)', '活跃付费率(%)', 'ARPU(元)', 'ARPPU(元)'
  ]
  const toRow = (r: ChannelRevenueRow) => [
    r.channel_app_id === -1 ? '-' : r.channel_app_id,
    r.channel_app_name,
    r.dau,
    r.new_reg,
    r.rolling_reg,
    (r.revenue_cent / 100).toFixed(2),
    r.revenue_share.toFixed(2),
    r.paid_orders,
    r.paying_users,
    r.new_paying_users,
    r.new_reg_pay_rate.toFixed(2),
    r.pay_rate.toFixed(2),
    r.arpu.toFixed(2),
    r.arppu.toFixed(2)
  ]
  exportCSV(
    `渠道营收对比_${dateRange.value[0]}_${dateRange.value[1]}.csv`,
    headers,
    [toRow(channelSummary.value), ...channelRows.value.map(toRow)]
  )
}

function handleExportTiers() {
  if (!tierSummary.value) return
  const label = tierMode.value === 'user' ? '用户累计充值' : '单笔订单'
  const headers = ['档位', '订单笔数', '订单占比(%)', '付费人数', '人数占比(%)', '充值金额(元)', '营收占比(%)', '均单(元)']
  const rows = tierRows.value.map(r => [
    r.label, r.orders, r.order_share.toFixed(2), r.paying_users, r.user_share.toFixed(2),
    (r.revenue_cent / 100).toFixed(2), r.revenue_share.toFixed(2), r.avg_order_yuan.toFixed(2)
  ])
  rows.push([
    '汇总', tierSummary.value.total_orders, '100.00',
    tierSummary.value.total_paying_users, '100.00',
    (tierSummary.value.total_revenue_cent / 100).toFixed(2), '100.00',
    tierSummary.value.avg_order_yuan.toFixed(2)
  ])
  exportCSV(`付费档位_${label}_${dateRange.value[0]}_${dateRange.value[1]}.csv`, headers, rows)
}

function handleExportMonthly() {
  if (monthlyView.value === 'summary') {
    const headers = ['月份', '活跃账号(DAU)', '新增注册', '充值金额(元)', '成功订单数', '付费账号数', '付费率(%)', 'ARPU(元)', 'ARPPU(元)']
    const rows = monthlyTotals.value.map(m => [
      m.month, m.dau, m.new_reg, (m.revenue_cent / 100).toFixed(2),
      m.paid_orders, m.paying_users, m.pay_rate.toFixed(2), m.arpu.toFixed(2), m.arppu.toFixed(2)
    ])
    exportCSV(`月度营收汇总_${monthWindow.value}个月.csv`, headers, rows)
  } else {
    const headers = ['月份', '渠道ID', '渠道名称', '活跃账号(DAU)', '新增注册', '充值金额(元)', '当月占比(%)', '成功订单数', '付费账号数', '付费率(%)', 'ARPU(元)', 'ARPPU(元)']
    const rows = monthlyDetailRows.value.map(r => [
      r.month, r.channel_app_id, r.channel_app_name, r.dau, r.new_reg,
      (r.revenue_cent / 100).toFixed(2), r.revenue_share.toFixed(2),
      r.paid_orders, r.paying_users, r.pay_rate.toFixed(2), r.arpu.toFixed(2), r.arppu.toFixed(2)
    ])
    exportCSV(`月度渠道营收明细_${monthWindow.value}个月.csv`, headers, rows)
  }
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
      :mode="activeTab === 'monthly' ? 'none' : 'date-range'"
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
      <template v-if="activeTab === 'monthly'" #extra>
        <div class="oa-seg-tabs oa-seg-tabs--xs">
          <button
            v-for="m in ([3, 6, 12] as const)"
            :key="m"
            class="oa-seg-btn"
            :class="{ 'is-active': monthWindow === m }"
            @click="handleMonthWindowChange(m)"
          >
            近 {{ m }} 个月
          </button>
        </div>
      </template>
      <template #actions>
        <span class="oa-compact-sub">币种：CNY（元）· 汇总跨渠道去重</span>
      </template>
    </AnalyticsFilterBar>

    <div class="oa-subtoolbar">
      <div class="oa-seg-tabs" role="tablist" aria-label="渠道与营收视图">
        <button class="oa-seg-btn" :class="{ 'is-active': activeTab === 'channels' }" @click="activeTab = 'channels'">渠道表现</button>
        <button class="oa-seg-btn" :class="{ 'is-active': activeTab === 'tiers' }" @click="activeTab = 'tiers'">付费档位</button>
        <button class="oa-seg-btn" :class="{ 'is-active': activeTab === 'monthly' }" @click="activeTab = 'monthly'">月度趋势</button>
      </div>

      <div class="oa-inline-controls">
        <template v-if="activeTab === 'tiers'">
          <div class="oa-seg-tabs oa-seg-tabs--xs">
            <button class="oa-seg-btn" :class="{ 'is-active': tierMode === 'order' }" @click="handleTierModeChange('order')">单笔订单</button>
            <button class="oa-seg-btn" :class="{ 'is-active': tierMode === 'user' }" @click="handleTierModeChange('user')">用户累计</button>
          </div>
          <el-button size="small" @click="handleExportTiers">导出 CSV</el-button>
        </template>
        <template v-else-if="activeTab === 'monthly'">
          <div class="oa-seg-tabs oa-seg-tabs--xs">
            <button class="oa-seg-btn" :class="{ 'is-active': monthlyView === 'detail' }" @click="monthlyView = 'detail'">按月 × 渠道</button>
            <button class="oa-seg-btn" :class="{ 'is-active': monthlyView === 'summary' }" @click="monthlyView = 'summary'">按月汇总</button>
          </div>
          <el-button size="small" @click="handleExportMonthly">导出 CSV</el-button>
        </template>
        <template v-else>
          <el-button size="small" @click="handleExportChannels">导出 CSV</el-button>
        </template>
      </div>
    </div>

    <section class="oa-kpi-strip" v-loading="loading">
      <div v-for="(item, idx) in kpiItems" :key="`${activeTab}-${idx}`" class="oa-kpi-cell">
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
      <!-- Tab 1: 渠道表现（左图右表） -->
      <div v-if="activeTab === 'channels'" class="oa-stage-grid oa-stage-grid--42-58">
        <div class="oa-fill-card">
          <div class="oa-compact-head">
            <h2>Top 10 渠道营收与活跃对比</h2>
            <span class="oa-compact-sub">按充值降序</span>
          </div>
          <div style="flex: 1 1 0; min-height: 0">
            <AnalyticsChart
              key="ch-chart"
              :option="channelChartOption"
              :loading="loading"
              :empty="channelChartEmpty"
              empty-text="所选区间暂无渠道活跃或充值数据"
              height="100%"
            />
          </div>
        </div>

        <div class="oa-fill-card" v-loading="loading">
          <div class="oa-compact-head">
            <h2>渠道明细（共 {{ channelRows.length }} 个）</h2>
            <span class="oa-compact-sub">渠道名关联 config_center</span>
          </div>
          <div class="oa-fill-scroll">
            <table class="oa-matrix">
              <thead>
                <tr>
                  <th>渠道包</th>
                  <th>DAU</th>
                  <th>新注</th>
                  <th>滚服</th>
                  <th>充值(元)</th>
                  <th><MetricLabel metric-key="channel_revenue_share" label="占比" /></th>
                  <th>订单</th>
                  <th>付费数</th>
                  <th>首付</th>
                  <th>新注付率</th>
                  <th>活付率</th>
                  <th>ARPU</th>
                  <th>ARPPU</th>
                </tr>
              </thead>
              <tbody>
                <tr v-if="channelSummary" class="oa-summary-row">
                  <td>{{ channelSummary.channel_app_name }}</td>
                  <td>{{ formatInt(channelSummary.dau) }}</td>
                  <td>{{ formatInt(channelSummary.new_reg) }}</td>
                  <td>{{ formatInt(channelSummary.rolling_reg) }}</td>
                  <td>¥{{ formatYuanFromCent(channelSummary.revenue_cent) }}</td>
                  <td>{{ formatPercent(channelSummary.revenue_share) }}</td>
                  <td>{{ formatInt(channelSummary.paid_orders) }}</td>
                  <td>{{ formatInt(channelSummary.paying_users) }}</td>
                  <td>{{ formatInt(channelSummary.new_paying_users) }}</td>
                  <td>{{ formatPercent(channelSummary.new_reg_pay_rate) }}</td>
                  <td>{{ formatPercent(channelSummary.pay_rate) }}</td>
                  <td>¥{{ formatYuan(channelSummary.arpu) }}</td>
                  <td>¥{{ formatYuan(channelSummary.arppu) }}</td>
                </tr>
                <tr v-for="r in channelRows" :key="r.channel_app_id">
                  <td>{{ r.channel_app_name }}</td>
                  <td>{{ formatInt(r.dau) }}</td>
                  <td>{{ formatInt(r.new_reg) }}</td>
                  <td>{{ formatInt(r.rolling_reg) }}</td>
                  <td>¥{{ formatYuanFromCent(r.revenue_cent) }}</td>
                  <td>
                    <div class="oa-share-bar">
                      <div class="oa-share-track">
                        <div class="oa-share-fill" :style="{ width: Math.min(100, r.revenue_share) + '%' }" />
                      </div>
                      <span>{{ formatPercent(r.revenue_share) }}</span>
                    </div>
                  </td>
                  <td>{{ formatInt(r.paid_orders) }}</td>
                  <td>{{ formatInt(r.paying_users) }}</td>
                  <td>{{ formatInt(r.new_paying_users) }}</td>
                  <td>{{ formatPercent(r.new_reg_pay_rate) }}</td>
                  <td>{{ formatPercent(r.pay_rate) }}</td>
                  <td>¥{{ formatYuan(r.arpu) }}</td>
                  <td>¥{{ formatYuan(r.arppu) }}</td>
                </tr>
                <tr v-if="!channelRows.length">
                  <td colspan="13" style="text-align: center; color: #94a3b8; padding: 24px;">暂无渠道数据</td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>
      </div>

      <!-- Tab 2: 付费档位（左图右表） -->
      <div v-else-if="activeTab === 'tiers'" class="oa-stage-grid oa-stage-grid--48-52">
        <div class="oa-fill-card">
          <div class="oa-compact-head">
            <div class="oa-seg-tabs oa-seg-tabs--xs" role="tablist">
              <button class="oa-seg-btn" :class="{ 'is-active': tierChartTab === 'bar' }" @click="tierChartTab = 'bar'">档位对比柱图</button>
              <button class="oa-seg-btn" :class="{ 'is-active': tierChartTab === 'pie' }" @click="tierChartTab = 'pie'">营收占比环图</button>
            </div>
            <span class="oa-compact-sub">{{ tierMode === 'user' ? '按用户累计实付分档' : '按单笔实付分档' }}</span>
          </div>
          <div style="flex: 1 1 0; min-height: 0">
            <AnalyticsChart
              v-if="tierChartTab === 'bar'"
              key="tier-bar"
              :option="tierBarOption"
              :loading="loading"
              :empty="tierChartEmpty"
              empty-text="所选区间暂无付费订单"
              height="100%"
            />
            <AnalyticsChart
              v-else
              key="tier-pie"
              :option="tierPieOption"
              :loading="loading"
              :empty="tierChartEmpty"
              empty-text="所选区间暂无付费订单"
              height="100%"
            />
          </div>
        </div>

        <div class="oa-fill-card" v-loading="loading">
          <div class="oa-compact-head">
            <h2>付费档位明细</h2>
            <span class="oa-compact-sub">实付金额优先于下单金额</span>
          </div>
          <div class="oa-fill-scroll">
            <table class="oa-matrix">
              <thead>
                <tr>
                  <th>充值档位</th>
                  <th>订单数</th>
                  <th>订单占比</th>
                  <th>付费账号</th>
                  <th>人数占比</th>
                  <th>充值(元)</th>
                  <th><MetricLabel metric-key="pay_tier_share" label="营收占比" /></th>
                  <th>均单(元)</th>
                </tr>
              </thead>
              <tbody>
                <tr v-if="tierSummary" class="oa-summary-row">
                  <td>汇总{{ tierMode === 'order' ? '（去重）' : '' }}</td>
                  <td>{{ formatInt(tierSummary.total_orders) }}</td>
                  <td>{{ tierSummary.total_orders > 0 ? '100.00%' : '0.00%' }}</td>
                  <td>{{ formatInt(tierSummary.total_paying_users) }}</td>
                  <td>{{ tierSummary.total_paying_users > 0 ? '100.00%' : '0.00%' }}</td>
                  <td>¥{{ formatYuanFromCent(tierSummary.total_revenue_cent) }}</td>
                  <td>{{ tierSummary.total_revenue_cent > 0 ? '100.00%' : '0.00%' }}</td>
                  <td>¥{{ formatYuan(tierSummary.avg_order_yuan) }}</td>
                </tr>
                <tr v-for="r in tierRows" :key="r.tier_key">
                  <td>{{ r.label }}</td>
                  <td>{{ formatInt(r.orders) }}</td>
                  <td>{{ formatPercent(r.order_share) }}</td>
                  <td>{{ formatInt(r.paying_users) }}</td>
                  <td>{{ formatPercent(r.user_share) }}</td>
                  <td>¥{{ formatYuanFromCent(r.revenue_cent) }}</td>
                  <td>
                    <div class="oa-share-bar">
                      <div class="oa-share-track">
                        <div class="oa-share-fill" :style="{ width: Math.min(100, r.revenue_share) + '%' }" />
                      </div>
                      <span>{{ formatPercent(r.revenue_share) }}</span>
                    </div>
                  </td>
                  <td>¥{{ formatYuan(r.avg_order_yuan) }}</td>
                </tr>
              </tbody>
            </table>
          </div>
          <div class="oa-inline-foot">
            <span>单笔订单模式下，同一玩家可跨档下单，人数占比之和可能大于 100%。</span>
          </div>
        </div>
      </div>

      <!-- Tab 3: 月度趋势（左图右表） -->
      <div v-else class="oa-stage-grid oa-stage-grid--48-52">
        <div class="oa-fill-card">
          <div class="oa-compact-head">
            <h2>月度总充值与付费账号趋势</h2>
            <span class="oa-compact-sub">{{ monthlyData ? `${monthlyData.start_month} ~ ${monthlyData.end_month}` : `近 ${monthWindow} 个自然月` }}</span>
          </div>
          <div style="flex: 1 1 0; min-height: 0">
            <AnalyticsChart
              key="monthly-chart"
              :option="monthlyChartOption"
              :loading="loading"
              :empty="monthlyChartEmpty"
              empty-text="所选月份暂无活跃或营收数据"
              height="100%"
            />
          </div>
        </div>

        <div class="oa-fill-card" v-loading="loading">
          <div class="oa-compact-head">
            <h2>{{ monthlyView === 'detail' ? '按月 × 渠道明细' : '按月汇总明细' }}</h2>
            <span class="oa-compact-sub">保留游戏/环境/渠道/区服筛选</span>
          </div>
          <div class="oa-fill-scroll">
            <table v-if="monthlyView === 'detail'" class="oa-matrix">
              <thead>
                <tr>
                  <th>月份</th>
                  <th>渠道包</th>
                  <th>DAU</th>
                  <th>新注</th>
                  <th>充值(元)</th>
                  <th>占比</th>
                  <th>订单</th>
                  <th>付费数</th>
                  <th>付费率</th>
                  <th>ARPU</th>
                  <th>ARPPU</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="r in monthlyDetailRows" :key="r.month + '-' + r.channel_app_id">
                  <td>{{ r.month }}</td>
                  <td>{{ r.channel_app_name }}</td>
                  <td>{{ formatInt(r.dau) }}</td>
                  <td>{{ formatInt(r.new_reg) }}</td>
                  <td>¥{{ formatYuanFromCent(r.revenue_cent) }}</td>
                  <td>{{ formatPercent(r.revenue_share) }}</td>
                  <td>{{ formatInt(r.paid_orders) }}</td>
                  <td>{{ formatInt(r.paying_users) }}</td>
                  <td>{{ formatPercent(r.pay_rate) }}</td>
                  <td>¥{{ formatYuan(r.arpu) }}</td>
                  <td>¥{{ formatYuan(r.arppu) }}</td>
                </tr>
                <tr v-if="!monthlyDetailRows.length">
                  <td colspan="11" style="text-align: center; color: #94a3b8; padding: 24px;">暂无月度渠道数据</td>
                </tr>
              </tbody>
            </table>

            <table v-else class="oa-matrix">
              <thead>
                <tr>
                  <th>月份</th>
                  <th>DAU(去重)</th>
                  <th>新注</th>
                  <th>充值(元)</th>
                  <th>订单</th>
                  <th>付费数(去重)</th>
                  <th>付费率</th>
                  <th>ARPU</th>
                  <th>ARPPU</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="m in [...monthlyTotals].reverse()" :key="m.month">
                  <td>{{ m.month }}</td>
                  <td>{{ formatInt(m.dau) }}</td>
                  <td>{{ formatInt(m.new_reg) }}</td>
                  <td>¥{{ formatYuanFromCent(m.revenue_cent) }}</td>
                  <td>{{ formatInt(m.paid_orders) }}</td>
                  <td>{{ formatInt(m.paying_users) }}</td>
                  <td>{{ formatPercent(m.pay_rate) }}</td>
                  <td>¥{{ formatYuan(m.arpu) }}</td>
                  <td>¥{{ formatYuan(m.arppu) }}</td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>
      </div>
    </section>
  </main>
</template>
