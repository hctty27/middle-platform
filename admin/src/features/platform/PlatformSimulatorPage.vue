<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { apiErrorMessage, sdkApi, sdkAdminApi, sdkServiceApi } from '../../api/http'
import { buildAdReward, formatPowerShellCurl, isProductionMutation, testOrderEnvironment, type RequestSnapshot } from './requestPreview'
import { generateNonce, signPaymentCallback, signServiceRequest } from './signature'

type Environment = 'test' | 'review' | 'prod'
type ApiKey = 'role_query' | 'server_query' | 'role_control' | 'ad_reward' | 'payment_callback'
type ServiceApiKey = Exclude<ApiKey, 'payment_callback' | 'ad_reward'>
type RoleControlType = 'close' | 'unClose' | 'lock' | 'unLock'
type RequestBody = Record<string, string | number>

interface ChannelApp {
  id: number
  code: string
  name: string
  status: number
  config: string
}

interface RequestDraft extends RequestSnapshot {
  signatureValues: string[]
  payment?: { orderNo: string; gameOrderId: string }
}

interface RequestResult extends RequestSnapshot {
  status: number | null
  durationMs: number
  responseBody: string
  error?: string
  acknowledged?: boolean
  preview?: boolean
  unsignedReason?: string
  orderEnvironment?: string
}

interface ServicePayload {
  path: string
  body: RequestBody
  signatureValues: string[]
}

const props = defineProps<{ gameId: number | null }>()

const apps = ref<ChannelApp[]>([])
const selectedAppCode = ref('')
const environment = ref<Environment>('test')
const activeApi = ref<ApiKey>('role_query')
const loadingApps = ref(false)
const action = ref<'preview' | 'send' | null>(null)
const allowPaymentCallback = ref(false)
const currentResult = ref<RequestResult | null>(null)
let appRequestSequence = 0
let requestRevision = 0

const roleQuery = ref({
  openId: '',
  roleId: '',
  originalServerId: '',
  currentServerId: '',
  extension: ''
})
const serverQuery = ref({
  originalServerId: '',
  currentServerId: '',
  page: '1',
  pageSize: '',
  zonekey: ''
})
const roleControl = ref({
  type: 'close' as RoleControlType,
  serverId: '',
  openId: '',
  roleId: '',
  roleName: '',
  ip: '',
  duration: '3600',
  describe: '',
  extension: ''
})
const adReward = ref({ openId: '', adUnitId: '', logId: '', logIdAsNumber: false, serverId: '', ext: '' })
const paymentCallback = ref({
  orderNo: 'P' + Date.now(),
  gameOrderId: '',
  amount: '600',
  attach: '',
  paidAt: ''
})

const selectedApp = computed(() => apps.value.find(item => item.code === selectedAppCode.value) ?? null)

function readAppSecret(app: ChannelApp | null): string {
  if (!app) return ''
  try {
    const config = JSON.parse(app.config) as { appSecret?: unknown }
    return typeof config.appSecret === 'string' ? config.appSecret : ''
  } catch {
    return ''
  }
}

const appSecret = computed(() => readAppSecret(selectedApp.value))
const productionMutation = computed(() => isProductionMutation(activeApi.value, environment.value))
const canPreview = computed(() => !!props.gameId && !loadingApps.value && !!selectedApp.value)
const unsignedReason = computed(() => {
  if (productionMutation.value) return '正式服写操作仅提供未签名预览'
  if (selectedApp.value?.status !== 1) return '当前渠道应用已停用'
  if (!appSecret.value) return '当前渠道应用未配置 appSecret'
  if (activeApi.value === 'payment_callback' && !allowPaymentCallback.value) return '确认隔离测试订单后，可核验订单环境并生成签名'
  return ''
})
const canSend = computed(() => canPreview.value && !unsignedReason.value)
const previewCurl = computed(() => {
  const result = currentResult.value
  return result?.preview && result.headers['x-signature'] && !unsignedReason.value ? formatPowerShellCurl(result) : ''
})
const sdkServiceBaseUrl = computed(() => sdkServiceApi.defaults.baseURL || '/api/service')
const sdkCoreBaseUrl = computed(() => sdkApi.defaults.baseURL || '/api/core')

function resolveUrl(baseUrl: string, path: string): string {
  const base = new URL(baseUrl.replace(/\/+$/, '') + '/', window.location.href)
  return new URL(path.replace(/^\/+/, ''), base).toString()
}

