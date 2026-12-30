<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import axios from 'axios'
import { chatApi, type ChatListParams } from '../api/chatClient'
import { extractErrorMessage } from '../api/client'
import type { GlobalContextState } from '../types/analytics'
import ChatInspector from '../components/chat/ChatInspector.vue'
import {
  beijingInputToUTC,
  CHAT_TYPE_LIST,
  type ChatBatchDivider,
  type ChatRecord,
  type ChatType,
  formatBeijingDateOnly,
  formatBeijingDateTime,
  formatBeijingTimeOnly,
  formatRechargeYuan,
  getChatTypeMeta,
  hasWatchwordHit,
  splitHighlightedSegments
} from '../components/chat/types'

const props = defineProps<{
  ctx: GlobalContextState
  dateRange: [string, string]
}>()

const emit = defineEmits<{
  'reset-date': []
}>()

const gameId = computed(() => props.ctx.gameId)

const WATCHWORDS_STORAGE_KEY = 'mp_chat_watchwords_v1'
const LIVE_MAX_ROWS = 500

interface ActiveQueryParams extends ChatListParams {
  startTime: string
  endTime: string
}

interface FilterChip {
  key: string
  label: string
  clear: () => void
}

const advPopoverRef = ref<{ hide?: () => void } | null>(null)

