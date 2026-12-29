<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import {
  containsMcpKey,
  getAiStatus,
  streamAiChat,
  type AiChartSpec,
  type AiChatTurn,
  type AiStatusPayload,
  type AiToolEvidence
} from '../api/aiClient'
import { workspaceApi, type AiSessionMeta } from '../api/workspaceClient'
import type { GlobalContextState } from '../types/analytics'
import { datedFilter } from '../utils/filters'
import { buildAiChartOption } from '../utils/chart'
import { saveBlob } from '../utils/format'
import AnalyticsChart from '../components/AnalyticsChart.vue'
import AiEvidenceCard from '../components/ai/AiEvidenceCard.vue'
import AiMessageMarkdown from '../components/ai/AiMessageMarkdown.vue'

interface UiStep { label: string; done: boolean }

interface UiMessage {
  id: string
  role: 'user' | 'assistant'
  content: string
  steps: UiStep[]
  evidences: AiToolEvidence[]
  charts: AiChartSpec[]
  error?: string
  streaming?: boolean
  durationMs?: number
}

const props = defineProps<{
  ctx: GlobalContextState
  gameName: string
  authenticated: boolean
  visible: boolean
  prefillPrompt?: string
}>()

const emit = defineEmits<{
  (e: 'open-reference', tab: 'realtime' | 'overview' | 'retention' | 'ltv' | 'revenue' | 'behavior'): void
  (e: 'consume-prefill'): void
}>()

const status = ref<AiStatusPayload | null>(null)
const statusLoading = ref(false)
const draftPrompt = ref('')
const messages = ref<UiMessage[]>([])
const sending = ref(false)
const scrollRef = ref<HTMLDivElement | null>(null)

const showHistory = ref(true)
const sessions = ref<AiSessionMeta[]>([])
const currentSessionId = ref('')
const sessionTitle = ref('')
const historyError = ref('')
const opening = ref(false)
const saving = ref(false)
const deletingId = ref('')
const saveError = ref('')
const sessionMode = ref<AiStatusPayload['workspace_mode']>()
let sessionContext: Record<string, unknown> = {}

// 游戏切换使列表和对话同时失效；会话切换只取消详情、保存、钉选和生成。
let gameCtrl = new AbortController()
let listCtrl: AbortController | undefined
let sessionCtrl = new AbortController()
let streamCtrl: AbortController | undefined
let msgSeq = 0

const aiEnabled = computed(() => Boolean(status.value?.enabled))
const deletingCurrent = computed(() => !!deletingId.value && deletingId.value === currentSessionId.value)
const workspaceMode = computed(() => status.value?.workspace_mode ?? 'disabled')
const workspaceReady = computed(() => workspaceMode.value !== 'disabled'
  && (!sessionMode.value || sessionMode.value === workspaceMode.value))

const templates = [
  { title: '异常波动归因', desc: '对比核心大盘与渠道，定位充值或新增骤降来源', prompt: '帮我对比当前周期和上一周期的充值与新增注册变化，拆解渠道贡献差异并给出可能原因。' },
  { title: '新用户首日质量', desc: '核对新户付费率、ARPU、ARPPU 及 10m/30m 留存', prompt: '分析当前周期新用户的付费率、ARPU、ARPPU 以及 10 分钟和 30 分钟留存情况，指出转化瓶颈。' },
  { title: '分层留存与复购', desc: '对比 0 元至 1000+ 各档位玩家的留存差异', prompt: '按 D0 付费区间对比各档位用户的 D1/D3/D7 留存率，并画一张对比柱状图。' },
  { title: '商品/礼包排行', desc: '统计热门商品销量、营收占比与人均次数', prompt: '列出当前周期充值金额 Top 10 的商品/礼包，分析占比结构并用图表展示。' }
]

function newSessionId(): string {
  return `s_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 8)}`
}

async function scrollToBottom() {
  await nextTick()
  if (scrollRef.value) scrollRef.value.scrollTop = scrollRef.value.scrollHeight
}

async function refreshStatus() {
  if (!props.authenticated || !props.ctx.gameId || statusLoading.value) return
  const { signal } = gameCtrl
  statusLoading.value = true
  try {
    const result = await getAiStatus(signal)
    if (signal.aborted) return
    status.value = result
    void loadSessions()
  } catch (err) {
    if (signal.aborted) return
    status.value = null
    listCtrl?.abort()
    sessions.value = []
    historyError.value = err instanceof Error ? err.message : '检测状态失败'
  } finally {
    if (!signal.aborted) statusLoading.value = false
  }
}