function parseInteger(raw: string, label: string, min: number, max: number): number {
  const value = raw.trim()
  if (!/^\d+$/.test(value)) throw new Error(label + '必须是整数')
  const number = Number(value)
  if (!Number.isSafeInteger(number) || number < min || number > max) {
    throw new Error(label + '范围必须为 ' + min + ' 到 ' + max)
  }
  return number
}

function addOptional(body: RequestBody, values: string[], key: string, raw: string): void {
  values.push(raw)
  if (raw !== '') body[key] = raw
}

function buildServicePayload(key: ServiceApiKey): ServicePayload {
  if (key === 'role_query') {
    const body: RequestBody = {}
    const values: string[] = []
    addOptional(body, values, 'open_id', roleQuery.value.openId)
    addOptional(body, values, 'role_id', roleQuery.value.roleId)
    addOptional(body, values, 'original_server_id', roleQuery.value.originalServerId)
    addOptional(body, values, 'current_server_id', roleQuery.value.currentServerId)
    addOptional(body, values, 'extension', roleQuery.value.extension)
    if (!values.slice(0, 4).some(value => value.trim() !== '')) {
      throw new Error('open_id、role_id、original_server_id、current_server_id 至少填写一项')
    }
    return { path: 'role/query', body, signatureValues: values }
  }

  if (key === 'server_query') {
    const page = parseInteger(serverQuery.value.page, 'page', 1, 1000000)
    const body: RequestBody = { page }
    const values: string[] = []
    addOptional(body, values, 'original_server_id', serverQuery.value.originalServerId)
    addOptional(body, values, 'current_server_id', serverQuery.value.currentServerId)
    values.push(String(page))

    const pageSizeRaw = serverQuery.value.pageSize.trim()
    if (pageSizeRaw) {
      const pageSize = parseInteger(pageSizeRaw, 'page_size', 1, 1000)
      body.page_size = pageSize
      values.push(String(pageSize))
    }
    addOptional(body, values, 'zonekey', serverQuery.value.zonekey)
    return { path: 'server/query', body, signatureValues: values }
  }

  const input = roleControl.value
  const body: RequestBody = { type: input.type }
  const values: string[] = [input.type]
  addOptional(body, values, 'server_id', input.serverId)
  addOptional(body, values, 'open_id', input.openId)
  addOptional(body, values, 'role_id', input.roleId)
  addOptional(body, values, 'role_name', input.roleName)
  addOptional(body, values, 'ip', input.ip)

  const durationRaw = input.duration.trim()
  if (durationRaw) {
    const duration = parseInteger(durationRaw, 'duration', 0, 9007199254740991)
    body.duration = duration
    values.push(String(duration))
  } else if (input.type === 'close' || input.type === 'lock') {
    throw new Error('封号和禁言必须填写 duration')
  }

  addOptional(body, values, 'describe', input.describe)
  addOptional(body, values, 'extension', input.extension)

  if (![input.openId, input.roleId, input.roleName, input.ip].some(value => value.trim())) {
    throw new Error('open_id、role_id、role_name、ip 至少填写一项')
  }
  return { path: 'role/control', body, signatureValues: values }
}

function validateOrderId(value: string, label: string): string {
  const id = value.trim()
  if (!/^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$/.test(id)) throw new Error(label + '格式无效')
  return id
}

function validatePaymentCallback(): {
  orderNo: string
  gameOrderId: string
  amount: number
  attach: string
  paidAt: string
} {
  const orderNo = validateOrderId(paymentCallback.value.orderNo, '平台订单号')
  const gameOrderId = validateOrderId(paymentCallback.value.gameOrderId, '游戏订单号')
  const amount = parseInteger(paymentCallback.value.amount, '金额（分）', 1, Number.MAX_SAFE_INTEGER)
  const attach = paymentCallback.value.attach
  if (new TextEncoder().encode(attach).byteLength > 4096) throw new Error('attach 超过 4096 字节')

  const paidAtInput = paymentCallback.value.paidAt.trim() || new Date().toISOString()
  const rfc3339 = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/
  if (!rfc3339.test(paidAtInput) || !Number.isFinite(Date.parse(paidAtInput))) {
    throw new Error('paid_at 必须是 RFC3339 时间格式')
  }
  const paidAt = new Date(paidAtInput).toISOString().replace(/\.\d{3}Z$/, 'Z')
  return { orderNo, gameOrderId, amount, attach, paidAt }
}

