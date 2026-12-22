<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { analyticsApi, extractErrorMessage } from '../../api/client'
import type { ECOption } from '../../echarts'
import type {
  ChannelRevenuePayload,
  GlobalContextState,
  MonthlyRevenuePayload,
  PayTierMode,
  PayTiersPayload
} from '../../types/analytics'
import { formatInt, formatPercent, formatYuan, formatYuanFromCent, saveBlob } from '../../utils/format'
import AnalyticsChart from '../AnalyticsChart.vue'
import ProductsTab from './ProductsTab.vue'

const props = defineProps<{ ctx: GlobalContextState; authenticated: boolean }>()

const subTab = ref<'channels' | 'tiers' | 'products' | 'monthly'>('channels')
const tierMode = ref<PayTierMode>('order')
const months = ref(6)
const loading = ref(false)
const channelData = ref<ChannelRevenuePayload | null>(null)
const tierData = ref<PayTiersPayload | null>(null)
const monthlyData = ref<MonthlyRevenuePayload | null>(null)
const productsRef = ref<InstanceType<typeof ProductsTab> | null>(null)
let seq = 0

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

async function load() {
  if (!props.authenticated || !props.ctx.gameId || subTab.value === 'products') return
  const curSeq = ++seq
  loading.value = true
  try {
    const base = { game_id: props.ctx.gameId, env: props.ctx.env || undefined, channel_app_ids: props.ctx.channelAppIds, server_ids: props.ctx.serverIds }
    if (subTab.value === 'channels') {
      const res = await analyticsApi.getChannelRevenue({ ...base, start_date: props.ctx.dateRange[0], end_date: props.ctx.dateRange[1] })
      if (curSeq === seq) channelData.value = res
    } else if (subTab.value === 'tiers') {
      const res = await analyticsApi.getPayTiers({ ...base, start_date: props.ctx.dateRange[0], end_date: props.ctx.dateRange[1], mode: tierMode.value })
      if (curSeq === seq) tierData.value = res
    } else if (subTab.value === 'monthly') {
      const res = await analyticsApi.getMonthlyRevenue({ ...base, months: months.value })
      if (curSeq === seq) monthlyData.value = res
    }
  } catch (err) {
    if (curSeq === seq) ElMessage.error(extractErrorMessage(err, '加载营收分析失败'))
  } finally {
    if (curSeq === seq) loading.value = false
  }
}

async function exportCurrent() {
  if (!props.ctx.gameId) return
  try {
    const report = subTab.value === 'monthly' ? 'monthly_revenue' : 'channel_revenue'
    const res = await analyticsApi.downloadExportCSV({
      game_id: props.ctx.gameId,
      env: props.ctx.env || undefined,
      channel_app_ids: props.ctx.channelAppIds,
      server_ids: props.ctx.serverIds,
      report,
      start_date: props.ctx.dateRange[0],
      end_date: props.ctx.dateRange[1],
      months: months.value
    })
    saveBlob(res.blob, res.filename)
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '导出营收报表失败'))
  }
}

watch(() => [props.authenticated, props.ctx.gameId, props.ctx.env, props.ctx.channelAppIds.join(','), props.ctx.serverIds.join(','), props.ctx.dateRange[0], props.ctx.dateRange[1], subTab.value, tierMode.value, months.value], () => { void load() }, { immediate: true })
defineExpose({ reload: () => subTab.value === 'products' ? productsRef.value?.reload() : load(), setSubTab: (t: 'channels' | 'tiers' | 'products' | 'monthly') => { subTab.value = t } })
</script>

<template>
  <div style="display: flex; flex-direction: column; gap: 12px;">
    <div class="aw-toolbar" style="justify-content: space-between;">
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
        <el-button size="small" @click="exportCurrent">导出 CSV</el-button>
      </div>
      <el-radio-group v-else-if="subTab === 'tiers'" v-model="tierMode" size="small">
        <el-radio-button value="order">按单笔金额</el-radio-button>
        <el-radio-button value="user">按用户累计</el-radio-button>
      </el-radio-group>
    </div>

    <ProductsTab v-if="subTab === 'products'" ref="productsRef" :ctx="ctx" :authenticated="authenticated" />

    <section v-else-if="subTab === 'channels'" class="aw-panel">
      <div class="aw-panel-body" style="padding: 0;">
        <el-table :data="channelRows" v-loading="loading" size="small" border max-height="540" style="width: 100%;">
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

    <section v-else-if="subTab === 'tiers'" class="aw-panel">
      <div class="aw-panel-body" style="padding: 0;">
        <el-table :data="tierData?.rows ?? []" v-loading="loading" size="small" border style="width: 100%;">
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

    <div v-else style="display: flex; flex-direction: column; gap: 12px;">
      <section class="aw-panel">
        <div class="aw-panel-head"><div class="aw-panel-title">月度充值趋势</div></div>
        <div class="aw-panel-body">
          <AnalyticsChart :option="monthlyOption" height="240px" :loading="loading" :empty="!monthlyData?.monthly_totals?.length" />
        </div>
      </section>
      <section class="aw-panel">
        <div class="aw-panel-body" style="padding: 0;">
          <el-table :data="monthlyData?.monthly_totals ?? []" v-loading="loading" size="small" border style="width: 100%;">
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
