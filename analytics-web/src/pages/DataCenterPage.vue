<script setup lang="ts">
import { contextFilter, datedFilter, serverScopeNote } from '../utils/filters'
import { describeGrant } from '../auth/dataScopes'
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { authMode, can, currentUser, formatLookbackDays, roleLabels } from '../auth/authStore'
import { analyticsApi, extractErrorMessage } from '../api/client'
import { mcpMonitorApi } from '../api/mcpMonitorClient'
import type {
  CohortType,
  EntityType,
  ExportReportType,
  ScopeOptions,
  GlobalContextState,
  IngestStatusPayload,
  MetricDefinition,
  ProductGranularity,
  RawTableType,
  RetentionType
} from '../types/analytics'
import type { McpApiKey, McpAuditLog, McpRole, SchemaGuidePayload } from '../types/mcpMonitor'
import { saveBlob } from '../utils/format'
import { copyToClipboard } from '../utils/clipboard'
import { buildMcpEndpoint, buildMcpSnippets, EXAMPLE_MONITOR_PROMPTS, EXAMPLE_QUERY_PROMPTS } from '../utils/mcpSnippets'
import { usePersonalMcp } from './usePersonalMcp'

export type DataCenterTabKey = 'mine' | 'mcp' | 'audit' | 'raw' | 'reports' | 'metrics'

const props = defineProps<ScopeOptions & {
  ctx: GlobalContextState
  authenticated: boolean
}>()

const emit = defineEmits<{
  (e: 'tab-change', tab: DataCenterTabKey): void
}>()

const isSso = authMode() === 'sso'
const activeTab = ref<DataCenterTabKey>(!isSso ? 'mcp' : can('report.export') ? 'reports' : 'metrics')
const personal = usePersonalMcp(() => activeTab.value === 'mine', () => props.games.length > 0)
const mine = personal.state
const promptCategory = ref<'query' | 'monitor'>('query')
const auditStatusFilter = ref<'all' | 'ok' | 'abnormal'>('all')
const auditKeyFilter = ref<string>('all')
const auditKeyword = ref('')
const auditPage = ref(1)
const auditPageSize = ref(20)
const schemaExpanded = ref(false)
const loadingMetrics = ref(false)
const metrics = ref<MetricDefinition[]>([])
const ingestStatus = ref<IngestStatusPayload | null>(null)
const schemaGuide = ref<SchemaGuidePayload | null>(null)
const keyword = ref('')
const groupFilter = ref('all')

watch(activeTab, tab => {
  emit('tab-change', tab)
  if (!isSso) clearAccess()
})
watch([auditStatusFilter, auditKeyFilter, auditKeyword], () => { auditPage.value = 1 })

const activeExamplePrompts = computed(() =>
  promptCategory.value === 'query' ? EXAMPLE_QUERY_PROMPTS : EXAMPLE_MONITOR_PROMPTS
)

const gameNameMap = computed<Record<number, string>>(() => {
  const map: Record<number, string> = {}
  for (const g of props.games) map[g.id] = g.name
  return map
})

const auditKeyOptions = computed(() => {
  const seen = new Map<string, string>()
  for (const k of mcpKeys.value) {
    if (k.name) seen.set(k.name, k.name)
  }
  for (const l of mcpAudits.value) {
    if (l.key_name) seen.set(l.key_name, l.key_name)
  }
  return Array.from(seen.values())
})

const filteredAudits = computed(() => {
  const kw = auditKeyword.value.trim().toLowerCase()
  return mcpAudits.value.filter(l => {
    if (auditStatusFilter.value === 'ok' && l.status !== 'ok') return false
    if (auditStatusFilter.value === 'abnormal' && l.status === 'ok') return false
    if (auditKeyFilter.value !== 'all' && l.key_name !== auditKeyFilter.value) return false
    if (kw) {
      const hay = `${l.sso_user_id || ''} ${l.tool_name || ''} ${l.args_summary || ''} ${l.error_msg || ''} ${l.key_name || ''}`.toLowerCase()
      if (!hay.includes(kw)) return false
    }
    return true
  })
})

const pagedAudits = computed(() => {
  const start = (auditPage.value - 1) * auditPageSize.value
  return filteredAudits.value.slice(start, start + auditPageSize.value)
})

function formatGameScope(ids: number[] | undefined): { text: string; full: string } {
  if (!ids || !ids.length) return { text: '全部游戏', full: '允许访问全部游戏' }
  const names = ids.map(id => gameNameMap.value[id] || `游戏#${id}`)
  if (names.length <= 2) return { text: names.join('、'), full: names.join('、') }
  return { text: `${names.slice(0, 2).join('、')} 等 ${names.length} 款`, full: names.join('、') }
}

const personalScope = computed(() => currentUser.value ? describeGrant(currentUser.value, props) : '')

// MCP state
const mcpLoading = ref(false)
const mcpKeys = ref<McpApiKey[]>([])
const mcpAudits = ref<McpAuditLog[]>([])
const mcpTableNotReady = ref('')
const createKeyVisible = ref(false)
const creatingKey = ref(false)
const newlyCreatedKey = ref('')
const snippetClient = ref<'opencode' | 'claude-code' | 'codex' | 'generic'>('opencode')
const keyForm = reactive({
  name: '',
  role: 'monitor_admin' as McpRole,
  allowed_game_ids: [] as number[],
  allow_semantic_sql: true,
  rate_limit_per_min: 60
})

