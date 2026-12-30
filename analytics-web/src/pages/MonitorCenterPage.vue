<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { authMode, can, currentUser } from '../auth/authStore'
import { extractErrorMessage } from '../api/client'
import { mcpMonitorApi } from '../api/mcpMonitorClient'
import { regionLabel, savedServerLabel } from '../utils/filters'
import type { GlobalContextState, ScopeOptions } from '../types/analytics'
import type {
  FeishuReachabilityStatus,
  MonitorEvent,
  MonitorRecipient,
  MonitorRule,
  MonitorRuleDraft,
  MonitorTemplateInfo
} from '../types/mcpMonitor'
import { formatComparatorLabel, ruleSourceLabel } from '../utils/mcpSnippets'
import MonitorRuleDialog from '../components/monitor/MonitorRuleDialog.vue'
import MonitorEventsTab from '../components/monitor/MonitorEventsTab.vue'

const props = defineProps<ScopeOptions & {
  ctx: GlobalContextState
  authenticated: boolean
  initialTab?: 'rules' | 'events'
  focusRuleId?: number | null
}>()

const emit = defineEmits<{
  (e: 'clear-focus'): void
}>()

const manageRules = computed(() => can('monitor.manage'))
const isSSO = computed(() => authMode() === 'sso')
const isSuperAdmin = computed(() => can('users.manage'))
const activeTab = ref<'rules' | 'events'>(props.initialTab ?? 'rules')
watch(() => props.initialTab, tab => {
  if (tab) activeTab.value = tab
})

function ruleRowClass({ row }: { row: MonitorRule }): string {
  return props.focusRuleId && row.id === props.focusRuleId ? 'aw-row-focus' : ''
}
const onlyCurrentGame = ref(true)
const loading = ref(false)
const testingSelf = ref(false)
const rules = ref<MonitorRule[]>([])
const events = ref<MonitorEvent[]>([])
const recipients = ref<MonitorRecipient[]>([])
const feishuAppConfigured = ref(true)
const templates = ref<MonitorTemplateInfo[]>([])
const tableNotReady = ref('')

const ruleDialogRef = ref<InstanceType<typeof MonitorRuleDialog> | null>(null)

const enabledCount = computed(() => rules.value.filter(r => r.enabled).length)
const firingCount = computed(() => rules.value.filter(r => r.enabled && r.state === 'firing').length)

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

const recipientMap = computed(() => {
  const m: Record<number, MonitorRecipient> = {}
  for (const r of recipients.value) m[r.sso_user_id] = r
  return m
})

function recipientDisplayName(id: number): string {
  const base = recipientMap.value[id]?.name || `SSO #${id}`
  return currentUser.value?.sso_user_id === id ? `${base}（我）` : base
}

function recipientHasWarning(id: number): boolean {
  const st = recipientMap.value[id]?.feishu_status
  return Boolean(st && st !== 'ok')
}

function recipientTip(id: number): string {
  const rec = recipientMap.value[id]
  if (!rec) return ''
  return rec.feishu_status === 'ok' ? '飞书应用私聊可达' : (rec.feishu_message || feishuStatusLabel(rec.feishu_status))
}

function feishuStatusLabel(st?: FeishuReachabilityStatus): string {
  switch (st) {
    case 'ok': return '可触达'
    case 'out_of_scope': return '不在飞书范围'
    case 'no_mobile': return '暂无手机号'
    case 'unconfigured': return '未配置飞书'
    case 'check_failed': return '探测失败'
    case 'invalid': return '格式有误'
    default: return ''
  }
}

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

function plainSummary(raw: string | null | undefined): string {
  if (!raw) return ''
  return raw.replace(/\*\*/g, '').replace(/\s*\r?\n\s*/g, ' ').replace(/\s{2,}/g, ' ').trim()
}

function readableSummary(raw: string | null | undefined): string {
  if (!raw) return ''
  return raw.replace(/\*\*/g, '').replace(/\r\n/g, '\n').trim()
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
    const [tplRes, recRes, rRes, evRes] = await Promise.all([
      mcpMonitorApi.listTemplates(),
      manageRules.value ? mcpMonitorApi.listRecipients() : Promise.resolve({ recipients: [], feishu_app_configured: true }),
      mcpMonitorApi.listRules(listFilter.value),
      mcpMonitorApi.listEvents({ ...listFilter.value, limit: 80 })
    ])
    if (seq !== requestSeq) return
    templates.value = tplRes.templates
    recipients.value = recRes.recipients || []
    feishuAppConfigured.value = Boolean(recRes.feishu_app_configured)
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

function ruleDraftFrom(r: MonitorRule, patch: Partial<MonitorRuleDraft>): MonitorRuleDraft {
  return {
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
    notify_sso_user_ids: [...(r.notify_sso_user_ids || [])],
    notify_extra_mobiles: isSuperAdmin.value ? [...(r.notify_extra_mobiles || [])] : [],
    enabled: r.enabled,
    muted_until: r.muted_until,
    ...patch
  }
}

async function toggleRuleEnabled(r: MonitorRule, enabled: boolean) {
  try {
    await mcpMonitorApi.updateRule(r.id, ruleDraftFrom(r, { enabled }))
    ElMessage.success(enabled ? '规则已启用' : '规则已暂停')
    await loadAll()
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '切换状态失败'))
  }
}

