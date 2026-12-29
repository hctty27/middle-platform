<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { analyticsApi, extractErrorMessage } from './api/client'
import { checkSession, logout } from './api/authClient'
import {
  authMode, can, clampDateRange, clearAuth, currentUser, effectiveLookbackDays, effectiveMinQueryDate,
  isAuthenticated, isDateBeforeMin, roleLabels, ssoState, syncLookbackWindow
} from './auth/authStore'
import type {
  ChannelAppOption,
  GameOption,
  GlobalContextState,
  RegionOption,
  ServerGroupOption,
  ServerOption
} from './types/analytics'
import { channelOptions, contextFilter, groupLabel, groupOptions, regionLabel, regionOptions, serverLabel, serverOptions, serverScopeNote } from './utils/filters'
import { describeGrant } from './auth/dataScopes'
import { shanghaiDateString } from './utils/format'
import { copyToClipboard } from './utils/clipboard'
import AuthGateDialog from './components/AuthGateDialog.vue'
import AiWorkbenchPage from './pages/AiWorkbenchPage.vue'
import ReferenceDashboardPage, { type ReferenceTabKey } from './pages/ReferenceDashboardPage.vue'
import PinnedBoardsPage from './pages/PinnedBoardsPage.vue'
import DataCenterPage, { type DataCenterTabKey } from './pages/DataCenterPage.vue'
import MonitorCenterPage from './pages/MonitorCenterPage.vue'
import SystemPage from './pages/SystemPage.vue'

type WorkspaceKey = 'reference' | 'monitor' | 'data' | 'ai' | 'pinned' | 'system'

const isSso = authMode() === 'sso'
const params = new URLSearchParams(window.location.search)
const showLegacyAi = computed(() => params.get('legacy_ai') === '1' && can('ai.use'))
const activeNav = ref<WorkspaceKey>(showLegacyAi.value ? 'ai' : 'reference')
const signingOut = ref(false)
const accountName = computed(() => currentUser.value?.name || currentUser.value?.username || '')
const noGames = computed(() => currentUser.value && !currentUser.value.all_games && !currentUser.value.allowed_game_ids?.length)
const gateText = computed(() => ({
  checking: ['正在确认登录状态', '请稍候…'],
  anonymous: ['登录运营分析工作台', '首次登录后，请联系管理员分配权限和游戏。'],
  pending: ['等待管理员授权', '请联系管理员分配权限和游戏。授权后，点击下方按钮刷新权限。'],
  denied: ['无权访问运营分析工作台', '请联系管理员确认账号状态与访问权限，或使用其他账号登录。'],
  failed: ['SSO 登录失败', '未能确认登录状态，请检查网络或重新登录。'],
  active: ['', '']
})[ssoState.value])
const refInitialTab = ref<ReferenceTabKey>('overview')
const dataSubTab = ref<DataCenterTabKey>('mcp')
const aiPrefill = ref('')
const authDialogVisible = ref(false)

const ctx = reactive<GlobalContextState>({
  gameId: null,
  env: 'prod',
  regionIds: [],
  serverGroupIds: [],
  channelAppIds: [],
  serverIds: [],
  dateRange: [shanghaiDateString(-13), shanghaiDateString(0)]
})

const games = ref<GameOption[]>([])
const regions = ref<RegionOption[]>([])
const serverGroups = ref<ServerGroupOption[]>([])
const scopeOptions = computed(() => ({ games: games.value, regions: regions.value, serverGroups: serverGroups.value }))
const accountScope = computed(() => currentUser.value ? describeGrant(currentUser.value, scopeOptions.value) : '')
const channelApps = ref<ChannelAppOption[]>([])
const servers = ref<ServerOption[]>([])
const filtersLoading = ref(false)
const filterError = ref(false)
const visibleRegions = computed(() => regionOptions(regions.value, ctx.gameId, ctx.env))
const visibleGroups = computed(() => groupOptions(serverGroups.value, visibleRegions.value, ctx.regionIds))
const visibleApps = computed(() => channelOptions(channelApps.value, visibleGroups.value, ctx.serverGroupIds, ctx.env))
const lastGameKey = computed(() => `analytics_last_game:${currentUser.value?.sso_user_id ?? 'hmac'}`)

function rememberedGame() {
  try { return Number(localStorage.getItem(lastGameKey.value)) } catch { return null }
}

function pruneSelections() {
  ctx.regionIds = ctx.regionIds.filter(id => visibleRegions.value.some(r => r.id === id))
  ctx.serverGroupIds = ctx.serverGroupIds.filter(id => visibleGroups.value.some(g => g.id === id))
  ctx.channelAppIds = ctx.channelAppIds.filter(id => visibleApps.value.some(a => a.id === id))
}

