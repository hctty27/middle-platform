<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { authMode, can, currentUser } from '../../auth/authStore'
import { canTargetScope } from '../../auth/dataScopes'
import { analyticsApi, extractErrorMessage } from '../../api/client'
import { mcpMonitorApi } from '../../api/mcpMonitorClient'
import {
  channelOptions, clearedRuleFilters, groupOptions, groupServers, regionLabel, regionOptions,
  savedServerLabel, serverName, serverOptions, serverScopeNote
} from '../../utils/filters'
import type { ChannelAppOption, GlobalContextState, ScopeOptions, ServerOption } from '../../types/analytics'
import type {
  FeishuReachabilityStatus,
  MobileCheckResult,
  MonitorPreviewResult,
  MonitorRecipient,
  MonitorRule,
  MonitorRuleDraft,
  MonitorTemplateInfo
} from '../../types/mcpMonitor'

const props = defineProps<ScopeOptions & {
  templates: MonitorTemplateInfo[]
  feishuAppConfigured?: boolean
}>()

const emit = defineEmits<{
  (e: 'saved'): void
}>()

const visible = ref(false)
const originalRule = ref<MonitorRule | null>(null)
const editingRuleId = computed(() => originalRule.value?.id ?? null)
const clearedFiltersConfirmed = ref(false)
const savingRule = ref(false)
const previewing = ref(false)
const previewResult = ref<MonitorPreviewResult | null>(null)

const isSSO = computed(() => authMode() === 'sso')
const canEditExtraMobiles = computed(() => !isSSO.value || can('users.manage'))
const scopedRecipients = ref<MonitorRecipient[]>([])
const recipientsLoading = ref(false)
const localFeishuConfigured = ref(true)
const mobileChecks = ref<MobileCheckResult[]>([])
const mobileChecking = ref(false)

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
  notify_sso_user_ids: [],
  notify_extra_mobiles: [],
  enabled: true
})

function statusLabel(st?: FeishuReachabilityStatus): string {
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

function recipientOptionName(r: MonitorRecipient): string {
  return currentUser.value?.sso_user_id === r.sso_user_id ? `${r.name}（我）` : r.name
}

const unlistedRecipientIds = computed(() =>
  ruleForm.notify_sso_user_ids.filter(id => !scopedRecipients.value.some(r => r.sso_user_id === id))
)

const selectedWarningRecipients = computed(() =>
  ruleForm.notify_sso_user_ids
    .map(id => scopedRecipients.value.find(r => r.sso_user_id === id))
    .filter((r): r is MonitorRecipient => Boolean(r && r.feishu_status !== 'ok'))
)

const hasInvalidExtraMobile = computed(() =>
  mobileChecks.value.some(c => c.feishu_status === 'invalid')
)

const extraMobileWarningCount = computed(() =>
  mobileChecks.value.filter(c => c.feishu_status !== 'ok' && c.feishu_status !== 'invalid').length
)

let recipientsSeq = 0
async function loadRecipients(refresh = false) {
  if (!visible.value || !isSSO.value) return
  const seq = ++recipientsSeq
  recipientsLoading.value = true
  try {
    const res = await mcpMonitorApi.listRecipients({
      ...(ruleForm.game_id > 0 && targetValid.value ? {
        game_id: ruleForm.game_id,
        region_id: ruleForm.region_id || undefined,
        server_group_id: ruleForm.server_group_id || undefined
      } : {}),
      refresh
    })
    if (seq !== recipientsSeq) return
    scopedRecipients.value = res.recipients || []
    localFeishuConfigured.value = Boolean(res.feishu_app_configured)
    if (refresh) ElMessage.success('已刷新飞书可用范围状态')
  } catch (err) {
    if (seq === recipientsSeq) ElMessage.error(extractErrorMessage(err, '加载通知人列表失败'))
  } finally {
    if (seq === recipientsSeq) recipientsLoading.value = false
  }
}

let mobileCheckSeq = 0
async function checkMobiles(refresh = false) {
  if (!canEditExtraMobiles.value) return
  const list = ruleForm.notify_extra_mobiles.map(m => m.trim()).filter(Boolean)
  if (!list.length) {
    mobileChecks.value = []
    return
  }
  const seq = ++mobileCheckSeq
  mobileChecking.value = true
  try {
    const res = await mcpMonitorApi.checkExtraMobiles(list, refresh)
    if (seq !== mobileCheckSeq) return
    mobileChecks.value = res.results || []
    localFeishuConfigured.value = Boolean(res.feishu_app_configured)
    if (refresh) ElMessage.success('已刷新手机号飞书状态')
  } catch (err) {
    if (seq === mobileCheckSeq) ElMessage.error(extractErrorMessage(err, '检测手机号飞书状态失败'))
  } finally {
    if (seq === mobileCheckSeq) mobileChecking.value = false
  }
}

watch(
  () => [visible.value, ruleForm.game_id, ruleForm.region_id, ruleForm.server_group_id, targetValid.value] as const,
  ([isOpen]) => {
    if (isOpen && isSSO.value) void loadRecipients(false)
  }
)

watch(
  () => [...ruleForm.notify_extra_mobiles],
  () => {
    if (visible.value && canEditExtraMobiles.value) void checkMobiles(false)
  }
)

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
const ruleServerGroups = computed(() => groupServers(ruleServers.value, ruleRegions.value, ruleGroups.value, ruleForm.env === 'all'))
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
  if (!visible.value || !targetValid.value) return null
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
  props.templates.find(t => t.code === ruleForm.template_code) ?? null
)

