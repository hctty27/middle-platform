<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { analyticsApi, extractErrorMessage } from '../../api/client'
import type { GlobalContextState, RegionOption, ServerGroupOption, ServerOption } from '../../types/analytics'
import {
  formatServerRangeTag,
  groupServers,
  mergeServerRange,
  savedServerLabel,
  serverGroupHeading,
  serverName
} from '../../utils/filters'

const MAX_DISCRETE_SERVER_IDS = 200
const RENDER_STEP = 60

const props = defineProps<{
  ctx: GlobalContextState
  regions: RegionOption[]
  serverGroups: ServerGroupOption[]
  servers: ServerOption[]
  serversTruncated: boolean
  loading: boolean
  showServerPicker: boolean
}>()

const emit = defineEmits<{
  'toggle-test': [value: boolean]
}>()

const searchText = ref('')
const searching = ref(false)
const searchResults = ref<ServerOption[] | null>(null)
const renderLimit = ref(RENDER_STEP)
const nameCache = ref<Map<string, string>>(new Map())

const rangeGroupId = ref<number | null>(null)
const rangeFrom = ref<number | undefined>(undefined)
const rangeTo = ref<number | undefined>(undefined)

let searchTimer: number | null = null
let searchSeq = 0
let searchController: AbortController | null = null

const includeEnv = computed(() => props.ctx.env === 'all')

const metaGroupOptions = computed(() => {
  const regionMap = new Map(props.regions.map(r => [r.id, r]))
  return props.serverGroups
    .filter(g => regionMap.has(g.region_id))
    .filter(g => !props.ctx.regionIds.length || props.ctx.regionIds.includes(g.region_id))
    .filter(g => !props.ctx.serverGroupIds.length || props.ctx.serverGroupIds.includes(g.id))
    .map(g => {
      const r = regionMap.get(g.region_id)!
      const env: 'prod' | 'test' = r.env_type === 'test' ? 'test' : 'prod'
      return {
        id: g.id,
        region_id: g.region_id,
        env,
        label: serverGroupHeading(env, g.region_id, g.id, props.regions, props.serverGroups, includeEnv.value)
      }
    })
})

const activeRangeGroup = computed(() =>
  metaGroupOptions.value.find(g => g.id === rangeGroupId.value) ?? metaGroupOptions.value[0] ?? null
)

watch(metaGroupOptions, list => {
  if (!list.length) {
    rangeGroupId.value = null
    return
  }
  if (!list.some(g => g.id === rangeGroupId.value)) {
    rangeGroupId.value = list[0].id
  }
}, { immediate: true })

watch(() => [props.servers, searchResults.value], () => {
  const next = new Map(nameCache.value)
  for (const s of props.servers) next.set(s.server_key, serverName(s))
  for (const s of searchResults.value ?? []) next.set(s.server_key, serverName(s))
  nameCache.value = next
}, { immediate: true })

watch(() => [props.ctx.gameId, props.ctx.env, props.ctx.regionIds, props.ctx.serverGroupIds, props.ctx.channelAppIds], () => {
  cancelSearch()
  searchText.value = ''
  searchResults.value = null
  renderLimit.value = RENDER_STEP
}, { deep: true })

function cancelSearch() {
  if (searchTimer !== null) {
    window.clearTimeout(searchTimer)
    searchTimer = null
  }
  searchSeq++
  searchController?.abort()
  searchController = null
  searching.value = false
}

onBeforeUnmount(cancelSearch)

watch(searchText, raw => {
  renderLimit.value = RENDER_STEP
  if (searchTimer !== null) {
    window.clearTimeout(searchTimer)
    searchTimer = null
  }
  const q = raw.trim()
  if (!q || !props.ctx.gameId) {
    searchSeq++
    searchController?.abort()
    searchController = null
    searchResults.value = null
    searching.value = false
    return
  }
  searchTimer = window.setTimeout(() => void runRemoteSearch(q), 280)
})

async function runRemoteSearch(q: string) {
  if (!props.ctx.gameId) return
  searchController?.abort()
  const controller = new AbortController()
  searchController = controller
  const curSeq = ++searchSeq
  searching.value = true
  try {
    const res = await analyticsApi.getFilters({
      game_id: props.ctx.gameId,
      env: props.ctx.env,
      region_ids: props.ctx.regionIds,
      server_group_ids: props.ctx.serverGroupIds,
      channel_app_ids: props.ctx.channelAppIds,
      server_q: q
    }, { signal: controller.signal })
    if (curSeq !== searchSeq) return
    searchResults.value = res.servers ?? []
  } catch (err) {
    if (controller.signal.aborted || curSeq !== searchSeq) return
    ElMessage.error(extractErrorMessage(err, '搜索区服失败'))
  } finally {
    if (curSeq === searchSeq) searching.value = false
  }
}

