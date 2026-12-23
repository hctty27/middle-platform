<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { analyticsApi, extractErrorMessage } from './api/client'
import { clearAuth, isAuthenticated } from './auth/authStore'
import type {
  ChannelAppOption,
  EnvOption,
  GameOption,
  GlobalContextState,
  ServerOption
} from './types/analytics'
import { shanghaiDateString } from './utils/format'
import { copyToClipboard } from './utils/clipboard'
import AuthGateDialog from './components/AuthGateDialog.vue'
import AiWorkbenchPage from './pages/AiWorkbenchPage.vue'
import ReferenceDashboardPage, { type ReferenceTabKey } from './pages/ReferenceDashboardPage.vue'
import PinnedBoardsPage from './pages/PinnedBoardsPage.vue'
import DataCenterPage, { type DataCenterTabKey } from './pages/DataCenterPage.vue'
import MonitorCenterPage from './pages/MonitorCenterPage.vue'

type WorkspaceKey = 'reference' | 'monitor' | 'data' | 'ai' | 'pinned'

const showLegacyAi = new URLSearchParams(window.location.search).get('legacy_ai') === '1'
const activeNav = ref<WorkspaceKey>(showLegacyAi ? 'ai' : 'reference')
const refInitialTab = ref<ReferenceTabKey>('overview')
const dataSubTab = ref<DataCenterTabKey>('mcp')
const aiPrefill = ref('')
const authDialogVisible = ref(false)

const ctx = reactive<GlobalContextState>({
  gameId: null,
  env: '',
  channelAppIds: [],
  serverIds: [],
  dateRange: [shanghaiDateString(-13), shanghaiDateString(0)]
})

const games = ref<GameOption[]>([])
const envs = ref<EnvOption[]>([
  { value: '', label: '全部环境' },
  { value: 'prod', label: '正式服 (prod)' },
  { value: 'test', label: '测试服 (test)' },
  { value: 'review', label: '提审服 (review)' }
])
const channelApps = ref<ChannelAppOption[]>([])
const servers = ref<ServerOption[]>([])
const filtersLoading = ref(false)

const refPageRef = ref<InstanceType<typeof ReferenceDashboardPage> | null>(null)
const dataPageRef = ref<InstanceType<typeof DataCenterPage> | null>(null)
const monitorPageRef = ref<InstanceType<typeof MonitorCenterPage> | null>(null)
const pinnedPageRef = ref<InstanceType<typeof PinnedBoardsPage> | null>(null)

const currentGameName = computed(() => games.value.find(g => g.id === ctx.gameId)?.name ?? '')

const showEnvFilter = computed(() => activeNav.value !== 'data' || dataSubTab.value === 'raw' || dataSubTab.value === 'reports')
const showFullFilters = computed(() =>
  activeNav.value === 'reference'
  || activeNav.value === 'ai'
  || activeNav.value === 'pinned'
  || (activeNav.value === 'data' && (dataSubTab.value === 'raw' || dataSubTab.value === 'reports'))
)

const contextHint = computed(() => {
  if (activeNav.value === 'monitor') return '服务端确定性巡检 · 30s 周期'
  if (activeNav.value === 'data' && (dataSubTab.value === 'mcp' || dataSubTab.value === 'audit' || dataSubTab.value === 'metrics')) {
    return '全局 MCP 与口径配置'
  }
  return ''
})

function dateRangeDays(startOffset: number, endOffset: number): [Date, Date] {
  const mk = (offset: number) => {
    const [y, m, d] = shanghaiDateString(offset).split('-').map(Number)
    return new Date(y, m - 1, d)
  }
  return [mk(startOffset), mk(endOffset)]
}

const dateShortcuts = [
  { text: '今天', value: () => dateRangeDays(0, 0) },
  { text: '昨天', value: () => dateRangeDays(-1, -1) },
  { text: '近 7 天', value: () => dateRangeDays(-6, 0) },
  { text: '近 14 天', value: () => dateRangeDays(-13, 0) },
  { text: '近 30 天', value: () => dateRangeDays(-29, 0) },
  {
    text: '本月',
    value: () => {
      const [y, m, d] = shanghaiDateString(0).split('-').map(Number)
      return [new Date(y, m - 1, 1), new Date(y, m - 1, d)]
    }
  }
]

const navItems = computed<Array<{ key: WorkspaceKey; label: string; tag?: string }>>(() => {
  const base: Array<{ key: WorkspaceKey; label: string; tag?: string }> = [
    { key: 'reference', label: '参考看板' },
    { key: 'monitor', label: '监控中心' },
    { key: 'data', label: 'MCP 与数据中心' }
  ]
  if (showLegacyAi) {
    base.push(
      { key: 'ai', label: 'AI 工作台(旧)' },
      { key: 'pinned', label: '钉选看板(旧)' }
    )
  }
  return base
})

