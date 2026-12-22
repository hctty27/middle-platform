<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { analyticsApi, extractErrorMessage } from '../../api/client'
import type {
  CohortType,
  EntityType,
  GlobalContextState,
  RetentionCell,
  RetentionCohortPayload,
  RetentionPayBucketPayload,
  RetentionType
} from '../../types/analytics'
import { formatInt, formatPercent, saveBlob } from '../../utils/format'

const props = defineProps<{
  ctx: GlobalContextState
  authenticated: boolean
}>()

const viewMode = ref<'cohort' | 'pay_buckets'>('cohort')
const entityType = ref<EntityType>('open_id')
const retentionType = ref<RetentionType>('active')
const cohortType = ref<CohortType>('new_reg')

const loading = ref(false)
const exporting = ref(false)
const cohortData = ref<RetentionCohortPayload | null>(null)
const bucketData = ref<RetentionPayBucketPayload | null>(null)
let seq = 0

const horizons = computed<number[]>(() =>
  (viewMode.value === 'cohort' ? cohortData.value?.horizons : bucketData.value?.horizons) ?? [1, 2, 3, 4, 5, 6, 7, 14, 30]
)

const cohortRows = computed(() => {
  if (!cohortData.value) return []
  return [{ ...cohortData.value.summary, cohort_date: '汇总(加权)' }, ...cohortData.value.rows]
})

const bucketRows = computed(() => {
  if (!bucketData.value) return []
  return [...bucketData.value.rows, bucketData.value.summary]
})

function heatStyle(cell: RetentionCell | undefined): Record<string, string> {
  if (!cell || !cell.matured || cell.rate === null) {
    return { background: '#f8fafc', color: '#94a3b8' }
  }
  const v = Math.max(0, Math.min(100, cell.rate))
  const alpha = 0.06 + (v / 100) * 0.34
  return {
    background: `rgba(29, 78, 216, ${alpha.toFixed(3)})`,
    color: v >= 55 ? '#0f172a' : '#1e293b'
  }
}

function getCell(cells: RetentionCell[], day: number): RetentionCell | undefined {
  return cells.find(c => c.day === day)
}

async function load() {
  if (!props.authenticated || !props.ctx.gameId) return
  const curSeq = ++seq
  loading.value = true
  try {
    const params = {
      game_id: props.ctx.gameId,
      env: props.ctx.env || undefined,
      channel_app_ids: props.ctx.channelAppIds,
      server_ids: props.ctx.serverIds,
      start_date: props.ctx.dateRange[0],
      end_date: props.ctx.dateRange[1],
      cohort_type: cohortType.value,
      entity_type: entityType.value,
      retention_type: retentionType.value
    }
    if (viewMode.value === 'cohort') {
      const res = await analyticsApi.getRetentionCohort(params)
      if (curSeq !== seq) return
      cohortData.value = res
    } else {
      const res = await analyticsApi.getRetentionPayBuckets(params)
      if (curSeq !== seq) return
      bucketData.value = res
    }
  } catch (err) {
    if (curSeq !== seq) return
    ElMessage.error(extractErrorMessage(err, '加载留存分析失败'))
  } finally {
    if (curSeq === seq) loading.value = false
  }
}

async function handleExport() {
  if (!props.ctx.gameId) return
  exporting.value = true
  try {
    const res = await analyticsApi.downloadExportCSV({
      game_id: props.ctx.gameId,
      env: props.ctx.env || undefined,
      channel_app_ids: props.ctx.channelAppIds,
      server_ids: props.ctx.serverIds,
      report: viewMode.value === 'cohort' ? 'retention_cohort' : 'retention_pay_buckets',
      start_date: props.ctx.dateRange[0],
      end_date: props.ctx.dateRange[1],
      cohort_type: cohortType.value,
      entity_type: entityType.value,
      retention_type: retentionType.value
    })
    saveBlob(res.blob, res.filename)
    ElMessage.success(`已导出 ${res.filename}`)
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '导出留存报表失败'))
  } finally {
    exporting.value = false
  }
}

watch(
  () => [
    props.authenticated,
    props.ctx.gameId,
    props.ctx.env,
    props.ctx.channelAppIds.join(','),
    props.ctx.serverIds.join(','),
    props.ctx.dateRange[0],
    props.ctx.dateRange[1],
    viewMode.value,
    entityType.value,
    retentionType.value,
    cohortType.value
  ],
  () => { void load() },
  { immediate: true }
)

defineExpose({ reload: load })
</script>