async function loadSessions() {
  listCtrl?.abort()
  historyError.value = ''
  const gameId = props.ctx.gameId
  if (!gameId || workspaceMode.value === 'disabled') {
    sessions.value = []
    return
  }
  listCtrl = new AbortController()
  const { signal } = listCtrl
  try {
    const res = await workspaceApi.listSessions(gameId, signal)
    if (!signal.aborted) sessions.value = (res.items ?? []).filter(s => s.game_id === gameId)
  } catch (err) {
    if (signal.aborted) return
    historyError.value = err instanceof Error ? err.message : '加载历史会话失败'
    sessions.value = []
  }
}

async function openSession(meta: AiSessionMeta) {
  if (meta.game_id !== props.ctx.gameId || workspaceMode.value === 'disabled' || deletingId.value === meta.id) return
  if (meta.id === currentSessionId.value) return
  resetConversation()
  const { signal } = sessionCtrl
  opening.value = true
  currentSessionId.value = meta.id
  sessionMode.value = workspaceMode.value
  try {
    const detail = await workspaceApi.getSession(meta.id, meta.game_id, signal)
    if (signal.aborted) return
    if (detail.id !== meta.id || detail.game_id !== props.ctx.gameId || !workspaceReady.value) {
      throw new Error('会话与当前工作区不匹配')
    }
    sessionTitle.value = detail.title
    sessionContext = detail.context ?? {}
    messages.value = (detail.messages as UiMessage[]).map(m => ({
      ...m, id: `m_${++msgSeq}`, streaming: false,
      steps: m.steps ?? [], charts: m.charts ?? [], evidences: m.evidences ?? []
    }))
    void scrollToBottom()
  } catch (err) {
    if (signal.aborted) return
    resetConversation()
    ElMessage.error(err instanceof Error ? err.message : '加载历史会话失败')
  } finally {
    if (!signal.aborted) opening.value = false
  }
}

async function removeSession(meta: AiSessionMeta) {
  if (meta.game_id !== props.ctx.gameId || workspaceMode.value === 'disabled' || deletingId.value) return
  if (currentSessionId.value === meta.id && (sending.value || saving.value)) return
  const { signal } = gameCtrl
  deletingId.value = meta.id
  try {
    await workspaceApi.deleteSession(meta.id, meta.game_id, signal)
    if (signal.aborted) return
    if (currentSessionId.value === meta.id) resetConversation()
    sessions.value = sessions.value.filter(s => s.id !== meta.id)
    void loadSessions()
  } catch (err) {
    if (!signal.aborted) ElMessage.error(err instanceof Error ? err.message : '删除会话失败')
  } finally {
    if (!signal.aborted) deletingId.value = ''
  }
}

function sessionSnapshot(gameId: number) {
  return { game_id: gameId, title: sessionTitle.value, context: sessionContext, messages: messages.value }
}

function downloadSession() {
  if (!props.ctx.gameId) return
  const json = JSON.stringify(sessionSnapshot(props.ctx.gameId), null, 2)
  saveBlob(new Blob([json], { type: 'application/json' }), `${currentSessionId.value}.json`)
}

async function persistCurrentSession() {
  if (deletingCurrent.value || sending.value || saving.value || !workspaceReady.value || !props.ctx.gameId || !messages.value.length) return
  const { signal } = sessionCtrl
  saving.value = true
  try {
    const result = await workspaceApi.saveSession(currentSessionId.value, sessionSnapshot(props.ctx.gameId), signal)
    if (signal.aborted) return
    if (!result.saved || result.id !== currentSessionId.value) throw new Error('服务端未确认保存')
    saveError.value = ''
    void loadSessions()
  } catch (err) {
    if (!signal.aborted) saveError.value = err instanceof Error ? err.message : '请稍后重试'
  } finally {
    if (!signal.aborted) saving.value = false
  }
}

