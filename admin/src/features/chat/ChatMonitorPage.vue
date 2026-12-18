<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import axios from 'axios'
import { apiErrorMessage, sdkAdminApi } from '../../api/http'
import { setPivot, takePivot } from '../archivePivot'
import ChatInspector from './ChatInspector.vue'
import {
  beijingInputToUTC,
  CHAT_TYPE_LIST,
  type ChannelAppSummary,
  type ChatBatchDivider,
  type ChatRecord,
  type ChatType,
  createQuickRange,
  createTodayRange,
  formatBeijingDateOnly,
  formatBeijingDateTime,
  formatBeijingTimeOnly,
  formatRechargeYuan,
  getChatTypeMeta,
  hasWatchwordHit,
  isChatArchiveEnabled,
  splitHighlightedSegments
} from './types'

const props = defineProps<{ gameId: number | null }>()
const emit = defineEmits<{ navigate: [page: 'channel_apps' | 'event_records'] }>()

const WATCHWORDS_STORAGE_KEY = 'mp_chat_watchwords_v1'
const LIVE_MAX_ROWS = 500

interface ActiveQueryParams {
  gameId: number
  env: 'prod' | 'test'
  channelAppIds?: string
  chatTypes?: string
  openId?: string
  roleId?: string
  peerRoleId?: string
  roleName?: string
  ip?: string
  serverId?: string
  serverIdMin?: string
  serverIdMax?: string
  keyword?: string
  includeRecipient?: boolean
  startTime: string
  endTime: string
}

interface FilterChip {
  key: string
  label: string
  clear: () => void
}

type QuickPreset = 'today' | number | null

const apps = ref<ChannelAppSummary[]>([])
const appsLoading = ref(false)
const showAdvanced = ref(false)
const viewMode = ref<'stream' | 'table'>('stream')

const form = reactive({
  env: 'prod' as 'prod' | 'test',
  channelAppIds: [] as number[],
  chatTypes: [] as ChatType[],
  dates: createTodayRange() as [string, string] | null,
  quickPreset: 'today' as QuickPreset,
  keyword: '',
  openId: '',
  roleId: '',
  peerRoleId: '',
  roleName: '',
  ip: '',
  serverId: '',
  serverIdMin: '',
  serverIdMax: '',
  includeRecipient: false
})

const activeQuery = ref<ActiveQueryParams | null>(null)
const items = ref<ChatRecord[]>([])
const nextCursor = ref('')
const archiveNotice = ref('')
const cursors = ref<string[]>([''])
const loading = ref(false)
const exporting = ref(false)

const liveEnabled = ref(false)
const liveIntervalSec = ref<3 | 5 | 10>(3)
const livePolling = ref(false)
const liveCursor = ref('')
const lastSyncTime = ref('')
const pendingLiveItems = ref<ChatRecord[]>([])
const batchDivider = ref<ChatBatchDivider | null>(null)
const streamContainer = ref<HTMLElement | null>(null)
const userScrolledDown = ref(false)

const selectedRecord = ref<ChatRecord | null>(null)
const isNarrowViewport = ref(typeof window !== 'undefined' ? window.innerWidth < 1200 : false)
const watchwords = ref<string[]>(loadWatchwords())
const onlyHits = ref(false)
const hitItems = computed(() => items.value.filter(row => hasWatchwordHit(row.content, watchwords.value)))
const visibleItems = computed(() => onlyHits.value ? hitItems.value : items.value)
const noHits = computed(() => onlyHits.value && items.value.length > 0 && !hitItems.value.length)
const contextAnchor = ref<ChatRecord | null>(null)
const contextRows = ref<ChatRecord[]>([])
const contextError = ref('')
const contextList = ref<HTMLElement | null>(null)
let contextController: AbortController | undefined

const newWatchword = ref('')
const suggestedWatchwords = ['拉人', '微信', 'QQ', '折扣', '退游', '代充']

let appSequence = 0
let listSequence = 0
let liveSequence = 0
let listController: AbortController | undefined
let liveController: AbortController | undefined
let liveTimer: ReturnType<typeof setTimeout> | undefined

const unarchivedApps = computed(() =>
  apps.value.filter(app => app.status === 1 && !isChatArchiveEnabled(app.config))
)

const advancedActiveCount = computed(() => {
  let count = 0
  if (form.openId.trim()) count++
  if (form.roleName.trim()) count++
  if (form.roleId.trim()) count++
  if (form.peerRoleId.trim()) count++
  if (form.ip.trim()) count++
  if (form.serverId.trim()) count++
  if (form.serverIdMin.trim() || form.serverIdMax.trim()) count++
  if (form.includeRecipient) count++
  return count
})

const filterChips = computed<FilterChip[]>(() => {
  const chips: FilterChip[] = []
  if (form.channelAppIds.length) {
    chips.push({
      key: 'channels',
      label: `渠道包: 已选 ${form.channelAppIds.length} 个`,
      clear: () => { form.channelAppIds = []; search() }
    })
  }
  if (form.chatTypes.length) {
    const names = form.chatTypes.map(t => getChatTypeMeta(t).label).join(' / ')
    chips.push({
      key: 'chatTypes',
      label: `频道: ${names}`,
      clear: () => { form.chatTypes = []; search() }
    })
  }
  if (form.keyword.trim()) {
    chips.push({
      key: 'keyword',
      label: `内容: ${form.keyword.trim()}`,
      clear: () => { form.keyword = ''; search() }
    })
  }
  if (form.peerRoleId.trim() && form.roleId.trim()) {
    chips.push({
      key: 'peer',
      label: `双人私聊: ${form.roleId.trim()} ↔ ${form.peerRoleId.trim()}`,
      clear: () => { form.peerRoleId = ''; search() }
    })
  } else if (form.roleId.trim()) {
    chips.push({
      key: 'roleId',
      label: `${form.includeRecipient ? '收发角色ID' : '角色ID'}: ${form.roleId.trim()}`,
      clear: () => { form.roleId = ''; form.includeRecipient = false; search() }
    })
  }
  if (form.openId.trim()) {
    chips.push({
      key: 'openId',
      label: `openId: ${form.openId.trim()}`,
      clear: () => { form.openId = ''; search() }
    })
  }
  if (form.roleName.trim()) {
    chips.push({
      key: 'roleName',
      label: `玩家名: ${form.roleName.trim()}`,
      clear: () => { form.roleName = ''; search() }
    })
  }
  if (form.ip.trim()) {
    chips.push({
      key: 'ip',
      label: `IP: ${form.ip.trim()}`,
      clear: () => { form.ip = ''; search() }
    })
  }
  if (form.serverId.trim()) {
    chips.push({
      key: 'serverId',
      label: `区服ID: ${form.serverId.trim()}`,
      clear: () => { form.serverId = ''; search() }
    })
  }
  if (form.serverIdMin.trim() || form.serverIdMax.trim()) {
    chips.push({
      key: 'serverRange',
      label: `区服区间: ${form.serverIdMin.trim() || '0'} ~ ${form.serverIdMax.trim() || '∞'}`,
      clear: () => { form.serverIdMin = ''; form.serverIdMax = ''; search() }
    })
  }
  return chips
})