function toggleTest(include: boolean) {
  ctx.env = include ? 'all' : 'prod'
  pruneSelections()
}

const systemPageRef = ref<InstanceType<typeof SystemPage> | null>(null)
const refPageRef = ref<InstanceType<typeof ReferenceDashboardPage> | null>(null)
const dataPageRef = ref<InstanceType<typeof DataCenterPage> | null>(null)
const monitorPageRef = ref<InstanceType<typeof MonitorCenterPage> | null>(null)
const pinnedPageRef = ref<InstanceType<typeof PinnedBoardsPage> | null>(null)

const currentGameName = computed(() => games.value.find(g => g.id === ctx.gameId)?.name ?? '')

const showFullFilters = computed(() =>
  activeNav.value === 'reference'
  || activeNav.value === 'ai'
  || activeNav.value === 'pinned'
  || (activeNav.value === 'data' && (dataSubTab.value === 'raw' || dataSubTab.value === 'reports'))
)

const contextHint = computed(() => {
  if (activeNav.value === 'monitor') return '勾选「包含测试服」可查看混合环境和旧告警'
  if (activeNav.value === 'data') {
    if (dataSubTab.value === 'mine') return '个人 Key 继承账号的数据范围'
    if (dataSubTab.value === 'metrics') return '指标口径'
    if (dataSubTab.value === 'mcp' || dataSubTab.value === 'audit') return '全局 MCP 管理'
  }
  return ''
})

const maxLookbackDays = computed(() => effectiveLookbackDays(currentUser.value))
const minQueryDate = computed(() => effectiveMinQueryDate(shanghaiDateString(0), currentUser.value))
const lookbackTooltip = computed(() =>
  maxLookbackDays.value && minQueryDate.value
    ? `当前账号仅可查询最近 ${maxLookbackDays.value} 天（${minQueryDate.value} 起）的数据，更早日期已置灰`
    : ''
)

function isDateDisabled(date: Date): boolean {
  return isDateBeforeMin(date, minQueryDate.value)
}

watch(minQueryDate, minDate => {
  const clamped = clampDateRange(ctx.dateRange, minDate, shanghaiDateString(0))
  if (clamped[0] !== ctx.dateRange[0] || clamped[1] !== ctx.dateRange[1]) {
    ctx.dateRange = clamped
  }
}, { immediate: true })

function dateRangeDays(startOffset: number, endOffset: number): [Date, Date] {
  const mk = (offset: number) => {
    const [y, m, d] = shanghaiDateString(offset).split('-').map(Number)
    return new Date(y, m - 1, d)
  }
  return [mk(startOffset), mk(endOffset)]
}

function parseYMD(ymd: string): Date {
  const [y, m, d] = ymd.split('-').map(Number)
  return new Date(y, m - 1, d)
}

const dateShortcuts = computed(() => {
  const limit = maxLookbackDays.value
  const minDate = minQueryDate.value
  const list: Array<{ text: string; value: () => [Date, Date] }> = [
    { text: '今天', value: () => dateRangeDays(0, 0) }
  ]
  if (!limit || limit >= 2) list.push({ text: '昨天', value: () => dateRangeDays(-1, -1) })
  if (!limit || limit >= 7) list.push({ text: '近 7 天', value: () => dateRangeDays(-6, 0) })
  if (!limit || limit >= 14) list.push({ text: '近 14 天', value: () => dateRangeDays(-13, 0) })
  if (!limit || limit >= 30) list.push({ text: '近 30 天', value: () => dateRangeDays(-29, 0) })
  if (limit && limit > 1 && ![7, 14, 30].includes(limit)) {
    list.push({ text: `近 ${limit} 天`, value: () => dateRangeDays(-(limit - 1), 0) })
  }
  list.push({
    text: '本月',
    value: () => {
      const today = shanghaiDateString(0)
      const monthStart = `${today.slice(0, 7)}-01`
      const start = minDate && monthStart < minDate ? minDate : monthStart
      return [parseYMD(start), parseYMD(today)]
    }
  })
  return list
})

const navItems = computed(() => {
  const base: Array<{ key: WorkspaceKey; label: string }> = []
  if (can('dashboard.read')) base.push({ key: 'reference', label: '参考看板' })
  if (can('monitor.read')) base.push({ key: 'monitor', label: '监控中心' })
  if (can('dashboard.read')) base.push({ key: 'data', label: 'MCP 与数据中心' })
  if (can('users.manage')) base.push({ key: 'system', label: '系统管理' })
  if (showLegacyAi.value) base.push({ key: 'ai', label: 'AI 工作台(旧)' })
  if (params.get('legacy_ai') === '1' && can('dashboard.read')) base.push({ key: 'pinned', label: '钉选看板(旧)' })
  return base
})

