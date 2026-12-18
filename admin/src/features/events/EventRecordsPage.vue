<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { sdkAdminApi, apiErrorMessage } from '../../api/http'
import { setPivot, takePivot } from '../archivePivot'

const props = defineProps<{ gameId: number | null }>()
const emit = defineEmits<{ navigate: [page: 'chat_monitor'] }>()

interface ChannelApp {
  id: number
  code: string
  name: string
  status: number
}

interface EventDefinition {
  scope: 'game' | 'server'
  code: string
  name: string
  enabled: boolean
}

interface EventCatalog {
  definitions: EventDefinition[]
}

interface EventRecord {
  id: string
  channelAppId: number
  channelAppCode: string
  channelAppName: string
  eventType: string
  env: 'prod' | 'test'
  openId: string
  roleId: string
  roleName: string
  serverId: string
  serverName: string
  roleLevel: number | null
  vipLevel: number | null
  eventTime: string | null
  createdAt: string
}

interface EventRecordDetail extends EventRecord {
  data: unknown
}

interface ActiveFilters {
  gameId: number
  channelAppId: number
  env: 'prod' | 'test'
  startTime: string
  endTime: string
  eventType?: string
  timeField: 'event' | 'created'
  pageSize: number
}

const apps = ref<ChannelApp[]>([])
const appsLoading = ref(false)
const channelAppId = ref<number | null>(null)
const env = ref<'' | 'prod' | 'test'>('')
const eventType = ref<string[]>([])
const timeField = ref<'event' | 'created'>('event')
const pageSize = ref(50)
const expanded = ref(false)
const labels = { roleId: '角色 ID', roleName: '角色名包含', openId: 'OpenID', serverId: '区服 ID', serverName: '区服名包含', recordId: '记录 ID' }
const emptyPlayer = () => ({ roleId: '', roleName: '', openId: '', serverId: '', serverName: '', recordId: '' })
const player = ref(emptyPlayer())
const filterCount = computed(() => Object.values(player.value).filter(Boolean).length)
const ranges = ['近15分钟', '近1小时', '今天', '昨天', '近7天', '近30天']
function quickRange(index: number) {
  const now = Date.now()
  const day = 86400000
  if (index < 2) {
    dates.value = [beijingDateTime(new Date(now - (index ? 3600000 : 900000))), beijingDateTime(new Date(now))]
  } else {
    const days = [0, 0, 0, 1, 6, 29][index] ?? 0
    dates.value = [defaultDateRange(now - days * day)[0], defaultDateRange(index === 3 ? now - day : now)[1]]
  }
}
function viewChat(row: EventRecord) {
  if (!props.gameId || !row.roleId || !row.serverId) return
  setPivot({ target: 'chat_monitor', gameId: props.gameId, channelAppId: row.channelAppId, env: row.env,
    roleId: row.roleId, serverId: row.serverId, at: Date.parse(row.eventTime || row.createdAt) })
  emit('navigate', 'chat_monitor')
}
function trace(row: EventRecord) {
  const filters = activeFilters.value
  if (!filters) return
  channelAppId.value = row.channelAppId
  env.value = row.env
  dates.value = [beijingDateTime(new Date(filters.startTime)), beijingDateTime(new Date(Date.parse(filters.endTime) - 1000))]
  timeField.value = filters.timeField
  player.value = { ...emptyPlayer(), roleId: row.roleId, serverId: row.serverId }
  expanded.value = true
  eventType.value = []
  search()
}
const dates = ref<[string, string] | null>(defaultDateRange())
const definitions = ref<EventDefinition[]>([])
const definitionsLoading = ref(false)

const activeFilters = ref<ActiveFilters | null>(null)
const items = ref<EventRecord[]>([])
const nextCursor = ref('')
const archiveNotice = ref('')
const cursors = ref<string[]>([''])
const loading = ref(false)

const drawer = ref(false)
const detail = ref<EventRecordDetail | null>(null)
const detailLoading = ref(false)
const detailJSON = computed(() => detail.value ? (JSON.stringify(detail.value.data, null, 2) ?? '') : '')

