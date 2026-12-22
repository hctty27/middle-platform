<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { sdkAdminApi, apiErrorMessage } from '../../api/http'

const props = defineProps<{ gameId: number | null }>()
interface Order {
  id: string
  appid: string
  env: string
  gameOrderId: string
  platformOrderNo: string
  amount: number
  paidAmount: number | null
  paymentStatus: number
  notifyStatus: number
  notifyAttempts: number
  createdAt: string
  paidAt: string | null
}
interface Detail extends Order {
  roleId: string | null
  originalServerId: string | null
  currentServerId: string | null
  openId: string | null
  attach: string
  lastNotifyAt: string | null
  notifySuccessAt: string | null
  nextNotifyAt: string | null
  lastNotifyError: string
}
interface Stats {
  registered: number
  paid: number
  paidAmount: string
  pending: number
  failed: number
  manualPending: number
  paidNotified: number
}
const env = ref('prod')
const appid = ref('')
const orderType = ref('gameOrderId')
const orderNo = ref('')
const payment = ref('')
const notification = ref('')
const dates = ref<[string, string] | null>(null)
const items = ref<Order[]>([])
const stats = ref<Stats | null>(null)
const nextCursor = ref('')
const cursors = ref<string[]>([''])
const active = ref<Record<string, string | number>>({})
const loading = ref(false)
const statsLoading = ref(false)
const drawer = ref(false)
const detail = ref<Detail | null>(null)
const detailLoading = ref(false)
const retrying = ref(false)
let listSeq = 0
let statSeq = 0
let detailSeq = 0
let listController: AbortController | undefined
let statController: AbortController | undefined
let detailController: AbortController | undefined

const envLabel: Record<string, string> = { prod: '正式', test: '测试', review: '测试（历史提审）' }
const displayTime = (value?: string | null) => value ? new Intl.DateTimeFormat('zh-CN', {
  timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit',
  hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false
}).format(new Date(value)) : '—'
function money(value: string | number) {
  const cents = BigInt(value)
  return '¥' + (cents / 100n).toLocaleString('zh-CN') + '.' + (cents % 100n).toString().padStart(2, '0')
}
function notifyLabel(o: Order) {
  return o.paymentStatus === 0 ? '未触发' : o.notifyStatus === 1 ? '通知成功' : o.notifyStatus === 2 ? '通知失败' : o.notifyStatus === 3 ? '待人工发货' : o.notifyStatus === 4 ? '禁止发货' : '待通知'
}
function canManual(o: Order) { return o.paymentStatus === 1 && o.notifyStatus === 3 }
function canRetry(o: Detail) {
  return o.paymentStatus === 1 && o.notifyStatus === 2 && !!o.nextNotifyAt
}
const cards = computed(() => [
  { label: '今日登记订单', value: stats.value?.registered ?? '—' },
  { label: '今日支付订单', value: stats.value?.paid ?? '—' },
  { label: '今日支付金额', value: stats.value ? money(stats.value.paidAmount) : '—' },
  { label: '已支付待通知', value: stats.value?.pending ?? '—' },
  { label: '待人工发货', value: stats.value?.manualPending ?? '—' },
  { label: '通知失败（含历史）', value: stats.value?.failed ?? '—' },
  { label: '今日支付订单通知成功率', value: stats.value?.paid ? (stats.value.paidNotified / stats.value.paid * 100).toFixed(2) + '%' : '—' }
])