function loadWatchwords(): string[] {
  try {
    const raw = localStorage.getItem(WATCHWORDS_STORAGE_KEY)
    if (!raw) return []
    const parsed = JSON.parse(raw) as unknown
    return Array.isArray(parsed) ? parsed.filter((x): x is string => typeof x === 'string' && x.trim() !== '') : []
  } catch {
    return []
  }
}

function saveWatchwords() {
  try {
    localStorage.setItem(WATCHWORDS_STORAGE_KEY, JSON.stringify(watchwords.value))
  } catch {
    // Ignore storage quota errors in restricted browser environments.
  }
}

function addWatchword(word?: string) {
  const clean = (word ?? newWatchword.value).trim()
  if (!clean) return
  if (!watchwords.value.some(w => w.toLowerCase() === clean.toLowerCase())) {
    watchwords.value = [...watchwords.value, clean]
    saveWatchwords()
  }
  if (!word) newWatchword.value = ''
}

function removeWatchword(word: string) {
  watchwords.value = watchwords.value.filter(w => w !== word)
  if (!watchwords.value.length) onlyHits.value = false
  saveWatchwords()
}

function resolveQuickRange(preset: Exclude<QuickPreset, null>): [string, string] {
  return preset === 'today' ? createTodayRange() : createQuickRange(preset)
}

function applyQuickRange(preset: Exclude<QuickPreset, null>) {
  form.quickPreset = preset
  form.dates = resolveQuickRange(preset)
  if (props.gameId) search()
}

function onCustomDateChange() {
  form.quickPreset = null
}

function toggleChannelType(type: ChatType) {
  if (form.chatTypes.includes(type)) {
    form.chatTypes = form.chatTypes.filter(t => t !== type)
  } else {
    form.chatTypes = [...form.chatTypes, type]
  }
  if (props.gameId) search()
}

function clearChannelTypes() {
  if (!form.chatTypes.length) return
  form.chatTypes = []
  if (props.gameId) search()
}

function stopLivePolling() {
  ++liveSequence
  if (liveTimer !== undefined) {
    clearTimeout(liveTimer)
    liveTimer = undefined
  }
  liveController?.abort()
  livePolling.value = false
}

function setLiveEnabled(enabled: boolean) {
  liveEnabled.value = enabled
  if (!enabled) {
    stopLivePolling()
    pendingLiveItems.value = []
    return
  }
  // Start live tail from page 1 using current filters so we acquire a fresh syncCursor.
  if (form.quickPreset !== null) {
    form.dates = resolveQuickRange(form.quickPreset)
  }
  void startFreshSearch(true)
}

function buildQueryParams(silent = false): ActiveQueryParams | null {
  if (!props.gameId) {
    if (!silent) ElMessage.warning('请先选择游戏')
    return null
  }
  if (!form.dates?.[0] || !form.dates?.[1]) {
    if (!silent) ElMessage.warning('请选择完整的时间范围')
    return null
  }
  const startMs = new Date(beijingInputToUTC(form.dates[0])).getTime()
  const endMs = new Date(beijingInputToUTC(form.dates[1])).getTime()
  if (Number.isNaN(startMs) || Number.isNaN(endMs) || endMs <= startMs) {
    if (!silent) ElMessage.warning('结束时间必须晚于开始时间')
    return null
  }
  if (endMs - startMs > 7 * 24 * 60 * 60 * 1000) {
    if (!silent) ElMessage.warning('单次查询时间跨度不能超过 7 天')
    return null
  }
  if (form.peerRoleId.trim() && !form.roleId.trim()) {
    if (!silent) ElMessage.warning('双人私聊筛选需同时填写角色 ID')
    return null
  }
  const minRaw = form.serverIdMin.trim()
  const maxRaw = form.serverIdMax.trim()
  if (minRaw && !/^\d+$/.test(minRaw)) {
    if (!silent) ElMessage.warning('区服最小值必须为非负整数')
    return null
  }
  if (maxRaw && !/^\d+$/.test(maxRaw)) {
    if (!silent) ElMessage.warning('区服最大值必须为非负整数')
    return null
  }
  if (minRaw && maxRaw && BigInt(minRaw) > BigInt(maxRaw)) {
    if (!silent) ElMessage.warning('区服最小值不能大于最大值')
    return null
  }

  const params: ActiveQueryParams = {
    gameId: props.gameId,
    env: form.env,
    startTime: new Date(startMs).toISOString(),
    endTime: new Date(endMs).toISOString()
  }
  if (form.channelAppIds.length) params.channelAppIds = form.channelAppIds.join(',')
  if (form.chatTypes.length) params.chatTypes = form.chatTypes.join(',')
  if (form.openId.trim()) params.openId = form.openId.trim()
  if (form.roleId.trim()) params.roleId = form.roleId.trim()
  if (form.peerRoleId.trim()) params.peerRoleId = form.peerRoleId.trim()
  if (form.roleName.trim()) params.roleName = form.roleName.trim()
  if (form.ip.trim()) params.ip = form.ip.trim()
  if (form.serverId.trim()) params.serverId = form.serverId.trim()
  if (minRaw) params.serverIdMin = minRaw
  if (maxRaw) params.serverIdMax = maxRaw
  if (form.keyword.trim()) params.keyword = form.keyword.trim()
  if (form.includeRecipient) params.includeRecipient = true
  return params
}

async function loadApps() {
  const sequence = ++appSequence
  const gameId = props.gameId
  if (!gameId) {
    apps.value = []
    form.channelAppIds = []
    appsLoading.value = false
    return
  }
  appsLoading.value = true
  try {
    const { data } = await sdkAdminApi.get<ChannelAppSummary[]>('/admin/channel-apps', { params: { gameId } })
    if (sequence !== appSequence || gameId !== props.gameId) return
    apps.value = data
    const validIds = new Set(data.map(a => a.id))
    form.channelAppIds = form.channelAppIds.filter(id => validIds.has(id))
  } catch (error) {
    if (sequence === appSequence) ElMessage.error(apiErrorMessage(error, '加载渠道应用失败'))
  } finally {
    if (sequence === appSequence) appsLoading.value = false
  }
}

async function loadHistoryPage(cursor = '', startLiveAfter = false): Promise<boolean> {
  selectedRecord.value = null
  listController?.abort()
  const sequence = ++listSequence
  const query = activeQuery.value
  nextCursor.value = ''
  if (!query || query.gameId !== props.gameId) {
    items.value = []
    loading.value = false
    return false
  }

  const controller = new AbortController()
  listController = controller
  loading.value = true
  try {
    const { data } = await sdkAdminApi.get<{
      data: { items: ChatRecord[]; nextCursor: string; syncCursor?: string; archiveNotice?: string }
    }>('/admin/chat-records', {
      params: { ...query, ...(cursor ? { cursor } : {}) },
      signal: controller.signal
    })
    if (sequence !== listSequence || query.gameId !== props.gameId) return false
    archiveNotice.value = data.data.archiveNotice ?? ''
    items.value = data.data.items
    nextCursor.value = data.data.nextCursor
    pendingLiveItems.value = []
    batchDivider.value = null
    if (cursor === '' && data.data.syncCursor) {
      liveCursor.value = data.data.syncCursor
      lastSyncTime.value = formatBeijingTimeOnly(new Date())
    }
    if (startLiveAfter && liveEnabled.value) {
      scheduleNextLivePoll(liveIntervalSec.value * 1000)
    }
    return true
  } catch (error) {
    if (axios.isCancel(error)) return false
    if (sequence === listSequence) {
      items.value = []
      ElMessage.error(apiErrorMessage(error, '查询聊天记录失败'))
      if (startLiveAfter) liveEnabled.value = false
    }
    return false
  } finally {
    if (sequence === listSequence) loading.value = false
  }
}