function applyTemplateDefaults(code: string) {
  const tpl = props.templates.find(t => t.code === code)
  if (!tpl) return
  ruleForm.comparator = tpl.default_comparator as MonitorRuleDraft['comparator']
  ruleForm.threshold = tpl.default_threshold
  ruleForm.interval_seconds = tpl.default_interval_seconds
  const nextCfg: Record<string, unknown> = {}
  for (const p of tpl.params) nextCfg[p.name] = p.default
  ruleForm.config = nextCfg
  previewResult.value = null
}

function openCreate(ctx: GlobalContextState) {
  originalRule.value = null
  previewResult.value = null
  ruleForm.name = ''
  ruleForm.description = ''
  ruleForm.game_id = ctx.gameId ?? (props.games[0]?.id || 0)
  ruleForm.env = ctx.env
  const { regionIds, serverGroupIds } = ctx
  const group = serverGroupIds.length === 1 ? props.serverGroups.find(g => g.id === serverGroupIds[0]) : undefined
  needsTarget.value = serverGroupIds.length > 1 || (!group && (regionIds.length > 1 || serverGroupIds.length > 0))
  ruleForm.region_id = group?.region_id ?? (regionIds.length === 1 ? regionIds[0] : 0)
  ruleForm.server_group_id = group?.id ?? 0
  ruleForm.channel_app_ids = targetValid.value ? [...ctx.channelAppIds] : []
  ruleForm.server_ids = targetValid.value ? [...ctx.serverIds] : []
  ruleForm.muted_until = null
  ruleForm.rule_type = 'template'
  ruleForm.template_code = 'burst_registration'
  ruleForm.custom_sql = ''
  ruleForm.severity = 'warning'
  ruleForm.consecutive_hits = 1
  ruleForm.cooldown_minutes = 30
  ruleForm.notify_on_recover = true
  ruleForm.notify_sso_user_ids = isSSO.value && currentUser.value?.sso_user_id ? [currentUser.value.sso_user_id] : []
  ruleForm.notify_extra_mobiles = []
  ruleForm.enabled = true
  mobileChecks.value = []
  localFeishuConfigured.value = props.feishuAppConfigured !== false
  applyTemplateDefaults('burst_registration')
  visible.value = true
}

function openEdit(r: MonitorRule) {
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
  ruleForm.notify_sso_user_ids = [...(r.notify_sso_user_ids || [])]
  ruleForm.notify_extra_mobiles = canEditExtraMobiles.value ? [...(r.notify_extra_mobiles || [])] : []
  ruleForm.enabled = r.enabled
  ruleForm.muted_until = r.muted_until
  mobileChecks.value = []
  localFeishuConfigured.value = props.feishuAppConfigured !== false
  visible.value = true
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
  if (canEditExtraMobiles.value && hasInvalidExtraMobile.value) {
    ElMessage.warning('请先修正或移除格式有误的系统外手机号')
    return
  }
  savingRule.value = true
  try {
    if (editingRuleId.value) {
      await mcpMonitorApi.updateRule(editingRuleId.value, { ...ruleForm })
      ElMessage.success('监控规则已更新')
    } else {
      await mcpMonitorApi.createRule({ ...ruleForm })
      ElMessage.success('监控规则已创建')
    }
    visible.value = false
    emit('saved')
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '保存规则失败'))
  } finally {
    savingRule.value = false
  }
}

defineExpose({ openCreate, openEdit })
</script>