<template>
  <div style="display: flex; flex-direction: column; gap: 12px;">
    <section class="aw-panel">
      <div class="aw-panel-head" style="flex-wrap: wrap;">
        <div class="aw-toolbar">
          <div class="aw-tabs">
            <button type="button" class="aw-tab-btn" :class="{ 'is-active': viewMode === 'cohort' }" @click="viewMode = 'cohort'">日期热力矩阵</button>
            <button type="button" class="aw-tab-btn" :class="{ 'is-active': viewMode === 'pay_buckets' }" @click="viewMode = 'pay_buckets'">付费区间分层留存</button>
          </div>
          <el-radio-group v-model="entityType" size="small">
            <el-radio-button value="open_id">按账号 (open_id)</el-radio-button>
            <el-radio-button value="role_id">按角色 (role_id)</el-radio-button>
          </el-radio-group>
          <el-radio-group v-model="retentionType" size="small">
            <el-radio-button value="active">活跃留存</el-radio-button>
            <el-radio-button value="paying_active">付费用户活跃留存</el-radio-button>
            <el-radio-button value="paying_repurchase">付费复购留存</el-radio-button>
          </el-radio-group>
          <el-select v-model="cohortType" size="small" style="width: 118px;">
            <el-option value="new_reg" label="新增注册" />
            <el-option value="all_create" label="全部创角" />
            <el-option value="rolling_reg" label="滚服创角" />
          </el-select>
        </div>
        <el-button size="small" :loading="exporting" @click="handleExport">导出 CSV</el-button>
      </div>

      <div class="aw-panel-body" style="padding: 0;">
        <el-table v-if="viewMode === 'cohort'" :data="cohortRows" v-loading="loading" size="small" border style="width: 100%;" max-height="560">
          <el-table-column prop="cohort_date" label="分群日期" width="118" fixed="left" />
          <el-table-column prop="cohort_size" label="分群规模" width="90" align="right" fixed="left">
            <template #default="{ row }"><span class="aw-num">{{ formatInt(row.cohort_size) }}</span></template>
          </el-table-column>
          <el-table-column v-for="d in horizons" :key="d" :label="`D${d}`" min-width="88" align="right">
            <template #default="{ row }">
              <div class="aw-ret-cell" :style="heatStyle(getCell(row.cells, d))">
                <span>{{ getCell(row.cells, d)?.matured && getCell(row.cells, d)?.rate !== null ? formatPercent(getCell(row.cells, d)?.rate) : '—' }}</span>
                <span v-if="getCell(row.cells, d)?.matured" class="aw-ret-sub">{{ getCell(row.cells, d)?.retained }}/{{ getCell(row.cells, d)?.base }}</span>
              </div>
            </template>
          </el-table-column>
        </el-table>

        <el-table v-else :data="bucketRows" v-loading="loading" size="small" border style="width: 100%;" max-height="560">
          <el-table-column prop="bucket_label" label="D0 累计充值区间" width="142" fixed="left" />
          <el-table-column prop="cohort_size" label="分群规模" width="90" align="right" fixed="left">
            <template #default="{ row }"><span class="aw-num">{{ formatInt(row.cohort_size) }}</span></template>
          </el-table-column>
          <el-table-column prop="share_pct" label="人数占比" width="88" align="right" fixed="left">
            <template #default="{ row }"><span class="aw-num">{{ formatPercent(row.share_pct) }}</span></template>
          </el-table-column>
          <el-table-column v-for="d in horizons" :key="d" :label="`D${d}`" min-width="88" align="right">
            <template #default="{ row }">
              <div class="aw-ret-cell" :style="heatStyle(getCell(row.cells, d))">
                <span>{{ getCell(row.cells, d)?.matured && getCell(row.cells, d)?.rate !== null ? formatPercent(getCell(row.cells, d)?.rate) : '—' }}</span>
                <span v-if="getCell(row.cells, d)?.matured" class="aw-ret-sub">{{ getCell(row.cells, d)?.retained }}/{{ getCell(row.cells, d)?.base }}</span>
              </div>
            </template>
          </el-table-column>
        </el-table>
      </div>
    </section>

    <div style="font-size: 12px; color: var(--aw-ink-3); padding: 0 2px;">
      说明：未到期分群显示 — 且不参与加权汇总。付费区间按 D0（分群当日）累计实付金额分为 8 档无断层区间（0元 / 0.01-6 / 7-49 / 50-100 / 101-200 / 201-500 / 501-1000 / 1000+）。
    </div>
  </div>
</template>