const mcpEndpoint = buildMcpEndpoint(window.location.origin)
// 只缓存占位模板，明文配置按需生成，切走时不在 computed 缓存中保留副本。
const mcpSnippets = buildMcpSnippets(mcpEndpoint, '')
const activeSnippet = computed(() => mcpSnippets.find(s => s.id === snippetClient.value) ?? mcpSnippets[0])
function rawKey() { return isSso ? mine.rawKey : newlyCreatedKey.value }
function snippetContent() {
  if (!rawKey()) return activeSnippet.value.content
  return buildMcpSnippets(mcpEndpoint, rawKey()).find(s => s.id === snippetClient.value)!.content
}
function hideKey() {
  mine.rawKey = ''
  newlyCreatedKey.value = ''
}
let accessRevision = 0
function clearAccess() {
  ++accessRevision
  personal.leave()
  newlyCreatedKey.value = ''
}
function onVisibilityChange() {
  if (!document.hidden) return
  if (mine.busy) clearAccess()
  else hideKey()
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

const bundling = ref(false)
const rawLoading = ref<Record<string, boolean>>({})

const exportReport = ref<ExportReportType>('revenue_products')
const exportCohortType = ref<CohortType>('new_reg')
const exportEntityType = ref<EntityType>('open_id')
const exportRetentionType = ref<RetentionType>('active')
const exportGranularity = ref<ProductGranularity>('summary')
const exporting = ref(false)

const rawTables: Array<{ table: RawTableType; title: string; pk: string; desc: string }> = [
  { table: 'v_roles', title: '角色/用户宽表 (roles.csv)', pk: '(env, role_id)', desc: '同时包含账号 open_id 与角色 role_id、创角/末活时间、等级、VIP、关卡、累计充值(元)' },
  { table: 'v_orders', title: '成功充值订单表 (orders.csv)', pk: 'order_id', desc: '已去重成功支付订单，含商品 ID/名称、实付金额(元)、支付时间、区服与账号角色' },
  { table: 'v_daily_activity', title: '每日活跃宽表 (daily_activity.csv)', pk: '(env, stat_date, ch, srv, open_id)', desc: '按日×渠道×创角服×账号汇总登录次数、在线时长(秒/分钟)、最高等级/关卡' },
  { table: 'v_server_open', title: '开服记录表 (server_open.csv)', pk: '(env, region_id, server_group_id, server_id)', desc: `区服名称、开服时间、合服/开服类型。请按完整主键关联同号服。${serverScopeNote}` }
]

const groupLabels: Record<string, string> = {
  all: '全部',
  realtime: '实时监控',
  scale: '规模与活跃',
  retention: '留存分析',
  ltv: '累计 LTV',
  revenue: '营收与付费',
  quality: '用户质量',
  behavior: '行为与流失'
}

const reportOptions: Array<{ value: ExportReportType; label: string; desc: string }> = [
  { value: 'overview_daily', label: '核心大盘日报', desc: '含新增付费率 / 新户 ARPU / ARPPU / 10m与30m留存' },
  { value: 'retention_cohort', label: '分群留存矩阵', desc: '支持按账号/角色、活跃/付费活跃/复购留存导出' },
  { value: 'retention_pay_buckets', label: '付费区间分层留存', desc: '8 档 D0 累计充值分层 D1-D30 留存' },
  { value: 'revenue_products', label: '商品/礼包营收明细', desc: '支持汇总或按日导出，含次数/人数/金额占比' },
  { value: 'ltv_cohort', label: '累计 LTV 分群', desc: 'LTV1-LTV30 与累计充值' },
  { value: 'channel_revenue', label: '渠道营收汇总', desc: '渠道 DAU、新增、营收占比、付费率' },
  { value: 'monthly_revenue', label: '月度营收趋势', desc: '按所选日期覆盖的整月与渠道包拆分营收指标' },
  { value: 'behavior_levels', label: '等级分布与流失', desc: '等级段角色占比与流失率' },
  { value: 'behavior_stages', label: '关卡推进漏斗', desc: '按关卡编号统计到达与滞留' },
  { value: 'behavior_professions', label: '职业分布与付费', desc: '职业创角占比及付费表现' }
]

const filteredMetrics = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  return metrics.value.filter(m => {
    if (groupFilter.value !== 'all' && m.group !== groupFilter.value) return false
    if (!kw) return true
    return m.name.toLowerCase().includes(kw) ||
      m.key.toLowerCase().includes(kw) ||
      m.formula.toLowerCase().includes(kw) ||
      m.description.toLowerCase().includes(kw)
  })
})

const groupCounts = computed(() => {
  const counts: Record<string, number> = { all: metrics.value.length }
  for (const m of metrics.value) counts[m.group] = (counts[m.group] ?? 0) + 1
  return counts
})

async function copyText(text: string, label = '已复制到剪贴板') {
  const ok = await copyToClipboard(text)
  if (ok) ElMessage.success(label)
  else ElMessage.warning('当前浏览器环境不支持自动复制，请手动选中复制')
}