const jsonSearch = ref('')
const jsonLines = computed(() => {
  const term = jsonSearch.value.toLowerCase()
  return detailJSON.value.split('\n').flatMap((line, index) => {
    if (term && !line.toLowerCase().includes(term)) return []
    const key = line.match(/^\s*"(?:[^"\\]|\\.)*":/)?.[0] ?? ''
    return [{ number: index + 1, key, value: line.slice(key.length) }]
  })
})

let appSequence = 0
let listSequence = 0
let detailSequence = 0
let listController: AbortController | undefined
let detailController: AbortController | undefined

const eventNames = computed(() => new Map(
  definitions.value.map(item => [item.code, (item.scope === 'server' ? '区服 · ' : '游戏 · ') + item.name + (item.enabled ? '' : '（已停用）')])
))

function beijingDateTime(value: Date): string {
  const parts = new Intl.DateTimeFormat('en-CA', {
    timeZone: 'Asia/Shanghai',
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hourCycle: 'h23'
  }).formatToParts(value)
  const part = (type: string) => parts.find(item => item.type === type)?.value ?? '00'
  return part('year') + '-' + part('month') + '-' + part('day') + ' ' +
    part('hour') + ':' + part('minute') + ':' + part('second')
}

function defaultDateRange(at = Date.now()): [string, string] {
  const today = beijingDateTime(new Date(at)).slice(0, 10)
  return [`${today} 00:00:00`, `${today} 23:59:59`]
}

function toUTC(value: string): string {
  return new Date(value.replace(' ', 'T') + '+08:00').toISOString()
}

function displayTime(value: string): string {
  return new Intl.DateTimeFormat('zh-CN', {
    timeZone: 'Asia/Shanghai',
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hour12: false
  }).format(new Date(value))
}

function eventTypeLabel(code: string): string {
  const name = eventNames.value.get(code)
  return name ? name + ' (' + code + ')' : code
}

async function loadApps() {
  const sequence = ++appSequence
  const gameId = props.gameId
  if (!gameId) {
    apps.value = []
    channelAppId.value = null
    appsLoading.value = false
    return
  }
  appsLoading.value = true
  try {
    const { data } = await sdkAdminApi.get<ChannelApp[]>('/admin/channel-apps', { params: { gameId } })
    if (sequence !== appSequence || gameId !== props.gameId) return
    apps.value = data
    if (!data.some(item => item.id === channelAppId.value)) channelAppId.value = null
  } catch (error) {
    if (sequence === appSequence) ElMessage.error(apiErrorMessage(error, '加载渠道应用失败'))
  } finally {
    if (sequence === appSequence) appsLoading.value = false
  }
}

async function loadDefinitions() {
  definitionsLoading.value = true
  try {
    const { data } = await sdkAdminApi.get<EventCatalog>('/admin/event-catalog')
    definitions.value = data.definitions ?? []
  } catch (error) {
    ElMessage.warning(apiErrorMessage(error, '加载事件类型失败，仍可查询全部事件'))
  } finally {
    definitionsLoading.value = false
  }
}

function buildFilters(): ActiveFilters | null {
  if (!props.gameId) {
    ElMessage.warning('请先选择游戏')
    return null
  }
  if (!channelAppId.value) {
    ElMessage.warning('请选择渠道应用')
    return null
  }
  if (!env.value) {
    ElMessage.warning('请选择环境')
    return null
  }
  if (!dates.value?.[0] || !dates.value?.[1]) {
    ElMessage.warning('请选择完整的时间范围')
    return null
  }

  const startTime = toUTC(dates.value[0])
  const endTime = new Date(Date.parse(toUTC(dates.value[1])) + 1000).toISOString()
  if (new Date(endTime).getTime() <= new Date(startTime).getTime()) {
    ElMessage.warning('结束时间必须晚于开始时间')
    return null
  }

  const filters: ActiveFilters = {
    gameId: props.gameId,
    channelAppId: channelAppId.value,
    env: env.value,
    startTime,
    endTime,
    timeField: timeField.value,
    pageSize: pageSize.value,
    ...Object.fromEntries(Object.entries(player.value).filter(([, value]) => value))
  }
  if (eventType.value.length) filters.eventType = eventType.value.join(',')
  return filters
}