async function pinEvidence(msg: UiMessage, ev: AiToolEvidence) {
  const gameId = props.ctx.gameId
  if (!gameId || !ev.source_type || !workspaceReady.value) return
  const { signal } = sessionCtrl
  const scope = ev.source_type === 'semantic_sql' ? 'SQL 使用固定筛选，不随顶部筛选变化' : '标准卡随顶部筛选重跑'
  let title = ev.title
  try {
    const { value } = await ElMessageBox.prompt(`为钉选卡片命名（${scope}）`, '钉选到看板', {
      inputValue: ev.title,
      confirmButtonText: '钉选',
      cancelButtonText: '取消',
      inputValidator: v => v.trim() ? true : '标题不能为空'
    })
    title = value.trim()
  } catch {
    return
  }
  if (signal.aborted || gameId !== props.ctx.gameId || !workspaceReady.value) return
  const linkedChart = msg.charts.find(c => c.artifact_id === ev.artifact_id)
  try {
    await workspaceApi.createPinned({
      game_id: gameId,
      title,
      source_type: ev.source_type,
      tool_name: ev.tool_name,
      payload: {
        sql: ev.original_sql || ev.sql,
        params: ev.params,
        chart: linkedChart ? {
          chart_type: linkedChart.chart_type,
          title: linkedChart.title,
          x_field: linkedChart.x_field,
          y_fields: linkedChart.y_fields,
          y_labels: linkedChart.y_labels
        } : undefined
      }
    }, signal)
    if (!signal.aborted) ElMessage.success(`已钉选「${title}」到看板`)
  } catch (err) {
    if (!signal.aborted) ElMessage.error(err instanceof Error ? err.message : '钉选失败')
  }
}

function resetConversation() {
  sessionCtrl.abort()
  sessionCtrl = new AbortController()
  streamCtrl?.abort()
  streamCtrl = undefined
  opening.value = saving.value = sending.value = false
  saveError.value = draftPrompt.value = ''
  messages.value = []
  currentSessionId.value = sessionTitle.value = ''
  sessionMode.value = undefined
  sessionContext = {}
}

function stopStreaming() {
  streamCtrl?.abort()
}

async function sendMessage(textOverride?: string) {
  const text = (textOverride ?? draftPrompt.value).trim()
  if (!text) return
  if (containsMcpKey(text)) { ElMessage.warning('请勿将 MCP Key 或含密钥的配置发送给 AI'); return }
  if (!props.ctx.gameId) { ElMessage.warning('请先在顶部选择游戏'); return }
  if (!aiEnabled.value) { ElMessage.warning('AI 引擎尚未启用，请先在 analytics-service.yaml 配置模型参数'); return }
  if (deletingCurrent.value || sending.value || opening.value || saving.value || statusLoading.value) return
  if (!currentSessionId.value) {
    currentSessionId.value = newSessionId()
    sessionMode.value = workspaceMode.value
  }
  if (!sessionTitle.value) sessionTitle.value = text.slice(0, 40)
  sessionContext = datedFilter(props.ctx)

  const history: AiChatTurn[] = messages.value
    .filter(m => m.content.trim().length > 0 && !m.error)
    .slice(-10)
    .map(m => ({ role: m.role, content: m.content }))

  messages.value.push({ id: `m_${++msgSeq}`, role: 'user', content: text, steps: [], evidences: [], charts: [] })
  const assistantMsg = reactive<UiMessage>({ id: `m_${++msgSeq}`, role: 'assistant', content: '', steps: [], evidences: [], charts: [], streaming: true })
  messages.value.push(assistantMsg)
  draftPrompt.value = ''
  sending.value = true
  void scrollToBottom()

  const ctrl = new AbortController()
  streamCtrl = ctrl
  try {
    await streamAiChat({ ctx: props.ctx, history, message: text }, {
      onStatus: data => { assistantMsg.steps.push({ label: data.message, done: false }); void scrollToBottom() },
      onToolStart: data => { assistantMsg.steps.push({ label: `调用工具：${data.title}`, done: false }); void scrollToBottom() },
      onToolResult: data => {
        const last = assistantMsg.steps[assistantMsg.steps.length - 1]
        if (last) last.done = true
        assistantMsg.evidences.push(data)
        void scrollToBottom()
      },
      onChart: spec => { assistantMsg.charts.push(spec); void scrollToBottom() },
      onDelta: data => { assistantMsg.content += data.content; void scrollToBottom() },
      onDone: data => {
        if (data.max_steps) {
          assistantMsg.error = '已达到最大分析步数，回答未完成，请缩小问题范围后重试'
          return
        }
        assistantMsg.durationMs = data.duration_ms
        for (const st of assistantMsg.steps) st.done = true
      }
    }, ctrl.signal)
  } catch (err) {
    assistantMsg.error = ctrl.signal.aborted ? '已手动停止生成'
      : `回答未完成：${err instanceof Error ? err.message : 'AI 对话请求失败'}`
  } finally {
    // 新建、切换历史和切游戏均会使旧请求失效；手动停止则保留中断记录。
    if (streamCtrl === ctrl) {
      assistantMsg.streaming = false
      sending.value = false
      streamCtrl = undefined
      void scrollToBottom()
      void persistCurrentSession()
    }
  }
}