function buildDraft(apiKey: ApiKey, appCode: string): RequestDraft {
  if (apiKey === 'payment_callback') {
    if (!/^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$/.test(appCode)) {
      throw new Error('当前 AppID 不符合 SDK Core 支付回调接口要求')
    }
    const { orderNo, gameOrderId, amount, attach, paidAt } = validatePaymentCallback()
    return {
      url: resolveUrl(sdkCoreBaseUrl.value, 'pay/notify/' + encodeURIComponent(appCode)),
      headers: { 'Content-Type': 'application/json' },
      requestBody: JSON.stringify({ order_no: orderNo, game_order_id: gameOrderId, amount, attach, paid_at: paidAt }),
      signatureValues: [],
      payment: { orderNo, gameOrderId }
    }
  }

  if (!/^[A-Za-z0-9_-]{1,128}$/.test(appCode)) throw new Error('当前 AppID 不符合 SDK Service 接口要求')
  const headers = { 'Content-Type': 'application/json', 'x-app-id': appCode }
  if (apiKey === 'ad_reward') {
    return { url: resolveUrl(sdkServiceBaseUrl.value, 'ad/reward/' + environment.value), headers, ...buildAdReward(adReward.value) }
  }
  const { path, body, signatureValues } = buildServicePayload(apiKey)
  return { url: resolveUrl(sdkServiceBaseUrl.value, path + '/' + environment.value), headers, requestBody: JSON.stringify(body), signatureValues }
}

async function signDraft(draft: RequestDraft, appCode: string, secret: string): Promise<RequestSnapshot> {
  const timestamp = String(Math.floor(Date.now() / 1000))
  const nonce = generateNonce()
  const signature = draft.payment
    ? await signPaymentCallback(secret, draft.payment.orderNo, draft.payment.gameOrderId, nonce, timestamp)
    : await signServiceRequest(secret, appCode, timestamp, nonce, draft.signatureValues)
  return {
    url: draft.url,
    requestBody: draft.requestBody,
    headers: { ...draft.headers, 'x-timestamp': timestamp, 'x-nonce': nonce, 'x-signature': signature }
  }
}

async function lookupOrderEnvironment(gameId: number, appid: string, gameOrderId: string): Promise<string> {
  const { data } = await sdkAdminApi.get('/admin/orders', { params: { gameId, appid, gameOrderId, pageSize: 2 } })
    .catch(error => { throw new Error(apiErrorMessage(error, '无法核验订单环境')) })
  return testOrderEnvironment(data.data.items, appid, gameOrderId)
}

function assertCurrent(revision: number): void {
  if (revision !== requestRevision) throw new Error('请求参数已变化，请重新操作')
}

async function executeRequest(request: RequestSnapshot, payment: boolean): Promise<RequestResult> {
  const started = performance.now()
  const controller = new AbortController()
  const timeout = window.setTimeout(() => controller.abort(), 40000)
  const { headers } = request
  try {
    const response = await fetch(request.url, {
      method: 'POST',
      headers,
      body: request.requestBody,
      signal: controller.signal,
      credentials: 'omit',
      cache: 'no-store'
    })
    const responseBody = await response.text()
    return {
      status: response.status,
      durationMs: Math.round(performance.now() - started),
      url: request.url,
      headers,
      requestBody: request.requestBody,
      responseBody,
      acknowledged: payment ? response.status === 200 && responseBody === headers['x-nonce'] : undefined
    }
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error)
    return {
      status: null,
      durationMs: Math.round(performance.now() - started),
      url: request.url,
      headers,
      requestBody: request.requestBody,
      responseBody: '',
      error: '请求失败：' + message + '（请检查服务地址、反向代理、CORS 和 HTTPS 混合内容限制）'
    }
  } finally {
    window.clearTimeout(timeout)
  }
}