function filters() {
  const params: Record<string, string | number> = { gameId: props.gameId ?? 0, pageSize: 20 }
  if (env.value) params.env = env.value
  if (appid.value.trim()) params.appid = appid.value.trim()
  if (orderNo.value.trim()) params[orderType.value] = orderNo.value.trim()
  if (payment.value !== '') params.paymentStatus = payment.value
  if (notification.value !== '') params.notifyStatus = notification.value
  if (dates.value?.[0] && dates.value?.[1]) {
    params.startTime = new Date(dates.value[0] + 'T00:00:00+08:00').toISOString()
    params.endTime = new Date(new Date(dates.value[1] + 'T00:00:00+08:00').getTime() + 86400000).toISOString()
  }
  return params
}
async function loadList(cursor = '') {
  listController?.abort()
  const seq = ++listSeq
  nextCursor.value = ''
  if (!props.gameId) { items.value = []; loading.value = false; return false }
  const controller = new AbortController()
  listController = controller
  loading.value = true
  try {
    const { data } = await sdkAdminApi.get('/admin/orders', { params: { ...active.value, ...(cursor ? { cursor } : {}) }, signal: controller.signal })
    if (seq !== listSeq) return false
    items.value = data.data.items
    nextCursor.value = data.data.nextCursor
    return true
  } catch (e) {
    if (seq === listSeq) {
      items.value = []
      ElMessage.error(apiErrorMessage(e, '查询订单失败'))
    }
    return false
  } finally {
    if (seq === listSeq) loading.value = false
  }
}
async function loadStats() {
  statController?.abort()
  const seq = ++statSeq
  const { gameId, env, appid } = active.value
  if (!gameId) { statsLoading.value = false; return }
  const controller = new AbortController()
  statController = controller
  statsLoading.value = true
  try {
    const { data } = await sdkAdminApi.get('/admin/orders/stats', { params: { gameId, env, appid }, signal: controller.signal })
    if (seq === statSeq) stats.value = data.data
  } catch (e) {
    if (seq === statSeq) ElMessage.warning(apiErrorMessage(e, '订单统计暂不可用'))
  } finally {
    if (seq === statSeq) statsLoading.value = false
  }
}
function search() {
  active.value = filters()
  cursors.value = ['']
  void loadList()
}
watch([() => active.value.gameId, () => active.value.env, () => active.value.appid], () => {
  stats.value = null
  void loadStats()
})
function reset() {
  env.value = 'prod'
  appid.value = ''
  orderNo.value = ''
  orderType.value = 'gameOrderId'
  payment.value = ''
  notification.value = ''
  dates.value = null
  search()
}
async function next() {
  const c = nextCursor.value
  if (c && await loadList(c)) cursors.value.push(c)
}
async function previous() {
  const index = cursors.value.length - 2
  if (index >= 0 && await loadList(cursors.value[index] ?? '')) cursors.value.pop()
}
async function openDetail(row: Order) {
  detailController?.abort()
  const seq = ++detailSeq
  const gameId = props.gameId
  detail.value = null
  drawer.value = true
  detailLoading.value = true
  const controller = new AbortController()
  detailController = controller
  try {
    const { data } = await sdkAdminApi.get('/admin/orders/' + encodeURIComponent(row.id), { params: { gameId }, signal: controller.signal })
    if (seq === detailSeq && gameId === props.gameId) detail.value = data.data
  } catch (e) {
    if (seq === detailSeq) ElMessage.error(apiErrorMessage(e, '查询订单详情失败'))
  } finally {
    if (seq === detailSeq) detailLoading.value = false
  }
}
async function manualFulfillment(row: Order) {
  const gameId = props.gameId
  if (!gameId || !canManual(row) || retrying.value) return
  retrying.value = true
  try {
    await ElMessageBox.confirm(`请核实平台交易后确认发货。下单金额：${money(row.amount)}；支付金额：${row.paidAmount == null ? '—' : money(row.paidAmount)}。游戏仍按下单金额发货。`, '确认手动发货', { type: 'warning', confirmButtonText: '确认发货', cancelButtonText: '取消', closeOnClickModal: false })
    if (gameId !== props.gameId) return
    await sdkAdminApi.post('/admin/orders/' + encodeURIComponent(row.id) + '/manual-fulfillment', undefined, { params: { gameId } })
    ElMessage.success('已安排人工发货')
    if (gameId === props.gameId) {
      if (drawer.value && detail.value?.id === row.id) void openDetail(row)
      void loadList(cursors.value[cursors.value.length - 1] ?? '')
      void loadStats()
    }
  } catch (e) {
    if (e !== 'cancel' && e !== 'close') ElMessage.warning(apiErrorMessage(e, '安排人工发货失败'))
  } finally { retrying.value = false }
}
async function rejectFulfillment(row: Order) {
  const gameId = props.gameId
  if (!gameId || !canManual(row) || retrying.value) return
  retrying.value = true
  try {
    const { value } = await ElMessageBox.prompt(
      `订单 ${row.gameOrderId} 将永久禁止发货，且不会自动退款。请核实交易并填写禁止原因。`,
      '确认禁止发货',
      { type: 'warning', confirmButtonText: '确认禁止', cancelButtonText: '取消',
        closeOnClickModal: false, inputPlaceholder: '请输入禁止发货原因（必填）',
        inputValidator: (value: string) => {
          const reason = (value ?? '').trim()
          return !!reason && Array.from(reason).length <= 200 && !/[\u0000-\u001f\u007f-\u009f]/.test(reason) || '请输入 1–200 字的有效原因'
        } })
    if (gameId !== props.gameId) return
    await sdkAdminApi.post('/admin/orders/' + encodeURIComponent(row.id) + '/reject-fulfillment', { reason: value.trim() }, { params: { gameId } })
    ElMessage.success('已禁止发货')
    if (gameId === props.gameId) {
      if (drawer.value && detail.value?.id === row.id) void openDetail(row)
      void loadList(cursors.value[cursors.value.length - 1] ?? '')
      void loadStats()
    }
  } catch (e) {
    if (e !== 'cancel' && e !== 'close') ElMessage.warning(apiErrorMessage(e, '禁止发货失败'))
  } finally { retrying.value = false }
}
async function retry() {
  const row = detail.value
  const gameId = props.gameId
  if (!row || !canRetry(row) || retrying.value) return
  retrying.value = true
  try {
    await ElMessageBox.confirm('将提前安排现有发货任务，不会直接发货。租约保护期内可能被拒绝。', '确认重试发货通知', { type: 'warning', confirmButtonText: '确认重试', cancelButtonText: '取消', closeOnClickModal: false })
    if (gameId !== props.gameId || detail.value?.id !== row.id) return
    await sdkAdminApi.post('/admin/orders/' + encodeURIComponent(row.id) + '/retry', undefined, { params: { gameId } })
    ElMessage.success('已安排发货补偿')
    if (props.gameId === gameId && drawer.value && detail.value?.id === row.id) {
      void openDetail(row)
      void loadList(cursors.value[cursors.value.length - 1] ?? '')
    }
  } catch (e) {
    if (e !== 'cancel' && e !== 'close') ElMessage.warning(apiErrorMessage(e, '安排补偿失败'))
  } finally {
    retrying.value = false
  }
}
function closeDetail() {
  ++detailSeq
  detailController?.abort()
  drawer.value = false
  detail.value = null
}
watch(() => props.gameId, () => { closeDetail(); reset() }, { immediate: true })
onBeforeUnmount(() => { ++listSeq; ++statSeq; ++detailSeq; listController?.abort(); statController?.abort(); detailController?.abort() })
</script>

