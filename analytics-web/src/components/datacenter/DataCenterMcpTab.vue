<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { can, currentUser, formatLookbackDays, roleLabels } from '../../auth/authStore'
import { extractErrorMessage } from '../../api/client'
import { mcpMonitorApi } from '../../api/mcpMonitorClient'
import type { GameOption } from '../../types/analytics'
import type { McpApiKey, McpAuditLog, McpRole, PersonalMcpPayload } from '../../types/mcpMonitor'
import {
  buildExamplePrompts,
  buildMcpCapabilities,
  buildMcpEndpoint,
  buildMcpSnippets,
  type McpCapabilityTab,
  type McpPromptCategory
} from '../../utils/mcpSnippets'

interface PersonalMcpState {
  busy: boolean
  notice: string
  key: PersonalMcpPayload['key'] | null
  rawKey: string
  sqlEnabled: boolean
}

const props = defineProps<{
  activeTab: 'mine' | 'mcp'
  isSso: boolean
  games: GameOption[]
  gameNameMap: Record<number, string>
  selectedGameName: string
  personalScope: string
  mine: PersonalMcpState
  myAudits: McpAuditLog[]
  myAuditsLoading: boolean
  myAuditsError: string
  mcpLoading: boolean
  mcpKeys: McpApiKey[]
  mcpTableNotReady: string
  newlyCreatedKey: string
  accessRevision: number
  copyText: (text: string, label?: string) => Promise<void>
  fmtTime: (raw: string | null | undefined) => string
}>()

const emit = defineEmits<{
  (e: 'reset-personal-key'): void
  (e: 'hide-key'): void
  (e: 'created-key', rawKey: string, revision: number): void
  (e: 'reload-mcp'): void
  (e: 'reload-my-audit'): void
}>()

const promptCategory = ref<McpPromptCategory>('query')
const capabilityTab = ref<McpCapabilityTab>('query')
const createKeyVisible = ref(false)
const creatingKey = ref(false)
const snippetClient = ref<'opencode' | 'claude-code' | 'codex' | 'generic'>('opencode')
const keyForm = reactive({
  name: '',
  role: 'monitor_admin' as McpRole,
  allowed_game_ids: [] as number[],
  allow_semantic_sql: true,
  rate_limit_per_min: 60
})

const hasMonitorManage = computed(() => can('monitor.manage'))
const hasMonitorRead = computed(() => can('monitor.read'))
const hasIngestView = computed(() => can('monitor.manage') || can('users.manage'))
const monitorPromptTab = computed<McpPromptCategory | null>(() =>
  hasMonitorManage.value ? 'monitor' : hasMonitorRead.value ? 'monitor-read' : null
)

watch(monitorPromptTab, next => {
  if (promptCategory.value !== 'query' && promptCategory.value !== next) {
    promptCategory.value = 'query'
  }
})

const mcpEndpoint = buildMcpEndpoint(window.location.origin)
// 只缓存占位模板，明文配置按需生成，切走时不在 computed 缓存中保留副本。
const mcpSnippets = buildMcpSnippets(mcpEndpoint, '')
const activeSnippet = computed(() => mcpSnippets.find(s => s.id === snippetClient.value) ?? mcpSnippets[0])
const promptGameName = computed(() => props.selectedGameName || props.games[0]?.name)
const activeExamplePrompts = computed(() => buildExamplePrompts(promptCategory.value, promptGameName.value))

const allCapabilities = computed(() => buildMcpCapabilities({
  canMonitorManage: hasMonitorManage.value,
  canViewIngest: hasIngestView.value,
  semanticSqlEnabled: props.isSso ? props.mine.sqlEnabled : true
}))

const capabilityCounts = computed(() => {
  const count = (tab: McpCapabilityTab) => {
    const items = allCapabilities.value.filter(c => c.tab === tab)
    return { enabled: items.filter(c => c.enabled).length, total: items.length }
  }
  return {
    query: count('query'),
    monitor: count('monitor'),
    extras: count('extras')
  }
})

const visibleCapabilities = computed(() =>
  allCapabilities.value.filter(c => c.tab === capabilityTab.value)
)

const capabilityBadges = computed(() => [
  { label: '标准数据查询', enabled: true },
  { label: '只读语义 SQL', enabled: props.mine.sqlEnabled },
  { label: '监控查看', enabled: hasMonitorRead.value },
  { label: '监控创建 / 回测 / 推送', enabled: hasMonitorManage.value, hint: '需「查询+监控」' },
  { label: '采集链路诊断', enabled: hasIngestView.value, hint: '需「查询+监控」' }
])

function rawKey() { return props.isSso ? props.mine.rawKey : props.newlyCreatedKey }
function currentSnippet() {
  if (!rawKey()) return activeSnippet.value
  return buildMcpSnippets(mcpEndpoint, rawKey()).find(s => s.id === snippetClient.value) ?? activeSnippet.value
}
function snippetContent() { return currentSnippet().content }
function secondarySnippet() { return currentSnippet().secondary }