async function loadList(cursor = ''): Promise<boolean> {
  listController?.abort()
  const sequence = ++listSequence
  const filters = activeFilters.value
  nextCursor.value = ''
  if (!filters || filters.gameId !== props.gameId) {
    items.value = []
    loading.value = false
    return false
  }

  const controller = new AbortController()
  listController = controller
  loading.value = true
  try {
    const { data } = await sdkAdminApi.get('/admin/event-records', {
      params: { ...filters, ...(cursor ? { cursor } : {}) },
      signal: controller.signal
    })
    if (sequence !== listSequence || filters.gameId !== props.gameId) return false
    archiveNotice.value = data.data.archiveNotice ?? ''
    items.value = data.data.items
    nextCursor.value = data.data.nextCursor
    return true
  } catch (error) {
    if (sequence === listSequence) {
      items.value = []
      ElMessage.error(apiErrorMessage(error, '查询事件记录失败'))
    }
    return false
  } finally {
    if (sequence === listSequence) loading.value = false
  }
}

function search() {
  const filters = buildFilters()
  if (!filters) return
  items.value = []
  activeFilters.value = filters
  cursors.value = ['']
  void loadList()
}

function reset() {
  channelAppId.value = null
  env.value = ''
  ++listSequence
  listController?.abort()
  archiveNotice.value = ''
  loading.value = false
  eventType.value = []
  timeField.value = 'event'
  pageSize.value = 50
  expanded.value = false
  player.value = emptyPlayer()
  dates.value = defaultDateRange()
  activeFilters.value = null
  items.value = []
  nextCursor.value = ''
  cursors.value = ['']
  closeDetail()
}

async function next() {
  const cursor = nextCursor.value
  if (cursor && await loadList(cursor)) cursors.value.push(cursor)
}

async function previous() {
  const index = cursors.value.length - 2
  if (index >= 0 && await loadList(cursors.value[index] ?? '')) cursors.value.pop()
}

async function openDetail(row: EventRecord) {
  detailController?.abort()
  const sequence = ++detailSequence
  const filters = activeFilters.value
  if (!filters) return

  detail.value = null
  jsonSearch.value = ''
  drawer.value = true
  detailLoading.value = true
  const controller = new AbortController()
  detailController = controller
  try {
    const { data } = await sdkAdminApi.get('/admin/event-records/' + encodeURIComponent(row.id), {
      params: { gameId: filters.gameId, channelAppId: row.channelAppId, env: row.env },
      signal: controller.signal
    })
    if (sequence === detailSequence && filters.gameId === props.gameId) detail.value = data.data
  } catch (error) {
    if (sequence === detailSequence) ElMessage.error(apiErrorMessage(error, '查询事件详情失败'))
  } finally {
    if (sequence === detailSequence) detailLoading.value = false
  }
}

async function copyText(text: string) {
  try {
    await navigator.clipboard.writeText(text)
    ElMessage.success('已复制')
  } catch {
    ElMessage.warning('复制失败，请手动选择内容')
  }
}

function closeDetail() {
  ++detailSequence
  detailController?.abort()
  drawer.value = false
  detail.value = null
}

watch(() => props.gameId, async gameId => {
  reset()
  apps.value = []
  const pivot = gameId && takePivot('event_records', gameId)
  await loadApps()
  if (!pivot || props.gameId !== gameId || !apps.value.some(app => app.id === pivot.channelAppId)) return
  channelAppId.value = pivot.channelAppId
  env.value = pivot.env
  player.value.roleId = pivot.roleId
  player.value.serverId = pivot.serverId
  expanded.value = true
  dates.value = defaultDateRange(pivot.at)
  search()
}, { immediate: true })

