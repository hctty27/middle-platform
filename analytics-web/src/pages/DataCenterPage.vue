<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { authMode, can, currentUser } from '../auth/authStore'
import { describeGrant } from '../auth/dataScopes'
import { analyticsApi, extractErrorMessage } from '../api/client'
import { mcpMonitorApi } from '../api/mcpMonitorClient'
import type { GlobalContextState, IngestStatusPayload, MetricDefinition, ScopeOptions } from '../types/analytics'
import type { McpApiKey, McpAuditLog, SchemaGuidePayload } from '../types/mcpMonitor'
import { copyToClipboard } from '../utils/clipboard'
import { usePersonalMcp } from './usePersonalMcp'
import DataCenterMcpTab from '../components/datacenter/DataCenterMcpTab.vue'
import DataCenterAuditTab from '../components/datacenter/DataCenterAuditTab.vue'
import DataCenterExportTab from '../components/datacenter/DataCenterExportTab.vue'
import DataCenterMetricsTab from '../components/datacenter/DataCenterMetricsTab.vue'

export type DataCenterTabKey = 'mine' | 'mcp' | 'audit' | 'raw' | 'reports' | 'metrics'

const props = defineProps<ScopeOptions & {
  ctx: GlobalContextState
  authenticated: boolean
}>()

const emit = defineEmits<{
  (e: 'tab-change', tab: DataCenterTabKey): void
}>()

const isSso = authMode() === 'sso'
const activeTab = ref<DataCenterTabKey>(!isSso ? 'mcp' : can('dashboard.read') ? 'mine' : can('report.export') ? 'reports' : 'metrics')
const personal = usePersonalMcp(() => activeTab.value === 'mine', () => props.games.length > 0)
const mine = personal.state

const loadingMetrics = ref(false)
const metrics = ref<MetricDefinition[]>([])
const ingestStatus = ref<IngestStatusPayload | null>(null)
const schemaGuide = ref<SchemaGuidePayload | null>(null)

const mcpLoading = ref(false)
const mcpKeys = ref<McpApiKey[]>([])
const mcpAudits = ref<McpAuditLog[]>([])
const mcpTableNotReady = ref('')
const myAudits = ref<McpAuditLog[]>([])
const myAuditsLoading = ref(false)
const myAuditsError = ref('')
const newlyCreatedKey = ref('')
const accessRevision = ref(0)
let myAuditSeq = 0

watch(activeTab, tab => {
  emit('tab-change', tab)
  if (!isSso) clearAccess()
  if (isSso && tab === 'mine') void loadMyAudit()
})

const gameNameMap = computed<Record<number, string>>(() => {
  const map: Record<number, string> = {}
  for (const g of props.games) map[g.id] = g.name
  return map
})

const selectedGameName = computed(() =>
  (props.ctx.gameId ? gameNameMap.value[props.ctx.gameId] : '') || props.games[0]?.name || ''
)

const personalScope = computed(() => currentUser.value ? describeGrant(currentUser.value, props) : '')

function hideKey() {
  mine.rawKey = ''
  newlyCreatedKey.value = ''
}

function clearAccess() {
  ++accessRevision.value
  personal.leave()
  newlyCreatedKey.value = ''
}

function onVisibilityChange() {
  if (!document.hidden) return
  if (mine.busy) clearAccess()
  else hideKey()
}

function handleCreatedKey(raw: string, revision: number) {
  if (revision === accessRevision.value) newlyCreatedKey.value = raw
}

function resetPersonalKey() {
  void personal.load(async () => {
    try {
      await ElMessageBox.confirm('重置后旧 Key 将立即失效，请保存新 Key 并更新所有客户端配置。', '重置个人 MCP Key', {
        type: 'warning', confirmButtonText: '确认重置', cancelButtonText: '取消'
      })
      return true
    } catch { return false }
  })
}

async function copyText(text: string, label = '已复制到剪贴板') {
  const ok = await copyToClipboard(text)
  if (ok) ElMessage.success(label)
  else ElMessage.warning('当前浏览器环境不支持自动复制，请手动选中复制')
}

function fmtTime(raw: string | null | undefined): string {
  if (!raw) return '—'
  const d = new Date(raw)
  return Number.isNaN(d.getTime()) ? raw : d.toLocaleString('zh-CN', { hour12: false })
}

async function loadMcp() {
  if (!props.authenticated || !can('mcp.manage')) return
  mcpLoading.value = true
  mcpTableNotReady.value = ''
  try {
    if (isSso) {
      const aRes = await mcpMonitorApi.listAudit({ limit: 200 })
      mcpKeys.value = []
      mcpAudits.value = aRes.logs ?? []
    } else {
      const [kRes, aRes] = await Promise.all([
        mcpMonitorApi.listKeys(),
        mcpMonitorApi.listAudit({ limit: 200 })
      ])
      mcpKeys.value = kRes.keys ?? []
      mcpAudits.value = aRes.logs ?? []
    }
  } catch (err) {
    const msg = extractErrorMessage(err, '加载 MCP 管控信息失败')
    if (msg.includes('ops_analytics.sql') || msg.includes('V0047') || msg.includes('尚未初始化')) {
      mcpTableNotReady.value = msg
    } else {
      ElMessage.error(msg)
    }
  } finally {
    mcpLoading.value = false
  }
}

