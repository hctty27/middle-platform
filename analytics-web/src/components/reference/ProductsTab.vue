<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { analyticsApi, extractErrorMessage } from '../../api/client'
import type { ECOption } from '../../echarts'
import type {
  GlobalContextState,
  ProductGranularity,
  ProductRevenuePayload,
  ProductRevenueRow,
  ProductSortBy,
  SortOrder
} from '../../types/analytics'
import { formatInt, formatPercent, formatYuan, formatYuanFromCent, saveBlob } from '../../utils/format'
import AnalyticsChart from '../AnalyticsChart.vue'

const props = defineProps<{
  ctx: GlobalContextState
  authenticated: boolean
}>()

const granularity = ref<ProductGranularity>('summary')
const keyword = ref('')
const sortBy = ref<ProductSortBy>('revenue')
const sortOrder = ref<SortOrder>('desc')
const page = ref(1)
const pageSize = ref(20)

const loading = ref(false)
const exporting = ref(false)
const payload = ref<ProductRevenuePayload | null>(null)
let seq = 0

const rows = computed<ProductRevenueRow[]>(() => payload.value?.rows ?? [])
const summary = computed<ProductRevenueRow | null>(() => payload.value?.summary ?? null)

const barOption = computed<ECOption | null>(() => {
  const bar = payload.value?.top_chart.bar ?? []
  if (!bar.length) return null
  const ordered = [...bar].reverse()
  return {
    tooltip: { trigger: 'axis', axisPointer: { type: 'shadow' } },
    grid: { left: 10, right: 24, top: 14, bottom: 10, containLabel: true },
    xAxis: {
      type: 'value',
      axisLabel: { color: '#64748b', fontSize: 11, formatter: '¥{value}' },
      splitLine: { lineStyle: { color: '#f1f5f9' } }
    },
    yAxis: {
      type: 'category',
      data: ordered.map(x => x.label.length > 14 ? `${x.label.slice(0, 14)}…` : x.label),
      axisLabel: { color: '#334155', fontSize: 11.5 }
    },
    series: [
      {
        name: '充值金额(元)',
        type: 'bar',
        barMaxWidth: 18,
        itemStyle: { color: '#1d4ed8', borderRadius: [0, 3, 3, 0] },
        data: ordered.map(x => Number((x.revenue_cent / 100).toFixed(2)))
      }
    ]
  }
})

const pieOption = computed<ECOption | null>(() => {
  const pie = payload.value?.top_chart.pie ?? []
  if (!pie.length) return null
  return {
    tooltip: {
      trigger: 'item',
      formatter: '{b}: ¥{c} ({d}%)'
    },
    legend: {
      type: 'scroll',
      bottom: 0,
      left: 'center',
      itemWidth: 12,
      itemHeight: 8,
      textStyle: { color: '#475569', fontSize: 11 }
    },
    series: [
      {
        name: '营收占比',
        type: 'pie',
        radius: ['42%', '68%'],
        center: ['50%', '43%'],
        avoidLabelOverlap: true,
        label: { show: false },
        data: pie.map(x => ({
          name: x.label,
          value: Number((x.revenue_cent / 100).toFixed(2))
        }))
      }
    ]
  }
})

async function load() {
  if (!props.authenticated || !props.ctx.gameId) return
  const curSeq = ++seq
  loading.value = true
  try {
    const res = await analyticsApi.getProductRevenue({
      game_id: props.ctx.gameId,
      env: props.ctx.env || undefined,
      channel_app_ids: props.ctx.channelAppIds,
      server_ids: props.ctx.serverIds,
      start_date: props.ctx.dateRange[0],
      end_date: props.ctx.dateRange[1],
      granularity: granularity.value,
      keyword: keyword.value,
      sort_by: sortBy.value,
      sort_order: sortOrder.value,
      page: page.value,
      page_size: pageSize.value
    })
    if (curSeq !== seq) return
    payload.value = res
  } catch (err) {
    if (curSeq !== seq) return
    ElMessage.error(extractErrorMessage(err, '加载商品/礼包营收失败'))
  } finally {
    if (curSeq === seq) loading.value = false
  }
}

