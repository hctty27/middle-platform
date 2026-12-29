<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { getAiStatus, type WorkspaceMode } from '../api/aiClient'
import { ElMessage, ElMessageBox } from 'element-plus'
import { workspaceApi, type PinnedCard, type PinnedRunResult } from '../api/workspaceClient'
import type { GlobalContextState } from '../types/analytics'
import { can } from '../auth/authStore'
import { saveBlob } from '../utils/format'
import { buildAiChartOption } from '../utils/chart'
import AnalyticsChart from '../components/AnalyticsChart.vue'

const props = defineProps<{
  ctx: GlobalContextState
  authenticated: boolean
}>()

const emit = defineEmits<{
  (e: 'go-ai'): void
}>()

const loading = ref(false)
const initError = ref('')
const cards = ref<PinnedCard[]>([])
const runResults = ref<Record<number, PinnedRunResult>>({})
const runningMap = ref<Record<number, boolean>>({})
const errMap = ref<Record<number, string>>({})
const showSqlMap = ref<Record<number, boolean>>({})
const showTableMap = ref<Record<number, boolean>>({})

const hasCards = computed(() => cards.value.length > 0)

const workspaceMode = ref<WorkspaceMode>()
let boardCtrl: AbortController | undefined
const runs = new Map<number, AbortController>()

function cancelBoard() {
  boardCtrl?.abort()
  for (const ctrl of runs.values()) ctrl.abort()
  runs.clear()
}

async function loadCards() {
  cancelBoard()
  cards.value = []
  runResults.value = {}
  runningMap.value = {}
  errMap.value = {}
  showSqlMap.value = {}
  showTableMap.value = {}
  workspaceMode.value = undefined
  initError.value = ''
  loading.value = false
  const gameId = props.ctx.gameId
  if (!props.authenticated || !gameId) return
  boardCtrl = new AbortController()
  const { signal } = boardCtrl
  loading.value = true
  try {
    const status = await getAiStatus(signal)
    if (signal.aborted) return
    workspaceMode.value = status.workspace_mode
    if (workspaceMode.value === 'disabled') return
    const res = await workspaceApi.listPinned(gameId, signal)
    if (signal.aborted) return
    cards.value = (res.items ?? []).filter(card => card.game_id === gameId)
    void refreshAll()
  } catch (err) {
    if (!signal.aborted) initError.value = err instanceof Error ? err.message : '加载钉选看板失败'
  } finally {
    if (!signal.aborted) loading.value = false
  }
}

async function runCard(card: PinnedCard) {
  if (!cards.value.includes(card) || card.game_id !== props.ctx.gameId) return
  const id = card.id
  runs.get(id)?.abort()
  const ctrl = new AbortController()
  runs.set(id, ctrl)
  delete runResults.value[id]
  runningMap.value[id] = true
  errMap.value[id] = ''
  try {
    const res = await workspaceApi.runPinned(id, props.ctx, ctrl.signal)
    if (ctrl.signal.aborted) return
    if (res.card.id !== id || res.card.game_id !== props.ctx.gameId) throw new Error('返回结果与当前卡片不匹配')
    runResults.value[id] = res
  } catch (err) {
    if (!ctrl.signal.aborted) errMap.value[id] = err instanceof Error ? err.message : '执行卡片失败'
  } finally {
    if (!ctrl.signal.aborted) {
      runs.delete(id)
      runningMap.value[id] = false
    }
  }
}

async function refreshAll() {
  await Promise.all(cards.value.map(c => runCard(c)))
}

