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
import AuthGateDialog from './components/AuthGateDialog.vue'
import AiWorkbenchPage from './pages/AiWorkbenchPage.vue'
import ReferenceDashboardPage, { type ReferenceTabKey } from './pages/ReferenceDashboardPage.vue'
import PinnedBoardsPage from './pages/PinnedBoardsPage.vue'
import DataCenterPage from './pages/DataCenterPage.vue'

type WorkspaceKey = 'ai' | 'reference' | 'pinned' | 'data'

const activeNav = ref<WorkspaceKey>('ai')
const refInitialTab = ref<ReferenceTabKey>('overview')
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
const pinnedPageRef = ref<InstanceType<typeof PinnedBoardsPage> | null>(null)

const currentGameName = computed(() => games.value.find(g => g.id === ctx.gameId)?.name ?? '')

const navItems: Array<{ key: WorkspaceKey; label: string; tag?: string }> = [
  { key: 'ai', label: 'AI 分析工作台' },
  { key: 'reference', label: '黄金参考看板' },
  { key: 'pinned', label: '钉选看板' },
  { key: 'data', label: '数据中心' }
]

const topTitle = computed(() => navItems.find(n => n.key === activeNav.value)?.label ?? '运营分析')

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
    if (res.envs.length) envs.value = res.envs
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

function handleAskAi(prompt: string) {
  aiPrefill.value = prompt
  activeNav.value = 'ai'
}

function handleRefresh() {
  if (!isAuthenticated.value) {
    authDialogVisible.value = true
    return
  }
  if (activeNav.value === 'reference') refPageRef.value?.reload()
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
          <div class="aw-brand-sub">AI-First · 独立版</div>
        </div>
      </div>

      <nav class="aw-nav">
        <button
          v-for="item in navItems"
          :key="item.key"
          type="button"
          class="aw-nav-item"
          :class="{ 'is-active': activeNav === item.key }"
          @click="activeNav = item.key"
        >
          <span>{{ item.label }}</span>
          <span v-if="item.tag" class="aw-nav-tag">{{ item.tag }}</span>
        </button>
      </nav>

      <div class="aw-rail-foot">
        <div class="aw-auth-status">
          <span :style="{ color: isAuthenticated ? 'var(--aw-verify)' : 'var(--aw-warn)' }">
            {{ isAuthenticated ? '● 已连接服务' : '○ 未连接' }}
          </span>
          <el-button v-if="isAuthenticated" link size="small" @click="clearAuth">断开</el-button>
          <el-button v-else link type="primary" size="small" @click="authDialogVisible = true">连接</el-button>
        </div>
        <div style="font-size: 11px; color: var(--aw-ink-3); padding: 0 6px;">
          时区：Asia/Shanghai
        </div>
      </div>
    </aside>

    <div class="aw-main">
      <header class="aw-topbar">
        <div class="aw-topbar-title">{{ topTitle }}</div>
        <el-select v-model="ctx.gameId" size="small" placeholder="选择游戏" style="width: 150px;" :loading="filtersLoading">
          <el-option v-for="g in games" :key="g.id" :value="g.id" :label="g.name" />
        </el-select>
        <el-select v-model="ctx.env" size="small" style="width: 118px;">
          <el-option v-for="e in envs" :key="e.value" :value="e.value" :label="e.label" />
        </el-select>
        <el-select v-model="ctx.channelAppIds" size="small" multiple collapse-tags placeholder="全部渠道包" style="width: 150px;">
          <el-option v-for="c in channelApps" :key="c.id" :value="c.id" :label="c.name || c.code" />
        </el-select>
        <el-select v-model="ctx.serverIds" size="small" multiple collapse-tags placeholder="全部区服" style="width: 150px;">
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
          :clearable="false"
          style="width: 224px;"
        />
        <div class="aw-topbar-spacer" />
        <el-button size="small" @click="handleRefresh">刷新</el-button>
      </header>

      <main class="aw-content">
        <div v-if="!isAuthenticated" class="aw-panel" style="max-width: 560px; margin: 40px auto; width: 100%;">
          <div class="aw-panel-head">
            <div class="aw-panel-title">尚未连接分析服务</div>
          </div>
          <div class="aw-panel-body" style="display: flex; flex-direction: column; gap: 12px; color: var(--aw-ink-2);">
            <div>请输入分析服务访问密钥（HMAC 签名模式）以加载游戏维度、黄金参考看板、指标口径手册与导出中心。</div>
            <div>
              <el-button type="primary" @click="authDialogVisible = true">输入访问密钥</el-button>
            </div>
          </div>
        </div>

        <template v-else>
          <AiWorkbenchPage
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
          <PinnedBoardsPage v-else-if="activeNav === 'pinned'" ref="pinnedPageRef" :ctx="ctx" :authenticated="isAuthenticated" @go-ai="activeNav = 'ai'" />
          <DataCenterPage
            v-else-if="activeNav === 'data'"
            ref="dataPageRef"
            :ctx="ctx"
            :authenticated="isAuthenticated"
          />
        </template>
      </main>
    </div>

    <AuthGateDialog v-model:visible="authDialogVisible" @authenticated="loadFilters(false)" />
  </div>
</template>