function formatGameScope(ids: number[] | undefined): { text: string; full: string } {
  if (!ids || !ids.length) return { text: '全部游戏', full: '允许访问全部游戏' }
  const names = ids.map(id => props.gameNameMap[id] || `游戏#${id}`)
  if (names.length <= 2) return { text: names.join('、'), full: names.join('、') }
  return { text: `${names.slice(0, 2).join('、')} 等 ${names.length} 款`, full: names.join('、') }
}

function formatShortTime(raw: string | null | undefined): string {
  if (!raw) return '—'
  const d = new Date(raw)
  if (Number.isNaN(d.getTime())) return raw
  const mm = String(d.getMonth() + 1).padStart(2, '0')
  const dd = String(d.getDate()).padStart(2, '0')
  const hh = String(d.getHours()).padStart(2, '0')
  const mi = String(d.getMinutes()).padStart(2, '0')
  const ss = String(d.getSeconds()).padStart(2, '0')
  return `${mm}-${dd} ${hh}:${mi}:${ss}`
}

async function createMcpKey() {
  if (props.isSso) return
  const revision = props.accessRevision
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
    emit('created-key', res.raw_key, revision)
    createKeyVisible.value = false
    keyForm.name = ''
    ElMessage.success('MCP API Key 已生成，请立即复制保存（仅展示这一次）')
    emit('reload-mcp')
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '生成 MCP API Key 失败'))
  } finally {
    creatingKey.value = false
  }
}

async function toggleKeyEnabled(k: McpApiKey, enabled: boolean) {
  if (props.isSso) return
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
    emit('reload-mcp')
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '更新 Key 失败'))
  }
}

async function deleteMcpKey(k: McpApiKey) {
  if (props.isSso) return
  try {
    await ElMessageBox.confirm(`确认吊销并删除 MCP Key「${k.name}」？`, '删除确认', { type: 'warning' })
    await mcpMonitorApi.deleteKey(k.id)
    ElMessage.success('已吊销删除')
    emit('reload-mcp')
  } catch (err) {
    if (err !== 'cancel') ElMessage.error(extractErrorMessage(err, '删除 Key 失败'))
  }
}
</script>

