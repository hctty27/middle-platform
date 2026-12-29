<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { can, currentUser } from '../auth/authStore'
import { canTargetScope } from '../auth/dataScopes'
import { analyticsApi, extractErrorMessage } from '../api/client'
import { mcpMonitorApi } from '../api/mcpMonitorClient'
import {
  channelOptions, clearedRuleFilters, groupOptions, regionLabel, regionOptions,
  savedServerLabel, serverLabel, serverOptions, serverScopeNote
} from '../utils/filters'
import type { ChannelAppOption, GlobalContextState, ScopeOptions, ServerOption } from '../types/analytics'
import type {
  MonitorEvent,
  MonitorPreviewResult,
  MonitorRule,
  MonitorRuleDraft,
  MonitorTemplateInfo,
  NotifyChannel
} from '../types/mcpMonitor'
import { formatComparatorLabel, ruleSourceLabel } from '../utils/mcpSnippets'

const props = defineProps<ScopeOptions & {
  ctx: GlobalContextState
  authenticated: boolean
}>()

const manageRules = computed(() => can('monitor.manage'))
const manageChannels = computed(() => can('channels.manage'))
const activeTab = ref<'rules' | 'events' | 'channels'>('rules')
const onlyCurrentGame = ref(true)
const loading = ref(false)
const rules = ref<MonitorRule[]>([])
const events = ref<MonitorEvent[]>([])
const channels = ref<NotifyChannel[]>([])
const templates = ref<MonitorTemplateInfo[]>([])
const tableNotReady = ref('')

// --- 统计栏 ---
const enabledCount = computed(() => rules.value.filter(r => r.enabled).length)
const firingCount = computed(() => rules.value.filter(r => r.enabled && r.state === 'firing').length)
const enabledChannelCount = computed(() => channels.value.filter(c => c.enabled).length)

const gameNameMap = computed(() => {
  const m: Record<number, string> = {}
  for (const g of props.games) m[g.id] = g.name
  return m
})

const templateNameMap = computed(() => {
  const m: Record<string, string> = {}
  for (const t of templates.value) m[t.code] = t.name
  return m
})

const channelMap = computed(() => {
  const m: Record<number, NotifyChannel> = {}
  for (const c of channels.value) m[c.id] = c
  return m
})

function isMuted(r: MonitorRule): boolean {
  if (!r.muted_until) return false
  return new Date(r.muted_until).getTime() > Date.now()
}

function fmtTime(raw: string | null | undefined): string {
  if (!raw) return '—'
  const d = new Date(raw)
  if (Number.isNaN(d.getTime())) return raw
  return d.toLocaleString('zh-CN', { hour12: false })
}

function targetLabel(row: MonitorRule | MonitorEvent) {
  const game = gameNameMap.value[row.game_id] || `游戏 #${row.game_id}`
  const region = props.regions.find(r => r.id === row.region_id)
  const group = props.serverGroups.find(g => g.id === row.server_group_id)
  const area = region ? regionLabel(region) : `大区 #${row.region_id}`
  return [game, row.region_id ? area : '整款游戏', row.server_group_id ? group?.name || `区服组 #${row.server_group_id}` : ''].filter(Boolean).join(' / ')
}

const listFilter = computed(() => onlyCurrentGame.value && props.ctx.gameId ? {
  env: props.ctx.env,
  game_id: props.ctx.gameId, region_ids: [...props.ctx.regionIds], server_group_ids: [...props.ctx.serverGroupIds]
} : { env: props.ctx.env })
let requestSeq = 0
async function loadAll() {
  const seq = ++requestSeq
  if (!props.authenticated || !can('monitor.read') || (onlyCurrentGame.value && !props.ctx.gameId)) {
    loading.value = false
    return
  }
  loading.value = true
  tableNotReady.value = ''
  try {
    const [tplRes, chRes, rRes, evRes] = await Promise.all([
      mcpMonitorApi.listTemplates(),
      manageRules.value ? mcpMonitorApi.listChannels() : { channels: [] },
      mcpMonitorApi.listRules(listFilter.value),
      mcpMonitorApi.listEvents({ ...listFilter.value, limit: 80 })
    ])
    if (seq !== requestSeq) return
    templates.value = tplRes.templates
    channels.value = chRes.channels
    rules.value = rRes.rules
    events.value = evRes.events
  } catch (err) {
    if (seq !== requestSeq) return
    const msg = extractErrorMessage(err, '加载监控中心失败')
    if (msg.includes('ops_analytics.sql') || msg.includes('V0047') || msg.includes('尚未初始化')) {
      tableNotReady.value = msg
    } else {
      ElMessage.error(msg)
    }
  } finally {
    if (seq === requestSeq) loading.value = false
  }
}

watch(listFilter, () => {
  rules.value = []
  events.value = []
  void loadAll()
}, { immediate: true })

// --- 规则编辑弹窗 ---
const ruleDialogVisible = ref(false)
const originalRule = ref<MonitorRule | null>(null)
const editingRuleId = computed(() => originalRule.value?.id ?? null)
const clearedFiltersConfirmed = ref(false)
const savingRule = ref(false)
const previewing = ref(false)
const previewResult = ref<MonitorPreviewResult | null>(null)

const ruleForm = reactive<MonitorRuleDraft>({
  name: '',
  description: '',
  game_id: 0,
  region_id: 0,
  server_group_id: 0,
  env: 'prod',
  channel_app_ids: [],
  server_ids: [],
  rule_type: 'template',
  template_code: 'burst_registration',
  config: { window_minutes: 5, entity_mode: 'role_create' },
  custom_sql: '',
  comparator: 'gte',
  threshold: 50,
  severity: 'warning',
  interval_seconds: 300,
  consecutive_hits: 1,
  cooldown_minutes: 30,
  notify_on_recover: true,
  notify_channel_ids: [],
  enabled: true
})