function scheduleNextLivePoll(delayMs: number) {
  if (!liveEnabled.value) return
  if (liveTimer !== undefined) clearTimeout(liveTimer)
  const seq = liveSequence
  liveTimer = setTimeout(() => {
    liveTimer = undefined
    if (seq !== liveSequence || !liveEnabled.value) return
    void runLivePoll(seq)
  }, delayMs)
}

function filterToLiveParams(query: ActiveQueryParams): Record<string, unknown> {
  const { startTime: _s, endTime: _e, ...rest } = query
  return rest
}

function mergeLiveRecords(incomingAsc: ChatRecord[]) {
  if (!incomingAsc.length) return
  const existingIds = new Set<string>([
    ...items.value.map(item => item.id),
    ...pendingLiveItems.value.map(item => item.id)
  ])
  // Incoming rows are ascending; display newest first.
  const freshDesc = [...incomingAsc].reverse().filter(item => !existingIds.has(item.id))
  if (!freshDesc.length) return

  if (viewMode.value === 'stream' && userScrolledDown.value) {
    pendingLiveItems.value = [...freshDesc, ...pendingLiveItems.value].slice(0, LIVE_MAX_ROWS)
    return
  }

  batchDivider.value = {
    afterRecordId: freshDesc[freshDesc.length - 1].id,
    count: freshDesc.length,
    arrivedAt: Date.now()
  }
  items.value = [...freshDesc, ...items.value].slice(0, LIVE_MAX_ROWS)
}

async function runLivePoll(expectedSeq: number) {
  const query = activeQuery.value
  if (!liveEnabled.value || !query || !liveCursor.value || query.gameId !== props.gameId) return

  liveController?.abort()
  const controller = new AbortController()
  liveController = controller
  livePolling.value = true

  try {
    const { data } = await sdkAdminApi.get<{
      data: { items: ChatRecord[]; afterCursor: string }
    }>('/admin/chat-records', {
      params: {
        ...filterToLiveParams(query),
        afterCursor: liveCursor.value,
        limit: 100
      },
      signal: controller.signal
    })
    if (expectedSeq !== liveSequence || !liveEnabled.value || query.gameId !== props.gameId) return
    if (data.data.afterCursor) liveCursor.value = data.data.afterCursor
    lastSyncTime.value = formatBeijingTimeOnly(new Date())
    mergeLiveRecords(data.data.items)
  } catch (error) {
    if (axios.isCancel(error)) return
    if (expectedSeq === liveSequence) {
      ElMessage.warning(apiErrorMessage(error, '实时拉取暂停'))
      liveEnabled.value = false
      stopLivePolling()
      return
    }
  } finally {
    if (expectedSeq === liveSequence) livePolling.value = false
  }

  if (expectedSeq === liveSequence && liveEnabled.value) {
    scheduleNextLivePoll(liveIntervalSec.value * 1000)
  }
}

async function startFreshSearch(keepLive = false) {
  if (!keepLive && liveEnabled.value) {
    liveEnabled.value = false
  }
  stopLivePolling()
  if (form.quickPreset !== null) {
    form.dates = resolveQuickRange(form.quickPreset)
  }
  const params = buildQueryParams(false)
  if (!params) {
    if (keepLive) liveEnabled.value = false
    return
  }
  activeQuery.value = params
  cursors.value = ['']
  await loadHistoryPage('', keepLive)
}

function search() {
  void startFreshSearch(liveEnabled.value)
}

function resetFilters() {
  onlyHits.value = false
  liveEnabled.value = false
  stopLivePolling()
  form.channelAppIds = []
  form.chatTypes = []
  form.quickPreset = 'today'
  form.dates = createTodayRange()
  form.keyword = ''
  form.openId = ''
  form.roleId = ''
  form.peerRoleId = ''
  form.roleName = ''
  form.ip = ''
  form.serverId = ''
  form.serverIdMin = ''
  form.serverIdMax = ''
  form.includeRecipient = false
  selectedRecord.value = null
  if (props.gameId) void startFreshSearch(false)
}

async function nextPage() {
  const cursor = nextCursor.value
  if (!cursor) return
  if (liveEnabled.value) {
    liveEnabled.value = false
    stopLivePolling()
  }
  if (await loadHistoryPage(cursor, false)) {
    cursors.value.push(cursor)
  }
}

async function prevPage() {
  const idx = cursors.value.length - 2
  if (idx < 0) return
  if (liveEnabled.value) {
    liveEnabled.value = false
    stopLivePolling()
  }
  if (await loadHistoryPage(cursors.value[idx] ?? '', false)) {
    cursors.value.pop()
  }
}

function flushPendingLive() {
  if (!pendingLiveItems.value.length) return
  const count = pendingLiveItems.value.length
  const existingIds = new Set(items.value.map(i => i.id))
  const uniquePending = pendingLiveItems.value.filter(i => !existingIds.has(i.id))
  if (uniquePending.length) {
    batchDivider.value = {
      afterRecordId: uniquePending[uniquePending.length - 1].id,
      count,
      arrivedAt: Date.now()
    }
    items.value = [...uniquePending, ...items.value].slice(0, LIVE_MAX_ROWS)
  }
  pendingLiveItems.value = []
  userScrolledDown.value = false
  streamContainer.value?.scrollTo({ top: 0, behavior: 'smooth' })
}

function onStreamScroll() {
  const el = streamContainer.value
  if (!el) return
  userScrolledDown.value = el.scrollTop > 40
  if (!userScrolledDown.value && pendingLiveItems.value.length > 0) {
    flushPendingLive()
  }
}

async function exportCSV() {
  const params = buildQueryParams(false)
  if (!params || exporting.value) return
  exporting.value = true
  try {
    const response = await sdkAdminApi.get<Blob>('/admin/chat-records/export', {
      params,
      responseType: 'blob',
      timeout: 25000
    })
    const blob = response.data
    const url = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = `chat-records-${params.gameId}-${params.env}.csv`
    document.body.appendChild(link)
    link.click()
    link.remove()
    URL.revokeObjectURL(url)
    ElMessage.success('导出成功（单次最多 10,000 条）')
  } catch (error) {
    if (axios.isAxiosError(error) && error.response?.data instanceof Blob) {
      try {
        const text = await error.response.data.text()
        const parsed = JSON.parse(text) as { message?: string }
        if (parsed.message) {
          ElMessage.error(parsed.message)
          return
        }
      } catch { /* Fall back to generic message. */ }
    }
    ElMessage.error(apiErrorMessage(error, '导出聊天记录失败'))
  } finally {
    exporting.value = false
  }
}

