<script setup lang="ts">
import { ref } from 'vue'
import { ElMessage } from 'element-plus'
import { analyticsApi, extractErrorMessage } from '../../api/client'
import type {
  CohortType,
  EntityType,
  ExportReportType,
  GlobalContextState,
  ProductGranularity,
  RawTableType,
  RetentionType
} from '../../types/analytics'
import { contextFilter, datedFilter, serverScopeNote } from '../../utils/filters'
import { saveBlob } from '../../utils/format'

const props = defineProps<{
  mode: 'raw' | 'reports'
  isSso: boolean
  ctx: GlobalContextState
}>()

const bundling = ref(false)
const rawLoading = ref<Record<string, boolean>>({})

const exportReport = ref<ExportReportType>('revenue_products')
const exportCohortType = ref<CohortType>('new_reg')
const exportEntityType = ref<EntityType>('open_id')
const exportRetentionType = ref<RetentionType>('active')
const exportGranularity = ref<ProductGranularity>('summary')
const exporting = ref(false)

const rawTables: Array<{ table: RawTableType; title: string; pk: string; desc: string }> = [
  { table: 'v_roles', title: '角色/用户宽表 (roles.csv)', pk: '(env, role_id)', desc: '同时包含账号 open_id 与角色 role_id、创角/末活时间、等级、VIP、关卡、累计充值(元)' },
  { table: 'v_orders', title: '成功充值订单表 (orders.csv)', pk: 'order_id', desc: '已去重成功支付订单，含商品 ID/名称、实付金额(元)、支付时间、区服与账号角色' },
  { table: 'v_daily_activity', title: '每日活跃宽表 (daily_activity.csv)', pk: '(env, stat_date, ch, srv, open_id)', desc: '按日×渠道×创角服×账号汇总登录次数、在线时长(秒/分钟)、最高等级/关卡' },
  { table: 'v_server_open', title: '开服记录表 (server_open.csv)', pk: '(env, region_id, server_group_id, server_id)', desc: `区服名称、开服时间、合服/开服类型。请按完整主键关联同号服。${serverScopeNote}` }
]

const reportOptions: Array<{ value: ExportReportType; label: string; desc: string }> = [
  { value: 'overview_daily', label: '核心大盘日报', desc: '含新增付费率 / 新户 ARPU / ARPPU / 10m与30m留存' },
  { value: 'retention_cohort', label: '分群留存矩阵', desc: '支持按账号/角色、活跃/付费活跃/复购留存导出' },
  { value: 'retention_pay_buckets', label: '付费区间分层留存', desc: '8 档 D0 累计充值分层 D1-D30 留存' },
  { value: 'revenue_products', label: '商品/礼包营收明细', desc: '支持汇总或按日导出，含次数/人数/金额占比' },
  { value: 'ltv_cohort', label: '累计 LTV 分群', desc: 'LTV1-LTV30 与累计充值' },
  { value: 'channel_revenue', label: '渠道营收汇总', desc: '渠道 DAU、新增、营收占比、付费率' },
  { value: 'monthly_revenue', label: '月度营收趋势', desc: '按所选日期覆盖的整月与渠道包拆分营收指标' },
  { value: 'behavior_levels', label: '等级分布与流失', desc: '等级段角色占比与流失率' },
  { value: 'behavior_stages', label: '关卡推进漏斗', desc: '按关卡编号统计到达与滞留' },
  { value: 'behavior_professions', label: '职业分布与付费', desc: '职业创角占比及付费表现' }
]

async function downloadBundle() {
  if (!props.ctx.gameId) { ElMessage.warning('请先在顶部选择游戏'); return }
  bundling.value = true
  try {
    const res = await analyticsApi.downloadAiBundle(datedFilter(props.ctx))
    saveBlob(res.blob, res.filename)
    ElMessage.success(`已导出 AI 分析包 ${res.filename}`)
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '导出 AI 分析包失败'))
  } finally {
    bundling.value = false
  }
}

async function downloadRaw(table: RawTableType) {
  if (!props.ctx.gameId) { ElMessage.warning('请先在顶部选择游戏'); return }
  rawLoading.value[table] = true
  try {
    const res = await analyticsApi.downloadRawCSV({ ...datedFilter(props.ctx), table })
    saveBlob(res.blob, res.filename)
    ElMessage.success(`已导出 ${res.filename}`)
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '导出明细底表失败'))
  } finally {
    rawLoading.value[table] = false
  }
}

async function doExport() {
  if (!props.ctx.gameId) { ElMessage.warning('请先在顶部选择游戏'); return }
  exporting.value = true
  try {
    const res = await analyticsApi.downloadExportCSV({
      ...contextFilter(props.ctx),
      report: exportReport.value,
      ...(exportReport.value === 'monthly_revenue'
        ? { start_month: props.ctx.dateRange[0].slice(0, 7), end_month: props.ctx.dateRange[1].slice(0, 7) }
        : { start_date: props.ctx.dateRange[0], end_date: props.ctx.dateRange[1] }),
      cohort_type: exportCohortType.value,
      entity_type: exportEntityType.value,
      retention_type: exportRetentionType.value,
      granularity: exportGranularity.value
    })
    saveBlob(res.blob, res.filename)
    ElMessage.success(`已导出 ${res.filename}（${res.rowCount} 行）`)
  } catch (err) {
    ElMessage.error(extractErrorMessage(err, '导出 CSV 失败'))
  } finally {
    exporting.value = false
  }
}
</script>