let previewSeq = 0
watch(ruleForm, () => {
  ++previewSeq
  previewResult.value = null
  previewing.value = false
})
const ruleRegions = computed(() => regionOptions(props.regions, ruleForm.game_id, ruleForm.env || 'all'))
const ruleGroups = computed(() => groupOptions(props.serverGroups, ruleRegions.value, ruleForm.region_id ? [ruleForm.region_id] : []))
const ruleApps = ref<ChannelAppOption[]>([])
const ruleServers = ref<ServerOption[]>([])
const ruleFiltersLoading = ref(false)
const needsTarget = ref(false)
const wholeGame = computed(() => canTargetScope(currentUser.value, ruleForm.game_id, 0, 0))
const wholeRegion = computed(() => canTargetScope(currentUser.value, ruleForm.game_id, ruleForm.region_id, 0))
const targetValid = computed(() => !needsTarget.value
  && (!ruleForm.region_id || ruleRegions.value.some(r => r.id === ruleForm.region_id))
  && (!ruleForm.server_group_id || ruleGroups.value.some(g => g.id === ruleForm.server_group_id))
  && canTargetScope(currentUser.value, ruleForm.game_id, ruleForm.region_id, ruleForm.server_group_id))

// 只补充当前选中的历史值，不能因候选列表截断或加载失败而丢失规则限制。
const unlistedServerIds = computed(() => ruleForm.server_ids.filter(id => !ruleServers.value.some(s => s.server_key === id)))
const hasLegacyServers = computed(() => ruleForm.server_ids.some(id => !id.startsWith('@srv:')))
const clearedFilters = computed(() => clearedRuleFilters(originalRule.value, ruleForm))
const ruleScopeReady = computed(() => targetValid.value && (!clearedFilters.value || clearedFiltersConfirmed.value))
watch(() => [ruleForm.env, ruleForm.channel_app_ids, ruleForm.server_ids], () => {
  clearedFiltersConfirmed.value = false
}, { deep: true })

function resetRuleFilters() {
  ruleForm.channel_app_ids = []
  ruleForm.server_ids = []
}
function changeRuleRegion(id: number) {
  needsTarget.value = false
  ruleForm.region_id = id
  ruleForm.server_group_id = 0
  resetRuleFilters()
}
function changeRuleEnv() {
  if (!editingRuleId.value && ruleForm.region_id && !ruleRegions.value.some(r => r.id === ruleForm.region_id)) {
    changeRuleRegion(0)
    needsTarget.value = true
  }
  resetRuleFilters()
}

// 编辑其他游戏或历史规则时不能复用顶部游戏的渠道与具体区服选项。
watch(() => {
  if (!ruleDialogVisible.value || !targetValid.value) return null
  return {
    game_id: ruleForm.game_id, env: ruleForm.env || 'all' as const,
    region_ids: ruleForm.region_id ? [ruleForm.region_id] : [],
    server_group_ids: ruleForm.server_group_id ? [ruleForm.server_group_id] : [],
    channel_app_ids: [...ruleForm.channel_app_ids]
  }
}, async (filter, _, onCleanup) => {
  let current = true
  onCleanup(() => { current = false })
  ruleApps.value = []
  ruleServers.value = []
  ruleFiltersLoading.value = !!filter
  if (!filter) return
  try {
    const options = await analyticsApi.getFilters(filter)
    if (!current) return
    ruleApps.value = channelOptions(options.channel_apps ?? [], ruleGroups.value, filter.server_group_ids, filter.env)
    ruleServers.value = serverOptions(options.servers ?? [], ruleApps.value, filter)
  } catch (err) {
    if (current) ElMessage.error(extractErrorMessage(err, '加载规则筛选项失败'))
  } finally {
    if (current) ruleFiltersLoading.value = false
  }
})

const selectedTemplate = computed(() =>
  templates.value.find(t => t.code === ruleForm.template_code) ?? null
)

function applyTemplateDefaults(code: string) {
  const tpl = templates.value.find(t => t.code === code)
  if (!tpl) return
  ruleForm.comparator = tpl.default_comparator as MonitorRuleDraft['comparator']
  ruleForm.threshold = tpl.default_threshold
  ruleForm.interval_seconds = tpl.default_interval_seconds
  const nextCfg: Record<string, unknown> = {}
  for (const p of tpl.params) nextCfg[p.name] = p.default
  ruleForm.config = nextCfg
  previewResult.value = null
}

function openCreateRule() {
  originalRule.value = null
  previewResult.value = null
  ruleForm.name = ''
  ruleForm.description = ''
  ruleForm.game_id = props.ctx.gameId ?? (props.games[0]?.id || 0)
  ruleForm.env = props.ctx.env
  const { regionIds, serverGroupIds } = props.ctx
  const group = serverGroupIds.length === 1 ? props.serverGroups.find(g => g.id === serverGroupIds[0]) : undefined
  needsTarget.value = serverGroupIds.length > 1 || (!group && (regionIds.length > 1 || serverGroupIds.length > 0))
  ruleForm.region_id = group?.region_id ?? (regionIds.length === 1 ? regionIds[0] : 0)
  ruleForm.server_group_id = group?.id ?? 0
  ruleForm.channel_app_ids = targetValid.value ? [...props.ctx.channelAppIds] : []
  ruleForm.server_ids = targetValid.value ? [...props.ctx.serverIds] : []
  ruleForm.muted_until = null
  ruleForm.rule_type = 'template'
  ruleForm.template_code = 'burst_registration'
  ruleForm.custom_sql = ''
  ruleForm.severity = 'warning'
  ruleForm.consecutive_hits = 1
  ruleForm.cooldown_minutes = 30
  ruleForm.notify_on_recover = true
  ruleForm.notify_channel_ids = channels.value.filter(c => c.enabled).slice(0, 1).map(c => c.id)
  ruleForm.enabled = true
  applyTemplateDefaults('burst_registration')
  ruleDialogVisible.value = true
}