let filterSeq = 0
async function loadFilters(keepGame = true) {
  if (!isAuthenticated.value) return
  const curSeq = ++filterSeq
  filtersLoading.value = true
  try {
    const res = await analyticsApi.getFilters({
      game_id: keepGame && ctx.gameId ? ctx.gameId : undefined,
      env: ctx.env || undefined
    })
    if (curSeq !== filterSeq) return
    games.value = res.games
    if (res.envs.length) {
      const hasAll = res.envs.some(e => e.value === '')
      envs.value = hasAll ? res.envs : [{ value: '', label: '全部环境' }, ...res.envs]
    }
    channelApps.value = res.channel_apps
    servers.value = res.servers
    if (!ctx.gameId && res.games.length) {
      ctx.gameId = res.games[0].id
    }
  } catch (err) {
    if (curSeq !== filterSeq) return
    ElMessage.error(extractErrorMessage(err, '加载筛选维度失败'))
  } finally {
    if (curSeq === filterSeq) filtersLoading.value = false
  }
}

function handleOpenReference(tab: ReferenceTabKey) {
  refInitialTab.value = tab
  activeNav.value = 'reference'
  refPageRef.value?.setTab(tab)
}

async function handleAskAi(prompt: string) {
  if (showLegacyAi) {
    aiPrefill.value = prompt
    activeNav.value = 'ai'
    return
  }
  const ok = await copyToClipboard(prompt)
  if (ok) {
    ElMessage.success('分析指令已复制，可直接粘贴给你的 Agent 查询')
  } else {
    ElMessage.error('自动复制失败，请手动复制或检查浏览器剪贴板权限')
  }
}

function handleRefresh() {
  if (!isAuthenticated.value) {
    authDialogVisible.value = true
    return
  }
  if (activeNav.value === 'reference') refPageRef.value?.reload()
  else if (activeNav.value === 'monitor') void monitorPageRef.value?.reload()
  else if (activeNav.value === 'data') void dataPageRef.value?.reload()
  else if (activeNav.value === 'pinned') void pinnedPageRef.value?.reload()
  else void loadFilters(true)
}

watch(isAuthenticated, connected => {
  if (connected) return
  ++filterSeq
  filtersLoading.value = false
  games.value = []
  aiPrefill.value = ''
  ctx.gameId = null
  ctx.env = ''
  authDialogVisible.value = true
})

watch(() => [ctx.gameId, ctx.env], () => {
  channelApps.value = []
  servers.value = []
  ctx.channelAppIds = []
  ctx.serverIds = []
  if (isAuthenticated.value && ctx.gameId) {
    void loadFilters(true)
  }
})

onMounted(() => {
  if (isAuthenticated.value) {
    void loadFilters(false)
  } else {
    authDialogVisible.value = true
  }
})
</script>

