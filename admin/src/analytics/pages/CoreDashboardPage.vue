<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { analyticsErrorMessage } from '../api/client'
import { useAnalyticsApi } from '../composables/useAnalyticsContext'
import type { ECOption } from '../echarts'
import type {
  ChannelAppOption,
  EnvOption,
  GameOption,
  OverviewDailyPayload,
  OverviewRow,
  OverviewSummaryPayload,
  ServerOption
} from '../types/analytics'
import {
  exportCSV,
  formatDelta,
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
const dateRange = ref<[string, string]>([shanghaiDateString(-13), shanghaiDateString(0)])

const revenueAxisMetric = ref<'pay_rate' | 'arppu' | 'arpu' | 'new_reg_pay_rate'>('pay_rate')
const columnGroup = ref<'core' | 'scale' | 'revenue' | 'all'>('core')

const filtersLoading = ref(false)
const loading = ref(false)
const summaryData = ref<OverviewSummaryPayload | null>(null)
const dailyData = ref<OverviewDailyPayload | null>(null)

let filterSeq = 0
let reqSeq = 0

const rows = computed<OverviewRow[]>(() => dailyData.value?.rows ?? [])
const periodSummary = computed<OverviewRow | null>(() => dailyData.value?.summary ?? summaryData.value?.current ?? null)

const ledgerItems = computed(() => {
  const cur = summaryData.value?.current
  const d = summaryData.value?.deltas
  return [
    {
      key: 'revenue_cent',
      label: '周期总充值 (元)',
      value: `¥${formatYuanFromCent(cur?.revenue_cent)}`,
      delta: formatDelta(d?.revenue_cent),
      sub: `${formatInt(cur?.paid_orders)} 笔成功订单`,
      revenue: true
    },
    {
      key: 'dau',
      label: '周期活跃账号 (去重)',
      value: formatInt(cur?.dau),
      delta: formatDelta(d?.dau),
      sub: `峰值 PCU ${formatInt(cur?.pcu)}`,
      revenue: false
    },
    {
      key: 'new_reg',
      label: '新增注册账号',
      value: formatInt(cur?.new_reg),
      delta: formatDelta(d?.new_reg),
      sub: `滚服创角 ${formatInt(cur?.rolling_reg)}`,
      revenue: false
    },
    {
      key: 'pay_rate',
      label: '活跃付费率',
      value: formatPercent(cur?.pay_rate),
      delta: formatDelta(d?.pay_rate),
      sub: `付费账号 ${formatInt(cur?.paying_users)}`,
      revenue: false
    },
    {
      key: 'arppu',
      label: 'ARPPU (元)',
      value: `¥${formatYuan(cur?.arppu)}`,
      delta: formatDelta(d?.arppu),
      sub: `ARPU ¥${formatYuan(cur?.arpu)}`,
      revenue: true
    }
  ]
})

const scaleChartEmpty = computed(() =>
  !rows.value.some(r => r.dau > 0 || r.new_reg > 0 || r.rolling_reg > 0)
)

const scaleChartOption = computed<ECOption | null>(() => {
  if (!rows.value.length) return null
  return {
    tooltip: { trigger: 'axis' },
    legend: { top: 0, right: 8, textStyle: { color: '#475569', fontSize: 12 } },
    grid: { left: 48, right: 20, top: 34, bottom: 28 },
    xAxis: {
      type: 'category',
      data: rows.value.map(r => r.stat_date.slice(5)),
      axisLine: { lineStyle: { color: '#dce3ee' } },
      axisLabel: { color: '#64748b', fontSize: 11 }
    },
    yAxis: {
      type: 'value',
      minInterval: 1,
      splitLine: { lineStyle: { color: '#eef2f6' } },
      axisLabel: { color: '#64748b', fontSize: 11 }
    },
    series: [
      {
        name: '活跃账号 (DAU)',
        type: 'bar',
        barMaxWidth: 22,
        itemStyle: { color: 'rgba(29, 78, 216, 0.28)', borderColor: '#1d4ed8', borderWidth: 1, borderRadius: [3, 3, 0, 0] },
        data: rows.value.map(r => r.dau)
      },
      {
        name: '新增注册',
        type: 'line',
        smooth: 0.2,
        symbolSize: 5,
        lineStyle: { width: 2, color: '#1d4ed8' },
        itemStyle: { color: '#1d4ed8' },
        data: rows.value.map(r => r.new_reg)
      },
      {
        name: '滚服创角',
        type: 'line',
        smooth: 0.2,
        symbolSize: 5,
        lineStyle: { width: 1.8, type: 'dashed', color: '#d97706' },
        itemStyle: { color: '#d97706' },
        data: rows.value.map(r => r.rolling_reg)
      }
    ]
  }
})

const revenueChartEmpty = computed(() =>
  !rows.value.some(r => r.revenue_cent > 0 || r.pay_rate > 0 || r.arppu > 0 || r.arpu > 0)
)

const revenueChartOption = computed<ECOption | null>(() => {
  if (!rows.value.length) return null
  const metricMeta: Record<typeof revenueAxisMetric.value, { name: string; unit: '%' | '元'; pick: (r: OverviewRow) => number }> = {
    pay_rate: { name: '活跃付费率 (%)', unit: '%', pick: r => r.pay_rate },
    arppu: { name: 'ARPPU (元)', unit: '元', pick: r => r.arppu },
    arpu: { name: 'ARPU (元)', unit: '元', pick: r => r.arpu },
    new_reg_pay_rate: { name: '新增付费率 (%)', unit: '%', pick: r => r.new_reg_pay_rate }
  }
  const active = metricMeta[revenueAxisMetric.value]
  return {
    tooltip: { trigger: 'axis' },
    legend: { top: 0, right: 8, textStyle: { color: '#475569', fontSize: 12 } },
    grid: { left: 54, right: 54, top: 34, bottom: 28 },
    xAxis: {
      type: 'category',
      data: rows.value.map(r => r.stat_date.slice(5)),
      axisLine: { lineStyle: { color: '#dce3ee' } },
      axisLabel: { color: '#64748b', fontSize: 11 }
    },
    yAxis: [
      {
        type: 'value',
        name: '元',
        nameTextStyle: { color: '#64748b', fontSize: 11 },
        splitLine: { lineStyle: { color: '#eef2f6' } },
        axisLabel: { color: '#64748b', fontSize: 11 }
      },
      {
        type: 'value',
        name: active.unit,
        nameTextStyle: { color: '#64748b', fontSize: 11 },
        splitLine: { show: false },
        axisLabel: { color: '#64748b', fontSize: 11 }
      }
    ],
    series: [
      {
        name: '充值金额 (元)',
        type: 'bar',
        barMaxWidth: 22,
        yAxisIndex: 0,
        itemStyle: { color: '#0d9488', borderRadius: [3, 3, 0, 0] },
        data: rows.value.map(r => Math.round(r.revenue_cent) / 100)
      },
      {
        name: active.name,
        type: 'line',
        yAxisIndex: 1,
        smooth: 0.2,
        symbolSize: 5,
        lineStyle: { width: 2, color: '#d97706' },
        itemStyle: { color: '#d97706' },
        data: rows.value.map(active.pick)
      }
    ]
  }
})

interface ColumnSpec {
  prop: keyof OverviewRow
  metricKey: string
  label: string
  width: number
  format: (r: OverviewRow) => string
  groups: Array<'core' | 'scale' | 'revenue' | 'all'>
}

const allColumns: ColumnSpec[] = [
  { prop: 'dau', metricKey: 'dau', label: 'DAU', width: 88, format: r => formatInt(r.dau), groups: ['core', 'scale', 'all'] },
  { prop: 'new_reg', metricKey: 'new_reg', label: '新增注册', width: 98, format: r => formatInt(r.new_reg), groups: ['core', 'scale', 'all'] },
  { prop: 'rolling_reg', metricKey: 'rolling_reg', label: '滚服创角', width: 98, format: r => formatInt(r.rolling_reg), groups: ['scale', 'all'] },
  { prop: 'rolling_dau', metricKey: 'rolling_dau', label: '滚服活跃', width: 98, format: r => formatInt(r.rolling_dau), groups: ['scale', 'all'] },
  { prop: 'new_roles', metricKey: 'new_roles', label: '新增角色', width: 98, format: r => formatInt(r.new_roles), groups: ['scale', 'all'] },
  { prop: 'effective_create', metricKey: 'effective_create', label: '有效创角', width: 98, format: r => formatInt(r.effective_create), groups: ['scale', 'all'] },
  { prop: 'effective_create_rate', metricKey: 'effective_create_rate', label: '有效率', width: 92, format: r => formatPercent(r.effective_create_rate), groups: ['core', 'scale', 'all'] },
  { prop: 'revenue_cent', metricKey: 'revenue_cent', label: '充值金额(元)', width: 122, format: r => formatYuanFromCent(r.revenue_cent), groups: ['core', 'revenue', 'all'] },
  { prop: 'paid_orders', metricKey: 'paid_orders', label: '订单数', width: 88, format: r => formatInt(r.paid_orders), groups: ['revenue', 'all'] },
  { prop: 'paying_users', metricKey: 'paying_users', label: '付费账号', width: 98, format: r => formatInt(r.paying_users), groups: ['core', 'revenue', 'all'] },
  { prop: 'new_paying_users', metricKey: 'new_paying_users', label: '首付账号', width: 98, format: r => formatInt(r.new_paying_users), groups: ['revenue', 'all'] },
  { prop: 'new_reg_paying_users', metricKey: 'new_reg_paying_users', label: '新注付费', width: 98, format: r => formatInt(r.new_reg_paying_users), groups: ['revenue', 'all'] },
  { prop: 'new_reg_pay_rate', metricKey: 'new_reg_pay_rate', label: '新注付费率', width: 108, format: r => formatPercent(r.new_reg_pay_rate), groups: ['revenue', 'all'] },
  { prop: 'pay_rate', metricKey: 'pay_rate', label: '付费率', width: 92, format: r => formatPercent(r.pay_rate), groups: ['core', 'revenue', 'all'] },
  { prop: 'arpu', metricKey: 'arpu', label: 'ARPU(元)', width: 102, format: r => formatYuan(r.arpu), groups: ['core', 'revenue', 'all'] },
  { prop: 'arppu', metricKey: 'arppu', label: 'ARPPU(元)', width: 106, format: r => formatYuan(r.arppu), groups: ['core', 'revenue', 'all'] },
  { prop: 'pcu', metricKey: 'pcu', label: 'PCU', width: 84, format: r => formatInt(r.pcu), groups: ['core', 'scale', 'all'] },
  { prop: 'acu', metricKey: 'acu', label: 'ACU', width: 84, format: r => formatInt(r.acu), groups: ['scale', 'all'] },
  { prop: 'avg_online_minutes', metricKey: 'avg_online_minutes', label: '人均时长', width: 100, format: r => formatMinutes(r.avg_online_minutes), groups: ['core', 'scale', 'all'] }
]

const visibleColumns = computed(() =>
  allColumns.filter(col => col.groups.includes(columnGroup.value))
)

// 使用后端整周期精确去重汇总行，避免错误地累加 DAU/付费人数或显示 '-'
function summaryMethod(param: { columns: Array<{ property?: string }> }): string[] {
  const sum = periodSummary.value
  return param.columns.map((col, idx) => {
    if (idx === 0) return '汇总（去重）'
    if (!sum) return '0'
    const spec = visibleColumns.value.find(c => c.prop === col.property)
    if (!spec) return ''
    return spec.format(sum)
  })
}

function handleExportCSV() {
  if (!rows.value.length) {
    ElMessage.warning('当前没有可导出的数据')
    return
  }
  const cols = visibleColumns.value
  const headers = ['日期', ...cols.map(c => c.label)]
  const body = rows.value.map(r => [r.stat_date, ...cols.map(c => c.format(r))])
  if (periodSummary.value) {
    body.push(['汇总（精确去重）', ...cols.map(c => c.format(periodSummary.value!))])
  }
  exportCSV(`core-dashboard_${dateRange.value[0]}_${dateRange.value[1]}.csv`, headers, body)
}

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
    if (!gameId.value && games.value.length > 0) {
      const preferred = targetGameId && games.value.some(g => g.id === targetGameId)
        ? targetGameId
        : props.hostGameId && games.value.some(g => g.id === props.hostGameId)
          ? props.hostGameId
          : games.value[0].id
      gameId.value = preferred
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
  if (!gameId.value || !dateRange.value[0] || !dateRange.value[1]) return
  const seq = ++reqSeq
  loading.value = true
  try {
    const filter = {
      game_id: gameId.value,
      env: env.value || undefined,
      channel_app_ids: channelAppIds.value.length ? channelAppIds.value : undefined,
      server_ids: serverIds.value.length ? serverIds.value : undefined,
      start_date: dateRange.value[0],
      end_date: dateRange.value[1]
    }
    const [sumRes, dailyRes] = await Promise.all([
      api.getOverviewSummary(filter),
      api.getOverviewDaily(filter)
    ])
    if (seq !== reqSeq) return
    summaryData.value = sumRes
    dailyData.value = dailyRes
  } catch (error) {
    if (seq === reqSeq) {
      ElMessage.error(analyticsErrorMessage(error, '加载核心大盘数据失败'))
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

watch(() => props.hostGameId, next => {
  if (next && games.value.some(g => g.id === next) && next !== gameId.value) {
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

watch([channelAppIds, serverIds, dateRange], () => {
  if (mountedReady && gameId.value) void loadData()
}, { deep: true })

let mountedReady = false

onMounted(async () => {
  await loadFilters(props.hostGameId ?? null, env.value)
  if (gameId.value) {
    if (props.hostGameId !== gameId.value) {
      await loadFilters(gameId.value, env.value)
    }
    await loadData()
  }
  mountedReady = true
})
</script>

<template>
  <main class="oa-root">
    <header class="oa-header">
      <div>
        <h1>核心大盘</h1>
        <p>周期汇总环比、规模与营收趋势对比，以及带精确去重合计行的日报明细。</p>
      </div>
      <div class="oa-header-meta" v-if="summaryData">
        <span>当前周期：{{ summaryData.start_date }} 至 {{ summaryData.end_date }}</span>
        <span>环比周期：{{ summaryData.prev_start_date }} 至 {{ summaryData.prev_end_date }}</span>
      </div>
    </header>

    <AnalyticsFilterBar
      :games="games"
      :envs="envs"
      :channel-apps="channelApps"
      :servers="servers"
      :game-id="gameId"
      :env="env"
      :channel-app-ids="channelAppIds"
      :server-ids="serverIds"
      mode="date-range"
      :date-range="dateRange"
      :loading="loading"
      :filters-loading="filtersLoading"
      @update:game-id="handleGameChange"
      @update:env="val => env = val"
      @update:channel-app-ids="val => channelAppIds = val"
      @update:server-ids="val => serverIds = val"
      @update:date-range="val => dateRange = val"
      @refresh="loadData"
    />

    <div v-if="dailyData?.channel_filter_note || summaryData?.channel_filter_note" class="oa-note-banner">
      {{ dailyData?.channel_filter_note || summaryData?.channel_filter_note }}
    </div>

    <section class="oa-ledger" v-loading="loading && !summaryData">
      <div v-for="item in ledgerItems" :key="item.key" class="oa-ledger-item">
        <div class="oa-ledger-label">
          <MetricLabel :metric-key="item.key" :label="item.label" />
        </div>
        <div class="oa-ledger-value" :class="{ 'oa-ledger-value--revenue': item.revenue }">
          {{ item.value }}
        </div>
        <div class="oa-ledger-foot">
          <span class="oa-delta" :class="`oa-delta--${item.delta.tone}`">{{ item.delta.text }}</span>
          <span class="oa-num">{{ item.sub }}</span>
        </div>
      </div>
    </section>

    <section class="oa-dual-charts">
      <div class="oa-surface oa-surface--padded">
        <div class="oa-panel-head">
          <div>
            <h2>用户规模趋势</h2>
            <p class="oa-panel-sub">活跃账号 (DAU)、新增注册与滚服创角日走势。</p>
          </div>
        </div>
        <AnalyticsChart
          :option="scaleChartOption"
          height="280px"
          :loading="loading"
          :empty="scaleChartEmpty"
          empty-text="所选区间暂无活跃或创角数据"
        />
      </div>

      <div class="oa-surface oa-surface--padded">
        <div class="oa-panel-head">
          <div>
            <h2>营收与变现趋势</h2>
            <p class="oa-panel-sub">实付金额柱状对比右轴变现效率指标。</p>
          </div>
          <el-select v-model="revenueAxisMetric" size="small" style="width: 120px">
            <el-option value="pay_rate" label="活跃付费率" />
            <el-option value="arppu" label="ARPPU" />
            <el-option value="arpu" label="ARPU" />
            <el-option value="new_reg_pay_rate" label="新增付费率" />
          </el-select>
        </div>
        <AnalyticsChart
          :option="revenueChartOption"
          height="280px"
          :loading="loading"
          :empty="revenueChartEmpty"
          empty-text="所选区间暂无成功支付订单"
        />
      </div>
    </section>

    <section class="oa-surface oa-table-wrap">
      <div class="oa-panel-head">
        <div>
          <h2>每日明细表</h2>
          <p class="oa-panel-sub">悬停列头「?」查看精确计算口径；支持按分组精简列宽或导出 CSV。</p>
        </div>
        <div style="display: flex; align-items: center; gap: 8px; flex-wrap: wrap">
          <el-radio-group v-model="columnGroup" size="small">
            <el-radio-button value="core">核心总览</el-radio-button>
            <el-radio-button value="scale">规模与滚服</el-radio-button>
            <el-radio-button value="revenue">营收与付费</el-radio-button>
            <el-radio-button value="all">全部指标</el-radio-button>
          </el-radio-group>
          <el-button size="small" @click="handleExportCSV">导出 CSV</el-button>
        </div>
      </div>

      <el-table
        :data="rows"
        v-loading="loading"
        size="small"
        border
        stripe
        show-summary
        :summary-method="summaryMethod"
        empty-text="暂无日报数据"
      >
        <el-table-column prop="stat_date" label="日期" fixed="left" width="124">
          <template #default="{ row }">
            <span class="oa-num" style="font-weight: 550">{{ row.stat_date }}</span>
          </template>
        </el-table-column>

        <el-table-column
          v-for="col in visibleColumns"
          :key="col.prop"
          :prop="col.prop"
          :min-width="col.width"
          align="right"
        >
          <template #header>
            <MetricLabel :metric-key="col.metricKey" :label="col.label" />
          </template>
          <template #default="{ row }">
            <span class="oa-num">{{ col.format(row) }}</span>
          </template>
        </el-table-column>
      </el-table>

      <div class="oa-table-note">
        汇总行中 DAU / 付费账号 / 新增角色为所选周期精确去重值，比率按周期总额重算。
      </div>
    </section>
  </main>
</template>