async function loadMyAudit() {
  if (!isSso || !props.authenticated || !can('dashboard.read')) return
  const seq = ++myAuditSeq
  myAuditsLoading.value = true
  myAuditsError.value = ''
  try {
    const res = await mcpMonitorApi.listMyAudit({ limit: 20 })
    if (seq === myAuditSeq) myAudits.value = res.logs ?? []
  } catch (err) {
    if (seq === myAuditSeq) myAuditsError.value = extractErrorMessage(err, '加载最近调用记录失败')
  } finally {
    if (seq === myAuditSeq) myAuditsLoading.value = false
  }
}

async function loadMeta() {
  if (!props.authenticated) return
  loadingMetrics.value = true
  try {
    const [mRes, stRes, sgRes] = await Promise.all([
      analyticsApi.getMetrics(),
      !isSso || can('users.manage') ? analyticsApi.getIngestStatus().catch(() => null) : null,
      mcpMonitorApi.getSchemaGuide().catch(() => null)
    ])
    metrics.value = mRes.metrics
    ingestStatus.value = stRes
    schemaGuide.value = sgRes
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '加载口径手册失败'))
  } finally {
    loadingMetrics.value = false
  }
}

async function loadAll() {
  if (activeTab.value === 'mine') {
    await Promise.all([personal.load(), loadMyAudit()])
    return
  }
  await Promise.all([loadMcp(), loadMeta()])
}

onMounted(() => {
  window.addEventListener('pagehide', clearAccess)
  document.addEventListener('visibilitychange', onVisibilityChange)
  emit('tab-change', activeTab.value)
  void Promise.all([loadMcp(), loadMeta()])
  if (activeTab.value === 'mine') {
    void personal.load()
    void loadMyAudit()
  }
})
onBeforeUnmount(() => {
  clearAccess()
  window.removeEventListener('pagehide', clearAccess)
  document.removeEventListener('visibilitychange', onVisibilityChange)
})
defineExpose({ reload: loadAll })
</script>

<template>
  <div class="aw-fill-col">
    <div class="aw-toolbar" style="justify-content: space-between; flex-shrink: 0;">
      <div class="aw-tabs" style="flex-wrap: wrap;">
        <button v-if="isSso && can('dashboard.read')" type="button" class="aw-tab-btn" :class="{ 'is-active': activeTab === 'mine' }" @click="activeTab = 'mine'">
          我的 MCP
        </button>
        <button v-if="!isSso && can('mcp.manage')" type="button" class="aw-tab-btn" :class="{ 'is-active': activeTab === 'mcp' }" @click="activeTab = 'mcp'">
          MCP 接入与管控
        </button>
        <button v-if="can('mcp.manage')" type="button" class="aw-tab-btn" :class="{ 'is-active': activeTab === 'audit' }" @click="activeTab = 'audit'">
          MCP 调用审计（{{ mcpAudits.length }}）
        </button>
        <button v-if="can('raw.export')" type="button" class="aw-tab-btn" :class="{ 'is-active': activeTab === 'raw' }" @click="activeTab = 'raw'">
          明细底表与分析包
        </button>
        <button v-if="can('report.export')" type="button" class="aw-tab-btn" :class="{ 'is-active': activeTab === 'reports' }" @click="activeTab = 'reports'">
          标准汇总报表导出
        </button>
        <button type="button" class="aw-tab-btn" :class="{ 'is-active': activeTab === 'metrics' }" @click="activeTab = 'metrics'">
          字段说明与口径手册（{{ metrics.length }}）
        </button>
      </div>
    </div>

    <DataCenterMcpTab
      v-if="activeTab === 'mine' || (!isSso && activeTab === 'mcp')"
      :active-tab="activeTab"
      :is-sso="isSso"
      :games="games"
      :game-name-map="gameNameMap"
      :selected-game-name="selectedGameName"
      :personal-scope="personalScope"
      :mine="mine"
      :my-audits="myAudits"
      :my-audits-loading="myAuditsLoading"
      :my-audits-error="myAuditsError"
      :mcp-loading="mcpLoading"
      :mcp-keys="mcpKeys"
      :mcp-table-not-ready="mcpTableNotReady"
      :newly-created-key="newlyCreatedKey"
      :access-revision="accessRevision"
      :copy-text="copyText"
      :fmt-time="fmtTime"
      @reset-personal-key="resetPersonalKey"
      @hide-key="hideKey"
      @created-key="handleCreatedKey"
      @reload-mcp="loadMcp"
      @reload-my-audit="loadMyAudit"
    />

    <DataCenterAuditTab
      v-else-if="activeTab === 'audit' && can('mcp.manage')"
      :is-sso="isSso"
      :loading="mcpLoading"
      :table-not-ready="mcpTableNotReady"
      :keys="mcpKeys"
      :audits="mcpAudits"
      :game-name-map="gameNameMap"
      :fmt-time="fmtTime"
    />

    <DataCenterExportTab
      v-else-if="(activeTab === 'raw' && can('raw.export')) || (activeTab === 'reports' && can('report.export'))"
      :mode="activeTab === 'raw' ? 'raw' : 'reports'"
      :is-sso="isSso"
      :ctx="ctx"
    />

    <DataCenterMetricsTab
      v-else-if="activeTab === 'metrics'"
      :loading="loadingMetrics"
      :metrics="metrics"
      :ingest-status="ingestStatus"
      :schema-guide="schemaGuide"
      :copy-text="copyText"
    />
  </div>
</template>