const activeList = computed(() => searchResults.value ?? props.servers)
const displayedServers = computed(() => activeList.value.slice(0, renderLimit.value))
const remainingCount = computed(() => Math.max(0, activeList.value.length - displayedServers.value.length))
const groupedList = computed(() => groupServers(displayedServers.value, props.regions, props.serverGroups, includeEnv.value, searchResults.value === null))

const selectedIds = computed(() => props.ctx.serverIds ?? [])
const selectedRanges = computed(() => props.ctx.serverRanges ?? [])
const selectedIdSet = computed(() => new Set(selectedIds.value))
const hasServerFilter = computed(() => selectedIds.value.length > 0 || selectedRanges.value.length > 0)

const buttonActive = computed(() =>
  props.ctx.env === 'all' || (props.showServerPicker && hasServerFilter.value)
)

const buttonLabel = computed(() => {
  const parts: string[] = []
  if (props.ctx.env === 'all') parts.push('含测试')
  if (props.showServerPicker) {
    if (selectedRanges.value.length) parts.push(`${selectedRanges.value.length} 区间`)
    if (selectedIds.value.length) parts.push(`${selectedIds.value.length} 服`)
  }
  return parts.length ? `更多（${parts.join(' · ')}）` : '更多'
})

function displayTagForServerId(key: string) {
  return nameCache.value.get(key) || savedServerLabel(key, props.regions, props.serverGroups)
}

function displayTagForRange(rng: string) {
  return formatServerRangeTag(rng, props.regions, props.serverGroups, metaGroupOptions.value.length > 1, includeEnv.value)
}

function applyRange() {
  const group = activeRangeGroup.value
  if (!group) return
  if (rangeFrom.value === undefined || rangeTo.value === undefined || !Number.isInteger(rangeFrom.value) || !Number.isInteger(rangeTo.value) || rangeFrom.value < 0 || rangeTo.value < 0) {
    ElMessage.warning('请输入非负整数起止服号')
    return
  }
  const from = BigInt(rangeFrom.value)
  const to = BigInt(rangeTo.value)
  const lo = from <= to ? from : to
  const hi = from <= to ? to : from
  const merged = mergeServerRange(selectedRanges.value, {
    env: group.env,
    region_id: group.region_id,
    server_group_id: group.id,
    from: lo,
    to: hi
  })
  if (merged.length > MAX_DISCRETE_SERVER_IDS) {
    ElMessage.warning(`单次最多添加 ${MAX_DISCRETE_SERVER_IDS} 段区间`)
    return
  }
  props.ctx.serverRanges = merged
}

function removeRange(rng: string) {
  props.ctx.serverRanges = selectedRanges.value.filter(item => item !== rng)
}

function toggleServer(key: string, checked: boolean) {
  const next = new Set(selectedIds.value)
  if (checked) {
    if (!next.has(key) && next.size >= MAX_DISCRETE_SERVER_IDS) {
      ElMessage.warning(`离散单服最多选择 ${MAX_DISCRETE_SERVER_IDS} 项，请改用区间`)
      return
    }
    next.add(key)
  } else {
    next.delete(key)
  }
  props.ctx.serverIds = Array.from(next)
}

function removeServerId(key: string) {
  props.ctx.serverIds = selectedIds.value.filter(item => item !== key)
}

function isGroupAllSelected(items: ServerOption[]) {
  return items.length > 0 && items.every(s => selectedIdSet.value.has(s.server_key))
}

function toggleGroupVisible(items: ServerOption[]) {
  const next = new Set(selectedIds.value)
  const allChecked = isGroupAllSelected(items)
  for (const s of items) {
    if (allChecked) next.delete(s.server_key)
    else {
      if (!next.has(s.server_key) && next.size >= MAX_DISCRETE_SERVER_IDS) {
        ElMessage.warning(`离散单服最多选择 ${MAX_DISCRETE_SERVER_IDS} 项，请改用区间`)
        break
      }
      next.add(s.server_key)
    }
  }
  props.ctx.serverIds = Array.from(next)
}

function clearServers() {
  props.ctx.serverIds = []
  props.ctx.serverRanges = []
}