function pivotByRole(roleId: string, includeRecipient: boolean) {
  form.roleId = roleId
  form.peerRoleId = ''
  form.includeRecipient = includeRecipient
  showAdvanced.value = true
  search()
}

function pivotByIp(ip: string) {
  form.ip = ip
  showAdvanced.value = true
  search()
}

function showEvents(row: ChatRecord) {
  if (!props.gameId) return
  setPivot({ target: 'event_records', gameId: props.gameId, channelAppId: row.channelAppId,
    env: row.env, roleId: row.senderRoleId, serverId: row.senderServerId, at: row.eventTimeMs })
  emit('navigate', 'event_records')
}

function closeContext() {
  contextController?.abort()
  if (contextAnchor.value && liveEnabled.value) scheduleNextLivePoll(0)
  contextAnchor.value = null
}

async function showContext(row: ChatRecord) {
  if (!props.gameId) return
  stopLivePolling()
  contextAnchor.value = row
  contextRows.value = []
  contextError.value = ''
  contextController?.abort()
  const controller = new AbortController()
  contextController = controller
  try {
    const { data } = await sdkAdminApi.get<{ data: { items: ChatRecord[] } }>(
      `/admin/chat-records/${encodeURIComponent(row.id)}/context`, {
        params: { gameId: props.gameId, env: row.env, channelAppId: row.channelAppId, eventTimeMs: row.eventTimeMs },
        signal: controller.signal
      })
    if (!controller.signal.aborted) contextRows.value = data.data.items
  } catch (error) {
    if (!controller.signal.aborted) contextError.value = apiErrorMessage(error, '查询上下文失败')
  }
}

watch(contextList, list => {
  const anchor = list?.querySelector<HTMLElement>('.selected')
  if (list && anchor) list.scrollTop = anchor.offsetTop - list.clientHeight / 3
})

function pivotByServer(serverId: string) {
  form.serverId = serverId
  showAdvanced.value = true
  search()
}

function shouldShowDateSeparator(index: number): boolean {
  if (index === 0) return false
  const prev = visibleItems.value[index - 1]
  const curr = visibleItems.value[index]
  return formatBeijingDateOnly(prev.eventTimeMs) !== formatBeijingDateOnly(curr.eventTimeMs)
}

function onResize() {
  isNarrowViewport.value = window.innerWidth < 1200
}

watch(() => form.env, () => {
  if (props.gameId && form.env !== activeQuery.value?.env) void startFreshSearch(liveEnabled.value)
})

watch(liveIntervalSec, () => {
  if (liveEnabled.value) scheduleNextLivePoll(liveIntervalSec.value * 1000)
})

watch(() => props.gameId, newGameId => {
  liveEnabled.value = false
  closeContext()
  stopLivePolling()
  listController?.abort()
  selectedRecord.value = null
  activeQuery.value = null
  items.value = []
  pendingLiveItems.value = []
  batchDivider.value = null
  nextCursor.value = ''
  cursors.value = ['']
  form.channelAppIds = []
  void loadApps()
  if (newGameId) {
    const pivot = takePivot('chat_monitor', newGameId)
    if (pivot) {
      form.env = pivot.env
      form.channelAppIds = [pivot.channelAppId]
      form.roleId = pivot.roleId
      form.serverId = pivot.serverId
      form.quickPreset = null
      form.dates = [`${formatBeijingDateOnly(pivot.at)} 00:00:00`, `${formatBeijingDateOnly(pivot.at + 86400000)} 00:00:00`]
    }
    if (form.quickPreset !== null) form.dates = resolveQuickRange(form.quickPreset)
    void startFreshSearch(false)
  }
}, { immediate: true })

onMounted(() => {
  window.addEventListener('resize', onResize)
})

onBeforeUnmount(() => {
  contextController?.abort()
  ++appSequence
  ++listSequence
  stopLivePolling()
  listController?.abort()
  window.removeEventListener('resize', onResize)
})
</script>