function openEditRule(r: MonitorRule) {
  originalRule.value = r
  previewResult.value = null
  ruleForm.name = r.name
  ruleForm.description = r.description
  needsTarget.value = false
  ruleForm.game_id = r.game_id
  ruleForm.region_id = r.region_id
  ruleForm.server_group_id = r.server_group_id
  ruleForm.env = r.env
  ruleForm.channel_app_ids = [...(r.channel_app_ids || [])]
  ruleForm.server_ids = [...(r.server_ids || [])]
  ruleForm.rule_type = r.rule_type
  ruleForm.template_code = r.template_code || 'burst_registration'
  ruleForm.config = { ...(r.config || {}) }
  ruleForm.custom_sql = r.custom_sql || ''
  ruleForm.comparator = r.comparator
  ruleForm.threshold = r.threshold
  ruleForm.severity = r.severity
  ruleForm.interval_seconds = r.interval_seconds
  ruleForm.consecutive_hits = r.consecutive_hits
  ruleForm.cooldown_minutes = r.cooldown_minutes
  ruleForm.notify_on_recover = r.notify_on_recover
  ruleForm.notify_channel_ids = [...(r.notify_channel_ids || [])]
  ruleForm.enabled = r.enabled
  ruleForm.muted_until = r.muted_until
  ruleDialogVisible.value = true
}

async function doPreviewRule() {
  if (!ruleScopeReady.value) return
  const seq = ++previewSeq
  previewing.value = true
  previewResult.value = null
  try {
    const result = await mcpMonitorApi.previewRule({
      ...ruleForm,
      name: ruleForm.name || '试跑预览'
    })
    if (seq === previewSeq) previewResult.value = result
  } catch (err) {
    if (seq === previewSeq) ElMessage.error(extractErrorMessage(err, '试跑回测失败'))
  } finally {
    if (seq === previewSeq) previewing.value = false
  }
}

async function saveRule() {
  if (!ruleScopeReady.value) return
  if (!ruleForm.name.trim()) { ElMessage.warning('请填写规则名称'); return }
  savingRule.value = true
  try {
    if (editingRuleId.value) {
      await mcpMonitorApi.updateRule(editingRuleId.value, { ...ruleForm })
      ElMessage.success('监控规则已更新')
    } else {
      await mcpMonitorApi.createRule({ ...ruleForm })
      ElMessage.success('监控规则已创建')
    }
    ruleDialogVisible.value = false
    await loadAll()
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '保存规则失败'))
  } finally {
    savingRule.value = false
  }
}

async function toggleRuleEnabled(r: MonitorRule, enabled: boolean) {
  try {
    await mcpMonitorApi.updateRule(r.id, {
      name: r.name,
      description: r.description,
      game_id: r.game_id,
      region_id: r.region_id,
      server_group_id: r.server_group_id,
      env: r.env,
      channel_app_ids: r.channel_app_ids,
      server_ids: r.server_ids,
      rule_type: r.rule_type,
      template_code: r.template_code,
      config: r.config,
      custom_sql: r.custom_sql,
      comparator: r.comparator,
      threshold: r.threshold,
      severity: r.severity,
      interval_seconds: r.interval_seconds,
      consecutive_hits: r.consecutive_hits,
      cooldown_minutes: r.cooldown_minutes,
      notify_on_recover: r.notify_on_recover,
      notify_channel_ids: r.notify_channel_ids,
      enabled,
      muted_until: r.muted_until
    })
    ElMessage.success(enabled ? '规则已启用' : '规则已暂停')
    await loadAll()
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '切换状态失败'))
  }
}

async function muteRule(r: MonitorRule, hours: number) {
  const mutedUntil = hours > 0 ? new Date(Date.now() + hours * 3600 * 1000).toISOString() : null
  try {
    await mcpMonitorApi.updateRule(r.id, {
      name: r.name,
      description: r.description,
      game_id: r.game_id,
      region_id: r.region_id,
      server_group_id: r.server_group_id,
      env: r.env,
      channel_app_ids: r.channel_app_ids,
      server_ids: r.server_ids,
      rule_type: r.rule_type,
      template_code: r.template_code,
      config: r.config,
      custom_sql: r.custom_sql,
      comparator: r.comparator,
      threshold: r.threshold,
      severity: r.severity,
      interval_seconds: r.interval_seconds,
      consecutive_hits: r.consecutive_hits,
      cooldown_minutes: r.cooldown_minutes,
      notify_on_recover: r.notify_on_recover,
      notify_channel_ids: r.notify_channel_ids,
      enabled: r.enabled,
      muted_until: mutedUntil
    })
    ElMessage.success(hours > 0 ? `已静默 ${hours} 小时` : '已解除静默')
    await loadAll()
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '操作失败'))
  }
}

async function runRuleNow(r: MonitorRule, notify: boolean) {
  try {
    const res = await mcpMonitorApi.runRule(r.id, notify)
    ElMessage.success(`执行完成：${res.event.summary}`)
    await loadAll()
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '执行规则失败'))
  }
}

async function removeRule(r: MonitorRule) {
  try {
    await ElMessageBox.confirm(`确认删除监控规则「${r.name}」？`, '删除确认', { type: 'warning' })
    await mcpMonitorApi.deleteRule(r.id)
    ElMessage.success('已删除')
    await loadAll()
  } catch (err) {
    if (err !== 'cancel') ElMessage.error(extractErrorMessage(err, '删除规则失败'))
  }
}

// --- 飞书渠道弹窗 ---
const channelDialogVisible = ref(false)
const editingChannelId = ref<number | null>(null)
const savingChannel = ref(false)
const testingChannelId = ref<number | null>(null)
const channelForm = reactive({
  code: '',
  name: '',
  webhook_url: '',
  signing_secret: '',
  enabled: true,
  description: ''
})

function openCreateChannel() {
  editingChannelId.value = null
  channelForm.code = ''
  channelForm.name = ''
  channelForm.webhook_url = ''
  channelForm.signing_secret = ''
  channelForm.enabled = true
  channelForm.description = ''
  channelDialogVisible.value = true
}

function openEditChannel(c: NotifyChannel) {
  editingChannelId.value = c.id
  channelForm.code = c.code ?? ''
  channelForm.name = c.name
  channelForm.webhook_url = ''
  channelForm.signing_secret = ''
  channelForm.enabled = c.enabled
  channelForm.description = c.description ?? ''
  channelDialogVisible.value = true
}