async function previewRequest(): Promise<void> {
  const gameId = props.gameId
  if (action.value || !gameId || !canPreview.value) return
  const revision = requestRevision
  const apiKey = activeApi.value
  const appCode = selectedAppCode.value
  const secret = appSecret.value
  const reason = unsignedReason.value
  action.value = 'preview'
  currentResult.value = null
  try {
    const draft = buildDraft(apiKey, appCode)
    const orderEnvironment = !reason && draft.payment
      ? await lookupOrderEnvironment(gameId, appCode, draft.payment.gameOrderId) : undefined
    assertCurrent(revision)
    const request = reason ? draft : await signDraft(draft, appCode, secret)
    assertCurrent(revision)
    currentResult.value = {
      url: request.url, headers: request.headers, requestBody: request.requestBody,
      status: null, durationMs: 0, responseBody: '', preview: true, unsignedReason: reason, orderEnvironment
    }
    ElMessage.success('请求已生成，尚未发送')
  } catch (error) {
    ElMessage.warning(error instanceof Error ? error.message : '请求参数不合法')
  } finally {
    action.value = null
  }
}

async function sendRequest(): Promise<void> {
  const gameId = props.gameId
  if (action.value || !gameId || !canSend.value) return
  const revision = requestRevision
  const apiKey = activeApi.value
  const appCode = selectedAppCode.value
  const secret = appSecret.value
  action.value = 'send'

  try {
    const draft = buildDraft(apiKey, appCode)
    const orderEnvironment = draft.payment
      ? await lookupOrderEnvironment(gameId, appCode, draft.payment.gameOrderId) : undefined
    assertCurrent(revision)
    const confirmation = draft.payment
      ? `确认支付？渠道 ${appCode}，订单 ${draft.payment.gameOrderId}（${orderEnvironment}）。此操作可能触发游戏服真实发货。`
      : apiKey === 'ad_reward'
        ? `确认向 ${environment.value} 环境的用户 ${adReward.value.openId} 发放激励视频奖励？超时后请先核对游戏服记录，不要直接重发。`
        : apiKey === 'role_control'
          ? `确认在 ${environment.value} 环境执行 ${roleControl.value.type}？此操作会调用真实游戏服，请确认使用测试角色。`
          : ''
    if (confirmation) {
      try {
        await ElMessageBox.confirm(confirmation, '确认发送请求', {
          type: 'warning', confirmButtonText: '确认发送', cancelButtonText: '取消'
        })
      } catch {
        return
      }
    }

    assertCurrent(revision)
    const request = await signDraft(draft, appCode, secret)
    assertCurrent(revision)
    currentResult.value = null
    const result = await executeRequest(request, !!draft.payment)
    if (revision === requestRevision) {
      if (draft.payment) allowPaymentCallback.value = false
      currentResult.value = { ...result, orderEnvironment }
    }

    if (draft.payment) {
      if (result.acknowledged) {
        ElMessage.success('支付回调已确认；游戏发货由后台 Worker 异步处理')
      } else {
        ElMessage.error(result.error || '支付回调未被正确确认，请查看响应内容')
      }
    } else if (result.status !== null && result.status >= 200 && result.status < 300) {
      ElMessage.success('请求已发送，请检查响应内容')
    } else if (apiKey === 'ad_reward' && (result.status === null || result.status >= 500)) {
      ElMessage.warning('发奖结果未确认，请先核对游戏服记录，不要直接重发')
    } else {
      ElMessage.error(result.error || '请求失败，请查看响应内容')
    }
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '请求发送失败')
  } finally {
    action.value = null
  }
}

async function copyPreviewCurl(): Promise<void> {
  const timestamp = Number(currentResult.value?.headers['x-timestamp'])
  if (!previewCurl.value || !Number.isFinite(timestamp)) return
  if (Math.floor(Date.now() / 1000) - timestamp >= 300) {
    ElMessage.warning('预览签名已过期，请重新预览请求')
    return
  }
  await copyText(previewCurl.value)
}

function prettyJSON(value: string): string {
  try {
    return JSON.stringify(JSON.parse(value), null, 2)
  } catch {
    return value
  }
}

async function copyText(value: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(value)
    ElMessage.success('已复制')
  } catch {
    ElMessage.error('复制失败，请检查浏览器剪贴板权限')
  }
}

async function loadApps(): Promise<void> {
  const request = ++appRequestSequence
  apps.value = []
  selectedAppCode.value = ''
  if (!props.gameId) {
    loadingApps.value = false
    return
  }

  loadingApps.value = true
  try {
    const { data } = await sdkAdminApi.get<ChannelApp[]>('/admin/channel-apps', {
      params: { gameId: props.gameId }
    })
    if (request !== appRequestSequence) return
    apps.value = data
    const selected = data.find(item => item.status === 1) ?? data[0]
    selectedAppCode.value = selected?.code ?? ''
  } catch (error) {
    if (request === appRequestSequence) {
      ElMessage.error(apiErrorMessage(error, '加载渠道应用失败'))
    }
  } finally {
    if (request === appRequestSequence) loadingApps.value = false
  }
}