function cancelWorkspace() {
  gameCtrl.abort()
  listCtrl?.abort()
  resetConversation()
}

watch([() => props.authenticated, () => props.ctx.gameId], () => {
  cancelWorkspace()
  gameCtrl = new AbortController()
  deletingId.value = ''
  sessions.value = []
  historyError.value = ''
  status.value = null
  statusLoading.value = false
  if (props.visible) void refreshStatus()
}, { immediate: true, flush: 'sync' })

// 保留未保存的对话，但在隐藏期间切换游戏时，延迟到再次打开再加载历史。
watch(() => props.visible, visible => {
  if (visible && !status.value) void refreshStatus()
})

watch(() => props.prefillPrompt, val => {
  if (val && val.trim()) {
    draftPrompt.value = val.trim()
    emit('consume-prefill')
  }
}, { immediate: true })

onBeforeUnmount(cancelWorkspace)
</script>

<template>
  <div class="aw-ai-wrap">
    <aside v-if="showHistory" class="aw-panel aw-history">
      <div class="aw-panel-head" style="padding: 9px 10px;">
        <span style="font-size: 12.5px; font-weight: 600;">历史会话</span>
        <el-button size="small" link type="primary" @click="resetConversation">新建</el-button>
      </div>
      <div class="aw-history-list">
        <div v-if="historyError" style="padding: 10px; font-size: 12px; color: var(--aw-danger);">{{ historyError }}</div>
        <div v-else-if="statusLoading || !ctx.gameId || workspaceMode === 'disabled'" style="padding: 10px; font-size: 12px; color: var(--aw-ink-3);">
          {{ !ctx.gameId ? '请先选择游戏' : statusLoading ? '检测工作区中…' : '历史保存和钉选已禁用，切换游戏或新建对话前请先下载。' }}
        </div>
        <div v-else-if="!sessions.length" style="padding: 10px; font-size: 12px; color: var(--aw-ink-3);">
          暂无历史对话
        </div>
        <div
          v-for="s in sessions"
          :key="s.id"
          class="aw-history-item"
          :class="{ 'is-active': currentSessionId === s.id }"
          @click="openSession(s)"
        >
          <span class="aw-history-title">{{ s.title }}</span>
          <el-button size="small" link type="danger" :loading="deletingId === s.id"
            :disabled="!!deletingId || (currentSessionId === s.id && (sending || saving))" @click.stop="removeSession(s)">×</el-button>
        </div>
      </div>
    </aside>

    <div class="aw-ai-layout">
      <div class="aw-panel aw-ai-header">
        <div class="aw-toolbar" style="gap: 8px;">
          <el-button size="small" link @click="showHistory = !showHistory">{{ showHistory ? '隐藏历史' : '历史会话' }}</el-button>
          <span style="font-weight: 600; color: var(--aw-ink);">AI 分析工作台</span>
          <span style="font-size: 12px; color: var(--aw-ink-3);">
            {{ gameName || '未选游戏' }} · {{ ctx.env === 'all' ? '含测试服' : '正式服' }} · {{ ctx.dateRange[0] }} 至 {{ ctx.dateRange[1] }}
          </span>
          <span v-if="!statusLoading && ctx.gameId" class="aw-ai-pill" :class="aiEnabled ? 'is-on' : 'is-off'">
            {{ aiEnabled ? `● 已就绪 · ${status?.model}` : status ? '○ 未启用模型' : '状态检测失败' }}
          </span>
          <el-tag v-if="workspaceMode === 'shared'" size="small" title="持有同一管理密钥的成员可查看、修改和删除本游戏的对话和钉选">团队共享</el-tag>
          <span v-if="status && !workspaceReady" class="aw-ai-pill is-off">
            {{ workspaceMode === 'disabled' ? '工作区已禁用，仅保留本页对话' : '工作区模式已变化，请下载后新建对话' }}
          </span>
        </div>
        <div class="aw-toolbar">
          <el-button size="small" :loading="statusLoading" :disabled="!ctx.gameId" @click="refreshStatus">检测状态</el-button>
          <el-button v-if="messages.length" size="small" @click="downloadSession">下载对话</el-button>
          <el-button v-if="messages.length || opening" size="small" @click="resetConversation">新建对话</el-button>
        </div>
      </div>

      <div ref="scrollRef" class="aw-ai-stream">
        <div v-if="opening" role="status">正在加载历史会话…</div>
        <div v-else-if="!messages.length" style="display: flex; flex-direction: column; gap: 12px; max-width: 960px; width: 100%; margin: 0 auto;">
          <section v-if="status && !status.enabled" class="aw-panel">
            <div class="aw-panel-head">
              <div class="aw-panel-title">启用 AI 模型配置（OpenAI 兼容协议）</div>
              <div class="aw-panel-sub">任意 DeepSeek / 千问 / 豆包 / Claude / 内网网关均可</div>
            </div>
            <div class="aw-panel-body" style="display: flex; flex-direction: column; gap: 8px; font-size: 12.5px; color: var(--aw-ink-2);">
              <div>在 <span class="aw-mono">analytics-service.yaml</span> 或环境变量中配置以下字段并重启 <span class="aw-mono">analytics-service</span> 后即可直接对话：</div>
              <pre class="aw-mono" style="margin: 0; padding: 10px 12px; background: #f8fafc; border: 1px solid var(--aw-line); border-radius: 6px; font-size: 12px;">ai:
  enabled: true
  baseUrl: "https://your-openai-compatible-endpoint/v1"
  apiKey: "" # 建议通过环境变量 ANALYTICS_AI_API_KEY 注入
  model: "your-model-name"
  timeout: "60s"
  maxSteps: 6</pre>
            </div>
          </section>

          <section class="aw-panel">
            <div class="aw-panel-head">
              <div class="aw-panel-title">常用分析场景</div>
              <div class="aw-panel-sub">标准 API 与只读 SQL 双层路由，证据表可导出 CSV{{ workspaceReady ? ' 或钉选到看板' : '' }}</div>
            </div>
            <div class="aw-panel-body">
              <div class="aw-prompt-grid">
                <button v-for="item in templates" :key="item.title" type="button" class="aw-prompt-card" @click="draftPrompt = item.prompt">
                  <div class="aw-prompt-title">{{ item.title }}</div>
                  <div class="aw-prompt-desc">{{ item.desc }}</div>
                </button>
              </div>
            </div>
          </section>
        </div>

        <div v-else style="display: flex; flex-direction: column; gap: 14px; max-width: 1020px; width: 100%; margin: 0 auto;">
          <div v-for="msg in messages" :key="msg.id" class="aw-msg" :class="`is-${msg.role}`">
            <div v-if="msg.role === 'user'" class="aw-msg-user">{{ msg.content }}</div>
            <div v-else class="aw-msg-assistant">
              <div v-if="msg.steps.length" class="aw-steps">
                <div v-for="(st, idx) in msg.steps" :key="idx" class="aw-step-item">
                  <span :style="{ color: st.done ? 'var(--aw-verify)' : 'var(--aw-accent)' }">{{ st.done ? '✓' : '…' }}</span>
                  <span>{{ st.label }}</span>
                </div>
              </div>
              <div v-if="msg.charts.length" style="display: flex; flex-direction: column; gap: 10px;">
                <div v-for="(ch, ci) in msg.charts" :key="ci" class="aw-panel">
                  <div class="aw-panel-head">
                    <div class="aw-panel-title">{{ ch.title }}</div>
                    <div class="aw-panel-sub">数据源：{{ ch.artifact_id }}</div>
                  </div>
                  <div class="aw-panel-body">
                    <AnalyticsChart :option="buildAiChartOption(ch)" height="240px" :empty="!ch.rows.length" />
                  </div>
                </div>
              </div>
              <AiMessageMarkdown v-if="msg.content" :content="msg.content" />
              <div v-if="msg.error" style="padding: 8px 10px; border-radius: 6px; font-size: 12.5px; color: var(--aw-danger); background: var(--aw-danger-soft); border: 1px solid #fecaca;">
                {{ msg.error }}
              </div>
              <div v-if="msg.evidences.length" style="display: flex; flex-direction: column; gap: 8px;">
                <AiEvidenceCard
                  v-for="(ev, ei) in msg.evidences"
                  :key="ei"
                  :evidence="ev"
                  :allow-pin="workspaceReady"
                  @pin="pinEvidence(msg, $event)"
                />
              </div>
              <div v-if="msg.streaming" role="status" style="font-size: 12px; color: var(--aw-accent);">生成中…</div>
              <div v-if="msg.durationMs !== undefined && !msg.streaming && !msg.error" style="font-size: 11px; color: var(--aw-ink-3);">
                总耗时 {{ (msg.durationMs / 1000).toFixed(2) }}s
              </div>
            </div>
          </div>
        </div>
      </div>

      <div class="aw-panel aw-ai-composer">
        <div v-if="saveError" class="aw-toolbar" role="alert" style="color: var(--aw-danger); font-size: 12px;">
          <span>会话未保存：{{ saveError }}。离开前请下载备份。</span>
          <el-button size="small" link type="primary" :disabled="!workspaceReady || sending || deletingCurrent" :loading="saving" @click="persistCurrentSession">重试保存</el-button>
          <el-button size="small" link type="primary" @click="downloadSession">下载对话</el-button>
        </div>
        <el-input v-model="draftPrompt" :disabled="opening" type="textarea" :rows="2" resize="none" placeholder="输入想探索的运营问题（Ctrl+Enter 发送）" @keydown.ctrl.enter.prevent="sendMessage()" />
        <div style="display: flex; align-items: center; justify-content: space-between; gap: 8px; flex-wrap: wrap;">
          <div class="aw-toolbar">
            <span style="font-size: 12px; color: var(--aw-ink-3);">参考坐标：</span>
            <el-button size="small" link @click="emit('open-reference', 'realtime')">实时</el-button>
            <el-button size="small" link @click="emit('open-reference', 'overview')">大盘</el-button>
            <el-button size="small" link @click="emit('open-reference', 'retention')">留存</el-button>
            <el-button size="small" link @click="emit('open-reference', 'revenue')">营收/商品</el-button>
          </div>
          <div class="aw-toolbar">
            <el-button v-if="sending" size="small" type="danger" plain @click="stopStreaming">停止生成</el-button>
            <el-button v-else size="small" type="primary" :loading="saving" :disabled="!aiEnabled || statusLoading || opening || deletingCurrent || !draftPrompt.trim()" @click="sendMessage()">{{ saving ? '保存中' : '发送提问' }}</el-button>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.aw-ai-wrap { display: flex; gap: 10px; height: 100%; min-height: 0; }
