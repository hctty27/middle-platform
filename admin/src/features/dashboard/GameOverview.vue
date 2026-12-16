<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { nodeApi } from '../../api/nodeApi'
import { apiErrorMessage } from '../../api/http'
import { focusNodeId, focusNodeRequest } from '../../app/gameContext'
import { regionEnvLabels } from '../nodes/types'
import type { NodeSummary, RegionEnvType } from '../nodes/types'

const props = defineProps<{ gameId: number | null }>()
const emit = defineEmits<{ navigate: [page: 'nodes' | 'channel_apps' | 'chat_monitor' | 'orders'] }>()
const regions = ref<NodeSummary[]>([])
const total = ref(0)
const busy = ref(false)
const filter = ref<RegionEnvType | ''>('')
const visible = computed(() => filter.value ? regions.value.filter(x => x.envType === filter.value) : regions.value)
function enterRegion(id: number) {
  focusNodeId.value = id
  focusNodeRequest.value++
  emit('navigate', 'nodes')
}
let requestId = 0

async function load() {
  const id = ++requestId
  if (!props.gameId) { regions.value = []; total.value = 0; return }
  busy.value = true
  try {
    const [tree, page] = await Promise.all([
      nodeApi.getTreeChildren(props.gameId),
      nodeApi.getChildren({ parentId: props.gameId, page: 1, size: 1, keyword: '' })
    ])
    if (id === requestId) { regions.value = tree.data; total.value = page.data.total }
  } catch (error) {
    if (id === requestId) ElMessage.error(apiErrorMessage(error, '加载大区概览失败'))
  } finally {
    if (id === requestId) busy.value = false
  }
}
watch(() => props.gameId, () => void load(), { immediate: true })
</script>

<template>
  <main class="mp-page">
    <div class="mp-page-header">
      <div>
        <h1>游戏配置概览</h1>
        <p>从当前游戏进入大区、区服组和渠道应用管理，减少重复切换。</p>
      </div>
      <el-button type="primary" @click="focusNodeId = null; focusNodeRequest++; emit('navigate', 'nodes')">进入配置管理</el-button>
    </div>
    <div class="mp-kpi-grid mp-kpi-grid--3">
      <div class="mp-kpi-card mp-kpi-card--primary">
        <span>大区总数</span>
        <strong>{{ total }}</strong>
        <small>当前游戏全部大区</small>
      </div>
      <div class="mp-kpi-card mp-kpi-card--success">
        <span>正式服大区</span>
        <strong>{{ regions.filter(x => x.envType === 'prod').length }}</strong>
        <small>正式环境节点</small>
      </div>
      <div class="mp-kpi-card mp-kpi-card--warning">
        <span>测试服大区</span>
        <strong>{{ regions.filter(x => x.envType === 'test').length }}</strong>
        <small>测试及提审环境节点</small>
      </div>
    </div>
    <section class="overview-panel" v-loading="busy">
      <div class="section-heading">
        <div>
          <h2>大区列表</h2>
          <p class="muted">快速定位当前游戏下的不同环境</p>
        </div>
        <el-select v-model="filter" clearable placeholder="全部环境" style="width: 160px">
          <el-option v-for="(label, key) in regionEnvLabels" :key="key" :label="label" :value="key" />
        </el-select>
      </div>
      <el-empty v-if="!gameId" description="请先在顶部选择游戏" />
      <el-empty v-else-if="!busy && !visible.length" description="暂无匹配的大区" />
      <div v-else class="region-grid">
        <button v-for="region in visible" :key="region.id" class="region-tile" @click="enterRegion(region.id)">
          <div class="region-tile-top">
            <strong>{{ region.name }}</strong>
            <el-tag size="small" :type="region.envType === 'prod' ? 'success' : region.envType === 'test' ? 'warning' : 'primary'">
              {{ region.envType ? regionEnvLabels[region.envType] : '未分类' }}
            </el-tag>
          </div>
          <div><span class="mp-code">{{ region.code }}</span></div>
          <div class="region-tile-footer">
            <span>大区节点 #{{ region.id }}</span>
            <span>进入区服组</span>
          </div>
        </button>
      </div>
    </section>
    <div class="quick-links">
      <button @click="focusNodeId = null; focusNodeRequest++; emit('navigate', 'nodes')">
        <strong>配置管理</strong>
        <span>游戏、大区与区服组层级维护</span>
      </button>
      <button @click="emit('navigate', 'channel_apps')">
        <strong>渠道应用</strong>
        <span>渠道参数、环境绑定与服务开关</span>
      </button>
      <button @click="emit('navigate', 'chat_monitor')">
        <strong>聊天监控</strong>
        <span>玩家发言实时盯屏、溯源与导出</span>
      </button>
      <button @click="emit('navigate', 'orders')">
        <strong>订单管理</strong>
        <span>支付订单状态、统计与人工发货</span>
      </button>
    </div>
  </main>
</template>
