<script setup lang="ts">
import { can } from '../../auth/authStore'
import { computed, ref } from 'vue'
import { useReferenceQuery } from './useReferenceQuery'
import { ElMessage } from 'element-plus'
import { analyticsApi, extractErrorMessage } from '../../api/client'
import type { CohortType, EntityType, GlobalContextState, LTVCell } from '../../types/analytics'
import { formatInt, formatMultiple, formatPercent, formatYuan, formatYuanFromCent, saveBlob } from '../../utils/format'

const props = defineProps<{ ctx: GlobalContextState; authenticated: boolean }>()

const COMMON_HORIZONS = new Set([1, 2, 3, 4, 5, 6, 7, 14, 30, 60, 90, 180, 360])

const viewMode = ref<'cohort' | 'pay_buckets'>('cohort')
const entityType = ref<EntityType>('open_id')
const cohortType = ref<CohortType>('new_reg')
const horizonPreset = ref<'common' | 'full'>('common')
const hideUnmatured = ref(true)
const exporting = ref(false)

const { data, loading, error, reload } = useReferenceQuery(
  props,
  () => ({
    view: viewMode.value,
    cohort_type: cohortType.value,
    entity_type: entityType.value
  }),
  async filter => filter.view === 'cohort'
    ? { cohort: await analyticsApi.getLtvCohort(filter) }
    : { buckets: await analyticsApi.getLtvPayBuckets(filter) },
  err => extractErrorMessage(err, '加载累计 LTV 失败')
)

const cohortData = computed(() => data.value?.cohort)
const bucketData = computed(() => data.value?.buckets)
const isRoleMode = computed(() => entityType.value === 'role_id')

const allHorizons = computed<number[]>(() =>
  (viewMode.value === 'cohort' ? cohortData.value?.horizons : bucketData.value?.horizons) ?? [1, 2, 3, 4, 5, 6, 7, 14, 30]
)

const summaryCells = computed<LTVCell[]>(() =>
  (viewMode.value === 'cohort' ? cohortData.value?.summary?.cells : bucketData.value?.summary?.cells) ?? []
)

const visibleHorizons = computed<number[]>(() => {
  const base = horizonPreset.value === 'common'
    ? allHorizons.value.filter(d => COMMON_HORIZONS.has(d))
    : allHorizons.value
  if (!hideUnmatured.value || !summaryCells.value.length) {
    return base
  }
  const maturedSet = new Set(summaryCells.value.filter(c => c.matured).map(c => c.day))
  const filtered = base.filter(d => maturedSet.has(d))
  return filtered.length > 0 ? filtered : base.slice(0, 7)
})

const cohortRows = computed(() => {
  if (!cohortData.value) return []
  return [{ ...cohortData.value.summary, cohort_date: '汇总(加权)' }, ...cohortData.value.rows]
})

const bucketRows = computed(() => {
  if (!bucketData.value) return []
  return [bucketData.value.summary, ...bucketData.value.rows]
})

function getCell(cells: LTVCell[] | undefined, day: number): LTVCell | undefined {
  return cells?.find(c => c.day === day)
}