<template>
  <el-alert v-if="activeTab === 'mcp' && mcpTableNotReady" type="warning" show-icon :closable="false" :title="mcpTableNotReady" />

  <!-- SSO 个人接入和 HMAC 手动接入共用客户端模板。 -->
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
            <el-button size="small" plain type="danger" @click="emit('reset-personal-key')">重置 Key</el-button>
            <span v-if="!mine.rawKey" class="aw-panel-sub">明文不再显示。请在本地替换模板中的占位符；如已遗失，请重置。</span>
          </template>
          <span v-else class="aw-panel-sub">旧 Key 已失效，无法自行重置。请联系管理员重新开放领取。</span>
        </div>
        <div v-else class="aw-panel-sub">请点击右上角「刷新」重新确认 Key 状态。</div>
      </div>
      <div v-if="rawKey()" class="aw-panel-body" style="padding: 10px 14px; border-top: 0;">
        <div style="border: 1px solid #86efac; background: #f0fdf4; border-radius: 8px; padding: 10px 12px; display: flex; align-items: center; justify-content: space-between; gap: 10px; flex-wrap: wrap;">
          <div style="font-size: 12.5px; color: #166534;">
            <strong>请立即保存新 Key。离开或切换页面后不再显示。请勿将 Key 或下方配置发给 AI。</strong>
            <span class="aw-mono" style="margin-left: 4px; word-break: break-all;">{{ rawKey() }}</span>
          </div>
          <div class="aw-toolbar">
            <el-button size="small" type="success" @click="copyText(rawKey(), 'API Key 已复制')">复制 Key</el-button>
            <el-button size="small" link @click="emit('hide-key')">隐藏</el-button>
          </div>
        </div>
      </div>
      <div v-if="isSso && mine.key?.enabled" class="aw-mcp-cap-strip">
        <div class="aw-mcp-cap-list">
          <span
            v-for="cap in capabilityBadges"
            :key="cap.label"
            class="aw-mcp-cap-pill"
            :class="cap.enabled ? 'is-on' : 'is-off'"
          >
            {{ cap.label }}<template v-if="!cap.enabled && cap.hint">（{{ cap.hint }}）</template>
          </span>
        </div>
        <span class="aw-panel-sub" style="margin-top: 0;">权限与游戏/大区/服组范围随账号实时同步，变更后无需重置 Key</span>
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
        <div class="aw-panel-body" style="flex: 1; display: flex; flex-direction: column; gap: 8px;">
          <pre class="aw-mono" style="margin: 0; padding: 10px 12px; background: #0f172a; color: #e2e8f0; border-radius: 8px; font-size: 12px; overflow: auto; line-height: 1.55; flex: 1; max-height: 290px;">{{ snippetContent() }}</pre>
          <div v-if="secondarySnippet()" style="display: flex; flex-direction: column; gap: 6px;">
            <div style="display: flex; align-items: center; justify-content: space-between; gap: 8px; flex-wrap: wrap;">
              <span class="aw-panel-sub">{{ secondarySnippet()!.label }}（{{ secondarySnippet()!.filenameHint }}）</span>
              <el-button size="small" plain @click="copyText(secondarySnippet()!.content, `已复制 ${secondarySnippet()!.filenameHint}`)">复制（{{ secondarySnippet()!.filenameHint }}）</el-button>
            </div>
            <pre class="aw-mono" style="margin: 0; padding: 8px 12px; background: #0f172a; color: #e2e8f0; border-radius: 8px; font-size: 12px; overflow: auto; line-height: 1.5; max-height: 165px;">{{ secondarySnippet()!.content }}</pre>
          </div>
          <div v-if="isSso" class="aw-mcp-steps">
            <span><span class="aw-mcp-step-num">1</span>复制配置并填入个人 Key</span>
            <span><span class="aw-mcp-step-num">2</span>重启或刷新你的 AI 客户端</span>
            <span><span class="aw-mcp-step-num">3</span>发送右侧指令，下方调用记录立即验证联通</span>
          </div>
        </div>
      </section>

      <section class="aw-panel aw-panel--compact" style="display: flex; flex-direction: column;">
        <div class="aw-panel-head" style="flex-wrap: wrap;">
          <div>
            <div class="aw-panel-title">示例自然语言指令</div>
            <div class="aw-panel-sub">已联动当前游戏{{ promptGameName ? `「${promptGameName}」` : '' }}，点击右侧复制发给你的 Agent</div>
          </div>
          <div class="aw-tabs">
            <button type="button" class="aw-tab-btn" :class="{ 'is-active': promptCategory === 'query' }" @click="promptCategory = 'query'">数据查询</button>
            <button
              v-if="monitorPromptTab"
              type="button"
              class="aw-tab-btn"
              :class="{ 'is-active': promptCategory === monitorPromptTab }"
              @click="promptCategory = monitorPromptTab"
            >
              {{ monitorPromptTab === 'monitor' ? '监控与推送' : '监控查看' }}
            </button>
          </div>
        </div>
        <div class="aw-panel-body" style="display: flex; flex-direction: column; gap: 7px; flex: 1; overflow: auto;">
          <div
            v-for="(prompt, idx) in activeExamplePrompts"
            :key="`${promptCategory}-${idx}`"
            style="display: flex; align-items: flex-start; justify-content: space-between; gap: 10px; padding: 8px 10px; background: var(--aw-surface-muted); border-radius: 7px; border: 1px solid var(--aw-line); font-size: 12px; color: var(--aw-ink-2); line-height: 1.5;"
          >
            <span>{{ idx + 1 }}. {{ prompt }}</span>
            <el-button link type="primary" size="small" style="flex-shrink: 0; margin-top: 1px;" @click="copyText(prompt, '示例指令已复制')">复制</el-button>
          </div>
        </div>
      </section>
    </div>

    <div v-if="isSso && mine.key?.enabled" class="aw-mcp-workbench">
      <section class="aw-panel aw-panel--compact">
        <div class="aw-panel-head" style="flex-wrap: wrap;">
          <div>
            <div class="aw-panel-title">已开通的 MCP 能力目录</div>
            <div class="aw-panel-sub">AI 客户端连接后自动发现下列工具、快捷 Prompt 与口径资源</div>
          </div>
          <div class="aw-tabs">
            <button type="button" class="aw-tab-btn" :class="{ 'is-active': capabilityTab === 'query' }" @click="capabilityTab = 'query'">
              数据查询（{{ capabilityCounts.query.enabled }}/{{ capabilityCounts.query.total }}）
            </button>
            <button type="button" class="aw-tab-btn" :class="{ 'is-active': capabilityTab === 'monitor' }" @click="capabilityTab = 'monitor'">
              监控与诊断（{{ capabilityCounts.monitor.enabled }}/{{ capabilityCounts.monitor.total }}）
            </button>
            <button type="button" class="aw-tab-btn" :class="{ 'is-active': capabilityTab === 'extras' }" @click="capabilityTab = 'extras'">
              Prompt 与资源（{{ capabilityCounts.extras.enabled }}/{{ capabilityCounts.extras.total }}）
            </button>
          </div>
        </div>
        <div class="aw-mcp-tool-list">
          <div
            v-for="item in visibleCapabilities"
            :key="item.name"
            class="aw-mcp-tool-row"
            :class="{ 'is-locked': !item.enabled }"
          >
            <span class="aw-mcp-tool-name" :title="item.name">{{ item.name }}</span>
            <el-tag
              size="small"
              :type="item.enabled ? (item.accessLabel.includes('写入') || item.accessLabel.includes('删除') ? 'warning' : 'success') : 'info'"
              :effect="item.enabled ? 'light' : 'plain'"
            >
              {{ item.enabled ? item.accessLabel : '未开通' }}
            </el-tag>
            <span class="aw-mcp-tool-desc">
              {{ item.summary }}
              <span v-if="!item.enabled && item.lockedReason" style="color: var(--aw-ink-3);">（{{ item.lockedReason }}）</span>
            </span>
          </div>
        </div>
      </section>

      <section class="aw-panel aw-panel--compact">
        <div class="aw-panel-head" style="flex-wrap: wrap;">
          <div>
            <div class="aw-panel-title">我的最近调用记录（{{ myAudits.length }}）</div>
            <div class="aw-panel-sub">仅展示当前账号最近 20 条 MCP 工具调用，便于快速排查连通性与权限拦截</div>
          </div>
          <el-button size="small" plain :loading="myAuditsLoading" @click="emit('reload-my-audit')">刷新记录</el-button>
        </div>
        <el-alert v-if="myAuditsError" type="warning" show-icon :closable="false" style="margin: 8px 14px 0; flex-shrink: 0;" :title="myAuditsError" />
        <div class="aw-panel-body aw-table-fill">
          <el-table :data="myAudits" v-loading="myAuditsLoading" size="small" stripe height="100%" style="width: 100%;">
            <el-table-column label="时间" width="122">
              <template #default="{ row }"><span class="aw-num" :title="fmtTime(row.created_at)">{{ formatShortTime(row.created_at) }}</span></template>
            </el-table-column>
            <el-table-column label="工具" min-width="150" show-overflow-tooltip>
              <template #default="{ row }"><span class="aw-mono">{{ row.tool_name }}</span></template>
            </el-table-column>
            <el-table-column label="游戏" width="90" show-overflow-tooltip>
              <template #default="{ row }">{{ row.game_id ? (gameNameMap[row.game_id] || `#${row.game_id}`) : '—' }}</template>
            </el-table-column>
            <el-table-column label="状态" width="84">
              <template #default="{ row }">
                <el-tag size="small" :type="row.status === 'ok' ? 'success' : row.status === 'denied' || row.status === 'rate_limited' ? 'warning' : 'danger'">
                  {{ row.status }}
                </el-tag>
              </template>
            </el-table-column>
            <el-table-column label="耗时" width="66" align="right">
              <template #default="{ row }"><span class="aw-num">{{ row.duration_ms }}ms</span></template>
            </el-table-column>
            <el-table-column label="摘要 / 报错" min-width="150" show-overflow-tooltip>
              <template #default="{ row }">
                <span :style="row.error_msg ? 'color: var(--aw-danger);' : ''">{{ row.error_msg || row.args_summary || '—' }}</span>
              </template>
            </el-table-column>
            <template #empty>
              <div class="aw-empty">
                <div class="aw-empty-title">暂无个人调用记录</div>
                <div class="aw-empty-desc">在上方客户端配好个人 Key 后，发一条示例指令并点击「刷新记录」，即可在这里确认是否联通。</div>
              </div>
            </template>
          </el-table>
        </div>
      </section>
    </div>
  </template>

  <template v-if="!isSso && activeTab === 'mcp' && can('mcp.manage')">
    <section class="aw-panel aw-panel--compact aw-panel-fill" style="min-height: 168px;">
      <div class="aw-panel-head">
        <div>
          <div class="aw-panel-title">API Key 管理（{{ mcpKeys.length }}）</div>
          <div class="aw-panel-sub">建监控规则需要选择「监控管理员」角色；仅查数分析建议用「只读查询」。</div>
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
              <el-switch :model-value="row.enabled" size="small" style="margin-right: 8px;" @change="(v: any) => toggleKeyEnabled(row, Boolean(v))" />
              <el-button link type="danger" size="small" @click="deleteMcpKey(row)">吊销</el-button>
            </template>
          </el-table-column>
          <template #empty>
            <div class="aw-empty">
              <div class="aw-empty-title">暂无 MCP API Key</div>
              <div class="aw-empty-desc">点击上方「生成 MCP API Key」创建访问令牌，填入 OpenCode / Claude Code / Codex 即可开始查数或配置监控。</div>
              <el-button type="primary" size="small" @click="createKeyVisible = true">生成第一个 Key</el-button>
            </div>
          </template>
        </el-table>
      </div>
    </section>
  </template>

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
</template>
