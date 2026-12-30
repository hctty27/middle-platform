<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { currentUser } from '../../auth/authStore'
import { canTargetScope } from '../../auth/dataScopes'
import { analyticsApi, extractErrorMessage } from '../../api/client'
import { mcpMonitorApi } from '../../api/mcpMonitorClient'
import {
  channelOptions, clearedRuleFilters, groupOptions, groupServers, regionLabel, regionOptions,
  savedServerLabel, serverName, serverOptions, serverScopeNote
} from '../../utils/filters'
import type { ChannelAppOption, GlobalContextState, ScopeOptions, ServerOption } from '../../types/analytics'
import type {
  MonitorPreviewResult,
  MonitorRule,
  MonitorRuleDraft,
  MonitorTemplateInfo,
  NotifyChannel
} from '../../types/mcpMonitor'

const props = defineProps<ScopeOptions & {
  templates: MonitorTemplateInfo[]
  channels: NotifyChannel[]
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
  notify_sso_user_id: 0,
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
  ruleForm.notify_channel_ids = props.channels.filter(c => c.enabled).slice(0, 1).map(c => c.id)
  ruleForm.notify_sso_user_id = 0
  ruleForm.enabled = true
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
  ruleForm.notify_channel_ids = [...(r.notify_channel_ids || [])]
  ruleForm.notify_sso_user_id = r.notify_sso_user_id || 0
  ruleForm.enabled = r.enabled
  ruleForm.muted_until = r.muted_until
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
      <el-form-item label="通知渠道">
        <el-select v-model="ruleForm.notify_channel_ids" multiple placeholder="选择已配置的通知渠道（应用私聊 / 飞书群）" style="width: 100%;">
          <el-option
            v-for="c in channels"
            :key="c.id"
            :value="c.id"
            :label="c.channel_type ? `${c.name} [${c.channel_type === 'feishu_app' ? '应用私聊' : '飞书群'}]` : c.name"
            :disabled="!c.enabled && !ruleForm.notify_channel_ids.includes(c.id)"
          />
        </el-select>
      </el-form-item>
      <el-form-item v-if="currentUser?.sso_user_id" label="本人私聊">
        <el-checkbox
          :model-value="ruleForm.notify_sso_user_id === currentUser.sso_user_id"
          @change="(v: any) => ruleForm.notify_sso_user_id = v ? currentUser!.sso_user_id : (ruleForm.notify_sso_user_id === currentUser!.sso_user_id ? 0 : ruleForm.notify_sso_user_id)"
        >
          同时通过飞书应用私聊通知我本人
        </el-checkbox>
        <div v-if="(ruleForm.notify_sso_user_id || 0) > 0 && ruleForm.notify_sso_user_id !== currentUser.sso_user_id" class="aw-panel-sub">
          当前规则还设置了私聊通知 SSO #{{ ruleForm.notify_sso_user_id }}
          <el-button link type="danger" size="small" style="margin-left: 6px;" @click="ruleForm.notify_sso_user_id = 0">清除</el-button>
        </div>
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