const form = reactive({
  chatTypes: [] as ChatType[],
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

let listSequence = 0
let liveSequence = 0
let listController: AbortController | undefined
let liveController: AbortController | undefined
let liveTimer: ReturnType<typeof setTimeout> | undefined
let statusController: AbortController | undefined

const chatEventDisabled = ref(false)

function chatTagType(chatType: string): 'warning' | 'info' | 'primary' | 'success' {
  if (chatType === 'private') return 'warning'
  if (chatType === 'family') return 'info'
  if (chatType === 'cross_server') return 'success'
  return 'primary'
}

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

const advancedFilterChips = computed<FilterChip[]>(() => {
  const chips: FilterChip[] = []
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
    // 禁用存储时忽略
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

function toggleChannelType(type: ChatType) {
  if (form.chatTypes.includes(type)) {
    form.chatTypes = form.chatTypes.filter(t => t !== type)
  } else {
    form.chatTypes = [...form.chatTypes, type]
  }
  if (gameId.value) search()
}

function clearChannelTypes() {
  if (!form.chatTypes.length) return
  form.chatTypes = []
  if (gameId.value) search()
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
  void startFreshSearch(true)
}

function buildQueryParams(silent = false): ActiveQueryParams | null {
  if (!gameId.value) {
    if (!silent) ElMessage.warning('请先选择游戏')
    return null
  }
  if (!props.dateRange?.[0] || !props.dateRange?.[1]) {
    if (!silent) ElMessage.warning('请选择完整的时间范围')
    return null
  }
  const startMs = new Date(beijingInputToUTC(`${props.dateRange[0]} 00:00:00`)).getTime()
  const endMs = new Date(beijingInputToUTC(`${props.dateRange[1]} 23:59:59`)).getTime()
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
    gameId: gameId.value,
    env: props.ctx.env || 'prod',
    startTime: new Date(startMs).toISOString(),
    endTime: new Date(endMs).toISOString()
  }
  if (props.ctx.regionIds.length) params.regionIds = props.ctx.regionIds.join(',')
  if (props.ctx.serverGroupIds.length) params.serverGroupIds = props.ctx.serverGroupIds.join(',')
  if (props.ctx.channelAppIds.length) params.channelAppIds = props.ctx.channelAppIds.join(',')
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

async function loadChatStatus() {
  statusController?.abort()
  const controller = new AbortController()
  statusController = controller
  try {
    const res = await chatApi.getStatus(controller.signal)
    if (!controller.signal.aborted) {
      chatEventDisabled.value = !res.role_chat_enabled
    }
  } catch {
    if (!controller.signal.aborted) chatEventDisabled.value = false
  }
}

async function loadHistoryPage(cursor = '', startLiveAfter = false): Promise<boolean> {
  selectedRecord.value = null
  listController?.abort()
  const sequence = ++listSequence
  const query = activeQuery.value
  nextCursor.value = ''
  if (!query || query.gameId !== gameId.value) {
    items.value = []
    loading.value = false
    return false
  }

  const controller = new AbortController()
  listController = controller
  loading.value = true
  try {
    const data = await chatApi.listRecords(
      { ...query, ...(cursor ? { cursor } : {}) },
      controller.signal
    )
    if (sequence !== listSequence || query.gameId !== gameId.value) return false
    items.value = data.items
    nextCursor.value = data.nextCursor
    pendingLiveItems.value = []
    batchDivider.value = null
    if (cursor === '' && data.syncCursor) {
      liveCursor.value = data.syncCursor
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
      ElMessage.error(extractErrorMessage(error, '查询聊天记录失败'))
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

function filterToLiveParams(query: ActiveQueryParams): ChatListParams {
  const { startTime: _s, endTime: _e, ...rest } = query
  return rest
}

function mergeLiveRecords(incomingAsc: ChatRecord[]) {
  if (!incomingAsc.length) return
  const existingIds = new Set<string>([
    ...items.value.map(item => item.id),
    ...pendingLiveItems.value.map(item => item.id)
  ])
  const freshDesc = [...incomingAsc].reverse().filter(item => !existingIds.has(item.id))
  if (!freshDesc.length) return

  if (userScrolledDown.value) {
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
  if (!liveEnabled.value || !query || !liveCursor.value || query.gameId !== gameId.value) return

  liveController?.abort()
  const controller = new AbortController()
  liveController = controller
  livePolling.value = true

  try {
    const data = await chatApi.pollRecords(
      {
        ...filterToLiveParams(query),
        afterCursor: liveCursor.value,
        limit: 100
      },
      controller.signal
    )
    if (expectedSeq !== liveSequence || !liveEnabled.value || query.gameId !== gameId.value) return
    if (data.afterCursor) liveCursor.value = data.afterCursor
    lastSyncTime.value = formatBeijingTimeOnly(new Date())
    mergeLiveRecords(data.items)
  } catch (error) {
    if (axios.isCancel(error)) return
    if (expectedSeq === liveSequence) {
      ElMessage.warning(extractErrorMessage(error, '实时拉取暂停'))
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

function reload() {
  void loadChatStatus()
  if (gameId.value) void startFreshSearch(liveEnabled.value)
}

defineExpose({ reload })

async function resetFilters() {
  onlyHits.value = false
  liveEnabled.value = false
  stopLivePolling()
  form.chatTypes = []
  emit('reset-date')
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
  await nextTick()
  if (gameId.value) void startFreshSearch(false)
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
    const blob = await chatApi.exportCSV(params)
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
    ElMessage.error(extractErrorMessage(error, '导出聊天记录失败'))
  } finally {
    exporting.value = false
  }
}

function applyAdvanced() {
  advPopoverRef.value?.hide?.()
  search()
}

function clearAdvancedFilters() {
  form.openId = ''
  form.roleId = ''
  form.peerRoleId = ''
  form.roleName = ''
  form.ip = ''
  form.serverId = ''
  form.serverIdMin = ''
  form.serverIdMax = ''
  form.includeRecipient = false
  if (gameId.value) search()
}

function pivotByRole(roleId: string, includeRecipient: boolean) {
  form.roleId = roleId
  form.peerRoleId = ''
  form.includeRecipient = includeRecipient
  search()
}

function pivotByIp(ip: string) {
  form.ip = ip
  search()
}

function closeContext() {
  contextController?.abort()
  if (contextAnchor.value && liveEnabled.value) scheduleNextLivePoll(0)
  contextAnchor.value = null
}

async function showContext(row: ChatRecord) {
  if (!gameId.value) return
  stopLivePolling()
  contextAnchor.value = row
  contextRows.value = []
  contextError.value = ''
  contextController?.abort()
  const controller = new AbortController()
  contextController = controller
  try {
    const data = await chatApi.getContext(
      row.id,
      { gameId: gameId.value, env: row.env, channelAppId: row.channelAppId, eventTimeMs: row.eventTimeMs },
      controller.signal
    )
    if (!controller.signal.aborted) contextRows.value = data.items
  } catch (error) {
    if (!controller.signal.aborted) contextError.value = extractErrorMessage(error, '查询上下文失败')
  }
}

watch(contextList, list => {
  const anchor = list?.querySelector<HTMLElement>('.selected')
  if (list && anchor) list.scrollTop = anchor.offsetTop - list.clientHeight / 3
})

function pivotByServer(serverId: string) {
  form.serverId = serverId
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

const topFilterKey = computed(() => JSON.stringify({
  env: props.ctx.env,
  regionIds: props.ctx.regionIds,
  serverGroupIds: props.ctx.serverGroupIds,
  channelAppIds: props.ctx.channelAppIds,
  dateRange: props.dateRange
}))

watch(topFilterKey, () => {
  if (gameId.value) void startFreshSearch(liveEnabled.value)
})

watch(liveIntervalSec, () => {
  if (liveEnabled.value) scheduleNextLivePoll(liveIntervalSec.value * 1000)
})

watch(gameId, newGameId => {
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
  if (newGameId) {
    void startFreshSearch(false)
  }
}, { immediate: true })

onMounted(() => {
  void loadChatStatus()
  window.addEventListener('resize', onResize)
})

onBeforeUnmount(() => {
  statusController?.abort()
  contextController?.abort()
  ++listSequence
  stopLivePolling()
  listController?.abort()
  window.removeEventListener('resize', onResize)
})
</script>

<template>
  <div class="aw-fill-col">
    <el-alert
      v-if="gameId && chatEventDisabled"
      type="warning"
      show-icon
      :closable="false"
      style="flex-shrink: 0;"
      title="全局事件 role_chat 当前未启用，启用前不会采集新的聊天监控记录（请联系管理员在事件管理中开启）。"
    />

    <div class="aw-toolbar" style="justify-content: space-between; flex-shrink: 0;">
      <div class="aw-tabs" role="group" aria-label="聊天频道">
        <button
          type="button"
          class="aw-tab-btn"
          :class="{ 'is-active': form.chatTypes.length === 0 }"
          @click="clearChannelTypes"
        >全部频道</button>
        <button
          v-for="ct in CHAT_TYPE_LIST"
          :key="ct.value"
          type="button"
          class="aw-tab-btn"
          :class="{ 'is-active': form.chatTypes.includes(ct.value) }"
          @click="toggleChannelType(ct.value)"
        >{{ ct.label }}</button>
      </div>

      <div class="aw-toolbar">
        <div class="live-strip" :class="{ 'is-on': liveEnabled }">
          <span class="aw-status-dot" :class="liveEnabled ? 'is-ok' : ''" />
          <span>实时</span>
          <el-switch
            :model-value="liveEnabled"
            size="small"
            :disabled="!gameId"
            @change="(val: string | number | boolean) => setLiveEnabled(val === true)"
          />
          <el-select v-model="liveIntervalSec" size="small" style="width: 60px;" :disabled="!gameId">
            <el-option label="3s" :value="3" />
            <el-option label="5s" :value="5" />
            <el-option label="10s" :value="10" />
          </el-select>
        </div>

        <el-popover placement="bottom-end" :width="300" trigger="click">
          <template #reference>
            <el-button size="small" :type="watchwords.length ? 'danger' : 'default'" plain>
              关注词{{ watchwords.length ? ` (${watchwords.length})` : '' }}
            </el-button>
          </template>
          <div class="watchword-popover">
            <div class="watchword-head">本地关注词（命中行左侧标红）</div>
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
                size="small"
                type="danger"
                closable
                effect="light"
                @close="removeWatchword(word)"
              >{{ word }}</el-tag>
            </div>
            <div class="watchword-presets">
              <span>推荐：</span>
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

        <el-popover
          ref="advPopoverRef"
          placement="bottom-end"
          :width="520"
          trigger="click"
          :popper-style="{ maxWidth: 'calc(100vw - 24px)' }"
        >
          <template #reference>
            <el-button size="small" :type="advancedActiveCount ? 'primary' : 'default'" plain>
              高级筛选{{ advancedActiveCount ? ` (${advancedActiveCount})` : '' }}
            </el-button>
          </template>
          <div class="adv-popover">
            <div class="adv-popover-head">
              <span class="adv-popover-title">高级筛选</span>
              <el-button v-if="advancedActiveCount" link type="primary" size="small" @click="clearAdvancedFilters">清空条件</el-button>
            </div>
            <div v-if="advancedFilterChips.length" class="adv-popover-chips">
              <el-tag
                v-for="chip in advancedFilterChips"
                :key="chip.key"
                closable
                size="small"
                effect="plain"
                @close="chip.clear()"
              >{{ chip.label }}</el-tag>
            </div>
            <div class="adv-popover-grid">
              <div class="adv-field">
                <label>角色 ID</label>
                <el-input v-model="form.roleId" size="small" clearable placeholder="精确角色 ID" @keyup.enter="applyAdvanced" />
              </div>
              <div class="adv-field">
                <label>玩家名称</label>
                <el-input v-model="form.roleName" size="small" clearable placeholder="模糊匹配角色名" @keyup.enter="applyAdvanced" />
              </div>
              <div class="adv-field">
                <label>openId</label>
                <el-input v-model="form.openId" size="small" clearable placeholder="精确 openId" @keyup.enter="applyAdvanced" />
              </div>
              <div class="adv-field">
                <label>IP 地址</label>
                <el-input v-model="form.ip" size="small" clearable placeholder="精确 IP" @keyup.enter="applyAdvanced" />
              </div>
              <div class="adv-field">
                <label>精确区服 ID</label>
                <el-input v-model="form.serverId" size="small" clearable placeholder="如 16 或 s1" @keyup.enter="applyAdvanced" />
              </div>
              <div class="adv-field">
                <label>区服数值区间</label>
                <div class="range-pair">
                  <el-input v-model="form.serverIdMin" size="small" clearable placeholder="最小" @keyup.enter="applyAdvanced" />
                  <span class="muted">-</span>
                  <el-input v-model="form.serverIdMax" size="small" clearable placeholder="最大" @keyup.enter="applyAdvanced" />
                </div>
              </div>
              <div class="adv-field">
                <label>私聊对象角色 ID</label>
                <el-input v-model="form.peerRoleId" size="small" clearable placeholder="需同时填角色 ID" @keyup.enter="applyAdvanced" />
              </div>
              <div class="adv-field adv-checkbox">
                <el-checkbox v-model="form.includeRecipient" size="small">包含私聊接收方</el-checkbox>
              </div>
            </div>
            <div class="adv-popover-foot">
              <el-button size="small" @click="clearAdvancedFilters">重置</el-button>
              <el-button size="small" type="primary" :loading="loading" :disabled="!gameId" @click="applyAdvanced">查询</el-button>
            </div>
          </div>
        </el-popover>
        <el-button size="small" :loading="exporting" :disabled="!gameId" @click="exportCSV">导出 CSV</el-button>
      </div>
    </div>

    <!-- Main Feed Panel + Optional Side Inspector -->
    <div class="chat-workspace">
      <section class="aw-panel aw-panel--compact aw-panel-fill">
        <div class="aw-panel-head chat-feed-head">
          <div class="chat-feed-title">
            <div class="aw-panel-title">聊天记录</div>
            <div class="aw-panel-sub aw-num" style="margin-top: 0;">
              {{ liveEnabled ? `实时每 ${liveIntervalSec}s 增量拉取` : '按发言时间倒序' }}
              · 已加载 {{ items.length }} 条
              <template v-if="lastSyncTime"> · 同步 {{ lastSyncTime }}</template>
            </div>
          </div>
          <div class="aw-toolbar chat-head-search">
            <el-checkbox v-if="watchwords.length" v-model="onlyHits" size="small">
              仅看命中（{{ hitItems.length }}/{{ items.length }}）
            </el-checkbox>
            <el-input
              v-model="form.keyword"
              size="small"
              clearable
              placeholder="搜索聊天内容关键词"
              class="chat-keyword"
              @keyup.enter="search"
            />
            <el-button size="small" type="primary" :loading="loading" :disabled="!gameId" @click="search">查询</el-button>
            <el-button size="small" :disabled="!gameId" @click="resetFilters">重置</el-button>
          </div>
        </div>

        <div v-if="!gameId" class="aw-panel-body aw-empty" style="flex: 1;">
          <div class="aw-empty-title">请先选择游戏</div>
          <div class="aw-empty-desc">在顶部选择游戏后即可查询或实时监控聊天记录。</div>
        </div>

        <div v-else class="aw-panel-body aw-table-fill stream-wrap" v-loading="loading">
            <button
              v-if="pendingLiveItems.length > 0"
              type="button"
              class="pending-pill"
              @click="flushPendingLive"
            >
              有 {{ pendingLiveItems.length }} 条新消息 · 点击回到顶部
            </button>

            <div ref="streamContainer" class="stream-scroll" @scroll="onStreamScroll">
              <div v-if="!loading && !visibleItems.length" class="aw-empty">
                <div class="aw-empty-title">暂无聊天记录</div>
                <div class="aw-empty-desc">
                  {{ noHits ? '已加载的消息未命中关注词，可关闭「仅看命中」或翻页。' : '可尝试放宽时间范围或检查全局事件 role_chat 开关。' }}
                </div>
              </div>

              <template v-for="(row, idx) in visibleItems" :key="row.id">
                <div v-if="shouldShowDateSeparator(idx)" class="date-separator">
                  <span class="aw-num">{{ formatBeijingDateOnly(row.eventTimeMs) }}</span>
                </div>

                <article
                  class="chat-row"
                  :class="{
                    'is-selected': selectedRecord?.id === row.id,
                    'is-watch': hasWatchwordHit(row.content, watchwords)
                  }"
                  @click="selectedRecord = row"
                >
                  <div class="chat-row-meta">
                    <span class="aw-mono time-stamp" :title="formatBeijingDateTime(row.eventTimeMs)">
                      {{ formatBeijingTimeOnly(row.eventTimeMs) }}
                    </span>
                    <el-tag size="small" :type="chatTagType(row.chatType)" effect="plain">
                      {{ getChatTypeMeta(row.chatType).label }}
                    </el-tag>
                    <button type="button" class="inline-chip" title="点击只看该区服" @click.stop="pivotByServer(row.senderServerId)">
                      {{ row.senderServerName }}
                    </button>
                    <button type="button" class="actor-link" title="点击只看此人发言" @click.stop="pivotByRole(row.senderRoleId, false)">
                      <strong>{{ row.senderRoleName }}</strong>
                      <small class="aw-mono">[{{ row.senderRoleId }}]</small>
                    </button>
                    <span v-if="row.senderVipLevel > 0" class="muted aw-num">VIP{{ row.senderVipLevel }}</span>
                    <span v-if="formatRechargeYuan(row.senderRechargeCent)" class="recharge-text aw-num">
                      {{ formatRechargeYuan(row.senderRechargeCent) }}
                    </span>
                    <template v-if="row.chatType === 'private' && row.recipientRoleName">
                      <span class="muted">→</span>
                      <button
                        type="button"
                        class="inline-chip"
                        title="查看私聊上下文"
                        :disabled="!row.recipientRoleId?.trim() || !row.recipientServerId?.trim() || !row.senderServerId.trim() || !row.senderRoleId.trim()"
                        @click.stop="showContext(row)"
                      >[{{ row.recipientServerName || row.recipientServerId }}] {{ row.recipientRoleName }}</button>
                    </template>
                    <template v-else-if="row.chatType === 'family' && row.familyName">
                      <span class="muted">帮派 · {{ row.familyName }}</span>
                    </template>

                    <div class="meta-tail">
                      <button
                        v-if="row.senderIp"
                        type="button"
                        class="inline-chip aw-mono"
                        title="点击查同 IP 发言"
                        @click.stop="pivotByIp(row.senderIp)"
                      >{{ row.senderIp }}</button>
                      <span class="muted">{{ row.channelAppName }}</span>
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

                <div v-if="batchDivider && batchDivider.afterRecordId === row.id" class="batch-divider">
                  <span>上次刷新位置 · 新增 {{ batchDivider.count }} 条</span>
                </div>
              </template>
            </div>
        </div>

        <footer class="aw-table-footer chat-footer">
          <span class="muted">
            {{ liveEnabled ? '实时模式增量追加最新消息（最多保留 500 条），关闭后可翻页查看历史。' : '点击任意行在右侧展开角色档案、上下文与溯源入口。' }}
          </span>
          <div class="pagination-controls">
            <el-button size="small" :disabled="liveEnabled || cursors.length <= 1 || loading" @click="prevPage">上一页</el-button>
            <span class="aw-num">第 {{ cursors.length }} 页</span>
            <el-button size="small" :disabled="liveEnabled || !nextCursor || loading" @click="nextPage">下一页</el-button>
          </div>
        </footer>
      </section>

      <ChatInspector
        v-if="selectedRecord && !isNarrowViewport"
        :record="selectedRecord"
        :keyword="activeQuery?.keyword ?? ''"
        :watchwords="watchwords"
        @close="selectedRecord = null"
        @pivot-role="pivotByRole"
        @pivot-ip="pivotByIp"
        @context="showContext"
        @pivot-server="pivotByServer"
      />
    </div>

    <el-drawer
      :model-value="!!selectedRecord && isNarrowViewport"
      title="聊天详情与溯源"
      size="min(420px, 100%)"
      @close="selectedRecord = null"
    >
      <ChatInspector
        v-if="selectedRecord"
        :record="selectedRecord"
        :keyword="activeQuery?.keyword ?? ''"
        :watchwords="watchwords"
        drawer-mode
        @close="selectedRecord = null"
        @pivot-role="pivotByRole"
        @pivot-ip="pivotByIp"
        @context="showContext"
        @pivot-server="pivotByServer"
      />
    </el-drawer>

    <el-drawer :model-value="!!contextAnchor" title="聊天上下文" size="min(560px, 100%)" @close="closeContext">
      <div v-if="contextAnchor" class="context-panel">
        <div class="aw-panel-title">
          {{ contextAnchor.channelAppName }} · {{ contextAnchor.senderServerName || contextAnchor.senderServerId }} · {{ getChatTypeMeta(contextAnchor.chatType).label }}
          {{ contextAnchor.familyName || contextAnchor.familyId }}
        </div>
        <div class="aw-panel-sub">前后 7 天内各最多 20 条，按发言时间正序{{ liveEnabled ? '，关闭后恢复实时监控' : '' }}</div>
        <el-alert v-if="contextError" :title="contextError" type="error" :closable="false" />
        <div v-else-if="contextRows.length" ref="contextList" class="context-list">
          <article v-for="row in contextRows" :key="row.id" class="chat-row" :class="{ 'is-selected': row.id === contextAnchor.id, selected: row.id === contextAnchor.id }">
            <div class="chat-row-meta">
              <el-tag v-if="row.id === contextAnchor.id" size="small" effect="plain">原消息</el-tag>
              <span class="aw-mono time-stamp">{{ formatBeijingDateTime(row.eventTimeMs) }}</span>
              <strong>{{ row.senderRoleName }} [{{ row.senderRoleId }}]</strong>
              <span v-if="row.chatType === 'private'" class="muted">→ {{ row.recipientRoleName || row.recipientRoleId }}</span>
            </div>
            <div class="chat-row-body">
              <template v-for="(seg, i) in splitHighlightedSegments(row.content, activeQuery?.keyword ?? '', watchwords)" :key="i">
                <mark v-if="seg.kind === 'watchword'" class="hl-watch">{{ seg.text }}</mark>
                <mark v-else-if="seg.kind === 'keyword'" class="hl-key">{{ seg.text }}</mark>
                <template v-else>{{ seg.text }}</template>
              </template>
            </div>
          </article>
          <div v-if="contextRows.length === 1" class="aw-panel-sub" style="padding: 10px 14px;">该会话在此范围内没有其他消息。</div>
        </div>
        <span v-else class="muted">正在加载上下文…</span>
      </div>
    </el-drawer>
  </div>
</template>

<style scoped>
.live-strip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 2px 8px;
  border: 1px solid var(--aw-line);
  border-radius: var(--aw-radius);
  background: var(--aw-surface);
  font-size: 12px;
  color: var(--aw-ink-2);
}
.live-strip.is-on {
  border-color: var(--aw-verify);
  background: var(--aw-verify-soft);
  color: var(--aw-verify);
}
.chat-head-search {
  flex-wrap: nowrap;
  flex-shrink: 0;
}
.chat-head-search .el-button {
  margin-left: 0;
}
.chat-keyword {
  width: 190px;
}
.adv-popover {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.adv-popover-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
}
.adv-popover-title {
  font-size: 13px;
  font-weight: 600;
  color: var(--aw-ink);
}
.adv-popover-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  padding: 6px 8px;
  border-radius: var(--aw-radius);
  background: var(--aw-surface-muted);
}
.adv-popover-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px 12px;
}
.adv-field {
  display: flex;
  flex-direction: column;
  gap: 3px;
}
.adv-field label {
  font-size: 11.5px;
  color: var(--aw-ink-3);
}
.adv-checkbox {
  justify-content: flex-end;
  padding-bottom: 2px;
}
.range-pair {
  display: flex;
  align-items: center;
  gap: 6px;
}
.adv-popover-foot {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  padding-top: 8px;
  border-top: 1px solid var(--aw-line);
}
.chat-workspace {
  flex: 1;
  min-height: 220px;
  display: flex;
  align-items: stretch;
  gap: 12px;
  min-width: 0;
}
.chat-feed-head {
  flex-wrap: nowrap;
  gap: 12px;
}
.chat-feed-title {
  display: flex;
  align-items: baseline;
  gap: 10px;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
}
.chat-feed-title .aw-panel-sub {
  overflow: hidden;
  text-overflow: ellipsis;
}
.stream-wrap {
  position: relative;
}
.stream-scroll {
  height: 100%;
  overflow-y: auto;
}
.pending-pill {
  position: absolute;
  top: 10px;
  left: 50%;
  transform: translateX(-50%);
  z-index: 5;
  border: 1px solid #bfdbfe;
  background: var(--aw-accent-soft);
  color: var(--aw-accent);
  font-size: 12px;
  font-weight: 600;
  padding: 4px 12px;
  border-radius: 999px;
  box-shadow: var(--aw-shadow-sm);
  cursor: pointer;
}
.date-separator {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 6px 14px;
  color: var(--aw-ink-3);
  font-size: 11px;
  font-weight: 600;
  background: var(--aw-surface-muted);
  border-bottom: 1px solid var(--aw-line);
}
.chat-row {
  padding: 8px 14px;
  border-bottom: 1px solid var(--aw-line);
  cursor: pointer;
  transition: background-color 0.12s ease;
}
.chat-row:hover {
  background: var(--aw-surface-muted);
}
.chat-row.is-selected {
  background: var(--aw-accent-soft);
  box-shadow: inset 3px 0 0 var(--aw-accent);
}
.chat-row.is-watch {
  background: var(--aw-danger-soft);
  box-shadow: inset 3px 0 0 var(--aw-danger);
}
.chat-row.is-watch.is-selected {
  background: var(--aw-danger-soft);
  box-shadow: inset 3px 0 0 var(--aw-accent);
}
.chat-row-meta {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  margin-bottom: 3px;
  font-size: 12px;
}
.time-stamp {
  font-size: 11.5px;
  color: var(--aw-ink-3);
}
.inline-chip,
.actor-link {
  border: 0;
  background: transparent;
  padding: 0 4px;
  border-radius: var(--aw-radius-sm);
  font-size: 12px;
  color: var(--aw-ink-2);
  cursor: pointer;
}
.inline-chip {
  background: var(--aw-surface-muted);
}
.inline-chip:hover {
  background: var(--aw-accent-soft);
  color: var(--aw-accent);
}
.inline-chip:disabled {
  cursor: default;
  opacity: 0.7;
}
.actor-link {
  color: var(--aw-ink);
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
}
.actor-link small {
  color: var(--aw-ink-3);
  font-size: 11px;
}
.actor-link:hover {
  background: var(--aw-accent-soft);
  color: var(--aw-accent);
}
.recharge-text {
  color: var(--aw-verify);
  font-size: 11.5px;
  font-weight: 500;
}
.meta-tail {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 11.5px;
}
.chat-row-body {
  font-size: 13px;
  line-height: 1.55;
  color: var(--aw-ink);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.batch-divider {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 4px 14px;
  font-size: 11px;
  color: var(--aw-verify);
  background: var(--aw-verify-soft);
  border-bottom: 1px solid var(--aw-line);
  font-weight: 500;
}
.muted {
  color: var(--aw-ink-3);
  font-size: 11.5px;
}
.chat-footer {
  justify-content: space-between;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  font-size: 12px;
}
.pagination-controls {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--aw-ink-2);
}
.watchword-popover {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.watchword-head {
  font-size: 12px;
  font-weight: 600;
  color: var(--aw-ink-2);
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
  font-size: 11.5px;
  color: var(--aw-ink-3);
}
.preset-chip {
  border: 1px dashed var(--aw-line-strong);
  background: var(--aw-surface-muted);
  color: var(--aw-ink-2);
  border-radius: 999px;
  padding: 1px 7px;
  font-size: 11px;
  cursor: pointer;
}
.preset-chip:hover {
  border-color: var(--aw-danger);
  color: var(--aw-danger);
}
.context-panel {
  display: flex;
  flex-direction: column;
  gap: 8px;
  height: 100%;
  overflow-wrap: anywhere;
}
.context-list {
  position: relative;
  overflow-y: auto;
  border: 1px solid var(--aw-line);
  border-radius: var(--aw-radius);
}
.context-list .chat-row {
  cursor: text;
}
.hl-key {
  background: #fef08a;
  color: var(--aw-ink);
  padding: 0 2px;
  border-radius: 3px;
}
.hl-watch {
  background: var(--aw-danger-soft);
  color: var(--aw-danger);
  font-weight: 600;
  padding: 0 2px;
  border-radius: 3px;
}
@media (max-width: 960px) {
  .chat-feed-head {
    flex-wrap: wrap;
  }
  .chat-head-search {
    flex-wrap: wrap;
  }
}
@media (max-width: 760px) {
  .adv-popover-grid {
    grid-template-columns: 1fr;
  }
  .meta-tail {
    margin-left: 0;
  }
}
</style>