<template>
  <template v-if="mode === 'raw'">
    <section class="aw-panel aw-panel--accent aw-panel--compact" style="flex-shrink: 0;">
      <div class="aw-panel-head" style="flex-wrap: wrap;">
        <div>
          <div class="aw-panel-title">一键导出 AI-Ready 分析包（.zip）</div>
          <div class="aw-panel-sub">打包 4 张明细底表 CSV + 自动生成的 <span class="aw-mono">DATA_GUIDE.md</span>（仅建议小规模抽样对账，大数据量请优先走 MCP）</div>
        </div>
        <el-button type="primary" :loading="bundling" @click="downloadBundle">下载 AI 分析包 (.zip)</el-button>
      </div>
      <div class="aw-panel-body" style="font-size: 12.5px; color: var(--aw-ink-2); line-height: 1.65;">
        适用范围：顶部所选游戏 / 大区 / 区服组 / 渠道包 / 环境 / 具体区服 / 日期（单次最多 90 天）。超过行数上限或需要高频分析时，请改用「{{ isSso ? '我的 MCP' : 'MCP 接入与管控' }}」让 Agent 直接调用服务端聚合查询，避免压垮服务器或截断上下文。
      </div>
    </section>

    <section class="aw-panel">
      <div class="aw-panel-head">
        <div>
          <div class="aw-panel-title">独立明细底表流式 CSV 导出（UTF-8 BOM，上限 20 万行）</div>
          <div class="aw-panel-sub">直接查询 ClickHouse 只读语义视图</div>
        </div>
      </div>
      <div class="aw-panel-body" style="display: grid; grid-template-columns: repeat(auto-fill, minmax(340px, 1fr)); gap: 12px;">
        <div v-for="item in rawTables" :key="item.table" style="border: 1px solid var(--aw-line); border-radius: 8px; padding: 14px; background: var(--aw-surface-muted); display: flex; flex-direction: column; gap: 7px;">
          <div style="display: flex; align-items: center; justify-content: space-between; gap: 8px;">
            <div style="display: flex; align-items: center; gap: 6px; min-width: 0;">
              <span class="aw-mono" style="font-size: 11px; padding: 1px 6px; border-radius: 4px; background: var(--aw-accent-soft); color: var(--aw-accent); border: 1px solid #dbeafe; flex-shrink: 0;">{{ item.table }}</span>
              <span style="font-weight: 600; color: var(--aw-ink); overflow: hidden; text-overflow: ellipsis; white-space: nowrap;">{{ item.title }}</span>
            </div>
            <el-button size="small" plain :loading="rawLoading[item.table]" @click="downloadRaw(item.table)">下载 CSV</el-button>
          </div>
          <div class="aw-mono" style="font-size: 11px; color: var(--aw-verify);">主键：{{ item.pk }}</div>
          <div style="font-size: 12px; color: var(--aw-ink-3); line-height: 1.5;">{{ item.desc }}</div>
        </div>
      </div>
    </section>
  </template>

  <section v-else class="aw-panel">
    <div class="aw-panel-head">
      <div>
        <div class="aw-panel-title">服务端标准汇总 CSV 导出</div>
        <div class="aw-panel-sub">与参考看板 100% 同源计算</div>
      </div>
    </div>
    <div class="aw-panel-body" style="max-width: 780px;">
      <el-form label-width="110px">
        <el-form-item label="选择报表">
          <el-select v-model="exportReport" style="width: 100%;">
            <el-option v-for="item in reportOptions" :key="item.value" :value="item.value" :label="`${item.label} — ${item.desc}`" />
          </el-select>
        </el-form-item>
        <el-form-item v-if="exportReport === 'retention_cohort' || exportReport === 'retention_pay_buckets'" label="留存口径">
          <div class="aw-toolbar">
            <el-select v-model="exportEntityType" style="width: 140px;">
              <el-option value="open_id" label="按账号 (open_id)" />
              <el-option value="role_id" label="按角色 (role_id)" />
            </el-select>
            <el-select v-model="exportRetentionType" style="width: 160px;">
              <el-option value="active" label="活跃留存" />
              <el-option value="paying_active" label="付费用户活跃留存" />
              <el-option value="paying_repurchase" label="付费复购留存" />
            </el-select>
            <el-select v-model="exportCohortType" style="width: 130px;">
              <el-option value="new_reg" label="新增注册" />
              <el-option value="all_create" label="全部创角" />
              <el-option value="rolling_reg" label="滚服创角" />
            </el-select>
          </div>
        </el-form-item>
        <el-form-item v-if="exportReport === 'revenue_products'" label="统计粒度">
          <el-radio-group v-model="exportGranularity">
            <el-radio-button value="summary">汇总统计</el-radio-button>
            <el-radio-button value="daily">按日统计</el-radio-button>
          </el-radio-group>
        </el-form-item>
        <el-form-item>
          <el-button type="primary" :loading="exporting" @click="doExport">下载 CSV</el-button>
        </el-form-item>
      </el-form>
    </div>
  </section>
</template>