async function removeCard(card: PinnedCard) {
  const signal = boardCtrl?.signal
  if (!signal || signal.aborted) return
  try {
    await ElMessageBox.confirm(`确认删除钉选卡片「${card.title}」？`, '删除确认', {
      type: 'warning',
      confirmButtonText: '删除',
      cancelButtonText: '取消'
    })
  } catch {
    return
  }
  try {
    if (signal.aborted || props.ctx.gameId !== card.game_id) return
    await workspaceApi.deletePinned(card.id, card.game_id, signal)
    if (signal.aborted) return
    runs.get(card.id)?.abort()
    runs.delete(card.id)
    cards.value = cards.value.filter(c => c.id !== card.id)
    delete runResults.value[card.id]
    ElMessage.success('已删除')
  } catch (err) {
    if (!signal.aborted) ElMessage.error(err instanceof Error ? err.message : '删除失败')
  }
}

function escapeCSV(val: unknown): string {
  const raw = val === null || val === undefined ? '' : String(val)
  const safe = /^[=+\-@\t\r]/.test(raw) ? `'${raw}` : raw
  return /[",\r\n]/.test(safe) ? `"${safe.replace(/"/g, '""')}"` : safe
}

function exportCardCSV(card: PinnedCard) {
  const art = runResults.value[card.id]?.artifact
  if (!art || !art.columns?.length) return
  const lines = [
    art.columns.map(escapeCSV).join(','),
    ...(art.rows ?? []).map(r => art.columns!.map(c => escapeCSV(r[c])).join(','))
  ]
  saveBlob(new Blob(['\uFEFF' + lines.join('\r\n')], { type: 'text/csv;charset=utf-8;' }), `pinned_${card.id}_${card.tool_name}.csv`)
}

watch([() => props.authenticated, () => props.ctx.gameId], loadCards, { immediate: true })
watch(() => [props.ctx.env, props.ctx.regionIds, props.ctx.serverGroupIds, props.ctx.dateRange, props.ctx.channelAppIds, props.ctx.serverIds], () => {
  for (const card of cards.value) {
    void runCard(card)
  }
}, { deep: true })
onBeforeUnmount(cancelBoard)

defineExpose({ reload: loadCards, refreshAll })
</script>

<template>
  <div style="display: flex; flex-direction: column; gap: 12px;">
    <div class="aw-toolbar" style="justify-content: space-between;">
      <div>
        <span style="font-weight: 600; color: var(--aw-ink);">钉选看板</span>
        <el-tag v-if="workspaceMode === 'shared'" size="small" style="margin-left: 8px;" title="持有同一管理密钥的成员可查看和删除本游戏的钉选卡片">团队共享</el-tag>
        <span v-if="hasCards" style="font-size: 12px; color: var(--aw-ink-3); margin-left: 8px;">
          标准卡跟随顶部筛选，SQL 卡在原条件上叠加当前数据范围；刷新不消耗大模型 Token
        </span>
      </div>
      <div class="aw-toolbar">
        <el-button v-if="hasCards" size="small" type="primary" plain @click="refreshAll">全部刷新</el-button>
        <el-button v-if="can('ai.use')" size="small" @click="emit('go-ai')">去 AI 工作台探索</el-button>
      </div>
    </div>

    <section v-if="initError" class="aw-panel">
      <div class="aw-panel-head"><div class="aw-panel-title">加载钉选看板失败</div></div>
      <div class="aw-panel-body" role="alert">
        {{ initError }}
        <el-button size="small" link type="primary" @click="loadCards">重试</el-button>
      </div>
    </section>
    <section v-else-if="workspaceMode === 'disabled'" class="aw-panel">
      <div class="aw-panel-head"><div class="aw-panel-title">工作区已禁用</div></div>
      <div class="aw-panel-body">当前连接不可保存历史或钉选卡片。仍可在 AI 工作台对话并下载记录。</div>
    </section>
    <div v-else-if="!ctx.gameId">请先选择游戏</div>

    <section v-else-if="!loading && !hasCards" class="aw-panel" style="max-width: 720px; width: 100%; margin: 20px auto;">
      <div class="aw-panel-head"><div class="aw-panel-title">暂无钉选卡片</div></div>
      <div class="aw-panel-body" style="display: flex; flex-direction: column; gap: 10px; color: var(--aw-ink-2);">
        <template v-if="can('ai.use')">
          <div>在「AI 分析工作台」得到验证过的数据卡片或 SQL 结果后，点击证据栏上的「钉选到看板」，即可在此重跑。标准卡随顶部筛选更新，SQL 卡在原条件上叠加当前数据范围。</div>
          <div><el-button type="primary" plain @click="emit('go-ai')">前往 AI 分析工作台</el-button></div>
        </template>
        <div v-else>这个游戏下还没有个人钉选卡片。</div>
      </div>
    </section>

    <div v-else v-loading="loading" style="display: grid; grid-template-columns: repeat(auto-fill, minmax(460px, 1fr)); gap: 12px;">
      <section v-for="card in cards" :key="card.id" class="aw-panel">
        <div class="aw-panel-head" style="flex-wrap: wrap;">
          <div>
            <div class="aw-panel-title">{{ card.title }}</div>
            <div class="aw-panel-sub">
              <span v-if="card.source_type === 'standard_api'">标准 API · 跟随顶部筛选</span>
              <strong v-else style="color: var(--aw-warn);">SQL · 保留原日期，叠加顶部数据范围</strong>
              <span v-if="card.description"> · {{ card.description }}</span>
            </div>
          </div>
          <div class="aw-toolbar" style="gap: 4px;">
            <el-button size="small" link :loading="runningMap[card.id]" @click="runCard(card)">刷新</el-button>
            <el-button v-if="card.payload.sql" size="small" link @click="showSqlMap[card.id] = !showSqlMap[card.id]">
              {{ showSqlMap[card.id] ? '隐藏 SQL' : 'SQL' }}
            </el-button>
            <el-button v-if="runResults[card.id]?.artifact?.rows?.length" size="small" link @click="showTableMap[card.id] = !showTableMap[card.id]">
              {{ showTableMap[card.id] ? '隐藏表' : '明细' }}
            </el-button>
            <el-button v-if="can('report.export') && runResults[card.id]?.artifact?.rows?.length" size="small" link type="primary" @click="exportCardCSV(card)">CSV</el-button>
            <el-button size="small" link type="danger" @click="removeCard(card)">删除</el-button>
          </div>
        </div>

        <div class="aw-panel-body" style="display: flex; flex-direction: column; gap: 10px;">
          <div v-if="errMap[card.id]" style="color: var(--aw-danger); font-size: 12px; background: var(--aw-danger-soft); padding: 8px; border-radius: 6px;">
            {{ errMap[card.id] }}
          </div>
          <div v-if="showSqlMap[card.id] && card.payload.sql">
            <pre class="aw-mono" style="margin: 0; padding: 8px; background: #f8fafc; border: 1px solid var(--aw-line); border-radius: 6px; font-size: 11px; white-space: pre-wrap;">{{ card.payload.sql }}</pre>
          </div>
          <AnalyticsChart
            v-if="runResults[card.id]?.chart"
            :option="buildAiChartOption(runResults[card.id].chart!)"
            height="220px"
            :loading="runningMap[card.id]"
          />
          <el-table
            v-if="(showTableMap[card.id] || !runResults[card.id]?.chart) && runResults[card.id]?.artifact?.rows?.length"
            :data="runResults[card.id].artifact.rows"
            v-loading="runningMap[card.id]"
            size="small"
            border
            max-height="240"
            style="width: 100%;"
          >
            <el-table-column
              v-for="col in runResults[card.id].artifact.columns ?? []"
              :key="col"
              :prop="col"
              :label="col"
              min-width="100"
              show-overflow-tooltip
            />
          </el-table>
          <div v-else-if="!runningMap[card.id] && !errMap[card.id] && !runResults[card.id]?.artifact?.rows?.length" style="color: var(--aw-ink-3); font-size: 12px;">
            当前查询条件下暂无数据
          </div>
        </div>
      </section>
    </div>
  </div>
</template>