async function saveChannel() {
  if (!channelForm.code.trim() || !channelForm.name.trim()) {
    ElMessage.warning('请填写渠道别名 code 与显示名称')
    return
  }
  if (!editingChannelId.value && !channelForm.webhook_url.trim()) {
    ElMessage.warning('请填写飞书自定义机器人 Webhook URL')
    return
  }
  savingChannel.value = true
  try {
    if (editingChannelId.value) {
      await mcpMonitorApi.updateChannel(editingChannelId.value, {
        code: channelForm.code.trim(),
        name: channelForm.name.trim(),
        webhook_url: channelForm.webhook_url.trim() || undefined,
        signing_secret: channelForm.signing_secret.trim() ? channelForm.signing_secret.trim() : undefined,
        enabled: channelForm.enabled,
        description: channelForm.description.trim()
      })
      ElMessage.success('飞书渠道已更新')
    } else {
      await mcpMonitorApi.createChannel({
        code: channelForm.code.trim(),
        name: channelForm.name.trim(),
        webhook_url: channelForm.webhook_url.trim(),
        signing_secret: channelForm.signing_secret.trim(),
        enabled: channelForm.enabled,
        description: channelForm.description.trim()
      })
      ElMessage.success('飞书渠道已创建')
    }
    channelDialogVisible.value = false
    await loadAll()
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '保存飞书渠道失败'))
  } finally {
    savingChannel.value = false
  }
}

async function testChannel(c: NotifyChannel) {
  testingChannelId.value = c.id
  try {
    await mcpMonitorApi.testChannel(c.id)
    ElMessage.success(`已向「${c.name}」发送飞书测试卡片`)
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '测试推送失败'))
  } finally {
    testingChannelId.value = null
  }
}

async function removeChannel(c: NotifyChannel) {
  try {
    await ElMessageBox.confirm(`确认删除飞书渠道「${c.name}」？`, '删除确认', { type: 'warning' })
    await mcpMonitorApi.deleteChannel(c.id)
    ElMessage.success('已删除')
    await loadAll()
  } catch (err) {
    if (err !== 'cancel') ElMessage.error(extractErrorMessage(err, '删除渠道失败'))
  }
}

function plainSummary(raw: string | null | undefined): string {
  if (!raw) return ''
  return raw.replace(/\*\*/g, '').replace(/\s*\r?\n\s*/g, ' ').replace(/\s{2,}/g, ' ').trim()
}

function readableSummary(raw: string | null | undefined): string {
  if (!raw) return ''
  return raw.replace(/\*\*/g, '').replace(/\r\n/g, '\n').trim()
}

function eventTagType(t: string): 'danger' | 'success' | 'info' | 'warning' | 'primary' {
  if (t === 'firing') return 'danger'
  if (t === 'recovered') return 'success'
  if (t === 'digest') return 'primary'
  if (t === 'eval_error') return 'warning'
  return 'info'
}

defineExpose({ reload: loadAll })
</script>