function resetAll() {
  cancelSearch()
  searchText.value = ''
  searchResults.value = null
  rangeFrom.value = undefined
  rangeTo.value = undefined
  if (props.ctx.env === 'all') {
    emit('toggle-test', false)
  }
  clearServers()
}
</script>

<template>
  <el-popover trigger="click" placement="bottom-start" :width="showServerPicker ? 500 : 280" popper-class="aw-more-popper">
    <template #reference>
      <el-button size="small" :type="buttonActive ? 'primary' : 'default'" plain>{{ buttonLabel }}</el-button>
    </template>

    <div class="aw-more-panel">
      <div class="aw-more-head">
        <span class="aw-more-title">更多筛选</span>
        <el-button link size="small" @click="resetAll">重置</el-button>
      </div>

      <el-checkbox
        :model-value="ctx.env === 'all'"
        size="small"
        style="margin-right: 0;"
        @change="emit('toggle-test', Boolean($event))"
      >
        包含测试服
      </el-checkbox>

      <template v-if="showServerPicker">
        <div class="aw-more-section aw-more-section--border">
          <div v-if="activeRangeGroup" class="aw-more-range">
            <div class="aw-more-range-head">
              <span>服号区间</span>
              <el-select
                v-if="metaGroupOptions.length > 1"
                v-model="rangeGroupId"
                size="small"
                filterable
                :teleported="false"
                aria-label="区间所属区服组"
                style="width: 210px;"
              >
                <el-option v-for="g in metaGroupOptions" :key="g.id" :value="g.id" :label="g.label" />
              </el-select>
              <span v-else class="aw-more-range-group">{{ activeRangeGroup.label }}</span>
            </div>
            <div class="aw-more-range-row">
              <el-input-number
                v-model="rangeFrom"
                size="small"
                :min="0"
                :precision="0"
                :controls="false"
                placeholder="起始服号"
                aria-label="起始服号"
                style="flex: 1; min-width: 100px;"
              />
              <span class="aw-more-range-sep">至</span>
              <el-input-number
                v-model="rangeTo"
                size="small"
                :min="0"
                :precision="0"
                :controls="false"
                placeholder="结束服号"
                aria-label="结束服号"
                style="flex: 1; min-width: 100px;"
              />
              <el-button size="small" type="primary" @click="applyRange">应用区间</el-button>
            </div>
          </div>

          <el-input
            v-model="searchText"
            size="small"
            clearable
            placeholder="搜索服名或服号"
            aria-label="搜索区服"
          />

          <div v-loading="loading || searching" class="aw-more-groups">
            <div v-if="!groupedList.length" class="aw-more-empty">暂无匹配区服</div>
            <div v-for="g in groupedList" :key="g.key" class="aw-more-group">
              <div class="aw-more-group-head">
                <span>{{ g.label }}</span>
                <el-button link type="primary" size="small" @click="toggleGroupVisible(g.servers)">
                  {{ isGroupAllSelected(g.servers) ? '取消当前' : '勾选当前' }}
                </el-button>
              </div>
              <div class="aw-more-group-grid">
                <el-checkbox
                  v-for="s in g.servers"
                  :key="s.server_key"
                  :model-value="selectedIdSet.has(s.server_key)"
                  size="small"
                  class="aw-more-server-item"
                  @change="toggleServer(s.server_key, Boolean($event))"
                >
                  <span class="aw-more-server-name" :title="serverName(s)">{{ serverName(s) }}</span>
                </el-checkbox>
              </div>
            </div>
            <div v-if="remainingCount > 0" class="aw-more-load-more">
              <el-button link type="primary" size="small" @click="renderLimit += RENDER_STEP">
                显示更多（{{ remainingCount }}）
              </el-button>
            </div>
          </div>

          <div v-if="hasServerFilter" class="aw-more-tags">
            <span class="aw-more-tags-label">已选</span>
            <el-tag
              v-for="rng in selectedRanges"
              :key="`r:${rng}`"
              size="small"
              closable
              @close="removeRange(rng)"
            >
              {{ displayTagForRange(rng) }}
            </el-tag>
            <el-tag
              v-for="id in selectedIds.slice(0, 8)"
              :key="`s:${id}`"
              size="small"
              type="info"
              closable
              @close="removeServerId(id)"
            >
              {{ displayTagForServerId(id) }}
            </el-tag>
            <el-tag v-if="selectedIds.length > 8" size="small" type="info">
              +{{ selectedIds.length - 8 }}
            </el-tag>
            <el-button link size="small" @click="clearServers">清空</el-button>
          </div>
        </div>
      </template>
    </div>
  </el-popover>
</template>