<template>
  <main class="chat-monitor-page">
    <el-alert v-if="archiveNotice" type="warning" :closable="false" :title="archiveNotice" show-icon />
    <!-- Top Command Bar -->
    <section class="command-bar">
      <div class="command-left">
        <div class="env-switch" role="group" aria-label="运行环境">
          <button
            type="button"
            :class="{ active: form.env === 'prod' }"
            @click="form.env = 'prod'"
          >正式</button>
          <button
            type="button"
            :class="{ active: form.env === 'test' }"
            @click="form.env = 'test'"
          >测试</button>
        </div>

        <el-select
          v-model="form.channelAppIds"
          multiple
          collapse-tags
          collapse-tags-tooltip
          clearable
          filterable
          :loading="appsLoading"
          :disabled="!gameId"
          placeholder="全部渠道应用"
          style="width: 196px"
        >
          <el-option
            v-for="app in apps"
            :key="app.id"
            :label="`${app.name} (${app.code})`"
            :value="app.id"
          />
        </el-select>

        <div class="quick-range-group">
          <button
            v-for="opt in [
              { label: '今日', preset: 'today' as const },
              { label: '15m', preset: 15 },
              { label: '1h', preset: 60 },
              { label: '24h', preset: 24 * 60 },
              { label: '7d', preset: 7 * 24 * 60 }
            ]"
            :key="opt.preset"
            type="button"
            :class="{ active: form.quickPreset === opt.preset }"
            @click="applyQuickRange(opt.preset)"
          >{{ opt.label }}</button>
        </div>

        <el-date-picker
          v-model="form.dates"
          type="datetimerange"
          value-format="YYYY-MM-DD HH:mm:ss"
          format="MM-DD HH:mm:ss"
          range-separator="至"
          start-placeholder="开始时间"
          end-placeholder="结束时间"
          :default-time="[new Date(2000, 0, 1, 0, 0, 0), new Date(2000, 0, 1, 23, 59, 59)]"
          style="width: 292px"
          @change="onCustomDateChange"
        />
      </div>

      <div class="command-right">
        <div class="live-control" :class="{ active: liveEnabled }">
          <span class="live-dot" :class="{ pulsing: liveEnabled }" />
          <span class="live-label">实时监控</span>
          <el-switch
            :model-value="liveEnabled"
            size="small"
            :disabled="!gameId"
            @change="(val: string | number | boolean) => setLiveEnabled(val === true)"
          />
          <el-select
            v-model="liveIntervalSec"
            size="small"
            style="width: 64px"
            :disabled="!gameId"
          >
            <el-option label="3s" :value="3" />
            <el-option label="5s" :value="5" />
            <el-option label="10s" :value="10" />
          </el-select>
        </div>

        <el-button
          :loading="exporting"
          :disabled="!gameId"
          @click="exportCSV"
        >导出 CSV</el-button>
      </div>
    </section>

    <!-- Archive Readiness Strip -->
    <el-alert
      v-if="gameId && !appsLoading && unarchivedApps.length > 0"
      type="warning"
      show-icon
      :closable="false"
      class="archive-notice"
    >
      <template #title>
        <div class="archive-notice-row">
          <span>
            当前游戏有 {{ unarchivedApps.length }} 个启用渠道包未开启 <code>role_chat</code> 归档（如：{{ unarchivedApps.slice(0, 3).map(a => a.name).join('、') }}{{ unarchivedApps.length > 3 ? ' 等' : '' }}），未开启的渠道将不会产生监控记录。
          </span>
          <el-button link type="primary" @click="emit('navigate', 'channel_apps')">前往配置渠道应用</el-button>
        </div>
      </template>
    </el-alert>

    <!-- Filter Strip -->
    <section class="filter-panel">
      <div class="filter-primary-row">
        <div class="channel-pills" role="group" aria-label="聊天频道">
          <button
            type="button"
            :class="{ active: form.chatTypes.length === 0 }"
            @click="clearChannelTypes"
          >全部频道</button>
          <button
            v-for="ct in CHAT_TYPE_LIST"
            :key="ct.value"
            type="button"
            :class="{ active: form.chatTypes.includes(ct.value) }"
            :style="form.chatTypes.includes(ct.value)
              ? { color: ct.accent, backgroundColor: ct.bg, borderColor: ct.border }
              : undefined"
            @click="toggleChannelType(ct.value)"
          >{{ ct.label }}</button>
        </div>

        <el-input
          v-model="form.keyword"
          clearable
          placeholder="搜索聊天内容关键词（回车查询）"
          class="keyword-input"
          @keyup.enter="search"
        />

        <el-popover placement="bottom-end" :width="320" trigger="click">
          <template #reference>
            <el-button :type="watchwords.length ? 'danger' : 'default'" plain>
              关注词标红{{ watchwords.length ? ` (${watchwords.length})` : '' }}
            </el-button>
          </template>
          <div class="watchword-popover">
            <div class="watchword-head">本地关注词（命中行左侧标红提醒）</div>
            <div class="watchword-input-row">
              <el-input
                v-model="newWatchword"
                size="small"
                placeholder="输入关注词，如：拉人"
                @keyup.enter="addWatchword()"
              />
              <el-button size="small" type="primary" @click="addWatchword()">添加</el-button>
            </div>
            <div v-if="watchwords.length" class="watchword-tags">
              <el-tag
                v-for="word in watchwords"
                :key="word"
                type="danger"
                closable
                effect="light"
                @close="removeWatchword(word)"
              >{{ word }}</el-tag>
            </div>
            <div class="watchword-presets">
              <span>常用推荐：</span>
              <button
                v-for="preset in suggestedWatchwords"
                :key="preset"
                type="button"
                class="preset-chip"
                @click="addWatchword(preset)"
              >+ {{ preset }}</button>
            </div>
          </div>
        </el-popover>

        <el-button @click="showAdvanced = !showAdvanced">
          高级筛选{{ advancedActiveCount ? ` (${advancedActiveCount})` : '' }}
        </el-button>

        <el-button type="primary" :loading="loading" :disabled="!gameId" @click="search">查询</el-button>
        <el-button :disabled="!gameId" @click="resetFilters">重置</el-button>
      </div>

      <div v-if="showAdvanced" class="filter-advanced-grid">
        <div class="adv-field">
          <label>角色 ID</label>
          <el-input v-model="form.roleId" clearable placeholder="精确角色 ID" @keyup.enter="search" />
        </div>
        <div class="adv-field">
          <label>玩家名称</label>
          <el-input v-model="form.roleName" clearable placeholder="模糊匹配角色名" @keyup.enter="search" />
        </div>
        <div class="adv-field">
          <label>openId</label>
          <el-input v-model="form.openId" clearable placeholder="精确 openId" @keyup.enter="search" />
        </div>
        <div class="adv-field">
          <label>IP 地址</label>
          <el-input v-model="form.ip" clearable placeholder="精确 IP" @keyup.enter="search" />
        </div>
        <div class="adv-field">
          <label>精确区服 ID</label>
          <el-input v-model="form.serverId" clearable placeholder="如 16 或 s1" @keyup.enter="search" />
        </div>
        <div class="adv-field">
          <label>区服数值区间（大于 ~ 小于）</label>
          <div class="range-pair">
            <el-input v-model="form.serverIdMin" clearable placeholder="大于等于" @keyup.enter="search" />
            <span>-</span>
            <el-input v-model="form.serverIdMax" clearable placeholder="小于等于" @keyup.enter="search" />
          </div>
        </div>
        <div class="adv-field">
          <label>私聊对象角色 ID（双人上下文）</label>
          <el-input v-model="form.peerRoleId" clearable placeholder="需同时填角色 ID" @keyup.enter="search" />
        </div>
        <div class="adv-field adv-checkbox">
          <el-checkbox v-model="form.includeRecipient">查询角色/玩家名/openId 时包含私聊接收方</el-checkbox>
        </div>
      </div>

      <div v-if="filterChips.length" class="active-chips-row">
        <span class="chips-label">已生效筛选：</span>
        <el-tag
          v-for="chip in filterChips"
          :key="chip.key"
          closable
          size="small"
          effect="plain"
          @close="chip.clear()"
        >{{ chip.label }}</el-tag>
        <el-button link type="primary" size="small" @click="resetFilters">清空全部</el-button>
      </div>
    </section>

    <!-- Workspace: Stream/Table + Inspector -->
    <section class="workspace-body">
      <div class="feed-card">
        <header class="feed-toolbar">
          <div class="feed-status">
            <span class="status-title">
              {{ liveEnabled ? `实时监控中 · 每 ${liveIntervalSec}s 增量拉取` : '历史查询 · 按发言时间倒序' }}
            </span>
            <span class="status-sub">
              已加载 {{ items.length }} 条
              <template v-if="lastSyncTime"> · 最近同步 {{ lastSyncTime }}</template>
            </span>
          </div>
          <div class="feed-actions">
            <el-checkbox v-if="watchwords.length" v-model="onlyHits" title="仅筛选已加载的消息，不影响导出">
              仅看命中（{{ liveEnabled ? '实时列表' : '当前页' }} {{ hitItems.length }}/{{ items.length }}）
            </el-checkbox>
            <div class="view-toggle">
              <button
                type="button"
                :class="{ active: viewMode === 'stream' }"
                @click="viewMode = 'stream'"
              >日志流</button>
              <button
                type="button"
                :class="{ active: viewMode === 'table' }"
                @click="viewMode = 'table'"
              >表格</button>
            </div>
            <el-button size="small" :loading="loading || livePolling" :disabled="!gameId" @click="search">
              刷新
            </el-button>
          </div>
        </header>

        <div v-if="!gameId" class="empty-wrap">
          <el-empty description="请在顶部选择游戏后查看聊天监控" :image-size="96" />
        </div>

        <template v-else-if="viewMode === 'stream'">
          <div class="stream-wrap" v-loading="loading">
            <button
              v-if="pendingLiveItems.length > 0"
              type="button"
              class="pending-pill"
              @click="flushPendingLive"
            >
              有 {{ pendingLiveItems.length }} 条新消息 · 点击回到顶部查看
            </button>

            <div ref="streamContainer" class="stream-scroll" @scroll="onStreamScroll">
              <el-empty
                v-if="!loading && !visibleItems.length"
                :description="noHits ? '已加载的消息未命中关注词，可关闭仅看命中或翻页' : '当前条件下暂无聊天记录，可尝试放宽时间范围或检查渠道包 role_chat 归档开关'"
                :image-size="88"
              />

              <template v-for="(row, idx) in visibleItems" :key="row.id">
                <div v-if="shouldShowDateSeparator(idx)" class="date-separator">
                  <span>{{ formatBeijingDateOnly(row.eventTimeMs) }}</span>
                </div>

                <article
                  class="chat-row"
                  :class="{
                    selected: selectedRecord?.id === row.id,
                    watchHit: hasWatchwordHit(row.content, watchwords)
                  }"
                  @click="selectedRecord = row"
                >
                  <div class="chat-row-meta">
                    <span class="time-stamp" :title="formatBeijingDateTime(row.eventTimeMs)">
                      {{ formatBeijingTimeOnly(row.eventTimeMs) }}
                    </span>

                    <span
                      class="channel-pill"
                      :style="{
                        color: getChatTypeMeta(row.chatType).accent,
                        backgroundColor: getChatTypeMeta(row.chatType).bg,
                        borderColor: getChatTypeMeta(row.chatType).border
                      }"
                    >{{ getChatTypeMeta(row.chatType).label }}</span>

                    <button
                      type="button"
                      class="server-chip"
                      title="点击只看该区服"
                      @click.stop="pivotByServer(row.senderServerId)"
                    >{{ row.senderServerName }}</button>

                    <span v-if="row.senderVipLevel > 0" class="vip-chip">VIP{{ row.senderVipLevel }}</span>

                    <button
                      type="button"
                      class="actor-link"
                      title="点击只看此人发言"
                      @click.stop="pivotByRole(row.senderRoleId, false)"
                    >
                      <strong>{{ row.senderRoleName }}</strong>
                      <small>[{{ row.senderRoleId }}]</small>
                    </button>

                    <span v-if="formatRechargeYuan(row.senderRechargeCent)" class="recharge-chip">
                      {{ formatRechargeYuan(row.senderRechargeCent) }}
                    </span>

                    <template v-if="row.chatType === 'private' && row.recipientRoleName">
                      <span class="flow-arrow">→</span>
                      <button
                        type="button"
                        class="peer-link"
                        title="查看私聊上下文"
                        :disabled="!row.recipientRoleId?.trim() || !row.recipientServerId?.trim() || !row.senderServerId.trim() || !row.senderRoleId.trim()"
                        @click.stop="showContext(row)"
                      >
                        [{{ row.recipientServerName || row.recipientServerId }}] {{ row.recipientRoleName }}
                      </button>
                    </template>
                    <template v-else-if="row.chatType === 'family' && row.familyName">
                      <span class="family-chip">帮派 · {{ row.familyName }}</span>
                    </template>

                    <div class="meta-tail">
                      <button
                        v-if="row.senderIp"
                        type="button"
                        class="ip-chip"
                        title="点击查同 IP 发言"
                        @click.stop="pivotByIp(row.senderIp)"
                      >{{ row.senderIp }}</button>
                      <span class="app-tag">{{ row.channelAppName }}</span>
                    </div>
                  </div>

                  <div class="chat-row-body">
                    <template
                      v-for="(seg, sIdx) in splitHighlightedSegments(row.content, activeQuery?.keyword ?? '', watchwords)"
                      :key="sIdx"
                    >
                      <mark v-if="seg.kind === 'watchword'" class="hl-watch">{{ seg.text }}</mark>
                      <mark v-else-if="seg.kind === 'keyword'" class="hl-key">{{ seg.text }}</mark>
                      <template v-else>{{ seg.text }}</template>
                    </template>
                  </div>
                </article>

                <div
                  v-if="batchDivider && batchDivider.afterRecordId === row.id"
                  class="batch-divider"
                >
                  <span>上次刷新位置 · 新增 {{ batchDivider.count }} 条</span>
                </div>
              </template>
            </div>
          </div>
        </template>

        <template v-else>
          <div class="table-wrap" v-loading="loading">
            <el-table
              :data="visibleItems"
              :empty-text="noHits ? '已加载的消息未命中关注词，可关闭仅看命中或翻页' : '暂无聊天记录'"
              row-key="id"
              stripe
              highlight-current-row
              height="100%"
              @row-click="(row: ChatRecord) => { selectedRecord = row }"
            >
              <el-table-column label="发言时间" width="168">
                <template #default="{ row }">
                  <span class="mono-sm">{{ formatBeijingDateTime(row.eventTimeMs) }}</span>
                </template>
              </el-table-column>
              <el-table-column label="频道" width="76">
                <template #default="{ row }">
                  <span
                    class="channel-pill"
                    :style="{
                      color: getChatTypeMeta(row.chatType).accent,
                      backgroundColor: getChatTypeMeta(row.chatType).bg,
                      borderColor: getChatTypeMeta(row.chatType).border
                    }"
                  >{{ getChatTypeMeta(row.chatType).label }}</span>
                </template>
              </el-table-column>
              <el-table-column prop="senderServerName" label="发送区服" min-width="115" show-overflow-tooltip />
              <el-table-column label="发送角色" min-width="165" show-overflow-tooltip>
                <template #default="{ row }">
                  <strong>{{ row.senderRoleName }}</strong>
                  <span class="muted"> ({{ row.senderRoleId }})</span>
                </template>
              </el-table-column>
              <el-table-column label="VIP / 累充" width="110">
                <template #default="{ row }">
                  <span>V{{ row.senderVipLevel }}</span>
                  <span v-if="formatRechargeYuan(row.senderRechargeCent)" class="recharge-inline">
                    · {{ formatRechargeYuan(row.senderRechargeCent) }}
                  </span>
                </template>
              </el-table-column>
              <el-table-column label="接收方 / 帮派" min-width="155" show-overflow-tooltip>
                <template #default="{ row }">
                  <template v-if="row.chatType === 'private' && row.recipientRoleName">
                    [{{ row.recipientServerName }}] {{ row.recipientRoleName }}
                  </template>
                  <template v-else-if="row.chatType === 'family' && row.familyName">
                    {{ row.familyName }}
                  </template>
                  <span v-else class="muted">-</span>
                </template>
              </el-table-column>
              <el-table-column label="IP" width="130" show-overflow-tooltip>
                <template #default="{ row }">
                  <span class="mono-sm">{{ row.senderIp || '-' }}</span>
                </template>
              </el-table-column>
              <el-table-column label="聊天内容" min-width="260">
                <template #default="{ row }">
                  <div class="table-content">
                    <template
                      v-for="(seg, sIdx) in splitHighlightedSegments(row.content, activeQuery?.keyword ?? '', watchwords)"
                      :key="sIdx"
                    >
                      <mark v-if="seg.kind === 'watchword'" class="hl-watch">{{ seg.text }}</mark>
                      <mark v-else-if="seg.kind === 'keyword'" class="hl-key">{{ seg.text }}</mark>
                      <template v-else>{{ seg.text }}</template>
                    </template>
                  </div>
                </template>
              </el-table-column>
              <el-table-column prop="channelAppName" label="渠道包" min-width="120" show-overflow-tooltip />
            </el-table>
          </div>
        </template>

        <footer class="feed-footer">
          <span class="muted">
            {{ liveEnabled ? '实时模式下增量追加最新消息（最多保留 500 条），关闭后可翻页查询更早历史。' : '点击任意行可在右侧展开完整角色档案、溯源入口与原始 JSON。' }}
          </span>
          <div class="pagination-controls">
            <el-button
              size="small"
              :disabled="liveEnabled || cursors.length <= 1 || loading"
              @click="prevPage"
            >上一页</el-button>
            <span>第 {{ cursors.length }} 页</span>
            <el-button
              size="small"
              :disabled="liveEnabled || !nextCursor || loading"
              @click="nextPage"
            >下一页</el-button>
          </div>
        </footer>
      </div>

      <ChatInspector
        v-if="selectedRecord && !isNarrowViewport"
        :game-id="gameId"
        :record="selectedRecord"
        :keyword="activeQuery?.keyword ?? ''"
        :watchwords="watchwords"
        @close="selectedRecord = null"
        @pivot-role="pivotByRole"
        @pivot-ip="pivotByIp"
        @context="showContext"
        @events="showEvents"
        @pivot-server="pivotByServer"
      />
    </section>

    <el-drawer
      :model-value="!!selectedRecord && isNarrowViewport"
      title="聊天详情与溯源"
      size="min(420px, 100%)"
      @close="selectedRecord = null"
    >
      <ChatInspector
        v-if="selectedRecord"
        :game-id="gameId"
        :record="selectedRecord"
        :keyword="activeQuery?.keyword ?? ''"
        :watchwords="watchwords"
        drawer-mode
        @close="selectedRecord = null"
        @pivot-role="pivotByRole"
        @pivot-ip="pivotByIp"
        @context="showContext"
        @events="showEvents"
        @pivot-server="pivotByServer"
      />
    </el-drawer>
    <el-drawer :model-value="!!contextAnchor" title="聊天上下文" size="min(560px, 100%)" @close="closeContext">
      <div v-if="contextAnchor" class="context-panel">
        <div class="status-title">
          {{ contextAnchor.channelAppName }} · {{ contextAnchor.senderServerName || contextAnchor.senderServerId }} · {{ getChatTypeMeta(contextAnchor.chatType).label }}
          {{ contextAnchor.familyName || contextAnchor.familyId }}
        </div>
        <div class="status-sub">前后 7 天内各最多 20 条，按发言时间正序{{ liveEnabled ? '，关闭后恢复实时监控' : '' }}</div>
        <el-alert v-if="contextError" :title="contextError" type="error" :closable="false" />
        <div v-else-if="contextRows.length" ref="contextList" class="context-list">
          <article v-for="row in contextRows" :key="row.id" class="chat-row" :class="{ selected: row.id === contextAnchor.id }">
            <div class="chat-row-meta">
              <strong v-if="row.id === contextAnchor.id" class="anchor-label">原消息</strong>
              <span class="time-stamp">{{ formatBeijingDateTime(row.eventTimeMs) }}</span>
              <strong>{{ row.senderRoleName }} [{{ row.senderRoleId }}]</strong>
              <span v-if="row.chatType === 'private'">→ {{ row.recipientRoleName || row.recipientRoleId }}</span>
            </div>
            <div class="chat-row-body">
              <template v-for="(seg, i) in splitHighlightedSegments(row.content, activeQuery?.keyword ?? '', watchwords)" :key="i">
                <mark v-if="seg.kind === 'watchword'" class="hl-watch">{{ seg.text }}</mark>
                <mark v-else-if="seg.kind === 'keyword'" class="hl-key">{{ seg.text }}</mark>
                <template v-else>{{ seg.text }}</template>
              </template>
            </div>
          </article>
          <p v-if="contextRows.length === 1" class="status-sub">该会话在此范围内没有其他消息。</p>
        </div>
        <span v-else>正在加载上下文…</span>
      </div>
    </el-drawer>
  </main>
