<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { analyticsApi, extractErrorMessage } from '../../api/client'
import type { CohortType, GlobalContextState, LTVCell, LTVCohortPayload } from '../../types/analytics'
import { formatInt, formatPercent, formatYuan, formatYuanFromCent, saveBlob } from '../../utils/format'

const props = defineProps<{ ctx: GlobalContextState; authenticated: boolean }>()

const cohortType = ref<CohortType>('new_reg')
const loading = ref(false)
const exporting = ref(false)
const data = ref<LTVCohortPayload | null>(null)
let seq = 0

const horizons = computed(() => data.value?.horizons ?? [1, 2, 3, 4, 5, 6, 7, 14, 30])
const rows = computed(() => data.value ? [{ ...data.value.summary, cohort_date: '汇总(加权)' }, ...data.value.rows] : [])

function getCell(cells: LTVCell[], day: number): LTVCell | undefined {
  return cells.find(c => c.day === day)
}

async function load() {
  if (!props.authenticated || !props.ctx.gameId) return
  const curSeq = ++seq
  loading.value = true
  try {
    const res = await analyticsApi.getLtvCohort({
      game_id: props.ctx.gameId,
      env: props.ctx.env || undefined,
      channel_app_ids: props.ctx.channelAppIds,
      server_ids: props.ctx.serverIds,
      start_date: props.ctx.dateRange[0],
      end_date: props.ctx.dateRange[1],
      cohort_type: cohortType.value
    })
    if (curSeq !== seq) return
    data.value = res
  } catch (err) {
    if (curSeq !== seq) return
    ElMessage.error(extractErrorMessage(err, '加载 LTV 分群失败'))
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
      report: 'ltv_cohort',
      start_date: props.ctx.dateRange[0],
      end_date: props.ctx.dateRange[1],
      cohort_type: cohortType.value
    })
    saveBlob(res.blob, res.filename)
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '导出 LTV 失败'))
  } finally {
    exporting.value = false
  }
}

watch(() => [props.authenticated, props.ctx.gameId, props.ctx.env, props.ctx.channelAppIds.join(','), props.ctx.serverIds.join(','), props.ctx.dateRange[0], props.ctx.dateRange[1], cohortType.value], () => { void load() }, { immediate: true })
defineExpose({ reload: load })
</script>

<template>
  <section class="aw-panel">
    <div class="aw-panel-head">
      <div class="aw-toolbar">
        <el-radio-group v-model="cohortType" size="small">
          <el-radio-button value="new_reg">新增注册</el-radio-button>
          <el-radio-button value="all_create">全部创角</el-radio-button>
          <el-radio-button value="rolling_reg">滚服创角</el-radio-button>
        </el-radio-group>
      </div>
      <el-button size="small" :loading="exporting" @click="handleExport">导出 CSV</el-button>
    </div>
    <div class="aw-panel-body" style="padding: 0;">
      <el-table :data="rows" v-loading="loading" size="small" border max-height="560" style="width: 100%;">
        <el-table-column prop="cohort_date" label="分群日期" width="114" fixed="left" />
        <el-table-column prop="cohort_size" label="规模" width="80" align="right" fixed="left"><template #default="{ row }"><span class="aw-num">{{ formatInt(row.cohort_size) }}</span></template></el-table-column>
        <el-table-column prop="pay_rate" label="付费率" width="82" align="right" fixed="left"><template #default="{ row }"><span class="aw-num">{{ formatPercent(row.pay_rate) }}</span></template></el-table-column>
        <el-table-column v-for="d in horizons" :key="d" :label="`LTV${d}`" min-width="82" align="right">
          <template #default="{ row }">
            <span class="aw-num" :style="{ color: getCell(row.cells, d)?.matured ? 'var(--aw-ink)' : '#94a3b8' }">
              {{ getCell(row.cells, d)?.matured && getCell(row.cells, d)?.ltv_yuan !== null ? `¥${formatYuan(getCell(row.cells, d)?.ltv_yuan)}` : '—' }}
            </span>
          </template>
        </el-table-column>
        <el-table-column label="累计充值" width="108" align="right">
          <template #default="{ row }"><span class="aw-num">¥{{ formatYuanFromCent(row.total?.revenue_cent) }}</span></template>
        </el-table-column>
      </el-table>
    </div>
  </section>
</template>
