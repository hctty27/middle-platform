<script setup lang="ts">
// 配置工作区负责展示懒加载目录树、直属子项列表和节点编辑抽屉。
// 数据加载、并发控制及表单状态集中交由 useNodeWorkspace 管理。
import { ref, watch } from 'vue'
import type { LoadFunction } from 'element-plus'
import { ElMessage } from 'element-plus'
import { nodeApi } from './api/nodeApi'
import { apiErrorMessage } from './api/http'
import { currentGameId, focusNodeId, focusNodeRequest } from './app/gameContext'
import type { NodeType, NodeMatch, NodeRecord, RegionEnvType, GameMarketType } from './features/nodes/types'
import { regionEnvLabels, gameMarketLabels } from './features/nodes/types'

function envLabel(env: RegionEnvType | null | undefined) {
  return env ? regionEnvLabels[env] : '未分类'
}
// 环境类型仅影响展示标签，不参与数据过滤或后端写入校验。
function envTagType(env: RegionEnvType | null | undefined): 'success' | 'warning' | 'primary' | 'info' {
  return env === 'prod' ? 'success' : env === 'test' ? 'warning' : 'info'
}
import { useNodeWorkspace } from './features/nodes/composables/useNodeWorkspace'
import NodeEditor from './features/nodes/components/NodeEditor.vue'
import ConfigSchemaEditor from './components/ConfigSchemaEditor.vue'
import GroupBindings from './features/nodes/components/GroupBindings.vue'

const props = defineProps<{ gameId: number | null }>()
const emit = defineEmits<{ changed: []; 'open-sdk-config': [nodeId: number] }>()
const { selectById, labels, nextType, treeProps, treeRef, treeScrollRef, treeVersion, restoredExpandedKeys, searchWord, searchMatches, searchLoading, selected, breadcrumbs, children, childTotal, childPage, childSize, childSearch, regionFilter, onRegionFilterChange, childrenLoading, drawerVisible, creating, detailLoading, saving, form, gameOptions, nextLabel, editorTitle, loadTree, onExpand, onCollapse, onTreeClick, onSearchInput, openMatch, openChild, navigateBreadcrumb, onChildSearch, onPageChange, openEditor, openCreate, beforeDrawerClose, closeEditor, save, removeNode, refresh } = useNodeWorkspace(emit)

const activeTab = ref<'list' | 'config' | 'info'>('list')
const nodeDetail = ref<NodeRecord | null>(null)
const nodeDetailLoading = ref(false)
let nodeDetailSequence = 0

watch(() => selected.value?.id, async id => {
  const sequence = ++nodeDetailSequence
  nodeDetail.value = null
  activeTab.value = 'list'
  if (!id) return
  nodeDetailLoading.value = true
  try {
    const result = await nodeApi.getNode(id)
    if (sequence === nodeDetailSequence) nodeDetail.value = result.data
  } finally {
    if (sequence === nodeDetailSequence) nodeDetailLoading.value = false
  }
}, { immediate: true })

async function saveAndRefresh() {
  await save()
  if (!drawerVisible.value && selected.value) {
    const id = selected.value.id
    const sequence = ++nodeDetailSequence
    try {
      const result = await nodeApi.getNode(id)
      if (sequence === nodeDetailSequence) nodeDetail.value = result.data
    } catch (error) { ElMessage.warning(apiErrorMessage(error, '已保存，但配置预览刷新失败')) }
  }
}

// 游戏切换与概览页跳转均直接定位目标节点。
// 当前工作台仅显示选中游戏的三级目录，跨游戏搜索仍可定位。
const loadTreeScoped: LoadFunction = (node, resolve, reject) => {
  if (node.level > 0) return loadTree(node, resolve, reject)
  if (!props.gameId) { resolve([]); return }
  void nodeApi.getTreeChildren(0).then(response => resolve(response.data.filter(game => game.id === props.gameId)))
    .catch((error) => { ElMessage.error(apiErrorMessage(error, '加载游戏目录失败')); reject() })
}
function openSearchMatch(match: NodeMatch) {
  const gameId = match.path[0]?.id
  if (gameId && gameId !== props.gameId) {
    currentGameId.value = gameId
    focusNodeId.value = match.node.id
    focusNodeRequest.value++
    searchWord.value = ''
    onSearchInput()
    return
  }
  void openMatch(match)
}
let focusSequence = 0
watch(() => [props.gameId, focusNodeRequest.value], async ([gameId]) => {
  const nodeId = focusNodeId.value
  const targetId = Number(nodeId ?? gameId ?? 0)
  if (!targetId) return
  ++focusSequence
  await selectById(targetId)
}, { immediate: true })
</script>

