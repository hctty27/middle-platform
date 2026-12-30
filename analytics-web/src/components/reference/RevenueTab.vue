<script setup lang="ts">
import { datedFilter } from '../../utils/filters'
import { can } from '../../auth/authStore'
import { computed, ref } from 'vue'
import { useReferenceQuery } from './useReferenceQuery'
import { ElMessage } from 'element-plus'
import { analyticsApi, extractErrorMessage } from '../../api/client'
import type { ECOption } from '../../echarts'
import type { GlobalContextState, PayTierMode } from '../../types/analytics'
import { formatInt, formatPercent, formatYuan, formatYuanFromCent, saveBlob } from '../../utils/format'
import AnalyticsChart from '../AnalyticsChart.vue'
import ProductsTab from './ProductsTab.vue'

const props = defineProps<{ ctx: GlobalContextState; authenticated: boolean }>()

const subTab = ref<'channels' | 'tiers' | 'products' | 'monthly'>('channels')
const tierMode = ref<PayTierMode>('order')
const months = ref(6)
const productsRef = ref<InstanceType<typeof ProductsTab> | null>(null)
const { data, loading, error, reload } = useReferenceQuery(
  props,
  () => subTab.value === 'products' ? null : { tab: subTab.value, mode: tierMode.value, months: months.value },
  async (filter, signal) => {
    if (filter.tab === 'channels') return { channels: await analyticsApi.getChannelRevenue(filter, { signal }) }
    if (filter.tab === 'tiers') return { tiers: await analyticsApi.getPayTiers(filter, { signal }) }
    return { monthly: await analyticsApi.getMonthlyRevenue(filter, { signal }) }
  },
  err => extractErrorMessage(err, '加载营收分析失败')
)
const channelData = computed(() => data.value?.channels)
const tierData = computed(() => data.value?.tiers)
const monthlyData = computed(() => data.value?.monthly)

const channelRows = computed(() => channelData.value ? [{ ...channelData.value.summary, channel_app_name: '全部渠道汇总' }, ...channelData.value.rows] : [])

const monthlyOption = computed<ECOption | null>(() => {
  const totals = monthlyData.value?.monthly_totals ?? []
  if (!totals.length) return null
  return {
    tooltip: { trigger: 'axis' },
    grid: { left: 16, right: 16, top: 26, bottom: 10, containLabel: true },
    xAxis: { type: 'category', data: totals.map(t => t.month), axisLabel: { color: '#64748b', fontSize: 11 } },
    yAxis: { type: 'value', axisLabel: { color: '#64748b', fontSize: 11, formatter: '¥{value}' }, splitLine: { lineStyle: { color: '#f1f5f9' } } },
    series: [{ name: '月充值(元)', type: 'bar', barMaxWidth: 32, itemStyle: { color: '#1d4ed8', borderRadius: [3, 3, 0, 0] }, data: totals.map(t => Number((t.revenue_cent / 100).toFixed(2))) }]
  }
})

async function exportCurrent() {
  if (!props.ctx.gameId) return
  try {
    const report = subTab.value === 'monthly' ? 'monthly_revenue' : 'channel_revenue'
    const res = await analyticsApi.downloadExportCSV({
      ...datedFilter(props.ctx),
      report,
      months: months.value
    })
    saveBlob(res.blob, res.filename)
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '导出营收报表失败'))
  }
}

defineExpose({ reload: () => subTab.value === 'products' ? productsRef.value?.reload() : reload(), setSubTab: (t: 'channels' | 'tiers' | 'products' | 'monthly') => { subTab.value = t } })
</script>