watch([() => props.gameId, selectedAppCode, environment, activeApi, paymentCallback], () => {
  allowPaymentCallback.value = false
}, { deep: true, flush: 'sync' })

watch([() => props.gameId, selectedAppCode, environment, activeApi, allowPaymentCallback, roleQuery, serverQuery, roleControl, adReward, paymentCallback], () => {
  ++requestRevision
  currentResult.value = null
}, { deep: true, flush: 'sync' })

watch(() => props.gameId, loadApps, { immediate: true, flush: 'sync' })
onBeforeUnmount(() => {
  ++appRequestSequence
  ++requestRevision
})

watch(() => roleControl.value.type, type => {
  if (type === 'unClose' || type === 'unLock') {
    roleControl.value.duration = ''
  } else if (!roleControl.value.duration) {
    roleControl.value.duration = '3600'
  }
})
</script>

<template>
  <main class="mp-page mp-page-narrow">
    <header class="mp-page-header">
      <div>
        <h1>发行平台模拟</h1>
        <p>模拟发行平台调用中台接口，自动读取渠道密钥、生成签名并查看真实响应。</p>
      </div>
      <el-tag type="warning" effect="plain">真实接口联调</el-tag>
    </header>

    <el-alert
      v-if="!props.gameId"
      title="请先选择游戏，再选择对应的渠道应用。"
      type="info"
      show-icon
      :closable="false"
      class="simulator-alert"
    />

    <section class="mp-surface mp-surface--padded simulator-panel">
      <el-form label-position="top" autocomplete="off" class="simulator-common-form">
        <div class="simulator-common-fields">
        <el-form-item label="渠道应用" required>
          <el-select
            v-model="selectedAppCode"
            filterable
            :loading="loadingApps"
            :disabled="!props.gameId"
            placeholder="选择当前游戏的渠道应用"
            style="width: 100%"
            autocomplete="off"
          >
            <el-option
              v-for="app in apps"
              :key="app.id"
              :value="app.code"
              :label="app.name + ' (' + app.code + ')' + (app.status === 1 ? '' : ' · 已停用')"
            />
          </el-select>
        </el-form-item>
        <el-form-item v-if="activeApi !== 'payment_callback'" label="请求环境" required>
          <el-select v-model="environment" style="width: 100%">
            <el-option label="测试服（test）" value="test" />
            <el-option label="提审服（review）" value="review" />
            <el-option label="正式服（prod）" value="prod" />
          </el-select>
        </el-form-item>
        <el-form-item label="密钥状态">
          <el-tag v-if="appSecret" type="success">已读取 appSecret</el-tag>
          <el-tag v-else type="danger">未配置 appSecret</el-tag>
          <span class="simulator-help">密钥仅在当前页面内存中使用，不展示、不持久化。</span>
        </el-form-item>
        </div>
      </el-form>

      <div class="simulator-endpoints">
        <span class="mp-code">SDK Service: {{ sdkServiceBaseUrl }}</span>
        <span class="mp-code">SDK Core: {{ sdkCoreBaseUrl }}</span>
      </div>

      <el-alert
        v-if="selectedApp && selectedApp.status !== 1"
        title="当前渠道应用已停用，不能发送真实请求。"
        type="warning"
        show-icon
        :closable="false"
        class="simulator-alert"
      />
      <el-alert
        v-if="selectedApp && !appSecret"
        title="当前渠道应用配置中未找到 appSecret，请先到渠道应用配置中设置。"
        type="error"
        show-icon
        :closable="false"
        class="simulator-alert"
      />
      <el-alert
        v-if="activeApi === 'payment_callback'"
        title="充值回调会确认订单支付，并由后台 Worker 异步通知游戏服；此操作可能触发真实发货。"
        type="warning"
        show-icon
        :closable="false"
        class="simulator-alert"
      />
      <el-alert
        v-if="productionMutation"
        title="正式服写操作仅提供未签名预览，不能发送或复制 cURL。"
        type="warning"
        show-icon
        :closable="false"
        class="simulator-alert"
      />

      <el-tabs v-model="activeApi" class="simulator-tabs">
        <el-tab-pane label="角色查询" name="role_query">
          <el-form label-position="top" autocomplete="off" class="simulator-form" @submit.prevent="sendRequest">
            <div class="simulator-fields">
              <el-form-item label="open_id"><el-input v-model="roleQuery.openId" placeholder="user_10001" /></el-form-item>
              <el-form-item label="role_id"><el-input v-model="roleQuery.roleId" placeholder="role_10001" /></el-form-item>
              <el-form-item label="original_server_id"><el-input v-model="roleQuery.originalServerId" placeholder="1001" /></el-form-item>
              <el-form-item label="current_server_id"><el-input v-model="roleQuery.currentServerId" placeholder="1001" /></el-form-item>
            </div>
            <el-form-item label="extension"><el-input v-model="roleQuery.extension" placeholder="可选扩展参数" /></el-form-item>
            <p class="simulator-help">open_id、role_id、original_server_id、current_server_id 至少填写一项。</p>
          </el-form>
        </el-tab-pane>

        <el-tab-pane label="区服查询" name="server_query">
          <el-form label-position="top" autocomplete="off" class="simulator-form" @submit.prevent="sendRequest">
            <div class="simulator-fields">
              <el-form-item label="original_server_id"><el-input v-model="serverQuery.originalServerId" placeholder="1001" /></el-form-item>
              <el-form-item label="current_server_id"><el-input v-model="serverQuery.currentServerId" placeholder="1001" /></el-form-item>
              <el-form-item label="page" required><el-input v-model="serverQuery.page" type="number" min="1" /></el-form-item>
              <el-form-item label="page_size"><el-input v-model="serverQuery.pageSize" type="number" min="1" max="1000" placeholder="不填写时默认 1000" /></el-form-item>
            </div>
            <el-form-item label="zonekey"><el-input v-model="serverQuery.zonekey" placeholder="可选区服标识" /></el-form-item>
            <p class="simulator-help">page 必须提交；page_size 不填写时不会参与签名，由中台使用默认值 1000。</p>
          </el-form>
        </el-tab-pane>

        <el-tab-pane label="角色封禁/解禁" name="role_control">
          <el-form label-position="top" autocomplete="off" class="simulator-form" @submit.prevent="sendRequest">
            <div class="simulator-fields">
              <el-form-item label="操作类型" required>
                <el-select v-model="roleControl.type" style="width: 100%">
                  <el-option label="封号（close）" value="close" />
                  <el-option label="解封（unClose）" value="unClose" />
                  <el-option label="禁言（lock）" value="lock" />
                  <el-option label="解禁言（unLock）" value="unLock" />
                </el-select>
              </el-form-item>
              <el-form-item label="server_id"><el-input v-model="roleControl.serverId" placeholder="1001" /></el-form-item>
              <el-form-item label="open_id"><el-input v-model="roleControl.openId" placeholder="user_10001" /></el-form-item>
              <el-form-item label="role_id"><el-input v-model="roleControl.roleId" placeholder="role_10001" /></el-form-item>
              <el-form-item label="role_name"><el-input v-model="roleControl.roleName" placeholder="玩家名称" /></el-form-item>
              <el-form-item label="ip"><el-input v-model="roleControl.ip" placeholder="192.0.2.10" /></el-form-item>
              <el-form-item label="duration（秒）">
                <el-input v-model="roleControl.duration" type="number" min="0" placeholder="封号/禁言必填" />
              </el-form-item>
            </div>
            <el-form-item label="describe"><el-input v-model="roleControl.describe" placeholder="操作原因，可选" /></el-form-item>
            <el-form-item label="extension"><el-input v-model="roleControl.extension" placeholder="扩展参数，可选" /></el-form-item>
            <p class="simulator-help">open_id、role_id、role_name、ip 至少填写一项；封号和禁言必须填写 duration。</p>
          </el-form>
        </el-tab-pane>

        <el-tab-pane label="激励视频奖励" name="ad_reward">
          <el-form label-position="top" autocomplete="off" class="simulator-form" @submit.prevent="sendRequest">
            <div class="simulator-fields">
              <el-form-item label="平台用户 open_id" required><el-input v-model="adReward.openId" /></el-form-item>
              <el-form-item label="广告位 ad_unit_id" required><el-input v-model="adReward.adUnitId" /></el-form-item>
              <el-form-item label="观看 ID log_id"><el-input v-model="adReward.logId" /></el-form-item>
              <el-form-item label="区服 server_id"><el-input v-model="adReward.serverId" /></el-form-item>
            </div>
            <el-checkbox v-model="adReward.logIdAsNumber">将 log_id 发送为整数（默认字符串）</el-checkbox>
            <el-form-item label="透传参数 ext"><el-input v-model="adReward.ext" /></el-form-item>
            <p class="simulator-help">需开启全局及渠道环境的激励视频奖励开关，并配置大区发奖地址。超时后先核对游戏服是否已发奖，不要直接重发。</p>
          </el-form>
        </el-tab-pane>

        <el-tab-pane label="平台充值回调" name="payment_callback">
          <el-form label-position="top" autocomplete="off" class="simulator-form" @submit.prevent="sendRequest">
            <div class="simulator-fields">
              <el-form-item label="平台订单号 order_no" required>
                <el-input v-model="paymentCallback.orderNo" placeholder="P202611120001" />
              </el-form-item>
              <el-form-item label="游戏订单号 game_order_id" required>
                <el-input v-model="paymentCallback.gameOrderId" placeholder="G202611120001" />
              </el-form-item>
              <el-form-item label="金额 amount（分）" required>
                <el-input v-model="paymentCallback.amount" type="number" min="1" />
              </el-form-item>
              <el-form-item label="支付时间 paid_at（RFC3339 秒级，可留空）">
                <el-input v-model="paymentCallback.paidAt" placeholder="留空使用当前 UTC 秒级时间" />
              </el-form-item>
            </div>
            <el-form-item label="透传参数 attach">
              <el-input v-model="paymentCallback.attach" placeholder="必须与订单登记时完全一致，可为空" />
            </el-form-item>
            <el-checkbox v-model="allowPaymentCallback">
              我确认这是隔离测试订单，并了解发送或运行 cURL 可能触发真实发货
            </el-checkbox>
            <p class="simulator-help">必须先完成订单登记。签名前将核验订单所属游戏、渠道和环境；只接受测试或历史提审订单。</p>
            <p class="simulator-help">请按实际测试订单填写金额和 attach。金额异常可能进入待人工发货。</p>
            <p class="simulator-help">同一订单重试必须复用首次使用的 order_no；支付确认后不能更换平台订单号。</p>
            <p class="simulator-help">此接口不带环境路径，SDK Core 会根据 game_order 记录定位订单所属环境。</p>
            <p class="simulator-help">V1 签名仅覆盖 order_no、game_order_id、appSecret、timestamp、nonce；amount、attach、paid_at 不参与签名。paid_at 会转换为 UTC 秒级时间后发送，兼容毫秒输入并截断。后端仍会与已登记订单核对金额和透传参数。</p>
          </el-form>
        </el-tab-pane>
      </el-tabs>

      <div class="simulator-actions">
        <el-button :loading="action === 'preview'" :disabled="!canPreview || !!action" @click="previewRequest">预览请求</el-button>
        <el-button
          v-if="!productionMutation"
          type="primary"
          :loading="action === 'send'"
          :disabled="!canSend || !!action"
          @click="sendRequest"
        >
          {{ activeApi === 'payment_callback' ? '确认并发送充值回调' : activeApi === 'ad_reward' ? '确认并发送奖励' : activeApi === 'role_control' ? '确认并发送操作' : '生成签名并发送' }}
        </el-button>
        <span class="simulator-help">每次发送都会重新生成时间戳、Nonce 和签名。</span>
      </div>
    </section>

    <section v-if="currentResult" class="mp-surface mp-surface--padded simulator-panel simulator-result">
      <div class="simulator-result-heading">
        <h3>请求结果</h3>
        <div class="simulator-result-tags">
          <el-tag v-if="currentResult.preview" type="info">仅预览，未发送</el-tag>
          <el-tag v-else-if="currentResult.status !== null" :type="currentResult.status >= 200 && currentResult.status < 300 ? 'success' : 'danger'">
            HTTP {{ currentResult.status }}
          </el-tag>
          <el-tag v-else type="danger">网络错误</el-tag>
          <el-tag v-if="currentResult.acknowledged !== undefined" :type="currentResult.acknowledged ? 'success' : 'warning'">
            {{ currentResult.acknowledged ? '平台回调已确认' : '未确认' }}
          </el-tag>
          <span>{{ currentResult.durationMs }} ms</span>
        </div>
      </div>
      <p class="simulator-request-url">POST {{ currentResult.url }}</p>
      <p v-if="currentResult.orderEnvironment" class="simulator-help">已核验订单环境：{{ currentResult.orderEnvironment }}</p>
      <el-alert v-if="currentResult.unsignedReason" :title="currentResult.unsignedReason" type="info" show-icon :closable="false" />
      <el-alert v-if="currentResult.error" :title="currentResult.error" type="error" show-icon :closable="false" />
      <template v-if="previewCurl">
        <div class="simulator-result-label">
          <h4>cURL（PowerShell）</h4>
          <el-button link size="small" :disabled="!!action" @click="copyPreviewCurl">复制 cURL</el-button>
        </div>
        <p class="simulator-help">命令含短期签名，请及时运行，不要公开分享。运行会真实发送请求；签名过期后请重新预览。</p>
        <pre>{{ previewCurl }}</pre>
      </template>
      <div class="simulator-result-label">
        <h4>请求 Header</h4>
        <el-button link size="small" @click="copyText(JSON.stringify(currentResult.headers, null, 2))">复制</el-button>
      </div>
      <pre>{{ JSON.stringify(currentResult.headers, null, 2) }}</pre>
      <div class="simulator-result-label">
        <h4>请求 Body</h4>
        <el-button link size="small" @click="copyText(currentResult.requestBody)">复制</el-button>
      </div>
      <pre>{{ activeApi === 'ad_reward' ? currentResult.requestBody : prettyJSON(currentResult.requestBody) }}</pre>
      <div class="simulator-result-label">
        <h4>响应 Body</h4>
        <el-button link size="small" :disabled="!currentResult.responseBody" @click="copyText(prettyJSON(currentResult.responseBody))">复制</el-button>
      </div>
      <pre>{{ currentResult.responseBody ? prettyJSON(currentResult.responseBody) : currentResult.preview ? '尚未发送' : '（空）' }}</pre>
      <p v-if="currentResult.acknowledged" class="simulator-help">
        SDK Core 已确认支付；游戏发货由后台 Worker 异步处理，此结果不代表游戏服已经发货。
      </p>
    </section>
  </main>