function searchNow() {
  page.value = 1
  void load()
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
      report: 'revenue_products',
      start_date: props.ctx.dateRange[0],
      end_date: props.ctx.dateRange[1],
      granularity: granularity.value,
      search: keyword.value
    })
    saveBlob(res.blob, res.filename)
    ElMessage.success(`已导出 ${res.filename}`)
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '导出商品营收失败'))
  } finally {
    exporting.value = false
  }
}

watch(
  () => [
    props.authenticated,
    props.ctx.gameId,
    props.ctx.env,
    props.ctx.channelAppIds.join(','),
    props.ctx.serverIds.join(','),
    props.ctx.dateRange[0],
    props.ctx.dateRange[1],
    granularity.value,
    sortBy.value,
    sortOrder.value,
    page.value,
    pageSize.value
  ],
  () => { void load() },
  { immediate: true }
)

defineExpose({ reload: load })
</script>

<template>
  <div style="display: flex; flex-direction: column; gap: 12px;">
    <div v-if="summary" class="aw-ledger">
      <div class="aw-ledger-cell">
        <div class="aw-ledger-label">周期总充值 (元)</div>
        <div class="aw-ledger-value">¥{{ formatYuanFromCent(summary.revenue_cent) }}</div>
        <div class="aw-ledger-meta"><span>跨商品精确汇总</span></div>
      </div>
      <div class="aw-ledger-cell">
        <div class="aw-ledger-label">总成功订单</div>
        <div class="aw-ledger-value">{{ formatInt(summary.paid_orders) }}</div>
        <div class="aw-ledger-meta"><span>均单 ¥{{ formatYuan(summary.avg_order_yuan) }}</span></div>
      </div>
      <div class="aw-ledger-cell">
        <div class="aw-ledger-label">付费账号数 (去重)</div>
        <div class="aw-ledger-value">{{ formatInt(summary.paying_users) }}</div>
        <div class="aw-ledger-meta"><span>人均 {{ summary.orders_per_payer.toFixed(2) }} 单</span></div>
      </div>
      <div class="aw-ledger-cell">
        <div class="aw-ledger-label">商品条目数</div>
        <div class="aw-ledger-value">{{ formatInt(payload?.total ?? 0) }}</div>
        <div class="aw-ledger-meta"><span>未上报字段归入“未上报商品”</span></div>
      </div>
    </div>

    <div class="aw-split">
      <section class="aw-panel">
        <div class="aw-panel-head">
          <div class="aw-panel-title">Top 10 商品营收排行</div>
        </div>
        <div class="aw-panel-body">
          <AnalyticsChart :option="barOption" height="270px" :loading="loading" :empty="!payload?.top_chart.bar.length" />
        </div>
      </section>
      <section class="aw-panel">
        <div class="aw-panel-head">
          <div class="aw-panel-title">营收占比环图（Top 8 + 其他）</div>
          <div class="aw-panel-sub">避免长尾商品图例重叠</div>
        </div>
        <div class="aw-panel-body">
          <AnalyticsChart :option="pieOption" height="270px" :loading="loading" :empty="!payload?.top_chart.pie.length" />
        </div>
      </section>
    </div>

    <section class="aw-panel">
      <div class="aw-panel-head" style="flex-wrap: wrap;">
        <div class="aw-toolbar">
          <el-radio-group v-model="granularity" size="small" @change="page = 1">
            <el-radio-button value="summary">汇总统计</el-radio-button>
            <el-radio-button value="daily">按日统计</el-radio-button>
          </el-radio-group>
          <el-input v-model="keyword" size="small" placeholder="搜索商品ID或名称" clearable style="width: 190px;" @keyup.enter="searchNow" @clear="searchNow" />
          <el-button size="small" @click="searchNow">搜索</el-button>
          <el-select v-model="sortBy" size="small" style="width: 112px;">
            <el-option value="revenue" label="按金额排序" />
            <el-option value="orders" label="按次数排序" />
            <el-option value="payers" label="按人数排序" />
          </el-select>
          <el-select v-model="sortOrder" size="small" style="width: 82px;">
            <el-option value="desc" label="降序" />
            <el-option value="asc" label="升序" />
          </el-select>
        </div>
        <el-button size="small" :loading="exporting" @click="handleExport">导出 CSV</el-button>
      </div>
      <div class="aw-panel-body" style="padding: 0;">
        <el-table :data="rows" v-loading="loading" size="small" border style="width: 100%;" max-height="420">
          <el-table-column v-if="granularity === 'daily'" prop="stat_date" label="日期" width="108" fixed="left" />
          <el-table-column prop="product_name" label="商品名称 / ID" min-width="210" fixed="left">
            <template #default="{ row }">
              <div style="font-weight: 500;">{{ row.product_name }}</div>
              <div v-if="row.product_id" class="aw-mono" style="font-size: 11px; color: var(--aw-ink-3);">{{ row.product_id }}</div>
            </template>
          </el-table-column>
          <el-table-column prop="paid_orders" label="订单次数" align="right" min-width="90">
            <template #default="{ row }"><span class="aw-num">{{ formatInt(row.paid_orders) }}</span></template>
          </el-table-column>
          <el-table-column prop="order_share_pct" label="次数占比" align="right" min-width="88">
            <template #default="{ row }"><span class="aw-num">{{ formatPercent(row.order_share_pct) }}</span></template>
          </el-table-column>
          <el-table-column prop="paying_users" label="付费人数" align="right" min-width="88">
            <template #default="{ row }"><span class="aw-num">{{ formatInt(row.paying_users) }}</span></template>
          </el-table-column>
          <el-table-column prop="payer_share_pct" label="人数占比" align="right" min-width="88">
            <template #default="{ row }"><span class="aw-num">{{ formatPercent(row.payer_share_pct) }}</span></template>
          </el-table-column>
          <el-table-column prop="orders_per_payer" label="人均次数" align="right" min-width="86">
            <template #default="{ row }"><span class="aw-num">{{ row.orders_per_payer.toFixed(2) }}</span></template>
          </el-table-column>
          <el-table-column prop="revenue_cent" label="充值金额(元)" align="right" min-width="112">
            <template #default="{ row }"><span class="aw-num">¥{{ formatYuanFromCent(row.revenue_cent) }}</span></template>
          </el-table-column>
          <el-table-column prop="revenue_share_pct" label="金额占比" min-width="148">
            <template #default="{ row }">
              <div class="aw-share-wrap">
                <div class="aw-share-track"><div class="aw-share-fill" :style="{ width: `${Math.min(100, row.revenue_share_pct)}%` }" /></div>
                <span class="aw-num" style="width: 50px; text-align: right;">{{ formatPercent(row.revenue_share_pct) }}</span>
              </div>
            </template>
          </el-table-column>
          <el-table-column prop="avg_order_yuan" label="均单(元)" align="right" min-width="88">
            <template #default="{ row }"><span class="aw-num">¥{{ formatYuan(row.avg_order_yuan) }}</span></template>
          </el-table-column>
        </el-table>
        <div style="display: flex; justify-content: flex-end; padding: 10px 14px; border-top: 1px solid var(--aw-line);">
          <el-pagination
            v-model:current-page="page"
            v-model:page-size="pageSize"
            :page-sizes="[20, 50, 100]"
            layout="total, sizes, prev, pager, next"
            :total="payload?.total ?? 0"
            size="small"
          />
        </div>
      </div>
    </section>
  </div>
</template>
