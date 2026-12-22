<script setup lang="ts">
import { computed, defineAsyncComponent, onMounted, onUnmounted, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import axios from 'axios'
import { api, apiErrorMessage } from './api/http'
import { adminAuthenticated, clearAdminSecret, setAdminSecret, unlockAdmin } from './api/adminAuth'
import { confirmDiscardChanges, preventUnloadWithUnsavedChanges } from './app/unsavedChanges'
import { currentGameId, focusNodeId, games, gamesLoading, loadGames } from './app/gameContext'
import { gameMarketLabels } from './features/nodes/types'
import NavIcon from './components/NavIcon.vue'
import ConfigWorkspace from './ConfigWorkspace.vue'
import GameOverview from './features/dashboard/GameOverview.vue'
import ChannelAppPage from './features/nodes/ChannelAppPage.vue'
import SDKServicePage from './features/services/SDKServicePage.vue'
import EventCatalogPage from './features/events/EventCatalogPage.vue'
import EventRecordsPage from './features/events/EventRecordsPage.vue'
import ChatMonitorPage from './features/chat/ChatMonitorPage.vue'
import SDKNodeConfigPage from './features/services/SDKNodeConfigPage.vue'
import SubscriberPage from './features/subscribers/SubscriberPage.vue'
import OrderPage from './features/orders/OrderPage.vue'
import PlatformSimulatorPage from './features/platform/PlatformSimulatorPage.vue'
import { analyticsHostAdapter } from './adapters/analyticsHostAdapter'

const AnalyticsShell = defineAsyncComponent(() => import('./analytics/AnalyticsShell.vue'))

type Page = 'overview' | 'nodes' | 'channel_apps' | 'sdk_node_config' | 'sdk_services' | 'event_catalog' | 'event_records' | 'chat_monitor' | 'orders' | 'subscribers' | 'platform_simulator' | 'analytics_realtime' | 'analytics_dashboard' | 'analytics_retention' | 'analytics_ltv' | 'analytics_revenue' | 'analytics_behavior' | 'analytics_dictionary' | 'about'
const pageSet: Page[] = ['overview', 'nodes', 'channel_apps', 'sdk_node_config', 'sdk_services', 'event_catalog', 'event_records', 'chat_monitor', 'orders', 'subscribers', 'platform_simulator', 'analytics_realtime', 'analytics_dashboard', 'analytics_retention', 'analytics_ltv', 'analytics_revenue', 'analytics_behavior', 'analytics_dictionary', 'about']
const panelPages: Page[] = [
  'nodes', 'channel_apps', 'sdk_node_config', 'sdk_services', 'event_catalog', 'event_records', 'orders', 'subscribers',
  'analytics_realtime', 'analytics_dashboard', 'analytics_retention', 'analytics_ltv', 'analytics_revenue', 'analytics_behavior', 'analytics_dictionary'
]
const navigation = ref<Page>('overview')
const sdkFocusNodeId = ref<number | null>(null)
const sidebarCollapsed = ref(false)
const titles: Record<Page, string> = {
  overview: '工作台', nodes: '配置管理', channel_apps: '渠道应用', sdk_node_config: 'SDK 配置', sdk_services: '服务管理', event_catalog: '事件管理', event_records: '事件记录', chat_monitor: '聊天监控', orders: '订单管理',
  subscribers: '接入同步', platform_simulator: '发行平台模拟', analytics_realtime: '实时监控', analytics_dashboard: '核心大盘', analytics_retention: '留存分析', analytics_ltv: 'LTV 分析', analytics_revenue: '渠道与营收', analytics_behavior: '行为与流失', analytics_dictionary: '口径手册与导出', about: '系统说明'
}
const currentTitle = computed(() => titles[navigation.value])
const currentSection = computed(() => ['analytics_realtime', 'analytics_dashboard', 'analytics_retention', 'analytics_ltv', 'analytics_revenue', 'analytics_behavior', 'analytics_dictionary'].includes(navigation.value)
  ? '运营分析' : ['sdk_node_config', 'sdk_services', 'event_catalog', 'event_records', 'chat_monitor', 'channel_apps', 'orders', 'platform_simulator'].includes(navigation.value)
    ? 'SDK 管理' : ['nodes', 'subscribers'].includes(navigation.value) ? '配置中心' : '工作空间')
const activeGame = computed(() => games.value.find(game => game.id === currentGameId.value))
const updating = ref(false)
const loginSecret = ref('')
const loggingIn = ref(false)
watch(currentGameId, () => { focusNodeId.value = null }, { flush: 'sync' })

async function readRoute() {
  const target = window.location.hash.replace(/^#\/?/, '').split('/')[0] as Page
  const next = pageSet.includes(target) ? target : 'overview'
  if (next === navigation.value) return
  if (!(await confirmDiscardChanges())) {
    window.location.hash = '/' + navigation.value
    return
  }
  sdkFocusNodeId.value = null
  navigation.value = next
}
async function navigate(page: Page, sdkNodeId: number | null = null) {
  if (navigation.value !== page && !(await confirmDiscardChanges())) return
  if (page === 'sdk_node_config') sdkFocusNodeId.value = sdkNodeId
  if (navigation.value === page) return
  navigation.value = page
  window.location.hash = '/' + page
}
function openSDKConfig(nodeId: number) {
  void navigate('sdk_node_config', nodeId)
}
async function switchGame(gameId: number) {
  if (gameId === currentGameId.value || !(await confirmDiscardChanges())) return
  currentGameId.value = gameId
}
async function refreshAll() {
  updating.value = true
  try { await loadGames() }
  catch { ElMessage.error('刷新游戏列表失败') }
  finally { updating.value = false }
}
async function login() {
  if (loggingIn.value) return
  if (loginSecret.value.length < 32) {
    ElMessage.warning('管理密钥至少需要 32 字节')
    return
  }
  loggingIn.value = true
  setAdminSecret(loginSecret.value)
  try {
    await api.get('/admin/nodes/tree', { params: { parentId: 0 } })
    unlockAdmin()
    loginSecret.value = ''
    void refreshAll()
  } catch (error) {
    clearAdminSecret()
    if (axios.isAxiosError(error) && error.response?.status === 401) {
      ElMessage.error('管理密钥错误')
    } else {
      ElMessage.error(apiErrorMessage(error, '验证管理密钥失败'))
    }
  } finally {
    loggingIn.value = false
  }
}
function openDoc(path: 'index.html' | 'guide.html') {
  window.open(`${import.meta.env.BASE_URL}docs/${path}`, '_blank', 'noopener,noreferrer')
}
async function logout() {
  if (!(await confirmDiscardChanges())) return
  window.removeEventListener('beforeunload', preventUnloadWithUnsavedChanges)
  clearAdminSecret()
  loginSecret.value = ''
  window.location.reload()
}
onMounted(() => {
  void readRoute()
  window.addEventListener('hashchange', readRoute)
  window.addEventListener('beforeunload', preventUnloadWithUnsavedChanges)
})
onUnmounted(() => {
  window.removeEventListener('hashchange', readRoute)
  window.removeEventListener('beforeunload', preventUnloadWithUnsavedChanges)
})
</script>

<template>
  <div v-if="!adminAuthenticated" class="admin-login">
    <section class="admin-login-panel">
      <div class="admin-login-logo">M</div>
      <h1>研发中台</h1>
      <p>输入管理密钥以访问后台</p>
      <el-input v-model="loginSecret" type="password" show-password clearable
                autocomplete="off" placeholder="请输入管理密钥"
                size="large" @keyup.enter="login" />
      <el-button type="primary" size="large" :loading="loggingIn" class="admin-login-button"
                 @click="login">进入管理后台</el-button>
      <span class="admin-login-hint">
        <NavIcon name="shield" />
        <span>密钥仅保存在当前页面内存中，刷新后需重新输入</span>
      </span>
    </section>
  </div>
  <div v-else class="shell v2-shell">
    <aside class="sidebar" :class="{ collapsed: sidebarCollapsed }">
      <div class="brand">
        <div class="brand-mark">M</div>
        <div v-if="!sidebarCollapsed">
          <strong>研发中台</strong><small>运营与配置控制台</small>
        </div>
      </div>
      <nav class="sidebar-nav" aria-label="主导航">
        <div v-if="!sidebarCollapsed" class="group-title">工作空间</div>
        <button class="nav-item" title="工作台" :class="{ active: navigation === 'overview' }" @click="navigate('overview')">
          <span class="nav-symbol"><NavIcon name="overview" /></span><span v-if="!sidebarCollapsed">工作台</span>
        </button>
        <div v-if="!sidebarCollapsed" class="group-title">配置中心</div>
        <button class="nav-item" title="节点与基础配置" :class="{ active: navigation === 'nodes' }" @click="navigate('nodes')">
          <span class="nav-symbol"><NavIcon name="nodes" /></span><span v-if="!sidebarCollapsed">节点与基础配置</span>
        </button>
        <button class="nav-item" title="接入同步" :class="{ active: navigation === 'subscribers' }" @click="navigate('subscribers')">
          <span class="nav-symbol"><NavIcon name="subscribers" /></span><span v-if="!sidebarCollapsed">接入同步</span>
        </button>
        <div v-if="!sidebarCollapsed" class="group-title">SDK 管理</div>
        <button class="nav-item" title="SDK 配置" :class="{ active: navigation === 'sdk_node_config' }" @click="navigate('sdk_node_config')">
          <span class="nav-symbol"><NavIcon name="sdk_node_config" /></span><span v-if="!sidebarCollapsed">SDK 配置</span>
        </button>
        <button class="nav-item" title="渠道应用" :class="{ active: navigation === 'channel_apps' }" @click="navigate('channel_apps')">
          <span class="nav-symbol"><NavIcon name="channel_apps" /></span><span v-if="!sidebarCollapsed">渠道应用</span>
        </button>
        <button class="nav-item" title="服务管理" :class="{ active: navigation === 'sdk_services' }" @click="navigate('sdk_services')">
          <span class="nav-symbol"><NavIcon name="sdk_services" /></span><span v-if="!sidebarCollapsed">服务管理</span>
        </button>
        <button class="nav-item" title="事件管理" :class="{ active: navigation === 'event_catalog' }" @click="navigate('event_catalog')">
          <span class="nav-symbol"><NavIcon name="event_catalog" /></span><span v-if="!sidebarCollapsed">事件管理</span>
        </button>
        <button class="nav-item" title="事件记录" :class="{ active: navigation === 'event_records' }" @click="navigate('event_records')">
          <span class="nav-symbol"><NavIcon name="event_records" /></span><span v-if="!sidebarCollapsed">事件记录</span>
        </button>
        <button class="nav-item" title="聊天监控" :class="{ active: navigation === 'chat_monitor' }" @click="navigate('chat_monitor')">
          <span class="nav-symbol"><NavIcon name="chat_monitor" /></span><span v-if="!sidebarCollapsed">聊天监控</span>
        </button>
        <button class="nav-item" title="订单管理" :class="{ active: navigation === 'orders' }" @click="navigate('orders')">
          <span class="nav-symbol"><NavIcon name="orders" /></span><span v-if="!sidebarCollapsed">订单管理</span>
        </button>
        <button class="nav-item" title="发行平台模拟" :class="{ active: navigation === 'platform_simulator' }" @click="navigate('platform_simulator')">
          <span class="nav-symbol"><NavIcon name="platform_simulator" /></span><span v-if="!sidebarCollapsed">发行平台模拟</span>
        </button>
        <div v-if="!sidebarCollapsed" class="group-title">运营分析</div>
        <button class="nav-item" title="实时监控" :class="{ active: navigation === 'analytics_realtime' }" @click="navigate('analytics_realtime')">
          <span class="nav-symbol"><NavIcon name="analytics_realtime" /></span><span v-if="!sidebarCollapsed">实时监控</span>
        </button>
        <button class="nav-item" title="核心大盘" :class="{ active: navigation === 'analytics_dashboard' }" @click="navigate('analytics_dashboard')">
          <span class="nav-symbol"><NavIcon name="analytics_dashboard" /></span><span v-if="!sidebarCollapsed">核心大盘</span>
        </button>
        <button class="nav-item" title="留存分析" :class="{ active: navigation === 'analytics_retention' }" @click="navigate('analytics_retention')">
          <span class="nav-symbol"><NavIcon name="analytics_retention" /></span><span v-if="!sidebarCollapsed">留存分析</span>
        </button>
        <button class="nav-item" title="LTV 分析" :class="{ active: navigation === 'analytics_ltv' }" @click="navigate('analytics_ltv')">
          <span class="nav-symbol"><NavIcon name="analytics_ltv" /></span><span v-if="!sidebarCollapsed">LTV 分析</span>
        </button>
        <button class="nav-item" title="渠道与营收" :class="{ active: navigation === 'analytics_revenue' }" @click="navigate('analytics_revenue')">
          <span class="nav-symbol"><NavIcon name="analytics_revenue" /></span><span v-if="!sidebarCollapsed">渠道与营收</span>
        </button>
        <button class="nav-item" title="行为与流失" :class="{ active: navigation === 'analytics_behavior' }" @click="navigate('analytics_behavior')">
          <span class="nav-symbol"><NavIcon name="analytics_behavior" /></span><span v-if="!sidebarCollapsed">行为与流失</span>
        </button>
        <button class="nav-item" title="口径手册与导出" :class="{ active: navigation === 'analytics_dictionary' }" @click="navigate('analytics_dictionary')">
          <span class="nav-symbol"><NavIcon name="analytics_dictionary" /></span><span v-if="!sidebarCollapsed">口径手册与导出</span>
        </button>
        <div v-if="!sidebarCollapsed" class="group-title">系统与文档</div>
        <button class="nav-item" title="系统说明" :class="{ active: navigation === 'about' }" @click="navigate('about')">
          <span class="nav-symbol"><NavIcon name="about" /></span><span v-if="!sidebarCollapsed">系统说明</span>
        </button>
        <button class="nav-item" title="接口文档" @click="openDoc('index.html')">
          <span class="nav-symbol"><NavIcon name="api_doc" /></span><span v-if="!sidebarCollapsed">接口文档</span>
        </button>
        <button class="nav-item" title="开发运维手册" @click="openDoc('guide.html')">
          <span class="nav-symbol"><NavIcon name="ops_doc" /></span><span v-if="!sidebarCollapsed">开发运维手册</span>
        </button>
      </nav>
      <div class="sidebar-bottom">
        <button class="collapse-button" :title="sidebarCollapsed ? '展开导航' : '收起导航'" @click="sidebarCollapsed = !sidebarCollapsed">
          <NavIcon :name="sidebarCollapsed ? 'expand' : 'collapse'" />
          <span v-if="!sidebarCollapsed">收起导航</span>
        </button>
        <small v-if="!sidebarCollapsed">配置中心 · V2</small>
      </div>
    </aside>
    <div class="main" :class="{ 'panel-workspace': panelPages.includes(navigation) }">
      <header class="topbar">
        <div class="topbar-heading">
          <div class="topbar-breadcrumb">研发中台 / <span>{{ currentSection }}</span></div>
          <strong>{{ currentTitle }}</strong>
        </div>
        <div class="top-right">
          <div class="topbar-game-group">
            <span class="topbar-game-label">当前游戏</span>
            <el-select :model-value="currentGameId" @change="switchGame" :loading="gamesLoading" filterable placeholder="选择游戏"
                       class="topbar-game-switcher" name="admin-game-switcher" autocomplete="off">
              <el-option v-for="game in games" :key="game.id" :value="game.id"
                         :label="game.name + (game.marketType ? ' · ' + gameMarketLabels[game.marketType] : '')" />
            </el-select>
            <el-tag v-if="activeGame?.marketType" size="small" type="info" effect="plain">{{ gameMarketLabels[activeGame.marketType] }}</el-tag>
          </div>
          <el-button :loading="updating" @click="refreshAll">刷新</el-button>
          <el-button @click="logout">退出</el-button>
        </div>
      </header>
      <div class="page-content">
        <GameOverview v-if="navigation === 'overview'" :game-id="currentGameId" @navigate="navigate" />
        <div v-show="navigation === 'nodes'" class="workspace-shell">
          <ConfigWorkspace :game-id="currentGameId" @changed="refreshAll" @open-sdk-config="openSDKConfig" />
        </div>
        <ChannelAppPage v-if="navigation === 'channel_apps'" :game-id="currentGameId" @changed="refreshAll" />
        <SDKNodeConfigPage v-if="navigation === 'sdk_node_config'" :game-id="currentGameId" :focus-node-id="sdkFocusNodeId" />
        <SDKServicePage v-if="navigation === 'sdk_services'" />
        <EventCatalogPage v-if="navigation === 'event_catalog'" />
        <EventRecordsPage v-if="navigation === 'event_records'" :game-id="currentGameId" @navigate="navigate" />
        <ChatMonitorPage v-if="navigation === 'chat_monitor'" :game-id="currentGameId" @navigate="navigate" />
        <SubscriberPage v-if="navigation === 'subscribers'" />
        <OrderPage v-if="navigation === 'orders'" :game-id="currentGameId" />
        <PlatformSimulatorPage v-if="navigation === 'platform_simulator'" :game-id="currentGameId" />
        <AnalyticsShell
          v-if="navigation === 'analytics_realtime'"
          :adapter="analyticsHostAdapter"
          page="realtime"
          :host-game-id="currentGameId"
          hide-game-selector
        />
        <AnalyticsShell
          v-if="navigation === 'analytics_dashboard'"
          :adapter="analyticsHostAdapter"
          page="dashboard"
          :host-game-id="currentGameId"
          hide-game-selector
        />
        <AnalyticsShell
          v-if="navigation === 'analytics_retention'"
          :adapter="analyticsHostAdapter"
          page="retention"
          :host-game-id="currentGameId"
          hide-game-selector
        />
        <AnalyticsShell
          v-if="navigation === 'analytics_ltv'"
          :adapter="analyticsHostAdapter"
          page="ltv"
          :host-game-id="currentGameId"
          hide-game-selector
        />
        <AnalyticsShell
          v-if="navigation === 'analytics_revenue'"
          :adapter="analyticsHostAdapter"
          page="revenue"
          :host-game-id="currentGameId"
          hide-game-selector
        />
        <AnalyticsShell
          v-if="navigation === 'analytics_behavior'"
          :adapter="analyticsHostAdapter"
          page="behavior"
          :host-game-id="currentGameId"
          hide-game-selector
        />
        <AnalyticsShell
          v-if="navigation === 'analytics_dictionary'"
          :adapter="analyticsHostAdapter"
          page="dictionary"
          :host-game-id="currentGameId"
          hide-game-selector
        />
        <main v-if="navigation === 'about'" class="mp-page mp-page-narrow">
          <div class="mp-page-header">
            <div>
              <h1>系统说明</h1>
              <p>配置中心目录结构、接入认证及运营模块概览。</p>
            </div>
          </div>
          <section class="mp-surface mp-surface--padded">
            <el-descriptions :column="1" border>
              <el-descriptions-item label="当前游戏">{{ activeGame?.name ?? '未选择' }}</el-descriptions-item>
              <el-descriptions-item label="运营地区">{{ activeGame?.marketType ? gameMarketLabels[activeGame.marketType] : '—' }}</el-descriptions-item>
              <el-descriptions-item label="配置树层级">游戏 → 大区 → 区服组；渠道应用归属游戏，通过绑定关联区服组，公共配置支持环境覆盖。</el-descriptions-item>
              <el-descriptions-item label="聊天归档与监控">role_chat 事件独立归档至专用聊天表，支持多维检索、实时盯屏与 CSV 导出。</el-descriptions-item>
            </el-descriptions>
            <el-alert title="管理页面使用密钥签名认证；仍需通过 HTTPS 和受控网关访问。"
                      type="warning" show-icon :closable="false" style="margin-top: 16px" />
          </section>
        </main>
      </div>
    </div>
  </div>
</template>