<template>
  <main class="mp-page order-page">
    <div class="mp-page-header">
      <div>
        <h1>订单管理</h1>
        <p>当前游戏的充值订单与发货通知状态。时间统一显示北京时间，统计按渠道、环境及今日支付时间计算。</p>
      </div>
      <el-button native-type="button" :loading="statsLoading" :disabled="!active.gameId" @click="loadStats">刷新统计</el-button>
    </div>

    <div class="order-stats" v-loading="statsLoading">
      <div
        v-for="card in cards"
        :key="card.label"
        class="order-stat"
        :class="{
          'is-warning': card.label === '待人工发货' && (stats?.manualPending ?? 0) > 0,
          'is-danger': card.label === '通知失败（含历史）' && (stats?.failed ?? 0) > 0
        }"
      >
        <span>{{ card.label }}</span>
        <strong>{{ card.value }}</strong>
      </div>
    </div>

    <section class="mp-surface mp-surface--padded mp-table-panel">
      <el-form inline class="mp-filter-bar" @submit.prevent="search">
        <el-form-item label="环境">
          <el-select v-model="env" style="width: 110px">
            <el-option label="全部" value="" /><el-option label="正式" value="prod" />
            <el-option label="测试" value="test" />
          </el-select>
        </el-form-item>
        <el-form-item label="渠道"><el-input v-model="appid" placeholder="精确 AppID" clearable maxlength="128" style="width: 160px" /></el-form-item>
        <el-form-item label="支付">
          <el-select v-model="payment" style="width: 110px">
            <el-option label="全部" value="" /><el-option label="未支付" value="0" /><el-option label="已支付" value="1" />
          </el-select>
        </el-form-item>
        <el-form-item label="通知">
          <el-select v-model="notification" style="width: 120px">
            <el-option label="全部" value="" /><el-option label="待通知" value="0" /><el-option label="成功" value="1" /><el-option label="失败" value="2" /><el-option label="待人工发货" value="3" /><el-option label="禁止发货" value="4" />
          </el-select>
        </el-form-item>
        <el-form-item label="创建日期">
          <el-date-picker v-model="dates" type="daterange" value-format="YYYY-MM-DD" start-placeholder="开始日期" end-placeholder="结束日期" />
        </el-form-item>
        <el-form-item>
          <el-input v-model="orderNo" placeholder="精确订单号" clearable maxlength="128" style="width: 320px">
            <template #prepend><el-select v-model="orderType" style="width: 125px">
              <el-option label="游戏订单号" value="gameOrderId" /><el-option label="平台订单号" value="platformOrderNo" />
            </el-select></template>
          </el-input>
        </el-form-item>
        <el-form-item>
          <el-button type="primary" native-type="submit" :loading="loading" :disabled="!gameId">查询</el-button>
          <el-button @click="reset">重置</el-button>
        </el-form-item>
      </el-form>
      <p class="order-hint">日期未选时查询全部历史订单；选择日期后按所选范围查询，不限制跨度。统计按已查询的游戏、环境和 AppID 显示，不受订单号、状态及创建日期影响；刷新时可能读到 60 秒内的缓存。</p>
      <el-table height="100%" :data="items" v-loading="loading" row-key="id" stripe>
        <el-table-column label="游戏订单号" min-width="155" show-overflow-tooltip>
          <template #default="{ row }"><span class="mp-mono">{{ row.gameOrderId }}</span></template>
        </el-table-column>
        <el-table-column label="平台订单号" min-width="155" show-overflow-tooltip>
          <template #default="{ row }"><span class="mp-mono">{{ row.platformOrderNo || '—' }}</span></template>
        </el-table-column>
        <el-table-column label="AppID" min-width="115" show-overflow-tooltip>
          <template #default="{ row }"><span class="mp-code">{{ row.appid }}</span></template>
        </el-table-column>
        <el-table-column label="环境" width="68"><template #default="{ row }">{{ envLabel[row.env] ?? row.env }}</template></el-table-column>
        <el-table-column label="下单金额" min-width="92"><template #default="{ row }"><span class="mp-mono">{{ money(row.amount) }}</span></template></el-table-column>
        <el-table-column label="支付金额" min-width="92"><template #default="{ row }"><span class="mp-mono">{{ row.paidAmount == null ? '—' : money(row.paidAmount) }}</span></template></el-table-column>
        <el-table-column label="支付" width="84"><template #default="{ row }"><el-tag :type="row.paymentStatus === 1 ? 'success' : 'info'">{{ row.paymentStatus === 1 ? '已支付' : '未支付' }}</el-tag></template></el-table-column>
        <el-table-column label="发货通知" width="108"><template #default="{ row }"><el-tag :type="row.paymentStatus === 0 ? 'info' : row.notifyStatus === 1 ? 'success' : [2,4].includes(row.notifyStatus) ? 'danger' : 'warning'">{{ notifyLabel(row) }}</el-tag></template></el-table-column>
        <el-table-column label="领取次数" width="80"><template #default="{ row }"><span class="mp-mono">{{ row.notifyAttempts }}</span></template></el-table-column>
        <el-table-column label="创建时间" min-width="160"><template #default="{ row }"><span class="mp-mono">{{ displayTime(row.createdAt) }}</span></template></el-table-column>
        <el-table-column label="支付时间" min-width="160"><template #default="{ row }"><span class="mp-mono">{{ displayTime(row.paidAt) }}</span></template></el-table-column>
        <el-table-column label="操作" width="190" fixed="right"><template #default="{ row }"><el-button link type="primary" @click="openDetail(row)">详情</el-button><el-button v-if="canManual(row)" link type="warning" :disabled="retrying" @click="manualFulfillment(row)">手动发货</el-button><el-button v-if="canManual(row)" link type="danger" :disabled="retrying" @click="rejectFulfillment(row)">禁止发货</el-button></template></el-table-column>
      </el-table>
      <div class="mp-pagination">
        <el-button :disabled="cursors.length <= 1 || loading" @click="previous">上一页</el-button>
        <span>第 {{ cursors.length }} 页</span>
        <el-button :disabled="!nextCursor || loading" @click="next">下一页</el-button>
      </div>
    </section>
    <el-drawer v-model="drawer" title="订单详情" size="min(680px, 100%)" @close="closeDetail">
      <div v-loading="detailLoading">
        <el-descriptions v-if="detail" border :column="1">
          <el-descriptions-item label="游戏订单号"><span class="mp-mono">{{ detail.gameOrderId }}</span></el-descriptions-item>
          <el-descriptions-item label="角色 ID"><span class="mp-mono">{{ detail.roleId ?? '—' }}</span></el-descriptions-item>
          <el-descriptions-item label="原始区服 ID"><span class="mp-mono">{{ detail.originalServerId ?? '—' }}</span></el-descriptions-item>
          <el-descriptions-item label="当前区服 ID"><span class="mp-mono">{{ detail.currentServerId ?? '—' }}</span></el-descriptions-item>
          <el-descriptions-item label="OpenID"><span class="mp-mono">{{ detail.openId ?? '—' }}</span></el-descriptions-item>
          <el-descriptions-item label="平台订单号"><span class="mp-mono">{{ detail.platformOrderNo || '—' }}</span></el-descriptions-item>
          <el-descriptions-item label="渠道 / 环境"><span class="mp-code">{{ detail.appid }}</span> / {{ envLabel[detail.env] }}</el-descriptions-item>
          <el-descriptions-item label="下单金额"><span class="mp-mono">{{ money(detail.amount) }}</span></el-descriptions-item>
          <el-descriptions-item label="支付金额"><span class="mp-mono">{{ detail.paidAmount == null ? '—' : money(detail.paidAmount) }}</span></el-descriptions-item>
          <el-descriptions-item label="支付状态">{{ detail.paymentStatus === 1 ? '已支付' : '未支付' }}</el-descriptions-item>
          <el-descriptions-item label="发货通知">{{ notifyLabel(detail) }}</el-descriptions-item>
          <el-descriptions-item label="任务领取次数"><span class="mp-mono">{{ detail.notifyAttempts }}</span></el-descriptions-item>
          <el-descriptions-item label="创建时间"><span class="mp-mono">{{ displayTime(detail.createdAt) }}</span></el-descriptions-item>
          <el-descriptions-item label="支付时间"><span class="mp-mono">{{ displayTime(detail.paidAt) }}</span></el-descriptions-item>
          <el-descriptions-item label="最近领取时间"><span class="mp-mono">{{ displayTime(detail.lastNotifyAt) }}</span></el-descriptions-item>
          <el-descriptions-item label="通知成功时间"><span class="mp-mono">{{ displayTime(detail.notifySuccessAt) }}</span></el-descriptions-item>
          <el-descriptions-item label="下次调度 / 租约时间"><span class="mp-mono">{{ displayTime(detail.nextNotifyAt) }}</span></el-descriptions-item>
          <el-descriptions-item :label="detail.notifyStatus === 4 ? '禁止原因' : '最近通知错误'">{{ detail.lastNotifyError || '—' }}</el-descriptions-item>
          <el-descriptions-item label="透传参数"><pre class="order-attach">{{ detail.attach }}</pre></el-descriptions-item>
        </el-descriptions>
        <el-button v-if="detail && canManual(detail)" class="order-retry" type="warning" :loading="retrying" @click="manualFulfillment(detail)">手动发货</el-button>
        <el-button v-if="detail && canManual(detail)" class="order-retry" type="danger" :disabled="retrying" @click="rejectFulfillment(detail)">禁止发货</el-button>
        <el-button v-if="detail && canRetry(detail)" class="order-retry" type="warning" :loading="retrying" @click="retry">重试发货通知</el-button>
      </div>
    </el-drawer>
  </main>