async function loadMcp() {
  if (!props.authenticated || !can('mcp.manage')) return
  mcpLoading.value = true
  mcpTableNotReady.value = ''
  try {
    const [kRes, aRes] = await Promise.all([
      mcpMonitorApi.listKeys(),
      mcpMonitorApi.listAudit({ limit: 200 })
    ])
    mcpKeys.value = kRes.keys ?? []
    mcpAudits.value = aRes.logs ?? []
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

async function createMcpKey() {
  if (isSso) return
  const revision = accessRevision
  if (!keyForm.name.trim()) { ElMessage.warning('请填写 Key 名称'); return }
  creatingKey.value = true
  try {
    const res = await mcpMonitorApi.createKey({
      name: keyForm.name.trim(),
      role: keyForm.role,
      allowed_game_ids: [...keyForm.allowed_game_ids],
      allow_semantic_sql: keyForm.allow_semantic_sql,
      rate_limit_per_min: keyForm.rate_limit_per_min
    })
    if (revision !== accessRevision) return
    newlyCreatedKey.value = res.raw_key
    createKeyVisible.value = false
    keyForm.name = ''
    ElMessage.success('MCP API Key 已生成，请立即复制保存（仅展示这一次）')
    await loadMcp()
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '生成 MCP API Key 失败'))
  } finally {
    creatingKey.value = false
  }
}

async function toggleKeyEnabled(k: McpApiKey, enabled: boolean) {
  if (isSso) return
  try {
    await mcpMonitorApi.updateKey(k.id, {
      name: k.name,
      role: k.role,
      allowed_game_ids: k.allowed_game_ids,
      allow_semantic_sql: k.allow_semantic_sql,
      rate_limit_per_min: k.rate_limit_per_min,
      enabled
    })
    ElMessage.success(enabled ? 'Key 已启用' : 'Key 已禁用')
    await loadMcp()
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '更新 Key 失败'))
  }
}

async function deleteMcpKey(k: McpApiKey) {
  try {
    await ElMessageBox.confirm(`确认吊销并删除 MCP Key「${k.name}」？`, '删除确认', { type: 'warning' })
    await mcpMonitorApi.deleteKey(k.id)
    ElMessage.success('已吊销删除')
    await loadMcp()
  } catch (err) {
    if (err !== 'cancel') ElMessage.error(extractErrorMessage(err, '删除 Key 失败'))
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
  if (activeTab.value === 'mine') return personal.load()
  await Promise.all([loadMcp(), loadMeta()])
}

async function downloadBundle() {
  if (!props.ctx.gameId) { ElMessage.warning('请先在顶部选择游戏'); return }
  bundling.value = true
  try {
    const res = await analyticsApi.downloadAiBundle(datedFilter(props.ctx))
    saveBlob(res.blob, res.filename)
    ElMessage.success(`已导出 AI 分析包 ${res.filename}`)
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '导出 AI 分析包失败'))
  } finally {
    bundling.value = false
  }
}

async function downloadRaw(table: RawTableType) {
  if (!props.ctx.gameId) { ElMessage.warning('请先在顶部选择游戏'); return }
  rawLoading.value[table] = true
  try {
    const res = await analyticsApi.downloadRawCSV({ ...datedFilter(props.ctx), table })
    saveBlob(res.blob, res.filename)
    ElMessage.success(`已导出 ${res.filename}`)
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '导出明细底表失败'))
  } finally {
    rawLoading.value[table] = false
  }
}

async function doExport() {
  if (!props.ctx.gameId) { ElMessage.warning('请先在顶部选择游戏'); return }
  exporting.value = true
  try {
    const res = await analyticsApi.downloadExportCSV({
      ...contextFilter(props.ctx),
      report: exportReport.value,
      ...(exportReport.value === 'monthly_revenue'
        ? { start_month: props.ctx.dateRange[0].slice(0, 7), end_month: props.ctx.dateRange[1].slice(0, 7) }
        : { start_date: props.ctx.dateRange[0], end_date: props.ctx.dateRange[1] }),
      cohort_type: exportCohortType.value,
      entity_type: exportEntityType.value,
      retention_type: exportRetentionType.value,
      granularity: exportGranularity.value
    })
    saveBlob(res.blob, res.filename)
    ElMessage.success(`已导出 ${res.filename}（${res.rowCount} 行）`)
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '导出 CSV 失败'))
  } finally {
    exporting.value = false
  }
}

function fmtTime(raw: string | null | undefined): string {
  if (!raw) return '—'
  const d = new Date(raw)
  return Number.isNaN(d.getTime()) ? raw : d.toLocaleString('zh-CN', { hour12: false })
}