<template>
  <div class="aw-fill-col">
    <el-alert
      v-if="tableNotReady"
      type="warning"
      show-icon
      :closable="false"
      style="flex-shrink: 0;"
      :title="tableNotReady"
    />

    <div class="aw-ledger aw-ledger--compact" :class="manageRules ? 'aw-ledger--4' : 'aw-ledger--3'" style="flex-shrink: 0;">
      <div class="aw-ledger-cell">
        <div class="aw-ledger-label">启用规则</div>
        <div class="aw-ledger-value">{{ enabledCount }}</div>
        <div class="aw-ledger-meta"><span>共 {{ rules.length }} 条规则</span></div>
      </div>
      <div class="aw-ledger-cell">
        <div class="aw-ledger-label">
          <span class="aw-status-dot" :class="firingCount > 0 ? 'is-danger' : 'is-ok'" />
          当前告警中
        </div>
        <div class="aw-ledger-value" :style="{ color: firingCount > 0 ? 'var(--aw-danger)' : 'var(--aw-verify)' }">{{ firingCount }}</div>
        <div class="aw-ledger-meta"><span>确定性巡检 · 零 Token 消耗</span></div>
      </div>
      <div v-if="manageRules" class="aw-ledger-cell">
        <div class="aw-ledger-label">飞书通知群</div>
        <div class="aw-ledger-value">{{ enabledChannelCount }}</div>
        <div class="aw-ledger-meta"><span>白名单托管 · 加签校验</span></div>
      </div>
      <div class="aw-ledger-cell">
        <div class="aw-ledger-label">近期事件记录</div>
        <div class="aw-ledger-value">{{ events.length }}</div>
        <div class="aw-ledger-meta"><span>含触发 / 恢复 / 简报</span></div>
      </div>
    </div>

    <div class="aw-toolbar" style="justify-content: space-between; flex-shrink: 0;">
      <div class="aw-tabs">
        <button type="button" class="aw-tab-btn" :class="{ 'is-active': activeTab === 'rules' }" @click="activeTab = 'rules'">
          监控规则（{{ rules.length }}）
        </button>
        <button type="button" class="aw-tab-btn" :class="{ 'is-active': activeTab === 'events' }" @click="activeTab = 'events'">
          告警历史（{{ events.length }}）
        </button>
        <button v-if="manageChannels" type="button" class="aw-tab-btn" :class="{ 'is-active': activeTab === 'channels' }" @click="activeTab = 'channels'">
          飞书通知渠道（{{ channels.length }}）
        </button>
      </div>
      <div class="aw-toolbar">
        <el-checkbox v-if="activeTab !== 'channels'" v-model="onlyCurrentGame" size="small">仅当前游戏</el-checkbox>
        <el-button v-if="manageRules && activeTab === 'rules'" type="primary" size="small" @click="openCreateRule">新建监控规则</el-button>
        <el-button v-if="manageChannels && activeTab === 'channels'" type="primary" size="small" @click="openCreateChannel">新增飞书群机器人</el-button>
      </div>
    </div>

    <section v-if="activeTab === 'rules'" class="aw-panel aw-panel--compact aw-panel-fill">
      <div class="aw-panel-head">
        <div>
          <div class="aw-panel-title">监控规则总控台</div>
          <div v-if="manageRules" class="aw-panel-sub">通过 OpenCode / Claude Code / Codex 连 MCP 用自然语言创建的规则也会实时出现在此处，随时可暂停、调阈值或手动试跑。</div>
        </div>
      </div>
      <div class="aw-panel-body aw-table-fill">
        <el-table :data="rules" v-loading="loading" size="small" stripe height="100%" style="width: 100%;">
          <el-table-column prop="id" label="ID" width="60" />
          <el-table-column label="规则名称" min-width="200">
            <template #default="{ row }">
              <div style="font-weight: 600; color: var(--aw-ink);">{{ row.name }}</div>
              <div style="font-size: 11px; color: var(--aw-ink-3);">
                {{ targetLabel(row) }} · {{ row.env === 'prod' ? '正式服' : row.env === 'test' ? '测试服' : '全部环境' }}
                <span v-if="row.server_ids?.length" :title="row.server_ids.map(savedServerLabel).join('\n')">
                  · {{ row.server_ids.length === 1 ? savedServerLabel(row.server_ids[0]) : `${row.server_ids.length} 项区服条件` }}
                </span>
                <span v-if="row.channel_app_ids?.length"> · {{ row.channel_app_ids.length }}渠道</span>
              </div>
            </template>
          </el-table-column>
          <el-table-column label="类型 / 模板" min-width="150">
            <template #default="{ row }">
              <span v-if="row.rule_type === 'template'">{{ templateNameMap[row.template_code] || row.template_code }}</span>
              <el-tag v-else size="small" type="info">自定义 SQL</el-tag>
            </template>
          </el-table-column>
          <el-table-column label="条件 / 周期" width="145">
            <template #default="{ row }">
              <div class="aw-mono" style="font-size: 12px;">
                {{ formatComparatorLabel(row.comparator) }} {{ row.comparator === 'always' ? (row.config?.schedule_time || '09:30') : row.threshold }}
              </div>
              <div style="font-size: 11px; color: var(--aw-ink-3);">
                每 {{ row.interval_seconds }}s · 连{{ row.consecutive_hits }}次
              </div>
            </template>
          </el-table-column>
          <el-table-column label="状态" width="112">
            <template #default="{ row }">
              <span v-if="!row.enabled" class="aw-status-pill is-muted">已暂停</span>
              <el-tag v-else-if="row.last_error" size="small" type="warning">执行异常</el-tag>
              <span v-else-if="isMuted(row)" class="aw-status-pill is-muted">静默中</span>
              <span v-else-if="row.state === 'firing'" class="aw-status-pill is-danger">告警中</span>
              <span v-else class="aw-status-pill is-ok">正常</span>
            </template>
          </el-table-column>
          <el-table-column label="最近检测" min-width="240">
            <template #default="{ row }">
              <el-popover
                v-if="plainSummary(row.last_error || row.last_summary).length > 36 || row.template_code === 'daily_digest'"
                placement="left"
                :width="380"
                trigger="hover"
                :show-after="200"
              >
                <template #reference>
                  <div style="font-size: 12px; color: var(--aw-ink-2); cursor: default;">
                    <div class="aw-clamp-2" :style="row.last_error ? 'color: var(--aw-danger);' : ''">
                      <span
                        v-if="row.template_code !== 'daily_digest' && row.last_metric_value !== undefined && row.last_metric_value !== null"
                        class="aw-mono"
                        style="font-weight: 600; color: var(--aw-ink); margin-right: 6px;"
                      >{{ row.last_metric_value }}</span>{{ plainSummary(row.last_error || row.last_summary || '尚未执行') }}
                    </div>
                  </div>
                </template>
                <div style="white-space: pre-line; font-size: 12px; line-height: 1.6; color: var(--aw-ink-2); max-height: 320px; overflow: auto;">
                  {{ readableSummary(row.last_error || row.last_summary) }}
                </div>
              </el-popover>
              <div v-else style="font-size: 12px; color: var(--aw-ink-2);">
                <div class="aw-clamp-2" :style="row.last_error ? 'color: var(--aw-danger);' : ''">
                  <span
                    v-if="row.template_code !== 'daily_digest' && row.last_metric_value !== undefined && row.last_metric_value !== null"
                    class="aw-mono"
                    style="font-weight: 600; color: var(--aw-ink); margin-right: 6px;"
                  >{{ row.last_metric_value }}</span>{{ plainSummary(row.last_error || row.last_summary || '尚未执行') }}
                </div>
              </div>
              <div style="font-size: 11px; color: var(--aw-ink-3); margin-top: 3px;">{{ fmtTime(row.last_eval_at) }}</div>
            </template>
          </el-table-column>
          <el-table-column v-if="manageRules" label="飞书群" width="120">
            <template #default="{ row }">
              <div style="font-size: 11.5px;">
                {{ (row.notify_channel_ids || []).map((id: number) => channelMap[id]?.name || `#${id}`).join(', ') || '未绑定' }}
              </div>
            </template>
          </el-table-column>
          <el-table-column label="来源" width="110">
            <template #default="{ row }">
              <span style="font-size: 11.5px; color: var(--aw-ink-3);">{{ ruleSourceLabel(row.created_by) }}</span>
            </template>
          </el-table-column>
          <el-table-column v-if="manageRules" label="操作" width="220" fixed="right">
            <template #default="{ row }">
              <div class="aw-actions">
                <el-switch :model-value="row.enabled" size="small" @change="(v: any) => toggleRuleEnabled(row, Boolean(v))" />
                <el-button link type="primary" size="small" @click="openEditRule(row)">编辑</el-button>
                <el-button link type="primary" size="small" @click="runRuleNow(row, false)">试跑</el-button>
                <el-dropdown trigger="click">
                  <el-button link type="primary" size="small">静默</el-button>
                  <template #dropdown>
                    <el-dropdown-menu>
                      <el-dropdown-item @click="muteRule(row, 1)">静默 1 小时</el-dropdown-item>
                      <el-dropdown-item @click="muteRule(row, 6)">静默 6 小时</el-dropdown-item>
                      <el-dropdown-item @click="muteRule(row, 24)">静默 24 小时</el-dropdown-item>
                      <el-dropdown-item divided @click="muteRule(row, 0)">解除静默</el-dropdown-item>
                    </el-dropdown-menu>
                  </template>
                </el-dropdown>
                <el-button link type="danger" size="small" @click="removeRule(row)">删除</el-button>
              </div>
            </template>
          </el-table-column>
          <template #empty>
            <div class="aw-empty">
              <div class="aw-empty-title">暂无监控规则</div>
              <div v-if="manageRules" class="aw-empty-desc">可以点击右上角「新建监控规则」手动配置，也可以用具备监控权限的 MCP Key 连接客户端，让 Agent 创建规则。</div>
              <el-button v-if="manageRules" type="primary" size="small" @click="openCreateRule">新建第一条规则</el-button>
            </div>
          </template>
        </el-table>
      </div>
    </section>

    <section v-else-if="activeTab === 'events'" class="aw-panel aw-panel--compact aw-panel-fill">
      <div class="aw-panel-head">
        <div class="aw-panel-title">告警与推送历史</div>
      </div>
      <div class="aw-panel-body aw-table-fill">
        <el-table :data="events" v-loading="loading" size="small" stripe height="100%" style="width: 100%;">
          <el-table-column label="时间" width="160"><template #default="{ row }">{{ fmtTime(row.created_at) }}</template></el-table-column>
          <el-table-column label="类型" width="95">
            <template #default="{ row }"><el-tag size="small" :type="eventTagType(row.event_type)">{{ row.event_type }}</el-tag></template>
          </el-table-column>
          <el-table-column label="规则名称 / 监控范围" min-width="190">
            <template #default="{ row }">
              {{ row.rule_name }}
              <div class="aw-panel-sub">{{ targetLabel(row) }} · {{ row.env === 'prod' ? '正式服' : row.env === 'test' ? '测试服' : '混合或历史' }}</div>
            </template>
          </el-table-column>
          <el-table-column label="数值 / 阈值" width="130">
            <template #default="{ row }"><span class="aw-mono">{{ row.metric_value ?? '—' }} / {{ row.threshold ?? '—' }}</span></template>
          </el-table-column>
          <el-table-column label="摘要" min-width="280">
            <template #default="{ row }">
              <el-popover
                v-if="plainSummary(row.summary).length > 36 || (row.summary && row.summary.includes('\n'))"
                placement="left"
                :width="380"
                trigger="hover"
                :show-after="200"
              >
                <template #reference>
                  <div class="aw-clamp-2" style="font-size: 12px; color: var(--aw-ink-2); cursor: default;">
                    {{ plainSummary(row.summary) || '—' }}
                  </div>
                </template>
                <div style="white-space: pre-line; font-size: 12px; line-height: 1.6; color: var(--aw-ink-2); max-height: 320px; overflow: auto;">
                  {{ readableSummary(row.summary) }}
                </div>
              </el-popover>
              <div v-else class="aw-clamp-2" style="font-size: 12px; color: var(--aw-ink-2);">
                {{ plainSummary(row.summary) || '—' }}
              </div>
            </template>
          </el-table-column>
          <el-table-column label="飞书推送" width="110">
            <template #default="{ row }">
              <el-tag size="small" :type="row.notify_status === 'sent' ? 'success' : row.notify_status === 'failed' ? 'danger' : 'info'">
                {{ row.notify_status }}
              </el-tag>
            </template>
          </el-table-column>
          <el-table-column prop="notify_error" label="失败说明" min-width="180" show-overflow-tooltip />
          <template #empty>
            <div class="aw-empty">
              <div class="aw-empty-title">暂无告警与推送记录</div>
              <div class="aw-empty-desc">当监控规则触发告警、恢复或定时战报推送时，事件与飞书送达状态会记录在这里。</div>
            </div>
          </template>
        </el-table>
      </div>
    </section>

    <section v-else-if="manageChannels" class="aw-panel aw-panel--compact aw-panel-fill">
      <div class="aw-panel-head">
        <div>
          <div class="aw-panel-title">飞书自定义机器人白名单</div>
          <div class="aw-panel-sub">AI 仅能看到渠道别名 <span class="aw-mono">code</span> 与名称，无法读取真实 Webhook 地址或加签 Secret。</div>
        </div>
      </div>
      <div class="aw-panel-body aw-table-fill">
        <el-table :data="channels" v-loading="loading" size="small" stripe height="100%" style="width: 100%;">
          <el-table-column prop="id" label="ID" width="60" />
          <el-table-column prop="code" label="AI 别名 (code)" min-width="160">
            <template #default="{ row }"><span class="aw-mono">{{ row.code }}</span></template>
          </el-table-column>
          <el-table-column prop="name" label="渠道名称" min-width="160" />
          <el-table-column prop="webhook_url" label="Webhook（已脱敏）" min-width="240">
            <template #default="{ row }"><span class="aw-mono" style="font-size: 12px;">{{ row.webhook_url }}</span></template>
          </el-table-column>
          <el-table-column label="加签" width="80">
            <template #default="{ row }"><el-tag size="small" :type="row.has_secret ? 'success' : 'warning'">{{ row.has_secret ? '已配置' : '未设' }}</el-tag></template>
          </el-table-column>
          <el-table-column label="启用" width="80">
            <template #default="{ row }"><el-tag size="small" :type="row.enabled ? 'success' : 'info'">{{ row.enabled ? '启用' : '停用' }}</el-tag></template>
          </el-table-column>
          <el-table-column prop="description" label="用途备注" min-width="160" />
          <el-table-column label="操作" width="180" fixed="right">
            <template #default="{ row }">
              <el-button link type="primary" size="small" :loading="testingChannelId === row.id" @click="testChannel(row)">发送测试卡片</el-button>
              <el-button link type="primary" size="small" @click="openEditChannel(row)">编辑</el-button>
              <el-button link type="danger" size="small" @click="removeChannel(row)">删除</el-button>
            </template>
          </el-table-column>
          <template #empty>
            <div class="aw-empty">
              <div class="aw-empty-title">尚未配置飞书通知渠道</div>
              <div class="aw-empty-desc">先添加飞书群自定义机器人（Webhook + 签名校验密钥），即可接收服务端告警推送、每日运营战报以及供 AI 绑定。</div>
              <el-button type="primary" size="small" @click="openCreateChannel">新增飞书群机器人</el-button>
            </div>
          </template>
        </el-table>
      </div>
    </section>

    <!-- 新建/编辑规则弹窗 -->
    <el-dialog v-if="manageRules" v-model="ruleDialogVisible" :title="editingRuleId ? '编辑监控规则' : '新建监控规则'" width="min(680px, 96vw)">
      <el-form label-width="110px" size="small">
        <el-form-item label="规则名称" required>
          <el-input v-model="ruleForm.name" placeholder="例如：测试服 5 分钟瞬时批量注册 > 50" />
        </el-form-item>
        <el-form-item label="游戏与环境" required>
          <div class="aw-toolbar" style="width: 100%;">
            <el-select v-model="ruleForm.game_id" @change="changeRuleRegion(0)" :disabled="editingRuleId !== null" filterable style="width: 180px;">
              <el-option v-for="g in games" :key="g.id" :value="g.id" :label="g.name" />
            </el-select>
            <el-select v-model="ruleForm.env" @change="changeRuleEnv" style="width: 150px;">
              <el-option v-if="ruleForm.env === ''" value="" label="全部环境（历史）" />
              <el-option value="all" label="正式服 + 测试服" />
              <el-option value="prod" label="正式服 (prod)" />
              <el-option value="test" label="测试服 (test)" />
            </el-select>
          </div>
        </el-form-item>
        <el-form-item label="监控范围" required>
          <div class="aw-toolbar" style="width: 100%;">
            <el-select :model-value="needsTarget || (!wholeGame && !ruleForm.region_id) ? undefined : ruleForm.region_id"
              aria-label="监控大区" filterable placeholder="请选择大区" :disabled="!!editingRuleId" style="width: 180px;" @change="changeRuleRegion">
              <el-option v-if="wholeGame" :value="0" label="全部大区" />
              <el-option v-for="r in ruleRegions" :key="r.id" :value="r.id" :label="regionLabel(r)" />
            </el-select>
            <el-select v-if="ruleForm.region_id && !needsTarget" :model-value="ruleForm.server_group_id || (wholeRegion ? 0 : undefined)"
              aria-label="监控区服组" filterable placeholder="请选择区服组" :disabled="!!editingRuleId" style="width: 185px;"
              @change="ruleForm.server_group_id = $event; resetRuleFilters()">
              <el-option v-if="wholeRegion" :value="0" label="全部区服组" />
              <el-option v-for="g in ruleGroups" :key="g.id" :value="g.id" :label="g.name || g.code" />
            </el-select>
          </div>
          <div v-if="!targetValid" class="aw-panel-sub">请在授权范围内选择一个大区或区服组，确认环境与大区一致。</div>
          <div v-else-if="editingRuleId" class="aw-panel-sub">已保存的规则不能更换游戏、大区或区服组。</div>
        </el-form-item>
        <el-form-item label="渠道包与区服">
          <div class="aw-toolbar" style="width: 100%;">
            <el-select v-model="ruleForm.channel_app_ids" :disabled="!targetValid" multiple filterable clearable collapse-tags collapse-tags-tooltip
              :loading="ruleFiltersLoading" placeholder="全部渠道包" style="width: 180px;" @change="ruleForm.server_ids = []">
              <el-option v-for="a in ruleApps" :key="a.id" :value="a.id" :label="a.name || a.code" />
            </el-select>
            <el-select v-model="ruleForm.server_ids" :disabled="!targetValid" multiple filterable clearable collapse-tags collapse-tags-tooltip
              :loading="ruleFiltersLoading" placeholder="全部区服" aria-label="监控具体区服" style="width: 300px;">
              <el-option v-for="id in unlistedServerIds" :key="id" :value="id" :label="savedServerLabel(id)" />
              <el-option v-for="s in ruleServers" :key="s.server_key" :value="s.server_key" :label="serverLabel(s, ruleRegions, ruleGroups)" />
            </el-select>
          </div>
          <div class="aw-panel-sub">{{ serverScopeNote }}</div>
          <div v-if="hasLegacyServers" class="aw-panel-sub" style="color: var(--aw-warn);">
            旧服号匹配监控范围内所有同号服。如需精确到单服，请先移除旧服号，再选择具体区服。
          </div>
          <el-checkbox v-if="clearedFilters" v-model="clearedFiltersConfirmed">
            确认取消原有的{{ clearedFilters }}限制，按当前范围内全部匹配
          </el-checkbox>
        </el-form-item>
        <el-form-item label="规则类型">
          <el-radio-group v-model="ruleForm.rule_type">
            <el-radio-button value="template">内置监控模板</el-radio-button>
            <el-radio-button value="semantic_sql">自定义只读 SQL</el-radio-button>
          </el-radio-group>
        </el-form-item>
        <template v-if="ruleForm.rule_type === 'template'">
          <el-form-item label="监控模板">
            <el-select v-model="ruleForm.template_code" style="width: 100%;" @change="applyTemplateDefaults">
              <el-option v-for="t in templates" :key="t.code" :value="t.code" :label="`${t.name}（${t.category}）— ${t.description}`" />
            </el-select>
          </el-form-item>
          <el-form-item v-for="p in selectedTemplate?.params || []" :key="p.name" :label="p.name">
            <el-select v-if="p.options?.length" v-model="ruleForm.config[p.name]" style="width: 220px;">
              <el-option v-for="opt in p.options" :key="opt" :value="opt" :label="opt" />
            </el-select>
            <el-input-number v-else-if="p.type === 'int'" v-model="ruleForm.config[p.name] as number" :min="1" :max="1440" />
            <el-input v-else v-model="ruleForm.config[p.name] as string" style="width: 180px;" />
            <span style="margin-left: 8px; font-size: 11px; color: var(--aw-ink-3);">{{ p.description }}</span>
          </el-form-item>
        </template>
        <el-form-item v-else label="只读 SQL" required>
          <el-input
            v-model="ruleForm.custom_sql"
            type="textarea"
            :rows="4"
            placeholder="SELECT count() AS metric_value FROM v_roles WHERE created_at >= now() - INTERVAL 10 MINUTE"
          />
        </el-form-item>
        <el-form-item label="触发条件" v-if="ruleForm.template_code !== 'daily_digest' || ruleForm.rule_type === 'semantic_sql'">
          <div class="aw-toolbar">
            <el-select v-model="ruleForm.comparator" style="width: 110px;">
              <el-option value="gt" label="大于 (>)" />
              <el-option value="gte" label="大于等于 (>=)" />
              <el-option value="lt" label="小于 (<)" />
              <el-option value="lte" label="小于等于 (<=)" />
              <el-option value="eq" label="等于 (==)" />
              <el-option value="neq" label="不等于 (!=)" />
            </el-select>
            <el-input-number v-model="ruleForm.threshold" :precision="2" />
            <el-select v-model="ruleForm.severity" style="width: 110px;">
              <el-option value="info" label="信息 (蓝卡)" />
              <el-option value="warning" label="警告 (橙卡)" />
              <el-option value="critical" label="严重 (红卡/@人)" />
            </el-select>
          </div>
        </el-form-item>
        <el-form-item label="防抖与冷却">
          <div class="aw-toolbar">
            <span>周期</span><el-input-number v-model="ruleForm.interval_seconds" :min="60" :max="86400" :step="60" style="width: 110px;" /><span>秒</span>
            <span>连击</span><el-input-number v-model="ruleForm.consecutive_hits" :min="1" :max="10" style="width: 85px;" /><span>次</span>
            <span>冷却</span><el-input-number v-model="ruleForm.cooldown_minutes" :min="1" :max="1440" style="width: 90px;" /><span>分</span>
          </div>
        </el-form-item>
        <el-form-item label="推送飞书群">
          <el-select v-model="ruleForm.notify_channel_ids" multiple placeholder="选择已配置的飞书群" style="width: 100%;">
            <el-option v-for="c in channels" :key="c.id" :value="c.id" :label="c.code ? `${c.name} (${c.code})` : c.name" :disabled="!c.enabled && !ruleForm.notify_channel_ids.includes(c.id)" />
          </el-select>
        </el-form-item>
        <el-form-item label="其他选项">
          <el-checkbox v-model="ruleForm.notify_on_recover">恢复后自动发飞书绿卡</el-checkbox>
          <el-checkbox v-model="ruleForm.enabled">保存后立即启用</el-checkbox>
        </el-form-item>
      </el-form>

      <div v-if="previewResult" style="margin-top: 8px; border: 1px solid #bfdbfe; background: #eff6ff; border-radius: 6px; padding: 10px 12px; font-size: 12.5px; line-height: 1.6;">
        <div>
          <strong>试跑结果：</strong>
          当前值 <span class="aw-mono">{{ previewResult.metric_value }} {{ previewResult.unit }}</span>
          · <el-tag size="small" :type="previewResult.triggered ? 'danger' : 'success'">{{ previewResult.triggered ? '当前命中阈值' : '当前未触发' }}</el-tag>
          · 耗时 {{ previewResult.duration_ms }}ms
        </div>
        <div style="color: var(--aw-ink-2);">{{ previewResult.summary }}</div>
        <div v-if="previewResult.backtest_note" style="color: var(--aw-accent);">{{ previewResult.backtest_note }}</div>
      </div>

      <template #footer>
        <el-button :disabled="!ruleScopeReady" :loading="previewing" @click="doPreviewRule">试跑回测 24h</el-button>
        <el-button @click="ruleDialogVisible = false">取消</el-button>
        <el-button type="primary" :disabled="!ruleScopeReady" :loading="savingRule" @click="saveRule">保存规则</el-button>
      </template>
    </el-dialog>

    <!-- 飞书渠道弹窗 -->
    <el-dialog v-if="manageChannels" v-model="channelDialogVisible" :title="editingChannelId ? '编辑飞书群机器人' : '新增飞书群机器人'" width="540px">
      <el-alert
        type="info"
        show-icon
        :closable="false"
        style="margin-bottom: 14px;"
        title="在飞书群 → 设置 → 群机器人 → 添加自定义机器人 → 开启签名校验，复制 Webhook 与密钥填入下方"
      />
      <el-form label-width="110px" size="small">
        <el-form-item label="AI 别名 code" required>
          <el-input v-model="channelForm.code" placeholder="例如：feishu_ops_alert（英文字母与下划线）" />
        </el-form-item>
        <el-form-item label="群显示名称" required>
          <el-input v-model="channelForm.name" placeholder="例如：运营告警群" />
        </el-form-item>
        <el-form-item label="Webhook URL" :required="!editingChannelId">
          <el-input v-model="channelForm.webhook_url" :placeholder="editingChannelId ? '留空表示不修改现有 Webhook' : 'https://open.feishu.cn/open-apis/bot/v2/hook/...'" />
        </el-form-item>
        <el-form-item label="加签 Secret">
          <el-input v-model="channelForm.signing_secret" show-password :placeholder="editingChannelId ? '留空表示不修改现有 Secret' : '飞书机器人安全设置 -> 签名校验密钥'" />
        </el-form-item>
        <el-form-item label="用途备注">
          <el-input v-model="channelForm.description" placeholder="例如：接收正式服/测试服异常告警与早报" />
        </el-form-item>
        <el-form-item label="启用">
          <el-switch v-model="channelForm.enabled" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="channelDialogVisible = false">取消</el-button>
        <el-button type="primary" :loading="savingChannel" @click="saveChannel">保存</el-button>
      </template>
    </el-dialog>
  </div>
</template>