</template>

<style scoped>
.order-hint { margin: 0 0 14px; color: var(--mp-ink-muted); font-size: 12px; line-height: 1.55; }
.order-stats { display: grid; grid-template-columns: repeat(7, minmax(0, 1fr)); gap: 10px; margin-bottom: 14px; }
.order-stat {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
  background: var(--mp-surface);
  border: 1px solid var(--mp-border);
  border-radius: 9px;
  padding: 12px 13px;
  box-shadow: 0 1px 2px rgba(15, 23, 42, 0.025);
}
.order-stat span { font-size: 12px; color: var(--mp-ink-muted); line-height: 1.35; }
.order-stat strong { font-size: 20px; font-weight: 700; color: var(--mp-ink); font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
@media (max-width: 1320px) {
  .order-stats { grid-template-columns: repeat(auto-fit, minmax(160px, 1fr)); }
}
@media (min-width: 851px) and (max-width: 1320px) and (max-height: 820px) {
  .order-stats { grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 6px; margin-bottom: 8px; }
  .order-stat { padding: 6px 8px; gap: 2px; }
  .order-stat strong { font-size: 16px; }
  .mp-table-panel { padding: 12px; }
  .mp-filter-bar, .order-hint { margin-bottom: 8px; }
}
.order-stat.is-warning { border-color: #fcd34d; background: #fffbeb; }
.order-stat.is-warning strong { color: #b45309; }
.order-stat.is-danger { border-color: #fca5a5; background: #fef2f2; }
.order-stat.is-danger strong { color: #b91c1c; }
.order-attach { font-family: var(--mp-font-mono); font-size: 12px; white-space: pre-wrap; overflow-wrap: anywhere; margin: 0; }
.order-retry { margin-top: 20px; }
</style>