<template>
  <el-dialog v-model="visible" :title="editingRuleId ? '编辑监控规则' : '新建监控规则'" width="min(680px, 96vw)">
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
            <el-option v-for="id in unlistedServerIds" :key="id" :value="id" :label="savedServerLabel(id, ruleRegions, ruleGroups)" />
            <el-option-group v-for="g in ruleServerGroups" :key="g.key" :label="g.label">
              <el-option v-for="s in g.servers" :key="s.server_key" :value="s.server_key" :label="serverName(s)" />
            </el-option-group>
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
      <el-form-item v-if="isSSO" label="通知人">
        <div style="width: 100%; display: flex; flex-direction: column; gap: 6px;">
          <div style="display: flex; gap: 8px; align-items: center;">
            <el-select
              v-model="ruleForm.notify_sso_user_ids"
              multiple
              filterable
              collapse-tags
              collapse-tags-tooltip
              :loading="recipientsLoading"
              placeholder="选择接收飞书应用私聊通知的同事（仅展示当前范围有权限成员）"
              style="flex: 1;"
            >
              <el-option
                v-for="id in unlistedRecipientIds"
                :key="'legacy-' + id"
                :value="id"
                :label="`SSO #${id}`"
              >
                <div style="display: flex; justify-content: space-between; align-items: center; gap: 8px;">
                  <span>SSO #{{ id }}</span>
                  <el-tag size="small" type="warning">不在当前范围或已停用</el-tag>
                </div>
              </el-option>
              <el-option
                v-for="r in scopedRecipients"
                :key="r.sso_user_id"
                :value="r.sso_user_id"
                :label="recipientOptionName(r)"
              >
                <div style="display: flex; justify-content: space-between; align-items: center; gap: 8px;">
                  <span>{{ recipientOptionName(r) }}</span>
                  <el-tag v-if="r.feishu_status !== 'ok'" size="small" type="warning">
                    {{ statusLabel(r.feishu_status) }}
                  </el-tag>
                </div>
              </el-option>
            </el-select>
            <el-button size="small" :loading="recipientsLoading" @click="loadRecipients(true)">刷新飞书状态</el-button>
          </div>
          <el-alert
            v-if="selectedWarningRecipients.length"
            type="warning"
            show-icon
            :closable="false"
            style="padding: 6px 10px;"
            :title="`以下已选通知人当前无法通过飞书收到私聊：${selectedWarningRecipients.map(r => `${r.name}（${statusLabel(r.feishu_status)}）`).join('、')}。仍可先保存规则，请联系管理员在飞书管理后台将「BI 数据后台」可用范围调整至包含对方（或等待对方首次登录）。`"
          />
          <div v-else-if="!localFeishuConfigured" class="aw-panel-sub" style="color: var(--aw-warn);">
            服务端尚未配置飞书应用凭据，配置生效前无法实际发送私聊卡片。
          </div>
        </div>
      </el-form-item>
      <el-form-item v-if="canEditExtraMobiles" label="系统外手机号">
        <div style="width: 100%; display: flex; flex-direction: column; gap: 6px;">
          <div style="display: flex; gap: 8px; align-items: center;">
            <el-select
              v-model="ruleForm.notify_extra_mobiles"
              multiple
              filterable
              allow-create
              default-first-option
              :reserve-keyword="false"
              placeholder="输入公司同事手机号回车添加（仅超管可配置）"
              style="flex: 1;"
            />
            <el-button size="small" :loading="mobileChecking" :disabled="!ruleForm.notify_extra_mobiles.length" @click="checkMobiles(true)">检测飞书状态</el-button>
          </div>
          <div v-if="mobileChecks.length" style="display: flex; flex-wrap: wrap; gap: 4px;">
            <el-tag
              v-for="c in mobileChecks"
              :key="c.mobile"
              size="small"
              :type="c.feishu_status === 'ok' ? 'success' : c.feishu_status === 'invalid' ? 'danger' : 'warning'"
              :title="c.feishu_message || '飞书应用私聊可达'"
            >
              {{ c.mobile }} · {{ statusLabel(c.feishu_status) }}
            </el-tag>
          </div>
          <el-alert
            v-if="extraMobileWarningCount > 0"
            type="warning"
            show-icon
            :closable="false"
            style="padding: 6px 10px;"
            title="部分系统外手机号当前不在飞书应用「BI 数据后台」可用范围内，仍可保存规则，飞书管理员调整范围后将自动恢复触达。"
          />
          <div class="aw-panel-sub">适用于不登录 BI 后台、仅接收飞书摘要卡片的公司同事（如制作人/负责人）。对方离职后自动停发。</div>
        </div>
      </el-form-item>
      <el-form-item v-else-if="originalRule && (originalRule.notify_extra_mobile_count || 0) > 0" label="系统外手机号">
        <div class="aw-panel-sub">此规则另含 {{ originalRule.notify_extra_mobile_count }} 个系统外手机号通知，仅超级管理员可查看或修改（保存其他修改不会清除）。</div>
      </el-form-item>
      <el-form-item label="其他选项">
        <el-checkbox v-model="ruleForm.notify_on_recover">恢复后自动发送恢复绿卡</el-checkbox>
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
      <el-button @click="visible = false">取消</el-button>
      <el-button type="primary" :disabled="!ruleScopeReady" :loading="savingRule" @click="saveRule">保存规则</el-button>
    </template>
  </el-dialog>
</template>