let filterSeq = 0
async function loadFilters(keepGame = true) {
  if (!isAuthenticated.value) return
  const curSeq = ++filterSeq
  filtersLoading.value = true
  try {
    const filter = keepGame && ctx.gameId ? {
      game_id: ctx.gameId, env: ctx.env,
      region_ids: ctx.regionIds, server_group_ids: ctx.serverGroupIds, channel_app_ids: ctx.channelAppIds
    } : { env: ctx.env }
    const res = await analyticsApi.getFilters(filter)
    if (curSeq !== filterSeq) return
    syncLookbackWindow(res.max_lookback_days, res.min_query_date)
    const user = currentUser.value
    games.value = user && !user.all_games
      ? res.games.filter(g => user.allowed_game_ids?.includes(g.id))
      : res.games
    regions.value = res.regions ?? []
    serverGroups.value = res.server_groups ?? []
    channelApps.value = res.channel_apps ?? []
    servers.value = serverOptions(res.servers ?? [], visibleApps.value, filter)
    filterError.value = false
    if (!games.value.some(g => g.id === ctx.gameId)) {
      const last = rememberedGame()
      ctx.gameId = games.value.find(g => g.id === last)?.id ?? games.value[0]?.id ?? null
    }
  } catch (err) {
    if (curSeq !== filterSeq) return
    filterError.value = true
    ElMessage.error(extractErrorMessage(err, '加载筛选维度失败，请刷新重试'))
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
  if (!can('ai.use')) return
  if (showLegacyAi.value) {
    aiPrefill.value = prompt
    activeNav.value = 'ai'
    return
  }
  if (!ctx.gameId) return
  const ok = await copyToClipboard(`${prompt}\n查询范围（空数组表示授权范围内全部）：${JSON.stringify(contextFilter(ctx))}`)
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
  const missingMcpGames = activeNav.value === 'data' && dataSubTab.value === 'mine' && !games.value.length
  if (missingMcpGames || (noGames.value && (activeNav.value === 'reference' || activeNav.value === 'monitor'))) void refreshSession()
  else if (activeNav.value === 'system') {
    void loadFilters(true)
    void systemPageRef.value?.reload()
  }
  else if (filterError.value && isSso) void refreshSession()
  else if (filterError.value) void loadFilters(true)
  else if (activeNav.value === 'reference') refPageRef.value?.reload()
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
  regions.value = []
  serverGroups.value = []
  filterError.value = false
  aiPrefill.value = ''
  ctx.gameId = null
  ctx.env = 'prod'
  authDialogVisible.value = !isSso
})

watch(() => ctx.gameId, gameId => {
  channelApps.value = []
  ctx.regionIds = []
  ctx.serverGroupIds = []
  ctx.channelAppIds = []
  if (gameId) {
    try { localStorage.setItem(lastGameKey.value, String(gameId)) } catch { /* 禁用本地存储时仍可查询 */ }
  }
})

watch(() => [ctx.gameId, ctx.env, ctx.regionIds, ctx.serverGroupIds, ctx.channelAppIds], () => {
  servers.value = []
  ctx.serverIds = []
  if (isAuthenticated.value && ctx.gameId) void loadFilters(true)
}, { deep: true })

async function refreshSession(callback?: string | null) {
  await checkSession(callback)
  if (!isAuthenticated.value) return
  activeNav.value = showLegacyAi.value ? 'ai' : 'reference'
  void loadFilters(false)
}

function goToLogin() {
  window.location.assign('/api/analytics/auth/sso/login')
}

async function signOut() {
  signingOut.value = true
  try {
    await logout()
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '退出登录失败'))
  } finally {
    signingOut.value = false
  }
}

onMounted(() => {
  if (isSso) {
    const callback = params.get('sso')
    if (callback) {
      params.delete('sso')
      const query = params.toString()
      window.history.replaceState(null, '', window.location.pathname + (query ? '?' + query : '') + window.location.hash)
    }
    void refreshSession(callback)
  } else if (isAuthenticated.value) {
    void loadFilters(false)
  } else {
    authDialogVisible.value = true
  }
})
</script>