<template>
  <main class="workspace">
    <!-- 目录树只展示游戏、大区和区服组；渠道应用独立管理。 -->
    <section class="tree-panel">
      <div class="panel-title">
        <strong>配置目录</strong>
        <div class="panel-actions">
          <el-button size="small" @click="refresh">刷新</el-button>
          <el-button size="small" type="primary" @click="openCreate(null)">+ 游戏</el-button>
        </div>
      </div>
      <el-input v-model="searchWord" clearable placeholder="全局搜索名称或 Code"
                name="admin-node-search" autocomplete="off"
                @input="onSearchInput" @clear="onSearchInput" />
      <div v-if="searchWord.trim()" class="tree-scroll search-results" v-loading="searchLoading">
        <div class="search-count">跨所有游戏、大区、区服组和渠道应用搜索</div>
        <el-empty v-if="!searchLoading && !searchMatches.length" description="无匹配节点" :image-size="75" />
        <button v-for="match in searchMatches" :key="match.node.id" class="search-result"
                @click="openSearchMatch(match)">
          <span class="search-result-title">{{ match.node.name }}
            <el-tag size="small" type="info">{{ labels[match.node.nodeType] }}</el-tag>
            <el-tag v-if="match.node.nodeType === 'game' && match.node.marketType" size="small" type="info">{{ gameMarketLabels[match.node.marketType] }}</el-tag>
            <el-tag v-if="match.node.nodeType === 'region'" size="small" :type="envTagType(match.node.envType)">{{ envLabel(match.node.envType) }}</el-tag>
          </span>
          <small>{{ match.path.map(item => item.name).join(' / ') }}</small>
          <small class="mp-mono">Code: {{ match.node.code }}</small>
        </button>
      </div>
      <div v-show="!searchWord.trim()" ref="treeScrollRef" class="tree-scroll">
        <el-tree :key="treeVersion + '-' + gameId" ref="treeRef" node-key="id" lazy :load="loadTreeScoped"
                 :props="treeProps" :default-expanded-keys="restoredExpandedKeys"
                 :auto-expand-parent="false"
                 :current-node-key="selected?.id" highlight-current
                 :expand-on-click-node="false" @node-click="onTreeClick"
                 @node-expand="onExpand" @node-collapse="onCollapse">
          <template #default="{ data }">
            <span class="node-row">
              <span class="node-name" :title="data.name">{{ data.name }}</span>
              <el-tag size="small" effect="plain" type="info">{{ labels[data.nodeType as NodeType] }}</el-tag>
              <el-tag v-if="data.nodeType === 'game' && data.marketType" size="small" type="info">{{ gameMarketLabels[data.marketType as GameMarketType] }}</el-tag>
              <el-tag v-if="data.nodeType === 'region'" size="small" :type="envTagType(data.envType)">{{ envLabel(data.envType) }}</el-tag>
            </span>
          </template>
        </el-tree>
      </div>
      <div class="tree-hint">目录共三级；渠道应用请使用左侧「渠道应用」页面统一管理。</div>
    </section>

    <!-- 右侧展示当前节点及直属子项，避免一次渲染整棵配置树。 -->
    <section class="editor-panel">
      <div class="page-crumbs" v-if="breadcrumbs.length">
        <el-breadcrumb separator="/">
          <el-breadcrumb-item v-for="(item, index) in breadcrumbs" :key="item.id">
            <button class="crumb-button" :class="{ current: index === breadcrumbs.length - 1 }"
                    @click="navigateBreadcrumb(index)">{{ item.name }}</button>
          </el-breadcrumb-item>
        </el-breadcrumb>
      </div>
      <div v-if="!selected" class="empty-workspace">
        <el-empty description="从左侧选择一个节点，或直接搜索名称 / Code" />
      </div>
      <template v-else>
        <div class="node-heading">
          <div>
            <div class="node-heading-title">
              <h2>{{ selected.name }}</h2>
              <el-tag :type="selected.status === 1 ? 'success' : 'info'" effect="plain">
                {{ selected.status === 1 ? '已启用' : '已停用' }}
              </el-tag>
              <el-tag v-if="selected.nodeType === 'game' && selected.marketType" type="info">{{ gameMarketLabels[selected.marketType] }}</el-tag>
              <el-tag v-if="selected.nodeType === 'region'" :type="envTagType(selected.envType)">{{ envLabel(selected.envType) }}</el-tag>
            </div>
            <div class="node-meta">
              <span>{{ labels[selected.nodeType] }}</span>
              <span class="mp-code">ID {{ selected.id }}</span>
              <span class="mp-code">{{ selected.code }}</span>
            </div>
          </div>
          <div class="panel-actions">
            <el-button @click="openEditor(selected)">查看 / 编辑</el-button>
            <el-button type="danger" plain @click="removeNode(selected)">删除</el-button>
          </div>
        </div>
        <el-tabs v-model="activeTab" class="node-detail-tabs">
          <el-tab-pane :label="selected.nodeType === 'game' ? '大区列表' : selected.nodeType === 'region' ? '区服组列表' : '渠道绑定'" name="list" />
          <el-tab-pane label="业务配置" name="config" />
          <el-tab-pane label="基本信息" name="info" />
        </el-tabs>
        <div v-if="activeTab === 'list'" class="node-child-pane">
        <div class="children-toolbar">
          <div>
            <strong>{{ selected.nodeType === 'server_group' ? '渠道绑定' : nextLabel + '列表' }}</strong>
            <span v-if="selected.nodeType !== 'server_group'" class="muted">共 {{ childTotal }} 条</span>
          </div>
          <div class="children-tools" v-if="selected.nodeType === 'game' || selected.nodeType === 'region'">
            <el-select v-if="selected.nodeType === 'game'" v-model="regionFilter" placeholder="全部大区类型"
                       clearable @change="onRegionFilterChange" style="width: 140px">
              <el-option v-for="(label, key) in regionEnvLabels" :key="key" :label="label" :value="key" />
            </el-select>
            <el-input v-model="childSearch" clearable placeholder="筛选直属子项"
                      name="admin-child-search" autocomplete="off" @input="onChildSearch" />
            <el-button type="primary" @click="openCreate(selected)">+ 新增{{ nextLabel }}</el-button>
          </div>
        </div>
        <GroupBindings v-if="selected.nodeType === 'server_group'" :key="selected.id"
          :game-id="breadcrumbs[0]?.id ?? selected.id" :group-id="selected.id" @changed="emit('changed')" />
        <template v-if="selected.nodeType !== 'server_group'">
          <div class="children-table">
            <el-table v-loading="childrenLoading" :data="children" stripe height="100%"
                      empty-text="暂无子项" @row-click="openChild">
              <el-table-column prop="name" label="名称" min-width="180" show-overflow-tooltip />
              <el-table-column prop="code" label="Code" min-width="145" show-overflow-tooltip>
                <template #default="{ row }">
                  <span class="mp-mono">{{ row.code }}</span>
                </template>
              </el-table-column>
              <el-table-column v-if="selected.nodeType === 'game'" label="大区类型" width="110">
                <template #default="{ row }">
                  <el-tag size="small" :type="envTagType(row.envType)">{{ envLabel(row.envType) }}</el-tag>
                </template>
              </el-table-column>
              <el-table-column label="状态" width="92">
                <template #default="{ row }">
                  <el-tag :type="row.status === 1 ? 'success' : 'info'" effect="plain" size="small">
                    {{ row.status === 1 ? '启用' : '停用' }}
                  </el-tag>
                </template>
              </el-table-column>
              <el-table-column label="操作" width="154" fixed="right">
                <template #default="{ row }">
                  <el-button link type="primary" @click.stop="openChild(row)">进入</el-button>
                  <el-button link @click.stop="openEditor(row)">编辑</el-button>
                  <el-button link type="danger" @click.stop="removeNode(row)">删除</el-button>
                </template>
              </el-table-column>
            </el-table>
          </div>
          <el-pagination v-if="childTotal > childSize" class="children-pagination"
                         :current-page="childPage" :page-size="childSize" :total="childTotal"
                         layout="total, prev, pager, next" @current-change="onPageChange" />
        </template>

        </div>
        <div v-else-if="activeTab === 'config'" class="node-detail-content" v-loading="nodeDetailLoading">
          <div class="section-heading"><div><h3>基础节点配置</h3>
            <p class="muted">这里只管理配置中心的基础 JSON；SDK 密钥、适配器及回调地址在「SDK 配置」中维护。</p></div>
            <div class="panel-actions">
              <el-button v-if="selected.nodeType === 'game' || selected.nodeType === 'region'"
                         @click="emit('open-sdk-config', selected.id)">编辑 SDK 配置</el-button>
              <el-button @click="openEditor(selected)">编辑基础配置</el-button>
            </div></div>
          <ConfigSchemaEditor :model-value="nodeDetail?.config ?? '{}'" :node-type="selected.nodeType" scope="base" readonly />
        </div>
        <div v-else class="node-detail-content" v-loading="nodeDetailLoading">
          <el-descriptions :column="1" border>
            <el-descriptions-item label="节点名称">{{ selected.name }}</el-descriptions-item>
            <el-descriptions-item label="业务编码">{{ selected.code }}</el-descriptions-item>
            <el-descriptions-item label="节点类型">{{ labels[selected.nodeType] }}</el-descriptions-item>
            <el-descriptions-item label="节点 ID">{{ selected.id }}</el-descriptions-item>
            <el-descriptions-item label="运营地区" v-if="selected.nodeType === 'game'">{{ selected.marketType ? gameMarketLabels[selected.marketType] : '未设置' }}</el-descriptions-item>
            <el-descriptions-item label="大区环境" v-if="selected.nodeType === 'region'">{{ envLabel(selected.envType) }}</el-descriptions-item>
            <el-descriptions-item label="状态">{{ selected.status ? '已启用' : '已停用' }}</el-descriptions-item>
            <el-descriptions-item label="备注">{{ nodeDetail?.remark || '—' }}</el-descriptions-item>
          </el-descriptions>
        </div>
      </template>
    </section>

    <NodeEditor v-model:visible="drawerVisible" :title="editorTitle"
                :detail-loading="detailLoading" :saving="saving" :creating="creating"
                :form="form" :game-options="gameOptions" :labels="labels" :before-close="beforeDrawerClose"
                @cancel="closeEditor" @save="saveAndRefresh" />
  </main>
</template>
