<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { workspaceApi, type PinnedCard, type PinnedRunResult } from '../api/workspaceClient'
import type { GlobalContextState } from '../types/analytics'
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

async function loadCards() {
  if (!props.authenticated || !props.ctx.gameId) return
  loading.value = true
  initError.value = ''
  try {
    const res = await workspaceApi.listPinned(props.ctx.gameId)
    cards.value = res.items ?? []
    void refreshAll()
  } catch (err) {
    const msg = err instanceof Error ? err.message : '加载钉选看板失败'
    if (msg.includes('V0046') || msg.includes('尚未初始化')) {
      initError.value = msg
    } else {
      ElMessage.error(msg)
    }
    cards.value = []
  } finally {
    loading.value = false
  }
}

async function runCard(card: PinnedCard) {
  runningMap.value[card.id] = true
  errMap.value[card.id] = ''
  try {
    const res = await workspaceApi.runPinned(card.id, props.ctx)
    runResults.value[card.id] = res
  } catch (err) {
    errMap.value[card.id] = err instanceof Error ? err.message : '执行卡片失败'
  } finally {
    runningMap.value[card.id] = false
  }
}

async function refreshAll() {
  await Promise.all(cards.value.map(c => runCard(c)))
}

async function removeCard(card: PinnedCard) {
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
    await workspaceApi.deletePinned(card.id)
    cards.value = cards.value.filter(c => c.id !== card.id)
    delete runResults.value[card.id]
    ElMessage.success('已删除')
  } catch (err) {
    ElMessage.error(err instanceof Error ? err.message : '删除失败')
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

watch(() => [props.authenticated, props.ctx.gameId], () => { void loadCards() })
onMounted(() => { void loadCards() })

defineExpose({ reload: loadCards, refreshAll })
</script>

<template>
  <div style="display: flex; flex-direction: column; gap: 12px;">
    <div class="aw-toolbar" style="justify-content: space-between;">
      <div>
        <span style="font-weight: 600; color: var(--aw-ink);">我的钉选看板</span>
        <span style="font-size: 12px; color: var(--aw-ink-3); margin-left: 8px;">
          按顶部全局筛选范围重跑，不消耗大模型 Token
        </span>
      </div>
      <div class="aw-toolbar">
        <el-button v-if="hasCards" size="small" type="primary" plain @click="refreshAll">全部刷新</el-button>
        <el-button size="small" @click="emit('go-ai')">去 AI 工作台探索</el-button>
      </div>
    </div>

    <section v-if="initError" class="aw-panel">
      <div class="aw-panel-head"><div class="aw-panel-title">工作区持久化表尚未初始化</div></div>
      <div class="aw-panel-body" style="color: var(--aw-ink-2); line-height: 1.65;">
        <div>{{ initError }}</div>
        <div style="margin-top: 6px; font-size: 12px; color: var(--aw-ink-3);">
          在 MySQL <span class="aw-mono">config_center</span> 库执行 <span class="aw-mono">db/incremental/V0046__analytics_workspace.sql</span> 后刷新页面即可启用钉选看板与 AI 历史会话。
        </div>
      </div>
    </section>

    <section v-else-if="!loading && !hasCards" class="aw-panel" style="max-width: 720px; width: 100%; margin: 20px auto;">
      <div class="aw-panel-head"><div class="aw-panel-title">暂无钉选卡片</div></div>
      <div class="aw-panel-body" style="display: flex; flex-direction: column; gap: 10px; color: var(--aw-ink-2);">
        <div>在「AI 分析工作台」得到验证过的数据卡片或 SQL 结果后，点击证据栏上的「钉选到看板」，即可固化在这里随时按新日期一键重跑。</div>
        <div><el-button type="primary" plain @click="emit('go-ai')">前往 AI 分析工作台</el-button></div>
      </div>
    </section>

    <div v-else v-loading="loading" style="display: grid; grid-template-columns: repeat(auto-fill, minmax(460px, 1fr)); gap: 12px;">
      <section v-for="card in cards" :key="card.id" class="aw-panel">
        <div class="aw-panel-head" style="flex-wrap: wrap;">
          <div>
            <div class="aw-panel-title">{{ card.title }}</div>
            <div class="aw-panel-sub">
              {{ card.source_type === 'standard_api' ? '标准坐标系 API' : '只读语义视图 SQL' }}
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
            <el-button v-if="runResults[card.id]?.artifact?.rows?.length" size="small" link type="primary" @click="exportCardCSV(card)">CSV</el-button>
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
          <div v-else-if="!runningMap[card.id] && !errMap[card.id]" style="color: var(--aw-ink-3); font-size: 12px;">
            当前筛选条件下暂无数据
          </div>
        </div>
      </section>
    </div>
  </div>
</template>