.aw-history { width: 204px; flex-shrink: 0; display: flex; flex-direction: column; overflow: hidden; }
.aw-history-list { flex: 1; overflow-y: auto; padding: 6px; display: flex; flex-direction: column; gap: 2px; }
.aw-history-item { display: flex; align-items: center; justify-content: space-between; gap: 4px; padding: 6px 8px; border-radius: 5px; cursor: pointer; font-size: 12px; color: var(--aw-ink-2); }
.aw-history-item:hover { background: var(--aw-canvas); }
.aw-history-item.is-active { background: var(--aw-accent-soft); color: var(--aw-accent); font-weight: 500; }
.aw-history-title { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; flex: 1; }
.aw-ai-layout { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 10px; height: 100%; min-height: 0; }
.aw-ai-header { display: flex; align-items: center; justify-content: space-between; gap: 8px; flex-wrap: wrap; padding: 9px 14px; flex-shrink: 0; }
.aw-ai-pill { font-size: 11.5px; font-weight: 500; padding: 2px 8px; border-radius: 4px; }
.aw-ai-pill.is-on { color: var(--aw-verify); background: var(--aw-verify-soft); border: 1px solid #99f6e4; }
.aw-ai-pill.is-off { color: var(--aw-warn); background: var(--aw-warn-soft); border: 1px solid #fde68a; }
.aw-ai-stream { flex: 1; min-height: 0; overflow-y: auto; padding: 2px 0; }
.aw-ai-composer { display: flex; flex-direction: column; gap: 8px; padding: 10px 12px; flex-shrink: 0; }
.aw-msg.is-user { display: flex; justify-content: flex-end; }
.aw-msg-user { max-width: 78%; background: var(--aw-accent); color: #ffffff; padding: 9px 13px; border-radius: 8px; font-size: 13px; line-height: 1.5; white-space: pre-wrap; }
.aw-msg-assistant { background: var(--aw-surface); border: 1px solid var(--aw-line); border-radius: 8px; padding: 12px 14px; display: flex; flex-direction: column; gap: 10px; }
.aw-steps { display: flex; flex-wrap: wrap; gap: 8px 14px; padding: 6px 10px; background: var(--aw-canvas); border-radius: 6px; font-size: 12px; color: var(--aw-ink-2); }
.aw-step-item { display: inline-flex; align-items: center; gap: 5px; }
</style>