<template>
  <main v-if="isSso && !isAuthenticated" class="sso-gate">
    <section class="aw-panel aw-panel--accent" aria-live="polite">
      <div class="aw-panel-head">
        <div class="aw-brand-mark" aria-hidden="true">OA</div>
        <h1>{{ gateText[0] }}</h1>
      </div>
      <div class="aw-panel-body">
        <strong v-if="currentUser">{{ accountName }}（SSO ID {{ currentUser.sso_user_id }}）</strong>
        <p>{{ gateText[1] }}</p>
        <div v-if="ssoState !== 'checking'" class="aw-toolbar">
          <el-button v-if="currentUser" type="primary" :disabled="signingOut" @click="refreshSession()">刷新权限</el-button>
          <el-button v-else type="primary" @click="goToLogin">SSO 登录</el-button>
          <el-button v-if="currentUser" :loading="signingOut" @click="signOut">退出登录</el-button>
          <el-button v-else-if="ssoState !== 'anonymous'" @click="refreshSession()">重新检查</el-button>
        </div>
      </div>
    </section>
  </main>
  <div v-else class="aw-shell">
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
          <svg v-else-if="item.key === 'system'" class="aw-nav-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <circle cx="9" cy="8" r="4" />
            <path d="M2 21v-1a7 6 0 0 1 14 0v1M16 4a4 4 0 0 1 0 8M18 15c3 1 4 3 4 6" />
          </svg>
          <svg v-else class="aw-nav-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <circle cx="12" cy="12" r="9" />
            <path d="M12 8v4l3 2" />
          </svg>
          <span class="aw-nav-label">{{ item.label }}</span>
        </button>
      </nav>

      <div class="aw-rail-foot">
        <div v-if="currentUser" class="aw-auth-card">
          <div class="aw-auth-status">
            <span class="aw-status-dot is-ok" />
            <div class="account" :title="currentUser.username">
              <strong>{{ accountName }}</strong>
              <div class="aw-panel-sub" :title="accountScope">{{ currentUser.role && roleLabels[currentUser.role] }}{{ currentUser.data_scopes?.length ? ' · 部分授权' : '' }}{{ maxLookbackDays ? ` · 近 ${maxLookbackDays} 天` : '' }}</div>
            </div>
          </div>
          <el-button link size="small" :loading="signingOut" @click="signOut">退出登录</el-button>
        </div>
        <div v-else class="aw-auth-card">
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
        <strong v-if="activeNav === 'system'">系统管理</strong>
        <div v-else class="aw-topbar-group scope-filters">
          <el-select v-model="ctx.gameId" size="small" filterable placeholder="选择游戏" aria-label="游戏" style="width: 142px;" :loading="filtersLoading && !games.length" :no-data-text="isSso ? '暂无可访问的游戏，请联系管理员' : '暂无数据'">
            <el-option v-for="g in games" :key="g.id" :value="g.id" :label="g.name" />
          </el-select>
          <template v-if="showFullFilters || activeNav === 'monitor'">
            <el-select v-model="ctx.regionIds" size="small" multiple filterable clearable collapse-tags collapse-tags-tooltip
              placeholder="全部大区" aria-label="大区" style="width: 120px;" @change="pruneSelections">
              <el-option v-for="r in visibleRegions" :key="r.id" :value="r.id" :label="regionLabel(r)" />
            </el-select>
            <el-select v-model="ctx.serverGroupIds" size="small" multiple filterable clearable collapse-tags collapse-tags-tooltip
              placeholder="全部区服组" aria-label="区服组" style="width: 162px;" @change="pruneSelections">
              <el-option v-for="g in visibleGroups" :key="g.id" :value="g.id" :label="groupLabel(g, visibleRegions)" />
            </el-select>
            <el-select v-if="showFullFilters" v-model="ctx.channelAppIds" size="small" multiple filterable clearable collapse-tags collapse-tags-tooltip
              placeholder="全部渠道包" aria-label="渠道包" style="width: 165px;">
              <el-option v-for="c in visibleApps" :key="c.id" :value="c.id" :label="c.name || c.code" />
            </el-select>
            <el-checkbox :model-value="ctx.env === 'all'" size="small" style="margin-right: 0;" @change="toggleTest(Boolean($event))">包含测试服</el-checkbox>
          </template>
          <template v-if="showFullFilters">
            <el-popover trigger="click" placement="bottom-start" :width="360">
              <template #reference>
                <el-button size="small" :type="ctx.serverIds.length ? 'primary' : 'default'" plain>更多{{ ctx.serverIds.length ? `（${ctx.serverIds.length}）` : '' }}</el-button>
              </template>
              <div class="aw-panel-sub" style="margin-bottom: 6px;">具体区服</div>
              <el-select v-model="ctx.serverIds" size="small" multiple filterable clearable collapse-tags collapse-tags-tooltip aria-label="具体区服" placeholder="全部区服" :loading="filtersLoading">
                <el-option v-for="s in servers" :key="s.server_key" :value="s.server_key" :label="serverLabel(s, visibleRegions, visibleGroups)" />
              </el-select>
              <div class="aw-panel-sub">{{ serverScopeNote }}</div>
            </el-popover>
            <el-tooltip :disabled="!lookbackTooltip" :content="lookbackTooltip" placement="bottom">
              <div class="aw-date-wrap">
                <el-date-picker
                  v-model="ctx.dateRange"
                  type="daterange"
                  size="small"
                  value-format="YYYY-MM-DD"
                  range-separator="至"
                  start-placeholder="开始日期"
                  end-placeholder="结束日期"
                  :disabled-date="isDateDisabled"
                  :shortcuts="dateShortcuts"
                  :editable="false"
                  :clearable="false"
                  style="width: 232px;"
                />
                <span v-if="maxLookbackDays && minQueryDate" class="aw-lookback-pill">仅查近 {{ maxLookbackDays }} 天</span>
              </div>
            </el-tooltip>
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

        <section v-else-if="noGames && (activeNav === 'reference' || activeNav === 'monitor')" class="aw-panel aw-empty">
          <div class="aw-empty-title">暂未分配游戏</div>
          <div class="aw-empty-desc">请联系管理员分配可访问的游戏，然后点击右上角的「刷新」。</div>
        </section>
        <template v-else>
          <SystemPage v-if="activeNav === 'system' && can('users.manage')" ref="systemPageRef" v-bind="scopeOptions" @session-changed="refreshSession()" />
          <AiWorkbenchPage
            v-if="showLegacyAi"
            v-show="activeNav === 'ai'"
            :visible="activeNav === 'ai'"
            :ctx="ctx"
            :game-name="currentGameName"
            :authenticated="isAuthenticated"
            :prefill-prompt="aiPrefill"
            @open-reference="handleOpenReference"
            @consume-prefill="aiPrefill = ''"
          />
          <ReferenceDashboardPage
            v-if="activeNav === 'reference' && can('dashboard.read')"
            ref="refPageRef"
            :ctx="ctx"
            :authenticated="isAuthenticated"
            :initial-tab="refInitialTab"
            @ask-ai="handleAskAi"
          />
          <MonitorCenterPage
            v-else-if="activeNav === 'monitor' && can('monitor.read')"
            ref="monitorPageRef"
            :ctx="ctx"
            v-bind="scopeOptions"
            :authenticated="isAuthenticated"
          />
          <PinnedBoardsPage v-else-if="activeNav === 'pinned' && can('dashboard.read')" ref="pinnedPageRef" :ctx="ctx" :authenticated="isAuthenticated" @go-ai="activeNav = 'ai'" />
          <DataCenterPage
            v-else-if="activeNav === 'data' && can('dashboard.read')"
            ref="dataPageRef"
            :ctx="ctx"
            v-bind="scopeOptions"
            :authenticated="isAuthenticated"
            @tab-change="dataSubTab = $event"
          />
        </template>
      </main>
    </div>

    <AuthGateDialog v-if="!isSso" v-model:visible="authDialogVisible" @authenticated="loadFilters(false)" />
  </div>
</template>

<style scoped>
.sso-gate {
  display: grid;
  min-height: 100%;
  place-items: center;
  padding: 20px;
}
.sso-gate .aw-panel { width: min(100%, 440px); }
.sso-gate .aw-panel-head { justify-content: flex-start; }
.sso-gate h1 { margin: 0; font-size: 16px; font-weight: 600; }
.sso-gate p { color: var(--aw-ink-2); margin: 6px 0 16px; }
.scope-filters { flex: 1 1 240px; }
.scope-filters + .aw-topbar-spacer { display: none; }
.scope-filters :deep(.el-date-editor) { flex: 0 0 232px; max-width: 100%; }
.aw-date-wrap { display: inline-flex; align-items: center; gap: 6px; flex: 0 0 auto; }
.aw-lookback-pill {
  font-size: 11.5px;
  line-height: 1;
  padding: 4px 7px;
  border-radius: 4px;
  color: var(--aw-warn, #b45309);
  background: rgba(217, 119, 6, 0.10);
  border: 1px solid rgba(217, 119, 6, 0.24);
  white-space: nowrap;
  user-select: none;
}
.account { min-width: 0; }
.account strong { display: block; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
</style>