<template>
  <div class="aw-fill-col">
    <div v-if="error" class="aw-reference-error" role="alert" style="flex-shrink: 0;">{{ error }}</div>
    <div class="aw-toolbar" style="justify-content: space-between; flex-shrink: 0;">
      <div class="aw-tabs">
        <button type="button" class="aw-tab-btn" :class="{ 'is-active': subTab === 'channels' }" @click="subTab = 'channels'">渠道表现</button>
        <button type="button" class="aw-tab-btn" :class="{ 'is-active': subTab === 'tiers' }" @click="subTab = 'tiers'">金额档位</button>
        <button type="button" class="aw-tab-btn" :class="{ 'is-active': subTab === 'products' }" @click="subTab = 'products'">商品/礼包</button>
        <button type="button" class="aw-tab-btn" :class="{ 'is-active': subTab === 'monthly' }" @click="subTab = 'monthly'">月度趋势</button>
      </div>
      <div v-if="subTab === 'channels' || subTab === 'monthly'" class="aw-toolbar">
        <el-radio-group v-if="subTab === 'monthly'" v-model="months" size="small">
          <el-radio-button :value="6">近 6 月</el-radio-button>
          <el-radio-button :value="12">近 12 月</el-radio-button>
        </el-radio-group>
        <el-button v-if="can('report.export')" size="small" @click="exportCurrent">导出 CSV</el-button>
      </div>
      <el-radio-group v-else-if="subTab === 'tiers'" v-model="tierMode" size="small">
        <el-radio-button value="order">按单笔金额</el-radio-button>
        <el-radio-button value="user">按用户累计</el-radio-button>
      </el-radio-group>
    </div>

    <ProductsTab v-if="subTab === 'products'" ref="productsRef" :ctx="ctx" :authenticated="authenticated" />

    <section v-else-if="subTab === 'channels'" class="aw-panel aw-panel--compact aw-panel-fill">
      <div class="aw-panel-body aw-table-fill">
        <el-table
          :data="channelRows"
          :row-class-name="({ rowIndex }: { rowIndex: number }) => (rowIndex === 0 ? 'aw-row-summary' : '')"
          v-loading="loading"
          size="small"
          border
          height="100%"
          style="width: 100%;"
        >
          <el-table-column prop="channel_app_name" label="渠道包" min-width="160" fixed="left" />
          <el-table-column prop="dau" label="DAU" align="right" min-width="82"><template #default="{ row }"><span class="aw-num">{{ formatInt(row.dau) }}</span></template></el-table-column>
          <el-table-column prop="new_reg" label="新增注册" align="right" min-width="88"><template #default="{ row }"><span class="aw-num">{{ formatInt(row.new_reg) }}</span></template></el-table-column>
          <el-table-column prop="revenue_cent" label="充值(元)" align="right" min-width="106"><template #default="{ row }"><span class="aw-num">¥{{ formatYuanFromCent(row.revenue_cent) }}</span></template></el-table-column>
          <el-table-column prop="revenue_share" label="占比" align="right" min-width="82"><template #default="{ row }"><span class="aw-num">{{ formatPercent(row.revenue_share) }}</span></template></el-table-column>
          <el-table-column prop="paid_orders" label="订单数" align="right" min-width="82"><template #default="{ row }"><span class="aw-num">{{ formatInt(row.paid_orders) }}</span></template></el-table-column>
          <el-table-column prop="pay_rate" label="付费率" align="right" min-width="84"><template #default="{ row }"><span class="aw-num">{{ formatPercent(row.pay_rate) }}</span></template></el-table-column>
          <el-table-column prop="arpu" label="ARPU" align="right" min-width="84"><template #default="{ row }"><span class="aw-num">¥{{ formatYuan(row.arpu) }}</span></template></el-table-column>
          <el-table-column prop="arppu" label="ARPPU" align="right" min-width="84"><template #default="{ row }"><span class="aw-num">¥{{ formatYuan(row.arppu) }}</span></template></el-table-column>
        </el-table>
      </div>
    </section>

    <section v-else-if="subTab === 'tiers'" class="aw-panel aw-panel--compact aw-panel-fill">
      <div class="aw-panel-body aw-table-fill">
        <el-table :data="tierData?.rows ?? []" v-loading="loading" size="small" border height="100%" style="width: 100%;">
          <el-table-column prop="label" label="金额区间" min-width="140" />
          <el-table-column prop="orders" label="订单数" align="right"><template #default="{ row }"><span class="aw-num">{{ formatInt(row.orders) }}</span></template></el-table-column>
          <el-table-column prop="order_share" label="订单占比" align="right"><template #default="{ row }"><span class="aw-num">{{ formatPercent(row.order_share) }}</span></template></el-table-column>
          <el-table-column prop="paying_users" label="付费人数" align="right"><template #default="{ row }"><span class="aw-num">{{ formatInt(row.paying_users) }}</span></template></el-table-column>
          <el-table-column prop="revenue_cent" label="金额(元)" align="right"><template #default="{ row }"><span class="aw-num">¥{{ formatYuanFromCent(row.revenue_cent) }}</span></template></el-table-column>
          <el-table-column prop="revenue_share" label="金额占比" align="right"><template #default="{ row }"><span class="aw-num">{{ formatPercent(row.revenue_share) }}</span></template></el-table-column>
          <el-table-column prop="avg_order_yuan" label="均单(元)" align="right"><template #default="{ row }"><span class="aw-num">¥{{ formatYuan(row.avg_order_yuan) }}</span></template></el-table-column>
        </el-table>
      </div>
    </section>

    <div v-else class="aw-fill-col">
      <el-alert v-if="monthlyData?.window_note" type="info" :closable="false" :title="monthlyData.window_note" show-icon style="flex-shrink: 0;" />
      <section class="aw-panel aw-panel--compact" style="flex-shrink: 0;">
        <div class="aw-panel-head"><div class="aw-panel-title">月度充值趋势</div></div>
        <div class="aw-panel-body">
          <AnalyticsChart :option="monthlyOption" height="190px" :loading="loading" :empty="!monthlyData?.monthly_totals?.length" />
        </div>
      </section>
      <section class="aw-panel aw-panel--compact aw-panel-fill">
        <div class="aw-panel-body aw-table-fill">
          <el-table :data="monthlyData?.monthly_totals ?? []" v-loading="loading" size="small" border height="100%" style="width: 100%;">
            <el-table-column prop="month" label="月份" width="110" />
            <el-table-column prop="dau" label="月活" align="right"><template #default="{ row }"><span class="aw-num">{{ formatInt(row.dau) }}</span></template></el-table-column>
            <el-table-column prop="new_reg" label="新增注册" align="right"><template #default="{ row }"><span class="aw-num">{{ formatInt(row.new_reg) }}</span></template></el-table-column>
            <el-table-column prop="revenue_cent" label="充值(元)" align="right"><template #default="{ row }"><span class="aw-num">¥{{ formatYuanFromCent(row.revenue_cent) }}</span></template></el-table-column>
            <el-table-column prop="paying_users" label="付费账号" align="right"><template #default="{ row }"><span class="aw-num">{{ formatInt(row.paying_users) }}</span></template></el-table-column>
            <el-table-column prop="pay_rate" label="付费率" align="right"><template #default="{ row }"><span class="aw-num">{{ formatPercent(row.pay_rate) }}</span></template></el-table-column>
            <el-table-column prop="arpu" label="ARPU" align="right"><template #default="{ row }"><span class="aw-num">¥{{ formatYuan(row.arpu) }}</span></template></el-table-column>
            <el-table-column prop="arppu" label="ARPPU" align="right"><template #default="{ row }"><span class="aw-num">¥{{ formatYuan(row.arppu) }}</span></template></el-table-column>
          </el-table>
        </div>
      </section>
    </div>
  </div>
</template>