onMounted(() => { void loadDefinitions() })

onBeforeUnmount(() => {
  ++appSequence
  ++listSequence
  ++detailSequence
  listController?.abort()
  detailController?.abort()
})
</script>

<template>
  <main class="mp-page event-record-page">
    <el-alert v-if="archiveNotice" type="warning" :closable="false" :title="archiveNotice" show-icon />
    <div class="mp-page-header">
      <div>
        <h1>事件记录</h1>
        <p>按北京时间查询游戏和区服事件。选择「追踪」查看同区服角色在所选时段的全部事件。</p>
      </div>
      <el-button :disabled="!activeFilters" :loading="loading" @click="search">刷新查询</el-button>
    </div>

    <section class="mp-surface mp-surface--padded mp-table-panel">
      <el-form inline class="mp-filter-bar event-record-filters" @submit.prevent="search">
        <el-form-item label="渠道应用">
          <el-select v-model="channelAppId" filterable clearable placeholder="请选择渠道包"
                     :loading="appsLoading" :disabled="!gameId" style="width: 230px">
            <el-option v-for="app in apps" :key="app.id" :label="app.name + ' (' + app.code + ')'" :value="app.id" />
          </el-select>
        </el-form-item>
        <el-form-item label="环境">
          <el-select v-model="env" clearable placeholder="请选择环境" style="width: 120px">
            <el-option label="正式" value="prod" />
            <el-option label="测试" value="test" />
          </el-select>
        </el-form-item>
        <el-form-item label="事件类型">
          <el-select v-model="eventType" multiple collapse-tags :multiple-limit="50" filterable clearable placeholder="全部事件"
                     :loading="definitionsLoading" style="width: 220px">
            <el-option v-for="item in definitions" :key="item.scope + '/' + item.code"
                       :label="eventTypeLabel(item.code)" :value="item.code" />
          </el-select>
        </el-form-item>
        <el-form-item>
          <el-select v-model="timeField" aria-label="时间维度" style="width: 116px">
            <el-option label="事件时间" value="event" />
            <el-option label="创建时间" value="created" />
          </el-select>
        </el-form-item>
        <el-form-item>
          <el-date-picker v-model="dates" type="datetimerange" value-format="YYYY-MM-DD HH:mm:ss"
                          format="YYYY-MM-DD HH:mm:ss" range-separator="至"
                          start-placeholder="开始时间" end-placeholder="结束时间"
                          :default-time="[new Date(2000, 0, 1, 0, 0, 0), new Date(2000, 0, 1, 23, 59, 59)]"
                          style="width: 365px" />
        </el-form-item>
        <el-form-item>
          <el-button type="primary" native-type="submit" :loading="loading"
                     :disabled="!gameId || appsLoading">查询</el-button>
          <el-button @click="reset">重置</el-button>
          <el-button link type="primary" @click="expanded = !expanded">{{ expanded ? '收起筛选' : '高级筛选' }}{{ filterCount ? ` (${filterCount})` : '' }}</el-button>
        </el-form-item>
        <div class="quick-times">
          <el-button v-for="(label, index) in ranges" :key="label" link @click="quickRange(index)">{{ label }}</el-button>
        </div>
        <div v-if="expanded" class="player-filters">
          <label v-for="(label, key) in labels" :key="key">
            <span>{{ label }}</span>
            <el-input v-model.trim="player[key]" :aria-label="label" clearable :maxlength="key === 'recordId' ? 32 : 128" />
          </label>
        </div>
      </el-form>

      <el-alert
        v-if="eventType.includes('role_chat')"
        type="info"
        show-icon
        :closable="false"
        style="margin-bottom: 14px"
      >
        <template #title>
          <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap">
            <span>聊天事件（role_chat）新数据已分流至专用聊天表归档，可使用「聊天监控」进行多维度检索、实时盯屏与导出。</span>
            <el-button link type="primary" @click="emit('navigate', 'chat_monitor')">前往聊天监控</el-button>
          </div>
        </template>
      </el-alert>

      <div class="event-record-table-heading">
        <span class="muted">按{{ (activeFilters?.timeField ?? timeField) === 'event' ? '事件' : '创建' }}时间倒序 · 本页 {{ items.length }} 条</span>
        <span v-if="activeFilters" class="muted">
          {{ apps.find(item => item.id === activeFilters?.channelAppId)?.name ?? '渠道应用' }}
          · {{ activeFilters.env === 'prod' ? '正式' : '测试' }}
        </span>
      </div>

      <el-table height="100%" :data="items" v-loading="loading" row-key="id" stripe>
        <el-table-column :label="activeFilters?.timeField === 'created' ? '创建时间' : '事件时间'" width="182">
          <template #default="{ row }">{{ displayTime(activeFilters?.timeField === 'created' ? row.createdAt : row.eventTime) }}</template>
        </el-table-column>
        <el-table-column label="事件类型" min-width="165" show-overflow-tooltip>
          <template #default="{ row }">
            <span :title="row.eventType">{{ eventNames.get(row.eventType) || row.eventType }}</span>
            <small v-if="eventNames.has(row.eventType)" class="secondary">{{ row.eventType }}</small>
          </template>
        </el-table-column>
        <el-table-column label="角色 / ID" min-width="145" show-overflow-tooltip>
          <template #default="{ row }">
            <div>{{ row.roleName || '—' }}</div>
            <el-button v-if="row.roleId" link title="复制角色 ID" @click="copyText(row.roleId)">{{ row.roleId }}</el-button>
          </template>
        </el-table-column>
        <el-table-column label="区服 / ID" min-width="120" show-overflow-tooltip>
          <template #default="{ row }">{{ row.serverName || '—' }}<small class="secondary">{{ row.serverId }}</small></template>
        </el-table-column>
        <el-table-column label="等级 / VIP" width="103">
          <template #default="{ row }">{{ row.roleLevel ?? '—' }} / {{ row.vipLevel ?? '—' }}</template>
        </el-table-column>
        <el-table-column label="渠道包 / 环境" min-width="125" show-overflow-tooltip>
          <template #default="{ row }">{{ row.channelAppCode }}<small class="secondary">{{ row.env === 'prod' ? '正式' : '测试' }}</small></template>
        </el-table-column>
        <el-table-column label="操作" width="164" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="openDetail(row)">详情</el-button>
            <template v-if="row.roleId && row.serverId">
              <el-button link type="primary" @click="trace(row)">追踪</el-button>
              <el-button link type="primary" title="查看事件当天的角色发言" @click="viewChat(row)">聊天</el-button>
            </template>
          </template>
        </el-table-column>
        <template #empty>
          <span v-if="!loading">{{ activeFilters ? '当前筛选条件下没有事件记录' : '选择渠道应用、环境和时间范围后查询' }}</span>
        </template>
      </el-table>

      <div class="mp-pagination">
        <el-select v-model="pageSize" aria-label="每页条数" style="width: 112px" :disabled="loading" @change="activeFilters && search()">
          <el-option v-for="n in [20,50,100,200]" :key="n" :value="n" :label="`${n} 条/页`" />
        </el-select>
        <el-button :disabled="cursors.length <= 1 || loading" @click="previous">上一页</el-button>
        <span>第 {{ cursors.length }} 页</span>
        <el-button :disabled="!nextCursor || loading" @click="next">下一页</el-button>
      </div>
    </section>

    <el-drawer v-model="drawer" title="事件记录详情" size="min(760px, 100%)" @close="closeDetail">
      <div v-loading="detailLoading" class="event-record-detail">
        <template v-if="detail">
          <el-descriptions border :column="1">
            <el-descriptions-item label="记录 ID"><span class="mp-mono">{{ detail.id }}</span></el-descriptions-item>
            <el-descriptions-item label="渠道应用">{{ detail.channelAppName }} (<span class="mp-mono">{{ detail.channelAppCode }}</span>)</el-descriptions-item>
            <el-descriptions-item label="事件类型">{{ eventTypeLabel(detail.eventType) }}</el-descriptions-item>
            <el-descriptions-item label="环境">{{ detail.env === 'prod' ? '正式' : '测试' }}</el-descriptions-item>
            <el-descriptions-item label="事件时间">{{ detail.eventTime ? displayTime(detail.eventTime) : '未上报' }}</el-descriptions-item>
            <el-descriptions-item label="创建时间"><span class="mp-mono">{{ displayTime(detail.createdAt) }}</span></el-descriptions-item>
          </el-descriptions>
          <el-descriptions title="玩家信息" border :column="1" style="margin-top: 18px">
            <el-descriptions-item label="角色">{{ detail.roleName || '—' }} <el-button v-if="detail.roleId" link type="primary" @click="copyText(detail.roleId)">{{ detail.roleId }} · 复制</el-button></el-descriptions-item>
            <el-descriptions-item label="OpenID"><el-button v-if="detail.openId" link type="primary" @click="copyText(detail.openId)">{{ detail.openId }} · 复制</el-button><span v-else>—</span></el-descriptions-item>
            <el-descriptions-item label="区服">{{ detail.serverName || '—' }} ({{ detail.serverId || '—' }})</el-descriptions-item>
            <el-descriptions-item label="等级 / VIP">{{ detail.roleLevel ?? '—' }} / {{ detail.vipLevel ?? '—' }}</el-descriptions-item>
          </el-descriptions>
          <div class="event-record-json-heading">
            <strong>原始游戏请求 JSON</strong>
            <el-button size="small" @click="copyText(detailJSON)">复制 JSON</el-button>
          </div>
          <el-input v-model="jsonSearch" clearable placeholder="筛选包含字段名或值的行" aria-label="查找 JSON" />
          <div class="event-record-json">
            <div v-for="line in jsonLines" :key="line.number"><span class="line-number">{{ line.number }}</span><span class="json-key">{{ line.key }}</span>{{ line.value }}</div>
            <span v-if="!jsonLines.length">没有匹配的行</span>
          </div>
        </template>
      </div>
    </el-drawer>
  </main>