<template>
  <div class="aw-shell">
    <aside class="aw-rail">
      <div class="aw-brand">
        <div class="aw-brand-mark">OA</div>
        <div>
          <div class="aw-brand-title">运营分析工作台</div>
          <div class="aw-brand-sub">参考看板 · 监控 · MCP</div>
        </div>
      </div>

      <nav class="aw-nav" aria-label="主导航">
        <button
          v-for="item in navItems"
          :key="item.key"
          type="button"
          class="aw-nav-item"
          :class="{ 'is-active': activeNav === item.key }"
          @click="activeNav = item.key"
        >
          <svg v-if="item.key === 'reference'" class="aw-nav-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <rect x="3" y="3" width="7" height="9" rx="1.5" />
            <rect x="14" y="3" width="7" height="5" rx="1.5" />
            <rect x="14" y="12" width="7" height="9" rx="1.5" />
            <rect x="3" y="16" width="7" height="5" rx="1.5" />
          </svg>
          <svg v-else-if="item.key === 'monitor'" class="aw-nav-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M18 8a6 6 0 0 0-12 0c0 7-3 9-3 9h18s-3-2-3-9" />
            <path d="M13.73 21a2 2 0 0 1-3.46 0" />
          </svg>
          <svg v-else-if="item.key === 'data'" class="aw-nav-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <ellipse cx="12" cy="5" rx="8" ry="3" />
            <path d="M4 5v6c0 1.66 3.58 3 8 3s8-1.34 8-3V5" />
            <path d="M4 11v6c0 1.66 3.58 3 8 3s8-1.34 8-3v-6" />
          </svg>
          <svg v-else class="aw-nav-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <circle cx="12" cy="12" r="9" />
            <path d="M12 8v4l3 2" />
          </svg>
          <span class="aw-nav-label">{{ item.label }}</span>
          <span v-if="item.tag" class="aw-nav-tag">{{ item.tag }}</span>
        </button>
      </nav>

      <div class="aw-rail-foot">
        <div class="aw-auth-card">
          <div class="aw-auth-status">
            <span class="aw-status-dot" :class="isAuthenticated ? 'is-ok' : 'is-warn'" />
            <span :style="{ color: isAuthenticated ? 'var(--aw-ink-2)' : 'var(--aw-warn)' }">
              {{ isAuthenticated ? '已连接服务' : '未连接' }}
            </span>
          </div>
          <el-button v-if="isAuthenticated" link size="small" @click="clearAuth">断开</el-button>
          <el-button v-else link type="primary" size="small" @click="authDialogVisible = true">连接</el-button>
        </div>
        <div class="aw-tz-hint">时区：Asia/Shanghai</div>
      </div>
    </aside>

    <div class="aw-main">
      <header class="aw-topbar">
        <div class="aw-topbar-group">
          <el-select v-model="ctx.gameId" size="small" placeholder="选择游戏" style="width: 152px;" :loading="filtersLoading">
            <el-option v-for="g in games" :key="g.id" :value="g.id" :label="g.name" />
          </el-select>
          <el-select v-if="showEnvFilter" v-model="ctx.env" size="small" placeholder="全部环境" style="width: 122px;">
            <el-option v-for="e in envs" :key="e.value" :value="e.value" :label="e.label" />
          </el-select>
          <template v-if="showFullFilters">
            <span class="aw-topbar-divider" aria-hidden="true" />
            <el-select v-model="ctx.channelAppIds" size="small" multiple collapse-tags collapse-tags-tooltip placeholder="全部渠道包" style="width: 152px;">
              <el-option v-for="c in channelApps" :key="c.id" :value="c.id" :label="c.name || c.code" />
            </el-select>
            <el-select v-model="ctx.serverIds" size="small" multiple collapse-tags collapse-tags-tooltip placeholder="全部区服" style="width: 152px;">
              <el-option v-for="s in servers" :key="s.server_id" :value="s.server_id" :label="s.server_name || s.server_id" />
            </el-select>
            <el-date-picker
              v-model="ctx.dateRange"
              type="daterange"
              size="small"
              value-format="YYYY-MM-DD"
              range-separator="至"
              start-placeholder="开始日期"
              end-placeholder="结束日期"
              :shortcuts="dateShortcuts"
              :clearable="false"
              style="width: 232px;"
            />
          </template>
        </div>
        <div class="aw-topbar-spacer" />
        <div class="aw-topbar-group">
          <span v-if="contextHint" class="aw-topbar-hint">{{ contextHint }}</span>
          <el-button size="small" @click="handleRefresh">刷新</el-button>
        </div>
      </header>

      <main class="aw-content">
        <div v-if="!isAuthenticated" class="aw-panel aw-panel--accent" style="max-width: 540px; margin: 48px auto; width: 100%;">
          <div class="aw-panel-head">
            <div>
              <div class="aw-panel-title">尚未连接分析服务</div>
              <div class="aw-panel-sub">连接后即可查看参考看板、配置监控告警与管理 MCP 访问密钥。</div>
            </div>
          </div>
          <div class="aw-panel-body" style="display: flex; flex-direction: column; gap: 14px; color: var(--aw-ink-2);">
            <div style="font-size: 12.5px; line-height: 1.6;">请输入分析服务访问密钥（HMAC 签名模式），凭证仅保存在当前浏览器会话中。</div>
            <div>
              <el-button type="primary" @click="authDialogVisible = true">输入访问密钥</el-button>
            </div>
          </div>
        </div>

        <template v-else>
          <AiWorkbenchPage
            v-if="showLegacyAi"
            v-show="activeNav === 'ai'"
            :ctx="ctx"
            :game-name="currentGameName"
            :authenticated="isAuthenticated"
            :prefill-prompt="aiPrefill"
            @open-reference="handleOpenReference"
            @consume-prefill="aiPrefill = ''"
          />
          <ReferenceDashboardPage
            v-if="activeNav === 'reference'"
            ref="refPageRef"
            :ctx="ctx"
            :authenticated="isAuthenticated"
            :initial-tab="refInitialTab"
            @ask-ai="handleAskAi"
          />
          <MonitorCenterPage
            v-else-if="activeNav === 'monitor'"
            ref="monitorPageRef"
            :ctx="ctx"
            :games="games"
            :channel-apps="channelApps"
            :servers="servers"
            :authenticated="isAuthenticated"
          />
          <PinnedBoardsPage v-else-if="showLegacyAi && activeNav === 'pinned'" ref="pinnedPageRef" :ctx="ctx" :authenticated="isAuthenticated" @go-ai="activeNav = 'ai'" />
          <DataCenterPage
            v-else-if="activeNav === 'data'"
            ref="dataPageRef"
            :ctx="ctx"
            :games="games"
            :authenticated="isAuthenticated"
            @tab-change="dataSubTab = $event"
          />
        </template>
      </main>
    </div>

    <AuthGateDialog v-model:visible="authDialogVisible" @authenticated="loadFilters(false)" />
  </div>
</template>