onMounted(() => {
  window.addEventListener('pagehide', clearAccess)
  document.addEventListener('visibilitychange', onVisibilityChange)
  emit('tab-change', activeTab.value)
  void loadAll()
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
        <button v-if="can('mcp.manage')" type="button" class="aw-tab-btn" :class="{ 'is-active': activeTab === 'mcp' }" @click="activeTab = 'mcp'">
          {{ isSso ? '历史 MCP Key' : 'MCP 接入与管控' }}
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

    <el-alert v-if="activeTab === 'mcp' && mcpTableNotReady" type="warning" show-icon :closable="false" :title="mcpTableNotReady" />
    <!-- SSO 个人接入和 HMAC 手动接入共用客户端模板，不在历史 Key 页展示。 -->
    <template v-if="isSso ? activeTab === 'mine' && can('dashboard.read') : activeTab === 'mcp' && can('mcp.manage')">
      <section class="aw-panel aw-panel--accent aw-panel--compact" style="flex-shrink: 0;">
        <div class="aw-panel-head" style="flex-wrap: wrap;">
          <div>
            <div class="aw-panel-title">{{ isSso ? '个人 MCP Key' : '远程 Streamable HTTP MCP 服务' }}</div>
            <div v-if="isSso && currentUser" class="aw-panel-sub">
              {{ currentUser.name || currentUser.username }} · {{ currentUser.role && roleLabels[currentUser.role] }} ·
              <span>{{ personalScope }}</span> · <span>数据期限：{{ formatLookbackDays(currentUser.max_lookback_days, currentUser.role) }}</span>
              <span v-if="mine.key?.enabled && !mine.sqlEnabled"> · 服务端未配置语义 SQL，标准查询仍可用</span>
            </div>
            <div v-else class="aw-panel-sub">兼容 OpenCode、Claude Code、Codex、Workbuddy、ChatGPT 等远程 MCP 客户端；服务端统一管控权限、限流与审计。</div>
          </div>
          <div class="aw-toolbar">
            <span class="aw-mono" style="font-size: 12px; background: var(--aw-surface-muted); border: 1px solid var(--aw-line-strong); padding: 4px 10px; border-radius: 6px; color: var(--aw-ink);">{{ mcpEndpoint }}</span>
            <el-button size="small" plain @click="copyText(mcpEndpoint, 'MCP 地址已复制')">复制地址</el-button>
            <el-button v-if="!isSso" size="small" type="primary" @click="createKeyVisible = true">生成 MCP API Key</el-button>
          </div>
        </div>
        <div v-if="isSso" class="aw-panel-body" aria-live="polite">
          <div v-if="mine.busy" class="aw-panel-sub">正在确认个人 Key 状态…</div>
          <el-alert v-else-if="mine.notice" type="warning" :closable="false" :title="mine.notice" />
          <div v-else-if="mine.key" class="aw-toolbar">
            <span class="aw-status-pill" :class="mine.key.enabled ? 'is-ok' : 'is-muted'">{{ mine.key.enabled ? '已启用' : '已停用' }}</span>
            <span class="aw-mono">{{ mine.key.key_prefix }}…</span>
            <span class="aw-panel-sub">最近调用：{{ fmtTime(mine.key.last_used_at) }}</span>
            <template v-if="mine.key.enabled">
              <el-button size="small" plain type="danger" @click="resetPersonalKey">重置 Key</el-button>
              <span v-if="!mine.rawKey" class="aw-panel-sub">明文不再显示。请在本地替换模板中的占位符；如已遗失，请重置。</span>
            </template>
            <span v-else class="aw-panel-sub">旧 Key 已失效，无法自行重置。请联系管理员重新开放领取。</span>
          </div>
          <div v-else class="aw-panel-sub">请点击右上角「刷新」重新确认 Key 状态。</div>
        </div>
        <div v-if="rawKey()" class="aw-panel-body" style="padding: 10px 16px; border-top: 0;">
          <div style="border: 1px solid #86efac; background: #f0fdf4; border-radius: 8px; padding: 10px 12px; display: flex; align-items: center; justify-content: space-between; gap: 10px; flex-wrap: wrap;">
            <div style="font-size: 12.5px; color: #166534;">
              <strong>请立即保存新 Key。离开或切换页面后不再显示。请勿将 Key 或下方配置发给 AI。</strong>
              <span class="aw-mono" style="margin-left: 4px; word-break: break-all;">{{ rawKey() }}</span>
            </div>
            <div class="aw-toolbar">
              <el-button size="small" type="success" @click="copyText(rawKey(), 'API Key 已复制')">复制 Key</el-button>
              <el-button size="small" link @click="hideKey">隐藏</el-button>
            </div>
          </div>
        </div>
      </section>

      <div v-if="!isSso || mine.key?.enabled" class="aw-mcp-grid" style="flex-shrink: 0;">
        <section class="aw-panel aw-panel--compact" style="display: flex; flex-direction: column;">
          <div class="aw-panel-head" style="flex-wrap: wrap;">
            <div class="aw-tabs" style="flex-wrap: wrap;">
              <button v-for="s in mcpSnippets" :key="s.id" type="button" class="aw-tab-btn" :class="{ 'is-active': snippetClient === s.id }" @click="snippetClient = s.id">
                {{ s.label }}
              </button>
            </div>
            <el-button size="small" plain @click="copyText(snippetContent(), `已复制 ${activeSnippet.label} 配置`)">复制配置（{{ activeSnippet.filenameHint }}）</el-button>
          </div>
          <div class="aw-panel-body" style="flex: 1; display: flex; flex-direction: column;">
            <pre class="aw-mono" style="margin: 0; padding: 10px 12px; background: #0f172a; color: #e2e8f0; border-radius: 8px; font-size: 12px; overflow: auto; line-height: 1.55; flex: 1; max-height: 205px;">{{ snippetContent() }}</pre>
          </div>
        </section>

        <section class="aw-panel aw-panel--compact" style="display: flex; flex-direction: column;">
          <div class="aw-panel-head" style="flex-wrap: wrap;">
            <div>
              <div class="aw-panel-title">示例自然语言指令</div>
              <div class="aw-panel-sub">接好 MCP 后，点击右侧复制并直接发给你的 Agent</div>
            </div>
            <div class="aw-tabs">
              <button type="button" class="aw-tab-btn" :class="{ 'is-active': promptCategory === 'query' }" @click="promptCategory = 'query'">数据查询</button>
              <button v-if="can('monitor.manage')" type="button" class="aw-tab-btn" :class="{ 'is-active': promptCategory === 'monitor' }" @click="promptCategory = 'monitor'">监控与推送</button>
            </div>
          </div>
          <div class="aw-panel-body" style="display: flex; flex-direction: column; gap: 6px; flex: 1; overflow: auto;">
            <div
              v-for="(prompt, idx) in activeExamplePrompts"
              :key="`${promptCategory}-${idx}`"
              style="display: flex; align-items: flex-start; justify-content: space-between; gap: 10px; padding: 6px 10px; background: var(--aw-surface-muted); border-radius: 7px; border: 1px solid var(--aw-line); font-size: 12px; color: var(--aw-ink-2); line-height: 1.45;"
            >
              <span>{{ idx + 1 }}. {{ prompt }}</span>
              <el-button link type="primary" size="small" style="flex-shrink: 0; margin-top: 1px;" @click="copyText(prompt, '示例指令已复制')">复制</el-button>
            </div>
          </div>
        </section>
      </div>

    </template>

    <template v-if="activeTab === 'mcp' && can('mcp.manage')">
      <section class="aw-panel aw-panel--compact aw-panel-fill" style="min-height: 168px;">
        <div class="aw-panel-head">
          <div>
            <div class="aw-panel-title">{{ isSso ? '历史 MCP Key' : 'API Key 管理' }}（{{ mcpKeys.length }}）</div>
            <div v-if="isSso" class="aw-panel-sub">历史手动 Key 仅可吊销。请在「系统管理」中停用或重新开放个人 Key。</div>
            <div v-else class="aw-panel-sub">建监控规则需要选择「监控管理员」角色；仅查数分析建议用「只读查询」。</div>
          </div>
        </div>
        <div class="aw-panel-body aw-table-fill">
          <el-table :data="mcpKeys" v-loading="mcpLoading" size="small" stripe height="100%" style="width: 100%;">
            <el-table-column prop="name" label="名称 / 用途" min-width="150" />
            <el-table-column prop="key_prefix" label="前缀" width="130"><template #default="{ row }"><span class="aw-mono">{{ row.key_prefix }}…</span></template></el-table-column>
            <el-table-column label="权限角色" width="140">
              <template #default="{ row }">
                <el-tag size="small" :type="row.role === 'monitor_admin' ? 'primary' : 'info'" :effect="row.role === 'monitor_admin' ? 'light' : 'plain'">
                  {{ row.role === 'monitor_admin' ? '监控管理员' : '只读查询' }}
                </el-tag>
              </template>
            </el-table-column>
            <el-table-column label="游戏范围" min-width="150">
              <template #default="{ row }">
                <el-tooltip :content="formatGameScope(row.allowed_game_ids).full" placement="top" :disabled="(row.allowed_game_ids?.length ?? 0) <= 2">
                  <span>{{ formatGameScope(row.allowed_game_ids).text }}</span>
                </el-tooltip>
              </template>
            </el-table-column>
            <el-table-column label="语义 SQL / 限流" width="140">
              <template #default="{ row }">{{ row.allow_semantic_sql ? '允许' : '禁用' }} · {{ row.rate_limit_per_min }}/分</template>
            </el-table-column>
            <el-table-column label="最近调用" min-width="180">
              <template #default="{ row }">{{ fmtTime(row.last_used_at) }} <span v-if="row.last_used_ip" style="color: var(--aw-ink-3);">({{ row.last_used_ip }})</span></template>
            </el-table-column>
            <el-table-column label="操作" width="130" fixed="right">
              <template #default="{ row }">
                <span v-if="isSso" class="aw-panel-sub" style="margin-right: 8px;">{{ row.enabled ? '已启用' : '已停用' }}</span>
                <el-switch v-else :model-value="row.enabled" size="small" style="margin-right: 8px;" @change="(v: any) => toggleKeyEnabled(row, Boolean(v))" />
                <el-button link type="danger" size="small" @click="deleteMcpKey(row)">吊销</el-button>
              </template>
            </el-table-column>
            <template #empty>
              <div class="aw-empty">
                <div v-if="isSso" class="aw-empty-title">暂无历史 MCP Key</div>
                <template v-else>
                  <div class="aw-empty-title">暂无 MCP API Key</div>
                  <div class="aw-empty-desc">点击上方「生成 MCP API Key」创建访问令牌，填入 OpenCode / Claude Code / Codex 即可开始查数或配置监控。</div>
                  <el-button type="primary" size="small" @click="createKeyVisible = true">生成第一个 Key</el-button>
                </template>
              </div>
            </template>
          </el-table>
        </div>
      </section>
    </template>

    <!-- MCP 调用审计 -->
    <template v-else-if="activeTab === 'audit' && can('mcp.manage')">
      <el-alert v-if="mcpTableNotReady" type="warning" show-icon :closable="false" style="flex-shrink: 0;" :title="mcpTableNotReady" />
      <section class="aw-panel aw-panel--compact aw-panel-fill">
        <div class="aw-panel-head" style="flex-wrap: wrap;">
          <div>
            <div class="aw-panel-title">MCP 调用审计（{{ filteredAudits.length }} / 最近 {{ mcpAudits.length }} 条）</div>
            <div class="aw-panel-sub">展示最近 200 条调用记录，可按 Key、SSO ID、工具、参数或状态筛选。</div>
          </div>
          <div class="aw-toolbar">
            <el-select v-model="auditKeyFilter" size="small" style="width: 140px;">
              <el-option value="all" label="全部 Key" />
              <el-option v-for="name in auditKeyOptions" :key="name" :value="name" :label="name" />
            </el-select>
            <el-input v-model="auditKeyword" size="small" clearable :placeholder="isSso ? 'SSO ID / 工具 / 参数 / 错误' : '搜索工具 / 参数 / 错误'" style="width: 210px;" />
            <el-radio-group v-model="auditStatusFilter" size="small">
              <el-radio-button value="all">全部</el-radio-button>
              <el-radio-button value="ok">仅成功</el-radio-button>
              <el-radio-button value="abnormal">仅异常</el-radio-button>
            </el-radio-group>
          </div>
        </div>
        <div class="aw-panel-body aw-table-fill">
          <el-table :data="pagedAudits" v-loading="mcpLoading" size="small" stripe height="100%" style="width: 100%;">
            <el-table-column label="时间" width="160"><template #default="{ row }">{{ fmtTime(row.created_at) }}</template></el-table-column>
            <el-table-column v-if="isSso" label="SSO ID" width="110"><template #default="{ row }">{{ row.sso_user_id || '—' }}</template></el-table-column>
            <el-table-column prop="key_name" label="Key" width="125" show-overflow-tooltip />
            <el-table-column prop="tool_name" label="工具" width="180"><template #default="{ row }"><span class="aw-mono">{{ row.tool_name }}</span></template></el-table-column>
            <el-table-column label="游戏" width="100" show-overflow-tooltip>
              <template #default="{ row }">{{ row.game_id ? (gameNameMap[row.game_id] || `#${row.game_id}`) : '—' }}</template>
            </el-table-column>
            <el-table-column label="状态" width="95">
              <template #default="{ row }">
                <el-tag size="small" :type="row.status === 'ok' ? 'success' : row.status === 'denied' || row.status === 'rate_limited' ? 'warning' : 'danger'">{{ row.status }}</el-tag>
              </template>
            </el-table-column>
            <el-table-column prop="duration_ms" label="耗时ms" width="78" align="right" />
            <el-table-column prop="args_summary" label="参数摘要" min-width="240" show-overflow-tooltip />
            <el-table-column prop="error_msg" label="错误" min-width="160" show-overflow-tooltip />
            <template #empty>
              <div class="aw-empty">
                <div class="aw-empty-title">暂无匹配的调用记录</div>
                <div class="aw-empty-desc">客户端通过 MCP 调用查询或监控工具后，每次调用的耗时、参数摘要与状态会实时记录在此。</div>
              </div>
            </template>
          </el-table>
        </div>
        <div class="aw-table-footer">
          <el-pagination
            v-model:current-page="auditPage"
            v-model:page-size="auditPageSize"
            :page-sizes="[20, 50, 100]"
            :total="filteredAudits.length"
            size="small"
            layout="total, sizes, prev, pager, next"
            background
          />
        </div>
      </section>
    </template>

    <template v-else-if="activeTab === 'raw' && can('raw.export')">
      <section class="aw-panel aw-panel--accent aw-panel--compact" style="flex-shrink: 0;">
        <div class="aw-panel-head" style="flex-wrap: wrap;">
          <div>
            <div class="aw-panel-title">一键导出 AI-Ready 分析包（.zip）</div>
            <div class="aw-panel-sub">打包 4 张明细底表 CSV + 自动生成的 <span class="aw-mono">DATA_GUIDE.md</span>（仅建议小规模抽样对账，大数据量请优先走 MCP）</div>
          </div>
          <el-button type="primary" :loading="bundling" @click="downloadBundle">下载 AI 分析包 (.zip)</el-button>
        </div>
        <div class="aw-panel-body" style="font-size: 12.5px; color: var(--aw-ink-2); line-height: 1.65;">
          适用范围：顶部所选游戏 / 大区 / 区服组 / 渠道包 / 环境 / 具体区服 / 日期（单次最多 90 天）。超过行数上限或需要高频分析时，请改用「{{ isSso ? '我的 MCP' : 'MCP 接入与管控' }}」让 Agent 直接调用服务端聚合查询，避免压垮服务器或截断上下文。
        </div>
      </section>

      <section class="aw-panel">
        <div class="aw-panel-head">
          <div>
            <div class="aw-panel-title">独立明细底表流式 CSV 导出（UTF-8 BOM，上限 20 万行）</div>
            <div class="aw-panel-sub">直接查询 ClickHouse 只读语义视图</div>
          </div>
        </div>
        <div class="aw-panel-body" style="display: grid; grid-template-columns: repeat(auto-fill, minmax(340px, 1fr)); gap: 12px;">
          <div v-for="item in rawTables" :key="item.table" style="border: 1px solid var(--aw-line); border-radius: 8px; padding: 14px; background: var(--aw-surface-muted); display: flex; flex-direction: column; gap: 7px;">
            <div style="display: flex; align-items: center; justify-content: space-between; gap: 8px;">
              <div style="display: flex; align-items: center; gap: 6px; min-width: 0;">
                <span class="aw-mono" style="font-size: 11px; padding: 1px 6px; border-radius: 4px; background: var(--aw-accent-soft); color: var(--aw-accent); border: 1px solid #dbeafe; flex-shrink: 0;">{{ item.table }}</span>
                <span style="font-weight: 600; color: var(--aw-ink); overflow: hidden; text-overflow: ellipsis; white-space: nowrap;">{{ item.title }}</span>
              </div>
              <el-button size="small" plain :loading="rawLoading[item.table]" @click="downloadRaw(item.table)">下载 CSV</el-button>
            </div>
            <div class="aw-mono" style="font-size: 11px; color: var(--aw-verify);">主键：{{ item.pk }}</div>
            <div style="font-size: 12px; color: var(--aw-ink-3); line-height: 1.5;">{{ item.desc }}</div>
          </div>
        </div>
      </section>
    </template>

    <section v-else-if="activeTab === 'reports' && can('report.export')" class="aw-panel">
      <div class="aw-panel-head">
        <div>
          <div class="aw-panel-title">服务端标准汇总 CSV 导出</div>
          <div class="aw-panel-sub">与参考看板 100% 同源计算</div>
        </div>
      </div>
      <div class="aw-panel-body" style="max-width: 780px;">
        <el-form label-width="110px">
          <el-form-item label="选择报表">
            <el-select v-model="exportReport" style="width: 100%;">
              <el-option v-for="item in reportOptions" :key="item.value" :value="item.value" :label="`${item.label} — ${item.desc}`" />
            </el-select>
          </el-form-item>
          <el-form-item v-if="exportReport === 'retention_cohort' || exportReport === 'retention_pay_buckets'" label="留存口径">
            <div class="aw-toolbar">
              <el-select v-model="exportEntityType" style="width: 140px;">
                <el-option value="open_id" label="按账号 (open_id)" />
                <el-option value="role_id" label="按角色 (role_id)" />
              </el-select>
              <el-select v-model="exportRetentionType" style="width: 160px;">
                <el-option value="active" label="活跃留存" />
                <el-option value="paying_active" label="付费用户活跃留存" />
                <el-option value="paying_repurchase" label="付费复购留存" />
              </el-select>
              <el-select v-model="exportCohortType" style="width: 130px;">
                <el-option value="new_reg" label="新增注册" />
                <el-option value="all_create" label="全部创角" />
                <el-option value="rolling_reg" label="滚服创角" />
              </el-select>
            </div>
          </el-form-item>
          <el-form-item v-if="exportReport === 'revenue_products'" label="统计粒度">
            <el-radio-group v-model="exportGranularity">
              <el-radio-button value="summary">汇总统计</el-radio-button>
              <el-radio-button value="daily">按日统计</el-radio-button>
            </el-radio-group>
          </el-form-item>
          <el-form-item>
            <el-button type="primary" :loading="exporting" @click="doExport">下载 CSV</el-button>
          </el-form-item>
        </el-form>
      </div>
    </section>

    <template v-else-if="activeTab === 'metrics'">
      <div v-if="ingestStatus" class="aw-ledger aw-ledger--4 aw-ledger--compact" style="flex-shrink: 0;">
        <div class="aw-ledger-cell">
          <div class="aw-ledger-label">鉴权模式</div>
          <div class="aw-ledger-value aw-ledger-value--sm">{{ ingestStatus.auth_mode }}</div>
        </div>
        <div class="aw-ledger-cell">
          <div class="aw-ledger-label">
            <span class="aw-status-dot" :class="ingestStatus.nats?.enabled ? (ingestStatus.nats.healthy ? 'is-ok' : 'is-danger') : ''" />
            NATS 采集消费
          </div>
          <div class="aw-ledger-value aw-ledger-value--sm">{{ ingestStatus.nats?.enabled ? (ingestStatus.nats.healthy ? '健康' : '异常') : '未启用' }}</div>
          <div class="aw-ledger-meta"><span>角色写入 {{ ingestStatus.nats?.role_written ?? 0 }} · DLQ {{ ingestStatus.nats?.dlq_count ?? 0 }}</span></div>
        </div>
        <div class="aw-ledger-cell">
          <div class="aw-ledger-label">
            <span class="aw-status-dot" :class="ingestStatus.order_sync?.enabled ? 'is-ok' : ''" />
            MySQL 订单同步
          </div>
          <div class="aw-ledger-value aw-ledger-value--sm">{{ ingestStatus.order_sync?.enabled ? '运行中' : '未启用' }}</div>
          <div class="aw-ledger-meta"><span>已同步 {{ ingestStatus.order_sync?.total_synced ?? 0 }} · 错误 {{ ingestStatus.order_sync?.sync_errors ?? 0 }}</span></div>
        </div>
        <div class="aw-ledger-cell">
          <div class="aw-ledger-label">语义视图</div>
          <div class="aw-ledger-value aw-ledger-value--sm">{{ schemaGuide?.allowed_views?.length ?? 4 }} 张</div>
          <div class="aw-ledger-meta"><span>MCP {{ schemaGuide?.mcp_enabled ? '已开启' : '未开启' }}</span></div>
        </div>
      </div>

      <section v-if="schemaGuide" class="aw-panel aw-panel--compact" style="flex-shrink: 0;">
        <div class="aw-panel-head" style="flex-wrap: wrap;">
          <div>
            <div class="aw-panel-title">语义视图字段说明 Markdown（与 MCP <span class="aw-mono">get_schema_guide</span> 同源）</div>
            <div class="aw-panel-sub">Agent 连接 MCP 后会自动读取；如需手动贴给外部工具，可直接一键复制。</div>
          </div>
          <div class="aw-toolbar">
            <el-button size="small" plain @click="schemaExpanded = !schemaExpanded">{{ schemaExpanded ? '收起预览' : '展开预览' }}</el-button>
            <el-button size="small" plain @click="copyText(schemaGuide.markdown, '字段说明 Markdown 已复制')">复制全部字段说明</el-button>
          </div>
        </div>
        <div v-if="schemaExpanded" class="aw-panel-body">
          <pre class="aw-mono" style="margin: 0; padding: 12px; background: #f8fafc; border: 1px solid var(--aw-line); border-radius: 6px; font-size: 12px; max-height: 240px; overflow: auto; white-space: pre-wrap;">{{ schemaGuide.markdown }}</pre>
        </div>
      </section>

      <section class="aw-panel aw-panel--compact aw-panel-fill">
        <div class="aw-panel-head">
          <div class="aw-toolbar">
            <button
              v-for="(label, key) in groupLabels"
              :key="key"
              type="button"
              class="aw-tab-btn"
              :class="{ 'is-active': groupFilter === key }"
              style="border: 1px solid var(--aw-line);"
              @click="groupFilter = key"
            >
              {{ label }}（{{ groupCounts[key] ?? 0 }}）
            </button>
          </div>
          <el-input v-model="keyword" placeholder="搜索指标名 / key / 公式" clearable style="width: 240px;" />
        </div>
        <div class="aw-panel-body aw-table-fill">
          <el-table :data="filteredMetrics" v-loading="loadingMetrics" size="small" stripe height="100%" style="width: 100%;">
            <el-table-column prop="name" label="指标名称" min-width="150" />
            <el-table-column prop="key" label="标识" min-width="170"><template #default="{ row }"><span class="aw-mono" style="font-size: 12px;">{{ row.key }}</span></template></el-table-column>
            <el-table-column prop="group" label="分类" width="100"><template #default="{ row }">{{ groupLabels[row.group] || row.group }}</template></el-table-column>
            <el-table-column prop="formula" label="计算公式" min-width="280" />
            <el-table-column prop="description" label="口径说明" min-width="240" />
          </el-table>
        </div>
      </section>
    </template>

    <!-- 创建 MCP API Key 弹窗 -->
    <el-dialog v-if="!isSso && can('mcp.manage')" v-model="createKeyVisible" title="生成 MCP API Key" width="520px">
      <el-form label-width="115px" size="small">
        <el-form-item label="名称 / 使用人" required>
          <el-input v-model="keyForm.name" placeholder="例如：运营-张三-OpenCode" />
        </el-form-item>
        <el-form-item label="权限角色">
          <el-radio-group v-model="keyForm.role">
            <el-radio-button value="readonly">仅只读查询</el-radio-button>
            <el-radio-button value="monitor_admin">查询 + 管理监控</el-radio-button>
          </el-radio-group>
        </el-form-item>
        <el-form-item label="授权游戏范围">
          <el-select v-model="keyForm.allowed_game_ids" multiple filterable placeholder="留空表示全部游戏" style="width: 100%;">
            <el-option v-for="g in games" :key="g.id" :value="g.id" :label="g.name" />
          </el-select>
        </el-form-item>
        <el-form-item label="每分钟限流">
          <el-input-number v-model="keyForm.rate_limit_per_min" :min="1" :max="600" />
          <span style="margin-left: 8px; font-size: 11px; color: var(--aw-ink-3);">次 / 分钟</span>
        </el-form-item>
        <el-form-item label="允许只读 SQL">
          <el-switch v-model="keyForm.allow_semantic_sql" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="createKeyVisible = false">取消</el-button>
        <el-button type="primary" :loading="creatingKey" @click="createMcpKey">生成 Key</el-button>
      </template>
    </el-dialog>
  </div>
</template>