async function muteRule(r: MonitorRule, hours: number) {
  const mutedUntil = hours > 0 ? new Date(Date.now() + hours * 3600 * 1000).toISOString() : null
  try {
    await mcpMonitorApi.updateRule(r.id, ruleDraftFrom(r, { muted_until: mutedUntil }))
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

async function testNotifySelf() {
  testingSelf.value = true
  try {
    await mcpMonitorApi.testNotifySelf()
    ElMessage.success('已向您的飞书发送「BI 数据后台」测试卡片')
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '测试通知发送失败'))
  } finally {
    testingSelf.value = false
  }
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

    <el-alert
      v-if="manageRules && !feishuAppConfigured"
      type="warning"
      show-icon
      :closable="false"
      style="flex-shrink: 0;"
      title="当前服务未配置飞书企业自建应用凭据（monitor.feishuApp.appId / appSecret），告警通知暂无法发送。"
    />

    <div class="aw-ledger aw-ledger--compact aw-ledger--3" style="flex-shrink: 0;">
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
      </div>
      <div class="aw-toolbar">
        <el-tag v-if="focusRuleId" size="small" type="primary" closable @close="emit('clear-focus')">已定位规则 #{{ focusRuleId }}</el-tag>
        <el-checkbox v-model="onlyCurrentGame" size="small">仅当前游戏</el-checkbox>
        <el-button
          v-if="manageRules && isSSO && activeTab === 'rules'"
          size="small"
          :loading="testingSelf"
          @click="testNotifySelf"
        >测试通知（发给我）</el-button>
        <el-button v-if="manageRules && activeTab === 'rules'" type="primary" size="small" @click="ruleDialogRef?.openCreate(ctx)">新建监控规则</el-button>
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
        <el-table :data="rules" v-loading="loading" :row-class-name="ruleRowClass" size="small" stripe height="100%" style="width: 100%;">
          <el-table-column prop="id" label="ID" width="60" />
          <el-table-column label="规则名称" min-width="200">
            <template #default="{ row }">
              <div style="font-weight: 600; color: var(--aw-ink);">{{ row.name }}</div>
              <div style="font-size: 11px; color: var(--aw-ink-3);">
                {{ targetLabel(row) }} · {{ row.env === 'prod' ? '正式服' : row.env === 'test' ? '测试服' : '全部环境' }}
                <span v-if="row.server_ids?.length" :title="row.server_ids.map((id: string) => savedServerLabel(id, props.regions, props.serverGroups)).join('\n')">
                  · {{ row.server_ids.length === 1 ? savedServerLabel(row.server_ids[0], props.regions, props.serverGroups) : `${row.server_ids.length} 项区服条件` }}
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
          <el-table-column v-if="manageRules" label="通知人" min-width="160">
            <template #default="{ row }">
              <div style="font-size: 11.5px; display: flex; flex-wrap: wrap; gap: 4px; align-items: center;">
                <el-tag
                  v-for="id in (row.notify_sso_user_ids || [])"
                  :key="id"
                  size="small"
                  :type="recipientHasWarning(id) ? 'warning' : 'primary'"
                  :title="recipientTip(id)"
                >
                  {{ recipientDisplayName(id) }}
                </el-tag>
                <el-tag
                  v-if="(row.notify_extra_mobiles?.length || row.notify_extra_mobile_count || 0) > 0"
                  size="small"
                  type="info"
                  :title="isSuperAdmin && row.notify_extra_mobiles?.length ? row.notify_extra_mobiles.join('、') : '仅超级管理员可查看系统外手机号'"
                >
                  系统外 +{{ row.notify_extra_mobiles?.length || row.notify_extra_mobile_count }} 人
                </el-tag>
                <span v-if="!(row.notify_sso_user_ids || []).length && !(row.notify_extra_mobiles?.length || row.notify_extra_mobile_count)" style="color: var(--aw-ink-3);">未绑定</span>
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
                <el-button link type="primary" size="small" @click="ruleDialogRef?.openEdit(row)">编辑</el-button>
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
              <el-button v-if="manageRules" type="primary" size="small" @click="ruleDialogRef?.openCreate(ctx)">新建第一条规则</el-button>
            </div>
          </template>
        </el-table>
      </div>
    </section>

    <MonitorEventsTab
      v-else
      :events="events"
      :loading="loading"
      :focus-rule-id="focusRuleId"
      :target-label="targetLabel"
      :fmt-time="fmtTime"
      :plain-summary="plainSummary"
      :readable-summary="readableSummary"
    />

    <MonitorRuleDialog
      v-if="manageRules"
      ref="ruleDialogRef"
      :games="games"
      :regions="regions"
      :server-groups="serverGroups"
      :templates="templates"
      :feishu-app-configured="feishuAppConfigured"
      @saved="loadAll"
    />
  </div>
</template>
