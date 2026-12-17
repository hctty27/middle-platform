<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { sdkAdminApi, apiErrorMessage } from '../../api/http'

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
}

const apps = ref<ChannelApp[]>([])
const appsLoading = ref(false)
const channelAppId = ref<number | null>(null)
const env = ref<'' | 'prod' | 'test'>('')
const eventType = ref('')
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

function defaultDateRange(): [string, string] {
  const today = beijingDateTime(new Date()).slice(0, 10)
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
  const endTime = toUTC(dates.value[1])
  if (new Date(endTime).getTime() <= new Date(startTime).getTime()) {
    ElMessage.warning('结束时间必须晚于开始时间')
    return null
  }

  const filters: ActiveFilters = {
    gameId: props.gameId,
    channelAppId: channelAppId.value,
    env: env.value,
    startTime,
    endTime
  }
  if (eventType.value) filters.eventType = eventType.value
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
  activeFilters.value = filters
  cursors.value = ['']
  void loadList()
}

function reset() {
  channelAppId.value = null
  env.value = ''
  eventType.value = ''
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

async function copyJSON() {
  if (!detailJSON.value) return
  try {
    await navigator.clipboard.writeText(detailJSON.value)
    ElMessage.success('JSON 已复制')
  } catch {
    ElMessage.warning('复制失败，请手动选择 JSON 内容')
  }
}

function closeDetail() {
  ++detailSequence
  detailController?.abort()
  drawer.value = false
  detail.value = null
}

watch(() => props.gameId, () => {
  listController?.abort()
  closeDetail()
  activeFilters.value = null
  items.value = []
  nextCursor.value = ''
  cursors.value = ['']
  void loadApps()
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
        <p>查询已归档到研发数据库的游戏事件和区服事件。原始数据只读，不提供修改或删除。</p>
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
          <el-select v-model="eventType" filterable clearable placeholder="全部事件"
                     :loading="definitionsLoading" style="width: 220px">
            <el-option v-for="item in definitions" :key="item.scope + '/' + item.code"
                       :label="eventTypeLabel(item.code)" :value="item.code" />
          </el-select>
        </el-form-item>
        <el-form-item label="时间范围">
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
        </el-form-item>
      </el-form>

      <el-alert
        v-if="eventType === 'role_chat'"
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
        <span class="muted">按创建时间倒序 · 默认当天 · 每页 50 条</span>
        <span v-if="activeFilters" class="muted">
          {{ apps.find(item => item.id === activeFilters?.channelAppId)?.name ?? '渠道应用' }}
          · {{ activeFilters.env === 'prod' ? '正式' : '测试' }}
        </span>
      </div>

      <el-table height="100%" :data="items" v-loading="loading" row-key="id" stripe>
        <el-table-column label="创建时间" min-width="180">
          <template #default="{ row }"><span class="mp-mono">{{ displayTime(row.createdAt) }}</span></template>
        </el-table-column>
        <el-table-column label="渠道包 Code" min-width="160" show-overflow-tooltip>
          <template #default="{ row }"><span class="mp-code">{{ row.channelAppCode }}</span></template>
        </el-table-column>
        <el-table-column label="事件类型" min-width="190" show-overflow-tooltip>
          <template #default="{ row }">{{ eventTypeLabel(row.eventType) }}</template>
        </el-table-column>
        <el-table-column label="环境" width="90">
          <template #default="{ row }">
            <el-tag :type="row.env === 'prod' ? 'success' : 'warning'">{{ row.env === 'prod' ? '正式' : '测试' }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="96" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" @click="openDetail(row)">查看 JSON</el-button>
          </template>
        </el-table-column>
        <template #empty>
          <span v-if="!loading">{{ activeFilters ? '当前筛选条件下没有事件记录' : '选择渠道应用、环境和时间范围后查询' }}</span>
        </template>
      </el-table>

      <div class="mp-pagination">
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
            <el-descriptions-item label="创建时间"><span class="mp-mono">{{ displayTime(detail.createdAt) }}</span></el-descriptions-item>
          </el-descriptions>
          <div class="event-record-json-heading">
            <strong>原始游戏请求 JSON</strong>
            <el-button size="small" @click="copyJSON">复制 JSON</el-button>
          </div>
          <pre class="event-record-json">{{ detailJSON }}</pre>
        </template>
      </div>
    </el-drawer>
  </main>
</template>

<style scoped>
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
  .event-record-filters { display: flex; flex-direction: column; align-items: stretch; }
  .event-record-filters :deep(.el-form-item) { margin-right: 0; }
  .event-record-filters :deep(.el-date-editor) { width: 100% !important; }
}
</style>