function ltvHeatStyle(cell: LTVCell | undefined): Record<string, string> {
  if (!cell || !cell.matured || cell.ltv_yuan === null) {
    return { background: '#f8fafc', color: '#94a3b8' }
  }
  if (cell.multiple === null || cell.multiple <= 1) {
    return { background: 'transparent', color: 'var(--aw-ink)' }
  }
  const intensity = Math.min(1, (cell.multiple - 1) / 4)
  const alpha = 0.04 + intensity * 0.16
  return {
    background: `rgba(29, 78, 216, ${alpha.toFixed(3)})`,
    color: 'var(--aw-ink)'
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
      report: viewMode.value === 'cohort' ? 'ltv_cohort' : 'ltv_pay_buckets',
      start_date: props.ctx.dateRange[0],
      end_date: props.ctx.dateRange[1],
      cohort_type: cohortType.value,
      entity_type: entityType.value
    })
    saveBlob(res.blob, res.filename)
    ElMessage.success(`已导出 ${res.filename}`)
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '导出 LTV 失败'))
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
            ? '当前按角色维度统计 · 新增注册取账号首创角色，倍数以 D0 首日付费为基准'
            : '当前默认按账号注册维度统计（与核心大盘/留存一致）· 倍数以 D0 首日付费为基准，支持至 LTV600' }}
        </span>
      </div>
      <el-button v-if="can('report.export')" size="small" :loading="exporting" @click="handleExport">导出 CSV</el-button>
    </div>

    <section class="aw-panel aw-panel--compact aw-panel-fill">
      <div class="aw-panel-head" style="flex-wrap: wrap;">
        <div class="aw-toolbar">
          <div class="aw-tabs">
            <button type="button" class="aw-tab-btn" :class="{ 'is-active': viewMode === 'cohort' }" @click="viewMode = 'cohort'">日期分群矩阵</button>
            <button type="button" class="aw-tab-btn" :class="{ 'is-active': viewMode === 'pay_buckets' }" @click="viewMode = 'pay_buckets'">付费区间分层 LTV</button>
          </div>
          <el-select v-model="cohortType" size="small" style="width: 112px;">
            <el-option value="new_reg" label="新增注册" />
            <el-option value="all_create" label="全部创角" />
            <el-option value="rolling_reg" label="滚服创角" />
          </el-select>
        </div>
        <div class="aw-toolbar">
          <el-radio-group v-model="horizonPreset" size="small">
            <el-radio-button value="common">常用节点</el-radio-button>
            <el-radio-button value="full">完整 600 天</el-radio-button>
          </el-radio-group>
          <el-checkbox v-model="hideUnmatured" size="small">隐藏未到期列</el-checkbox>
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
          <el-table-column prop="cohort_date" label="分群日期" width="114" fixed="left" />
          <el-table-column prop="cohort_size" label="规模" width="80" align="right" fixed="left">
            <template #default="{ row }"><span class="aw-num">{{ formatInt(row.cohort_size) }}</span></template>
          </el-table-column>
          <el-table-column prop="pay_rate" label="付费率" width="80" align="right" fixed="left">
            <template #default="{ row }"><span class="aw-num">{{ formatPercent(row.pay_rate) }}</span></template>
          </el-table-column>
          <el-table-column prop="d0_revenue_cent" label="首日充值" width="98" align="right">
            <template #default="{ row }"><span class="aw-num">¥{{ formatYuanFromCent(row.d0_revenue_cent) }}</span></template>
          </el-table-column>
          <el-table-column v-for="d in visibleHorizons" :key="d" :label="`LTV${d}`" min-width="92" align="right">
            <template #default="{ row }">
              <div class="aw-ltv-cell" :style="ltvHeatStyle(getCell(row.cells, d))">
                <span class="aw-ltv-val">
                  {{ getCell(row.cells, d)?.matured && getCell(row.cells, d)?.ltv_yuan !== null ? `¥${formatYuan(getCell(row.cells, d)?.ltv_yuan)}` : '—' }}
                </span>
                <span
                  v-if="getCell(row.cells, d)?.matured"
                  class="aw-ltv-mul"
                  :class="{ 'is-empty': getCell(row.cells, d)?.multiple === null || getCell(row.cells, d)?.multiple === undefined }"
                >
                  {{ formatMultiple(getCell(row.cells, d)?.multiple) }}
                </span>
              </div>
            </template>
          </el-table-column>
          <el-table-column label="累计LTV / 倍数" width="112" align="right">
            <template #default="{ row }">
              <div class="aw-ltv-cell" :style="ltvHeatStyle(row.total)">
                <span class="aw-ltv-val">
                  {{ row.total?.matured && row.total?.ltv_yuan !== null ? `¥${formatYuan(row.total?.ltv_yuan)}` : '—' }}
                </span>
                <span
                  v-if="row.total?.matured"
                  class="aw-ltv-mul"
                  :class="{ 'is-empty': row.total?.multiple === null || row.total?.multiple === undefined }"
                >
                  {{ formatMultiple(row.total?.multiple) }}
                </span>
              </div>
            </template>
          </el-table-column>
          <el-table-column label="累计充值" width="108" align="right">
            <template #default="{ row }"><span class="aw-num">¥{{ formatYuanFromCent(row.total?.revenue_cent) }}</span></template>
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
          <el-table-column prop="cohort_size" label="分群规模" width="88" align="right" fixed="left">
            <template #default="{ row }"><span class="aw-num">{{ formatInt(row.cohort_size) }}</span></template>
          </el-table-column>
          <el-table-column prop="share_pct" label="人数占比" width="84" align="right" fixed="left">
            <template #default="{ row }"><span class="aw-num">{{ formatPercent(row.share_pct) }}</span></template>
          </el-table-column>
          <el-table-column prop="d0_revenue_cent" label="首日充值(D0)" width="106" align="right">
            <template #default="{ row }"><span class="aw-num">¥{{ formatYuanFromCent(row.d0_revenue_cent) }}</span></template>
          </el-table-column>
          <el-table-column v-for="d in visibleHorizons" :key="d" :label="`LTV${d}`" min-width="92" align="right">
            <template #default="{ row }">
              <div class="aw-ltv-cell" :style="ltvHeatStyle(getCell(row.cells, d))">
                <span class="aw-ltv-val">
                  {{ getCell(row.cells, d)?.matured && getCell(row.cells, d)?.ltv_yuan !== null ? `¥${formatYuan(getCell(row.cells, d)?.ltv_yuan)}` : '—' }}
                </span>
                <span
                  v-if="getCell(row.cells, d)?.matured"
                  class="aw-ltv-mul"
                  :class="{ 'is-empty': getCell(row.cells, d)?.multiple === null || getCell(row.cells, d)?.multiple === undefined }"
                >
                  {{ formatMultiple(getCell(row.cells, d)?.multiple) }}
                </span>
              </div>
            </template>
          </el-table-column>
          <el-table-column label="累计LTV / 倍数" width="112" align="right">
            <template #default="{ row }">
              <div class="aw-ltv-cell" :style="ltvHeatStyle(row.total)">
                <span class="aw-ltv-val">
                  {{ row.total?.matured && row.total?.ltv_yuan !== null ? `¥${formatYuan(row.total?.ltv_yuan)}` : '—' }}
                </span>
                <span
                  v-if="row.total?.matured"
                  class="aw-ltv-mul"
                  :class="{ 'is-empty': row.total?.multiple === null || row.total?.multiple === undefined }"
                >
                  {{ formatMultiple(row.total?.multiple) }}
                </span>
              </div>
            </template>
          </el-table-column>
          <el-table-column label="累计充值" width="108" align="right">
            <template #default="{ row }"><span class="aw-num">¥{{ formatYuanFromCent(row.total?.revenue_cent) }}</span></template>
          </el-table-column>
        </el-table>
      </div>
    </section>

    <div style="font-size: 12px; color: var(--aw-ink-3); padding: 0 2px; flex-shrink: 0;">
      说明：倍数 = LTV_N / LTV1（以 D0 首日付费为基准，汇总行严格按同成熟期日期对齐首日分母）。付费区间与留存分析同口径，按 D0 当日累计实付分 8 档（0元档无首日付费，倍数显示 —，仍展示后续转化 LTV）<template v-if="can('report.export')">；导出 CSV 包含完整 600 天节点</template>。
    </div>
  </div>
</template>