</template>

<style scoped>
.simulator-panel { margin-bottom: 14px; }
.simulator-common-fields { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 16px; align-items: end; }
.simulator-common-fields :deep(.el-form-item) { margin-bottom: 10px; }
.simulator-common-form { margin-bottom: 0; }
.simulator-endpoints { display: flex; gap: 10px; flex-wrap: wrap; margin: 2px 0 14px; }
.simulator-alert { margin: 12px 0; }
.simulator-tabs :deep(.el-tabs__content) { padding-top: 12px; }
.simulator-form { max-width: 900px; }
.simulator-form :deep(.el-form-item) { margin-bottom: 15px; }
.simulator-fields { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); column-gap: 16px; }
.simulator-help { display: block; color: var(--mp-ink-muted); font-size: 12px; line-height: 1.7; }
.simulator-actions { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; margin-top: 16px; }
.simulator-result-heading, .simulator-result-tags { display: flex; align-items: center; gap: 10px; justify-content: space-between; flex-wrap: wrap; }
.simulator-result-heading h3 { font-size: 15px; font-weight: 600; margin: 0; }
.simulator-result-tags { justify-content: flex-end; color: var(--mp-ink-muted); font-size: 12px; font-variant-numeric: tabular-nums; }
.simulator-result-label { display: flex; align-items: center; justify-content: space-between; margin-top: 14px; }
.simulator-result h4 { font-size: 12px; margin: 0 0 6px; color: var(--mp-ink-secondary); }
.simulator-result pre {
  padding: 12px;
  border: 1px solid var(--mp-border);
  background: var(--mp-surface-subtle);
  border-radius: 7px;
  overflow-wrap: anywhere;
  white-space: pre-wrap;
  font-family: var(--mp-font-mono);
  font-size: 12px;
  line-height: 1.6;
}
.simulator-request-url { font-family: var(--mp-font-mono); overflow-wrap: anywhere; color: var(--mp-ink-secondary); font-size: 12px; }
@media (max-width: 760px) {
  .simulator-common-fields, .simulator-fields { grid-template-columns: 1fr; }
}
</style>