</template>

<style scoped>
.secondary { display: block; color: var(--el-text-color-secondary); font-size: 12px; }
.quick-times, .player-filters { display: flex; flex-wrap: wrap; gap: 8px; width: 100%; margin-bottom: 8px; }
.player-filters { display: grid; grid-template-columns: repeat(auto-fit, minmax(180px, 1fr)); }
.player-filters label { display: flex; align-items: center; gap: 8px; font-size: 13px; white-space: nowrap; color: var(--el-text-color-regular); }
.player-filters .el-input { min-width: 0; }
.event-record-filters { max-height: 38vh; overflow: auto; flex-shrink: 0; }

.event-record-table-heading,
.event-record-json-heading {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 14px;
}
.event-record-table-heading { margin: 4px 0 10px; }
.event-record-detail { min-height: 160px; }
.event-record-json-heading { margin: 20px 0 10px; }
.line-number { display: inline-block; min-width: 4ch; margin-right: 1em; text-align: right; user-select: none; color: var(--el-text-color-secondary); }
.json-key { color: var(--el-color-primary); }
.event-record-json {
  max-height: 60vh;
  overflow: auto;
  margin: 0;
  padding: 16px;
  border: 1px solid var(--mp-border);
  border-radius: 8px;
  background: var(--mp-surface-subtle);
  color: var(--mp-ink);
  font: 12px/1.7 var(--mp-font-mono);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
@media (max-width: 900px) {
  .event-record-filters { display: flex; flex-direction: column; flex-wrap: nowrap; align-items: stretch; }
  .event-record-filters :deep(.el-form-item) { margin-right: 0; }
  .event-record-filters :deep(.el-date-editor) { width: 100% !important; }
}
</style>
