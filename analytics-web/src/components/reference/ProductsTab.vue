<script setup lang="ts">
import { can } from '../../auth/authStore'
import { computed, ref } from 'vue'
import { useReferenceQuery } from './useReferenceQuery'
import { ElMessage } from 'element-plus'
import { analyticsApi, extractErrorMessage } from '../../api/client'
import type { ECOption } from '../../echarts'
import type {
  GlobalContextState,
  ProductGranularity,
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

const exporting = ref(false)
const appliedKeyword = ref('')
const searchPending = computed(() => keyword.value.trim() !== appliedKeyword.value)
const { data: payload, loading, error, reload } = useReferenceQuery(
  props,
  () => searchPending.value ? null : {
    granularity: granularity.value,
    keyword: appliedKeyword.value,
    sort_by: sortBy.value,
    sort_order: sortOrder.value,
    page_size: pageSize.value
  },
  filter => analyticsApi.getProductRevenue({ ...filter, page: page.value }),
  err => extractErrorMessage(err, '加载商品/礼包营收失败'),
  page
)

const rows = computed<ProductRevenueRow[]>(() => payload.value?.rows ?? [])
const summary = computed<ProductRevenueRow | null>(() => payload.value?.summary ?? null)

const barOption = computed<ECOption | null>(() => {
  const bar = payload.value?.top_chart.bar ?? []
  if (!bar.length) return null
  const ordered = [...bar].reverse()
  return {
    tooltip: {
      trigger: 'axis',
      axisPointer: { type: 'shadow' },
      formatter: (params: unknown) => {
        const list = Array.isArray(params) ? params : [params]
        const first = list[0] as { data?: { fullLabel?: string; value?: number; share?: number; orders?: number } } | undefined
        const d = first?.data
        if (!d) return ''
        return `${d.fullLabel ?? ''}<br/>充值金额：¥${formatYuan(d.value ?? 0)}<br/>金额占比：${formatPercent(d.share ?? 0)}<br/>成功订单：${formatInt(d.orders ?? 0)} 笔`
      }
    },
    grid: { left: 10, right: 115, top: 10, bottom: 10, containLabel: true },
    xAxis: {
      type: 'value',
      axisLabel: { color: '#64748b', fontSize: 11, formatter: '¥{value}' },
      splitLine: { lineStyle: { color: '#f1f5f9' } }
    },
    yAxis: {
      type: 'category',
      data: ordered.map(x => x.label.length > 24 ? `${x.label.slice(0, 24)}…` : x.label),
      axisLabel: { color: '#334155', fontSize: 11.5 }
    },
    series: [
      {
        name: '充值金额(元)',
        type: 'bar',
        barMaxWidth: 18,
        itemStyle: { color: '#1d4ed8', borderRadius: [0, 3, 3, 0] },
        label: {
          show: true,
          position: 'right',
          color: '#475569',
          fontSize: 11,
          formatter: (params: unknown) => {
            const d = (params as { data?: { value?: number; share?: number } }).data
            if (!d) return ''
            return `¥${formatYuan(d.value ?? 0)} (${formatPercent(d.share ?? 0)})`
          }
        },
        data: ordered.map(x => ({
          value: Number((x.revenue_cent / 100).toFixed(2)),
          share: x.revenue_share_pct,
          orders: x.paid_orders,
          fullLabel: x.label
        }))
      }
    ]
  }
})

function searchNow() {
  appliedKeyword.value = keyword.value.trim()
  page.value = 1
  reload()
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
      search: appliedKeyword.value
    })
    saveBlob(res.blob, res.filename)
    ElMessage.success(`已导出 ${res.filename}`)
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '导出商品营收失败'))
  } finally {
    exporting.value = false
  }
}

defineExpose({ reload: () => searchPending.value ? searchNow() : reload() })
</script>

<template>
  <div class="aw-fill-col">
    <div v-if="error" class="aw-reference-error" role="alert" style="flex-shrink: 0;">{{ error }}</div>
    <div v-if="searchPending" class="aw-panel-sub" style="flex-shrink: 0;">按回车键或点击搜索以应用关键词。</div>
    <section class="aw-panel aw-panel--compact" style="flex-shrink: 0;">
      <div class="aw-panel-head" style="flex-wrap: wrap; gap: 10px;">
        <div class="aw-panel-title">Top 10 商品营收排行</div>
        <div v-if="summary" class="aw-toolbar" style="font-size: 12px; color: var(--aw-ink-2); gap: 8px; flex-wrap: wrap;">
          <span>{{ appliedKeyword ? '命中充值' : '周期充值' }} <strong class="aw-num" style="color: var(--aw-ink);">¥{{ formatYuanFromCent(summary.revenue_cent) }}</strong></span>
          <span style="color: var(--aw-line-strong, #cbd5e1);">·</span>
          <span><strong class="aw-num" style="color: var(--aw-ink);">{{ formatInt(summary.paid_orders) }}</strong> 笔 (均单 ¥{{ formatYuan(summary.avg_order_yuan) }})</span>
          <span style="color: var(--aw-line-strong, #cbd5e1);">·</span>
          <span>付费账号 <strong class="aw-num" style="color: var(--aw-ink);">{{ formatInt(summary.paying_users) }}</strong> 人 (人均 {{ summary.orders_per_payer.toFixed(2) }} 单)</span>
          <span style="color: var(--aw-line-strong, #cbd5e1);">·</span>
          <span><strong class="aw-num" style="color: var(--aw-ink);">{{ formatInt(payload?.total ?? 0) }}</strong> 个商品</span>
        </div>
      </div>
      <div class="aw-panel-body">
        <AnalyticsChart :option="barOption" height="175px" :loading="loading" :empty="!payload?.top_chart.bar.length" />
      </div>
    </section>

    <section class="aw-panel aw-panel--compact aw-panel-fill" style="min-height: 220px;">
      <div class="aw-panel-head" style="flex-wrap: wrap;">
        <div class="aw-toolbar">
          <el-radio-group v-model="granularity" size="small">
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
        <el-button v-if="can('report.export')" size="small" :disabled="searchPending" :loading="exporting" @click="handleExport">导出 CSV</el-button>
      </div>
      <div class="aw-panel-body aw-table-fill">
        <el-table :data="rows" v-loading="loading" size="small" border height="100%" style="width: 100%;">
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
      </div>
      <div v-if="payload" class="aw-table-footer">
        <el-pagination
          v-model:current-page="page"
          v-model:page-size="pageSize"
          :page-sizes="[20, 50, 100]"
          layout="total, sizes, prev, pager, next"
          :total="payload?.total ?? 0"
          size="small"
        />
      </div>
    </section>
  </div>
</template>