</template>

<style scoped>
.chat-monitor-page {
  height: 100%;
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 18px 24px 24px;
  max-width: 1760px;
  margin: 0 auto;
}
.command-bar,
.filter-panel,
.feed-card {
  background: var(--mp-surface);
  border: 1px solid var(--mp-border);
  border-radius: 10px;
  box-shadow: 0 1px 2px rgba(15, 23, 42, 0.03);
}
.command-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
  padding: 10px 14px;
}
.command-left,
.command-right {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.env-switch,
.quick-range-group,
.view-toggle {
  display: inline-flex;
  padding: 3px;
  border-radius: 7px;
  background: var(--mp-surface-subtle);
  border: 1px solid var(--mp-border-subtle);
}
.env-switch button,
.quick-range-group button,
.view-toggle button {
  border: 0;
  padding: 5px 10px;
  border-radius: 5px;
  font-size: 12px;
  font-weight: 500;
  color: var(--mp-ink-secondary);
  background: transparent;
  cursor: pointer;
}
.quick-range-group button {
  padding: 5px 9px;
}
.env-switch button.active,
.quick-range-group button.active,
.view-toggle button.active {
  background: var(--mp-surface);
  color: var(--mp-ink);
  font-weight: 600;
  box-shadow: 0 1px 2px rgba(15, 23, 42, 0.08);
}
.live-control {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  padding: 3px 8px;
  border-radius: 7px;
  border: 1px solid var(--mp-border);
  background: var(--mp-surface-subtle);
}
.live-label {
  font-size: 12px;
  font-weight: 500;
  color: var(--mp-ink-secondary);
  white-space: nowrap;
}
.live-control.active {
  border-color: #a7f3d0;
  background: #ecfdf5;
}
.live-control.active .live-label {
  color: #047857;
  font-weight: 600;
}
.live-dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: #94a3b8;
}
.live-dot.pulsing {
  background: #10b981;
  box-shadow: 0 0 0 3px rgba(16, 185, 129, 0.2);
}
.archive-notice {
  border-radius: 10px;
}
.archive-notice-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}
.filter-panel {
  padding: 12px 16px;
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.filter-primary-row {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}
.filter-primary-row .el-button {
  margin-left: 0;
}
.channel-pills {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
.channel-pills button {
  border: 1px solid #e1e7f0;
  background: #f8fafd;
  color: #4f6078;
  border-radius: 999px;
  padding: 5px 12px;
  font-size: 12px;
  font-weight: 500;
  cursor: pointer;
}
.channel-pills button.active {
  border-color: var(--mp-primary);
  background: var(--mp-primary-soft);
  color: var(--mp-primary-hover);
  font-weight: 600;
}
.keyword-input {
  flex: 1;
  min-width: 210px;
  max-width: 340px;
}
.filter-advanced-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 10px 14px;
  padding-top: 10px;
  border-top: 1px solid #eef2f8;
}
.adv-field {
  display: flex;
  flex-direction: column;
  gap: 5px;
}
.adv-field label {
  font-size: 12px;
  color: #607087;
}
.adv-checkbox {
  justify-content: flex-end;
  padding-bottom: 4px;
}
.range-pair {
  display: flex;
  align-items: center;
  gap: 6px;
}
.active-chips-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  padding-top: 8px;
  border-top: 1px dashed #e7ecf4;
}
.chips-label {
  font-size: 12px;
  color: #6e7f96;
}
.watchword-popover {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.watchword-head {
  font-size: 12px;
  font-weight: 600;
  color: #344965;
}
.watchword-input-row {
  display: flex;
  gap: 6px;
}
.watchword-tags,
.watchword-presets {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  align-items: center;
}
.watchword-presets span {
  font-size: 11px;
  color: #7c8ca3;
}
.preset-chip {
  border: 1px dashed #cbd5e1;
  background: #f8fafc;
  color: #475569;
  border-radius: 999px;
  padding: 2px 8px;
  font-size: 11px;
  cursor: pointer;
}
.preset-chip:hover {
  border-color: #f87171;
  color: #b91c1c;
}
.workspace-body {
  flex: 1;
  min-height: 240px;
  display: flex;
  align-items: stretch;
  gap: 14px;
  min-width: 0;
}
.feed-card {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}
.feed-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  padding: 12px 16px;
  border-bottom: 1px solid #edf1f7;
  background: #fafcff;
}
.feed-status {
  display: flex;
  align-items: baseline;
  gap: 10px;
  flex-wrap: wrap;
}
.status-title {
  font-size: 13px;
  font-weight: 600;
  color: #1d2d44;
}
.status-sub {
  font-size: 12px;
  color: #7a8aa1;
  font-variant-numeric: tabular-nums;
}
.context-panel {
  display: flex;
  flex-direction: column;
  gap: 10px;
  height: 100%;
  overflow-wrap: anywhere;
}
.context-list {
  position: relative;
  overflow-y: auto;
  border-top: 1px solid var(--mp-border);
}
.context-list .chat-row { cursor: text; }
.anchor-label { color: #1d4ed8; }
.feed-actions {
  flex-wrap: wrap;
  display: flex;
  align-items: center;
  gap: 8px;
}
.empty-wrap {
  padding: 40px 16px;
}
.stream-wrap,
.table-wrap,
.empty-wrap {
  flex: 1;
  min-height: 0;
}
.empty-wrap {
  overflow: auto;
}
.stream-wrap {
  position: relative;
}
.pending-pill {
  position: absolute;
  top: 12px;
  left: 50%;
  transform: translateX(-50%);
  z-index: 5;
  border: 1px solid #93c5fd;
  background: #eff6ff;
  color: #1d4ed8;
  font-size: 12px;
  font-weight: 600;
  padding: 6px 14px;
  border-radius: 999px;
  box-shadow: 0 6px 16px rgba(29, 78, 216, 0.14);
  cursor: pointer;
}
.stream-scroll {
  height: 100%;
  overflow-y: auto;
  padding: 6px 0;
}
.date-separator {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 8px 16px;
  color: #7a8aa1;
  font-size: 11px;
  font-weight: 600;
}
.date-separator::before,
.date-separator::after {
  content: '';
  flex: 1;
  height: 1px;
  background: #edf1f7;
}
.chat-row {
  padding: 10px 16px;
  border-bottom: 1px solid #f1f4f9;
  border-left: 3px solid transparent;
  cursor: pointer;
  transition: background-color 0.12s ease;
}
.chat-row:hover {
  background: #f8faff;
}
.chat-row.selected {
  background: #eef4ff;
  border-left-color: #386df6;
}
.chat-row.watchHit {
  border-left-color: #ef4444;
  background: #fff9f9;
}
.chat-row.watchHit.selected {
  background: #feecec;
}
.chat-row-meta {
  display: flex;
  align-items: center;
  gap: 7px;
  flex-wrap: wrap;
  margin-bottom: 5px;
  font-size: 12px;
}
.time-stamp {
  font-family: var(--mp-font-mono);
  font-variant-numeric: tabular-nums;
  color: var(--mp-ink-muted);
  font-size: 12px;
}
.channel-pill {
  display: inline-flex;
  align-items: center;
  padding: 1px 7px;
  font-size: 11px;
  font-weight: 600;
  border: 1px solid;
  border-radius: 999px;
}
.server-chip,
.actor-link,
.peer-link,
.ip-chip {
  border: 0;
  background: transparent;
  padding: 1px 5px;
  border-radius: 4px;
  cursor: pointer;
  font-size: 12px;
}
.server-chip {
  color: #4c5e78;
  background: #f3f6fb;
}
.server-chip:hover {
  background: #e6eefb;
  color: #1d4ed8;
}
.vip-chip {
  font-size: 11px;
  font-weight: 700;
  color: #b45309;
  background: #fef3c7;
  padding: 1px 6px;
  border-radius: 4px;
}
.actor-link {
  color: #17253a;
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
}
.actor-link small {
  color: var(--mp-ink-muted);
  font-family: var(--mp-font-mono);
}
.actor-link:hover {
  background: #eaf0ff;
  color: #2457d6;
}
.recharge-chip {
  font-size: 11px;
  font-weight: 600;
  color: #047857;
  background: #ecfdf5;
  padding: 1px 6px;
  border-radius: 4px;
}
.flow-arrow {
  color: #94a3b8;
  font-weight: 600;
}
.peer-link {
  color: #9a3412;
  background: #fff7ed;
}
.peer-link:hover {
  background: #ffedd5;
}
.family-chip {
  font-size: 11px;
  color: #6d28d9;
  background: #f5f3ff;
  padding: 1px 6px;
  border-radius: 4px;
}
.meta-tail {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: 8px;
}
.ip-chip {
  color: var(--mp-ink-secondary);
  font-family: var(--mp-font-mono);
  font-size: 11px;
}
.ip-chip:hover {
  background: #eef3ff;
  color: #2457d6;
}
.app-tag {
  font-size: 11px;
  color: #8a99ae;
}
.chat-row-body {
  font-size: 14px;
  line-height: 1.55;
  color: #17253a;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  padding-left: 2px;
}
.batch-divider {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 6px 16px;
  font-size: 11px;
  color: #059669;
  font-weight: 600;
}
.batch-divider::before,
.batch-divider::after {
  content: '';
  flex: 1;
  height: 1px;
  background: #a7f3d0;
}
.table-wrap {
  padding: 0 12px 8px;
}
.table-content {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  line-height: 1.5;
}
.mono-sm {
  font-family: var(--mp-font-mono);
  font-size: 12px;
  font-variant-numeric: tabular-nums;
}
.recharge-inline {
  color: #047857;
  font-size: 12px;
}
.feed-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  padding: 10px 16px;
  border-top: 1px solid #edf1f7;
  background: #fafcff;
}
.pagination-controls {
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: 12px;
  color: #607087;
}
.hl-key {
  background: #fef08a;
  color: #17253a;
  padding: 0 2px;
  border-radius: 3px;
}
.hl-watch {
  background: #fee2e2;
  color: #b91c1c;
  font-weight: 600;
  padding: 0 2px;
  border-radius: 3px;
}
@media (max-width: 1280px) {
  .filter-advanced-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
@media (max-width: 760px) {
  .chat-monitor-page {
    padding: 12px;
  }
  .filter-advanced-grid {
    grid-template-columns: 1fr;
  }
  .meta-tail {
    margin-left: 0;
  }
}
</style>
