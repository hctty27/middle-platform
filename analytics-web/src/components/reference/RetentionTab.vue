<script setup lang="ts">
import { can } from '../../auth/authStore'
import { computed, ref } from 'vue'
import { useReferenceQuery } from './useReferenceQuery'
import { ElMessage } from 'element-plus'
import { analyticsApi, extractErrorMessage } from '../../api/client'
import type {
  CohortType,
  EntityType,
  GlobalContextState,
  RetentionCell,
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

const exporting = ref(false)
const { data, loading, error, reload } = useReferenceQuery(
  props,
  () => ({
    view: viewMode.value,
    cohort_type: cohortType.value,
    entity_type: entityType.value,
    retention_type: retentionType.value
  }),
  async filter => filter.view === 'cohort'
    ? { cohort: await analyticsApi.getRetentionCohort(filter) }
    : { buckets: await analyticsApi.getRetentionPayBuckets(filter) },
  err => extractErrorMessage(err, '加载留存分析失败')
)
const cohortData = computed(() => data.value?.cohort)
const bucketData = computed(() => data.value?.buckets)
const isRoleMode = computed(() => entityType.value === 'role_id')

const horizons = computed<number[]>(() =>
  (viewMode.value === 'cohort' ? cohortData.value?.horizons : bucketData.value?.horizons) ?? [1, 2, 3, 4, 5, 6, 7, 14, 30]
)

const cohortRows = computed(() => {
  if (!cohortData.value) return []
  return [{ ...cohortData.value.summary, cohort_date: '汇总(加权)' }, ...cohortData.value.rows]
})

const bucketRows = computed(() => {
  if (!bucketData.value) return []
  return [bucketData.value.summary, ...bucketData.value.rows]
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

defineExpose({ reload })
</script>

<template>
  <div class="aw-fill-col">
    <div v-if="error" class="aw-reference-error" role="alert" style="flex-shrink: 0;">{{ error }}</div>

    <div class="aw-toolbar" style="justify-content: space-between; flex-shrink: 0;">
      <div class="aw-toolbar" style="gap: 10px;">
        <el-radio-group v-model="entityType" size="small">
          <el-radio-button value="open_id">按账号 (open_id)</el-radio-button>
          <el-radio-button value="role_id">按角色 (role_id)</el-radio-button>
        </el-radio-group>
        <span style="font-size: 12px; color: var(--aw-ink-3);">
          {{ isRoleMode
            ? '当前按角色维度统计 · 新增注册取账号首创角色，滚服/全部创角按角色归属'
            : '当前默认按账号注册维度统计（与核心大盘/LTV一致）· 付费分层按 D0 首日累计实付分 8 档' }}
        </span>
      </div>
      <el-button v-if="can('report.export')" size="small" :loading="exporting" @click="handleExport">导出 CSV</el-button>
    </div>

    <section class="aw-panel aw-panel--compact aw-panel-fill">
      <div class="aw-panel-head" style="flex-wrap: wrap;">
        <div class="aw-toolbar">
          <div class="aw-tabs">
            <button type="button" class="aw-tab-btn" :class="{ 'is-active': viewMode === 'cohort' }" @click="viewMode = 'cohort'">日期热力矩阵</button>
            <button type="button" class="aw-tab-btn" :class="{ 'is-active': viewMode === 'pay_buckets' }" @click="viewMode = 'pay_buckets'">付费区间分层留存</button>
          </div>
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
      </div>

      <div class="aw-panel-body aw-table-fill">
        <el-table
          v-if="viewMode === 'cohort'"
          :data="cohortRows"
          :row-class-name="({ row, rowIndex }: { row: any; rowIndex: number }) => (rowIndex === 0 && String(row?.cohort_date ?? '').includes('汇总') ? 'aw-row-summary' : '')"
          v-loading="loading"
          size="small"
          border
          height="100%"
          style="width: 100%;"
        >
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

        <el-table
          v-else
          :data="bucketRows"
          :row-class-name="({ rowIndex }: { rowIndex: number }) => (rowIndex === 0 ? 'aw-row-summary' : '')"
          v-loading="loading"
          size="small"
          border
          height="100%"
          style="width: 100%;"
        >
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

    <div style="font-size: 12px; color: var(--aw-ink-3); padding: 0 2px; flex-shrink: 0;">
      说明：未到期分群显示 — 且不参与加权汇总。付费区间按 D0（分群当日）累计实付金额分为 8 档无断层区间（0元 / 0.01-6 / 7-49 / 50-100 / 101-200 / 201-500 / 501-1000 / 1000+）。
    </div>
  </div>
</template>
