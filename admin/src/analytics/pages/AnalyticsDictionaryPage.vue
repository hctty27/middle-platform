<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { analyticsErrorMessage } from '../api/client'
import { useAnalyticsApi } from '../composables/useAnalyticsContext'
import type {
  BehaviorScope,
  ChannelAppOption,
  CohortType,
  EnvOption,
  ExportReportType,
  GameOption,
  IngestStatusPayload,
  MetricDefinition,
  ServerOption
} from '../types/analytics'
import { exportCSV, formatInt, shanghaiDateString } from '../utils/format'
import AnalyticsFilterBar from '../components/AnalyticsFilterBar.vue'

const props = defineProps<{ hostGameId?: number | null }>()

const api = useAnalyticsApi()

const activeTab = ref<'metrics' | 'export' | 'status'>('metrics')

// ==================== Tab 1: 指标口径手册 ====================
const metrics = ref<MetricDefinition[]>([])
const timezone = ref('Asia/Shanghai')
const metricsLoading = ref(false)
const selectedGroup = ref('all')
const keyword = ref('')

const groupLabels: Record<string, string> = {
  realtime: '实时监控',
  scale: '规模与活跃',
  retention: '留存分析',
  ltv: '累计 LTV',
  revenue: '营收与付费',
  quality: '用户质量',
  behavior: '行为与流失'
}

const unitLabels: Record<string, string> = {
  count: '人数/次',
  yuan: '元 (CNY)',
  percent: '百分比 (%)',
  minutes: '分钟'
}

const groupTabs = computed(() => {
  const counts: Record<string, number> = {}
  for (const m of metrics.value) {
    counts[m.group] = (counts[m.group] ?? 0) + 1
  }
  const order = ['realtime', 'scale', 'retention', 'ltv', 'revenue', 'quality', 'behavior']
  const list = [{ key: 'all', label: `全部 (${metrics.value.length})` }]
  for (const g of order) {
    if (counts[g]) {
      list.push({ key: g, label: `${groupLabels[g] || g} (${counts[g]})` })
    }
  }
  return list
})

const filteredMetrics = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  return metrics.value.filter(m => {
    if (selectedGroup.value !== 'all' && m.group !== selectedGroup.value) return false
    if (!kw) return true
    return (
      m.key.toLowerCase().includes(kw) ||
      m.name.toLowerCase().includes(kw) ||
      m.short_name.toLowerCase().includes(kw) ||
      m.formula.toLowerCase().includes(kw) ||
      m.description.toLowerCase().includes(kw)
    )
  })
})

function exportMetricsCSV(): void {
  exportCSV(
    `ops_analytics_metric_dictionary_${shanghaiDateString(0)}.csv`,
    ['指标Key', '中文名称', '简称', '分组', '单位', '计算公式', '口径说明', '注意事项'],
    filteredMetrics.value.map(m => [
      m.key,
      m.name,
      m.short_name,
      groupLabels[m.group] || m.group,
      unitLabels[m.unit] || m.unit,
      m.formula,
      m.description,
      m.caveat || ''
    ])
  )
}

async function loadMetrics(): Promise<void> {
  metricsLoading.value = true
  try {
    const res = await api.getMetrics()
    metrics.value = res.metrics ?? []
    timezone.value = res.timezone || 'Asia/Shanghai'
  } catch (err) {
    ElMessage.error(analyticsErrorMessage(err, '加载指标口径字典失败'))
  } finally {
    metricsLoading.value = false
  }
}

// ==================== Tab 2: 报表导出中心 ====================
const games = ref<GameOption[]>([])
const envs = ref<EnvOption[]>([
  { value: '', label: '全部环境' },
  { value: 'prod', label: '正式服 (prod)' },
  { value: 'test', label: '测试服 (test)' },
  { value: 'review', label: '提审服 (review)' }
])
const channelApps = ref<ChannelAppOption[]>([])
const servers = ref<ServerOption[]>([])
const gameId = ref<number | null>(null)
const env = ref('')
const channelAppIds = ref<number[]>([])
const serverIds = ref<string[]>([])
const dateRange = ref<[string, string]>([shanghaiDateString(-29), shanghaiDateString(0)])
const filtersLoading = ref(false)

const cohortType = ref<CohortType>('new_reg')
const monthWindow = ref(6)
const behaviorScope = ref<BehaviorScope>('created')
const churnDays = ref(7)
const bucketSize = ref(10)
const downloadingKey = ref<string | null>(null)

interface ExportHistoryItem {
  time: string
  label: string
  filename: string
  rows: number
  sizeText: string
  status: '成功' | '失败'
}
const exportHistory = ref<ExportHistoryItem[]>([])

const reportCatalog: Array<{
  report: ExportReportType
  title: string
  desc: string
  tag: string
}> = [
  { report: 'overview_daily', title: '核心大盘每日明细', desc: '含 DAU、新增注册、滚服、充值、付费率、ARPU/ARPPU、PCU/ACU 及跨日精确去重汇总行。', tag: '日期范围' },
  { report: 'retention_cohort', title: '留存分群矩阵', desc: 'D1~D7 / D14 / D30 留存率及精确分子/分母，未到期自动留空，附带加权汇总行。', tag: '分群口径' },
  { report: 'ltv_cohort', title: '累计 LTV 分群矩阵', desc: 'LTV1~LTV7 / LTV14 / LTV30 及至今累计 LTV 与分群付费率，人民币元计价。', tag: '分群口径' },
  { report: 'channel_revenue', title: '渠道包营收对比', desc: '各渠道包活跃、注册、滚服、营收、占比、新注付费率与 ARPU/ARPPU，含去重总计。', tag: '日期范围' },
  { report: 'monthly_revenue', title: '月度渠道营收账单', desc: '按月输出全局精确去重月度汇总行与各渠道包月度拆解账单。', tag: '按月回溯' },
  { report: 'behavior_levels', title: '角色等级分布与流失（全量）', desc: '无分页截断全量导出全部等级段的角色数、占比、流失率及付费角色数。', tag: '全量行为' },
  { report: 'behavior_stages', title: '关卡推进漏斗（全量）', desc: '无分页截断全量导出全部关卡（关卡 #<id>）到达数、停留数、通过率与流失率。', tag: '全量行为' },
  { report: 'behavior_professions', title: '职业分布与付费表现', desc: '各职业角色占比、流失率、平均等级及关联真实订单的营收、ARPU/ARPPU。', tag: '全量行为' }
]

let filterSeq = 0
let mountedReady = false

async function loadFilters(targetGameId: number | null, targetEnv: string): Promise<void> {
  const seq = ++filterSeq
  filtersLoading.value = true
  try {
    const data = await api.getFilters({ game_id: targetGameId ?? undefined, env: targetEnv || undefined })
    if (seq !== filterSeq) return
    games.value = data.games ?? []
    envs.value = data.envs ?? envs.value
    channelApps.value = data.channel_apps ?? []
    servers.value = data.servers ?? []
    if (targetGameId) {
      gameId.value = targetGameId
    } else if (props.hostGameId) {
      gameId.value = props.hostGameId
      await loadFilters(props.hostGameId, targetEnv)
      return
    } else if (games.value.length > 0) {
      const preferred = games.value[0].id
      gameId.value = preferred
      await loadFilters(preferred, targetEnv)
      return
    }
    const validCh = new Set(channelApps.value.map(c => c.id))
    channelAppIds.value = channelAppIds.value.filter(id => validCh.has(id))
    const validSrv = new Set(servers.value.map(s => s.server_id))
    serverIds.value = serverIds.value.filter(id => validSrv.has(id))
  } catch (err) {
    if (seq === filterSeq) ElMessage.error(analyticsErrorMessage(err, '加载导出筛选维度失败'))
  } finally {
    if (seq === filterSeq) filtersLoading.value = false
  }
}

function formatSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`
}

async function downloadReport(item: (typeof reportCatalog)[number]): Promise<void> {
  if (!gameId.value) {
    ElMessage.warning('请先选择要导出的游戏')
    return
  }
  const [startDate, endDate] = dateRange.value
  downloadingKey.value = item.report
  const nowStr = new Date().toLocaleTimeString('zh-CN', { hour12: false })
  try {
    const res = await api.downloadExportCSV({
      report: item.report,
      game_id: gameId.value,
      env: env.value || undefined,
      channel_app_ids: channelAppIds.value.length ? channelAppIds.value : undefined,
      server_ids: serverIds.value.length ? serverIds.value : undefined,
      start_date: item.report === 'monthly_revenue' ? undefined : startDate,
      end_date: item.report === 'monthly_revenue' ? undefined : endDate,
      cohort_type: (item.report === 'retention_cohort' || item.report === 'ltv_cohort') ? cohortType.value : undefined,
      months: item.report === 'monthly_revenue' ? monthWindow.value : undefined,
      scope: item.report.startsWith('behavior_') ? behaviorScope.value : undefined,
      churn_days: item.report.startsWith('behavior_') ? churnDays.value : undefined,
      bucket_size: item.report === 'behavior_levels' ? bucketSize.value : undefined
    })
    const url = URL.createObjectURL(res.blob)
    const link = document.createElement('a')
    link.href = url
    link.download = res.filename
    document.body.appendChild(link)
    link.click()
    document.body.removeChild(link)
    URL.revokeObjectURL(url)
    exportHistory.value.unshift({
      time: nowStr,
      label: item.title,
      filename: res.filename,
      rows: res.rowCount,
      sizeText: formatSize(res.blob.size),
      status: '成功'
    })
    ElMessage.success(`${item.title}已导出（${res.rowCount} 行）`)
  } catch (err) {
    exportHistory.value.unshift({
      time: nowStr,
      label: item.title,
      filename: '—',
      rows: 0,
      sizeText: '—',
      status: '失败'
    })
    ElMessage.error(analyticsErrorMessage(err, `导出「${item.title}」失败`))
  } finally {
    downloadingKey.value = null
  }
}

// ==================== Tab 3: 采集与同步诊断 ====================
const statusLoading = ref(false)
const ingestStatus = ref<IngestStatusPayload | null>(null)

function formatTimestamp(raw?: string): string {
  if (!raw || raw.startsWith('0001-')) return '—'
  const d = new Date(raw)
  if (Number.isNaN(d.getTime())) return raw
  return d.toLocaleString('zh-CN', { hour12: false, timeZone: 'Asia/Shanghai' })
}

async function loadIngestStatus(): Promise<void> {
  statusLoading.value = true
  try {
    ingestStatus.value = await api.getIngestStatus()
  } catch (err) {
    ElMessage.error(analyticsErrorMessage(err, '加载采集与同步状态失败'))
  } finally {
    statusLoading.value = false
  }
}

watch(() => props.hostGameId, next => {
  if (mountedReady && next && next !== gameId.value) {
    gameId.value = next
  }
})

watch(gameId, async next => {
  if (!mountedReady || !next) return
  channelAppIds.value = []
  serverIds.value = []
  await loadFilters(next, env.value)
})

watch(env, async next => {
  if (!mountedReady || !gameId.value) return
  serverIds.value = []
  await loadFilters(gameId.value, next)
})

watch(activeTab, tab => {
  if (tab === 'status' && !ingestStatus.value) {
    void loadIngestStatus()
  }
})

onMounted(async () => {
  await Promise.all([
    loadMetrics(),
    loadFilters(props.hostGameId ?? null, env.value)
  ])
  mountedReady = true
})
</script>

<template>
  <main class="oa-root oa-root--viewport">
    <div class="oa-subtoolbar">
      <div class="oa-seg-tabs" role="tablist" aria-label="口径手册与导出页签">
        <button class="oa-seg-btn" :class="{ 'is-active': activeTab === 'metrics' }" @click="activeTab = 'metrics'">指标口径手册 ({{ metrics.length || 40 }})</button>
        <button class="oa-seg-btn" :class="{ 'is-active': activeTab === 'export' }" @click="activeTab = 'export'">报表导出中心</button>
        <button class="oa-seg-btn" :class="{ 'is-active': activeTab === 'status' }" @click="activeTab = 'status'">采集与同步诊断</button>
      </div>

      <div class="oa-inline-controls">
        <span class="oa-live-pill">时区 {{ timezone }} · 单一口径源</span>
        <template v-if="activeTab === 'metrics'">
          <el-input v-model="keyword" size="small" clearable placeholder="搜索指标名 / Key / 公式" style="width: 210px" />
          <el-button size="small" @click="exportMetricsCSV">导出手册 CSV</el-button>
        </template>
        <template v-else-if="activeTab === 'status'">
          <el-button size="small" :loading="statusLoading" @click="loadIngestStatus">刷新状态</el-button>
        </template>
      </div>
    </div>

    <section class="oa-stage">
      <!-- Tab 1: 指标口径手册 -->
      <div v-if="activeTab === 'metrics'" class="oa-fill-card">
        <div class="oa-compact-head">
          <div class="oa-inline-controls">
            <el-tag
              v-for="tab in groupTabs"
              :key="tab.key"
              size="small"
              :type="selectedGroup === tab.key ? 'primary' : 'info'"
              :effect="selectedGroup === tab.key ? 'dark' : 'plain'"
              style="cursor: pointer"
              @click="selectedGroup = tab.key"
            >
              {{ tab.label }}
            </el-tag>
          </div>
          <span class="oa-compact-sub">匹配 {{ filteredMetrics.length }} 项定义</span>
        </div>

        <div class="oa-fill-scroll" v-loading="metricsLoading">
          <div class="oa-dict-grid oa-dict-grid--3">
            <article v-for="m in filteredMetrics" :key="m.key" class="oa-dict-card">
              <div class="oa-dict-head">
                <div>
                  <div class="oa-dict-title">{{ m.name }}</div>
                  <div class="oa-dict-tags" style="margin-top: 3px">
                    <span class="oa-dict-key">{{ m.key }}</span>
                    <el-tag size="small" effect="plain" type="info">{{ groupLabels[m.group] || m.group }}</el-tag>
                    <el-tag size="small" effect="plain">{{ unitLabels[m.unit] || m.unit }}</el-tag>
                  </div>
                </div>
              </div>
              <div class="oa-formula-box">{{ m.formula }}</div>
              <p class="oa-dict-desc">{{ m.description }}</p>
              <div v-if="m.caveat" class="oa-caveat-bar">注意：{{ m.caveat }}</div>
            </article>
          </div>
          <el-empty v-if="!metricsLoading && filteredMetrics.length === 0" description="未找到匹配的指标定义" />
        </div>
      </div>

      <!-- Tab 2: 报表导出中心 -->
      <template v-else-if="activeTab === 'export'">
        <AnalyticsFilterBar
          :games="games"
          :envs="envs"
          :channel-apps="channelApps"
          :servers="servers"
          v-model:game-id="gameId"
          v-model:env="env"
          v-model:channel-app-ids="channelAppIds"
          v-model:server-ids="serverIds"
          v-model:date-range="dateRange"
          mode="date-range"
          :filters-loading="filtersLoading"
          @refresh="() => loadFilters(gameId, env)"
        />

        <div class="oa-export-params">
          <span>附加参数：</span>
          <label>分群口径
            <el-select v-model="cohortType" size="small" style="width: 106px; margin-left: 4px">
              <el-option value="new_reg" label="新增注册" />
              <el-option value="rolling_reg" label="滚服新增" />
              <el-option value="all_create" label="全部创角" />
            </el-select>
          </label>
          <label>月度回溯
            <el-select v-model="monthWindow" size="small" style="width: 90px; margin-left: 4px">
              <el-option :value="3" label="近 3 月" />
              <el-option :value="6" label="近 6 月" />
              <el-option :value="12" label="近 12 月" />
              <el-option :value="24" label="近 24 月" />
            </el-select>
          </label>
          <label>行为口径
            <el-select v-model="behaviorScope" size="small" style="width: 96px; margin-left: 4px">
              <el-option value="created" label="创角角色" />
              <el-option value="active" label="活跃角色" />
            </el-select>
          </label>
          <label>流失天数
            <el-select v-model="churnDays" size="small" style="width: 82px; margin-left: 4px">
              <el-option :value="3" label="3 天" />
              <el-option :value="7" label="7 天" />
              <el-option :value="14" label="14 天" />
              <el-option :value="30" label="30 天" />
            </el-select>
          </label>
          <label>等级步长
            <el-select v-model="bucketSize" size="small" style="width: 88px; margin-left: 4px">
              <el-option :value="1" label="每 1 级" />
              <el-option :value="5" label="每 5 级" />
              <el-option :value="10" label="每 10 级" />
              <el-option :value="20" label="每 20 级" />
              <el-option :value="50" label="每 50 级" />
            </el-select>
          </label>
        </div>

        <div class="oa-stage-grid oa-stage-grid--62-38">
          <div class="oa-fill-card">
            <div class="oa-compact-head">
              <h2>全量报表清单（{{ reportCatalog.length }} 项）</h2>
              <span class="oa-compact-sub">服务端导出统一带 UTF-8 BOM，Excel 打开无乱码</span>
            </div>
            <div class="oa-fill-scroll">
              <div class="oa-export-grid oa-export-grid--compact">
                <div v-for="item in reportCatalog" :key="item.report" class="oa-export-card">
                  <div class="oa-export-card-body">
                    <div class="oa-export-card-title">
                      {{ item.title }}
                      <el-tag size="small" type="info" effect="plain" style="margin-left: 4px">{{ item.tag }}</el-tag>
                    </div>
                    <div class="oa-export-card-desc">{{ item.desc }}</div>
                  </div>
                  <el-button
                    type="primary"
                    plain
                    size="small"
                    :loading="downloadingKey === item.report"
                    @click="downloadReport(item)"
                  >
                    下载 CSV
                  </el-button>
                </div>
              </div>
            </div>
          </div>

          <div class="oa-fill-card">
            <div class="oa-compact-head">
              <h2>本次会话导出记录</h2>
              <span class="oa-compact-sub">共 {{ exportHistory.length }} 次</span>
            </div>
            <div class="oa-table-fill">
              <el-table :data="exportHistory" size="small" border stripe height="100%" empty-text="暂未触发导出">
                <el-table-column prop="time" label="时间" width="78" />
                <el-table-column prop="label" label="报表" min-width="118" show-overflow-tooltip />
                <el-table-column label="行数" width="66" align="right">
                  <template #default="{ row }">{{ formatInt(row.rows) }}</template>
                </el-table-column>
                <el-table-column prop="sizeText" label="大小" width="76" align="right" />
                <el-table-column label="状态" width="64" align="center">
                  <template #default="{ row }">
                    <el-tag size="small" :type="row.status === '成功' ? 'success' : 'danger'">{{ row.status }}</el-tag>
                  </template>
                </el-table-column>
              </el-table>
            </div>
          </div>
        </div>
      </template>

      <!-- Tab 3: 采集与同步诊断 -->
      <template v-else>
        <section class="oa-kpi-strip oa-kpi-strip--4" v-loading="statusLoading">
          <div class="oa-kpi-cell">
            <div class="oa-kpi-top"><span>鉴权模式</span></div>
            <div class="oa-kpi-val oa-kpi-val--primary">{{ ingestStatus?.auth_mode || '—' }}</div>
            <div class="oa-kpi-sub">{{ metrics.length }} 项口径 · {{ timezone }}</div>
          </div>
          <div class="oa-kpi-cell">
            <div class="oa-kpi-top"><span>NATS 消费</span></div>
            <div class="oa-kpi-val" :class="ingestStatus?.nats?.healthy ? '' : 'oa-kpi-val--warn'">
              {{ ingestStatus?.nats?.enabled ? (ingestStatus.nats.healthy ? '正常' : '异常') : '未启用' }}
            </div>
            <div class="oa-kpi-sub">接收 {{ formatInt(ingestStatus?.nats?.received) }} · DLQ {{ formatInt(ingestStatus?.nats?.dlq_count) }}</div>
          </div>
          <div class="oa-kpi-cell">
            <div class="oa-kpi-top"><span>订单同步</span></div>
            <div class="oa-kpi-val">{{ formatInt(ingestStatus?.order_sync?.total_synced) }}</div>
            <div class="oa-kpi-sub">错误 {{ formatInt(ingestStatus?.order_sync?.sync_errors) }} · 水位 ID {{ formatInt(ingestStatus?.order_sync?.watermark_id) }}</div>
          </div>
          <div class="oa-kpi-cell">
            <div class="oa-kpi-top"><span>元数据缓存</span></div>
            <div class="oa-kpi-val">{{ formatInt(ingestStatus?.meta_cache?.game_count) }} 游戏</div>
            <div class="oa-kpi-sub">{{ formatInt(ingestStatus?.meta_cache?.channel_app_count) }} 渠道包 · 60s 刷新</div>
          </div>
        </section>

        <div v-loading="statusLoading" class="oa-fill-scroll">
          <div class="oa-status-grid">
            <section class="oa-status-card">
              <div class="oa-status-head">
                <span class="oa-status-title">
                  <span class="oa-status-dot is-ok" />
                  分析服务与鉴权架构
                </span>
                <el-tag size="small" effect="plain">{{ ingestStatus?.auth_mode || '—' }}</el-tag>
              </div>
              <div class="oa-kv-list">
                <div class="oa-kv-item">
                  <div class="oa-kv-label">鉴权模式</div>
                  <div class="oa-kv-value">{{ ingestStatus?.auth_mode || '—' }}</div>
                </div>
                <div class="oa-kv-item">
                  <div class="oa-kv-label">统计时区</div>
                  <div class="oa-kv-value">{{ timezone }}</div>
                </div>
                <div class="oa-kv-item">
                  <div class="oa-kv-label">指标字典数量</div>
                  <div class="oa-kv-value">{{ formatInt(metrics.length) }} 项</div>
                </div>
                <div class="oa-kv-item">
                  <div class="oa-kv-label">ClickHouse 数仓</div>
                  <div class="oa-kv-value">sdk_ops_analytics (8 表解耦)</div>
                </div>
              </div>
            </section>

            <section class="oa-status-card">
              <div class="oa-status-head">
                <span class="oa-status-title">
                  <span class="oa-status-dot" :class="ingestStatus?.nats?.healthy ? 'is-ok' : 'is-warn'" />
                  NATS JetStream 事件消费
                </span>
                <el-tag size="small" :type="ingestStatus?.nats?.enabled ? (ingestStatus.nats.healthy ? 'success' : 'danger') : 'info'">
                  {{ ingestStatus?.nats?.enabled ? (ingestStatus.nats.healthy ? '运行正常' : '异常') : '未启用' }}
                </el-tag>
              </div>
              <div class="oa-kv-list">
                <div class="oa-kv-item">
                  <div class="oa-kv-label">已接收消息</div>
                  <div class="oa-kv-value">{{ formatInt(ingestStatus?.nats?.received) }}</div>
                </div>
                <div class="oa-kv-item">
                  <div class="oa-kv-label">角色事件写入</div>
                  <div class="oa-kv-value">{{ formatInt(ingestStatus?.nats?.role_written) }}</div>
                </div>
                <div class="oa-kv-item">
                  <div class="oa-kv-label">在线快照写入</div>
                  <div class="oa-kv-value">{{ formatInt(ingestStatus?.nats?.server_online_written) }}</div>
                </div>
                <div class="oa-kv-item">
                  <div class="oa-kv-label">开服记录写入</div>
                  <div class="oa-kv-value">{{ formatInt(ingestStatus?.nats?.server_open_written) }}</div>
                </div>
                <div class="oa-kv-item">
                  <div class="oa-kv-label">DLQ / 写入错误</div>
                  <div class="oa-kv-value">{{ formatInt(ingestStatus?.nats?.dlq_count) }} / {{ formatInt(ingestStatus?.nats?.write_errors) }}</div>
                </div>
                <div class="oa-kv-item">
                  <div class="oa-kv-label">最近消息时间</div>
                  <div class="oa-kv-value">{{ formatTimestamp(ingestStatus?.nats?.last_message_at) }}</div>
                </div>
              </div>
            </section>

            <section class="oa-status-card">
              <div class="oa-status-head">
                <span class="oa-status-title">
                  <span class="oa-status-dot" :class="ingestStatus?.order_sync?.enabled && !(ingestStatus.order_sync.sync_errors > 0) ? 'is-ok' : 'is-warn'" />
                  MySQL 订单增量同步
                </span>
                <el-tag size="small" :type="ingestStatus?.order_sync?.enabled ? 'success' : 'info'">
                  {{ ingestStatus?.order_sync?.enabled ? '同步中' : '未启用' }}
                </el-tag>
              </div>
              <div class="oa-kv-list">
                <div class="oa-kv-item">
                  <div class="oa-kv-label">累计同步单数</div>
                  <div class="oa-kv-value">{{ formatInt(ingestStatus?.order_sync?.total_synced) }}</div>
                </div>
                <div class="oa-kv-item">
                  <div class="oa-kv-label">同步错误数</div>
                  <div class="oa-kv-value">{{ formatInt(ingestStatus?.order_sync?.sync_errors) }}</div>
                </div>
                <div class="oa-kv-item">
                  <div class="oa-kv-label">水位时间</div>
                  <div class="oa-kv-value">{{ formatTimestamp(ingestStatus?.order_sync?.watermark_at) }}</div>
                </div>
                <div class="oa-kv-item">
                  <div class="oa-kv-label">水位 ID</div>
                  <div class="oa-kv-value">{{ formatInt(ingestStatus?.order_sync?.watermark_id) }}</div>
                </div>
                <div class="oa-kv-item">
                  <div class="oa-kv-label">最近增量同步</div>
                  <div class="oa-kv-value">{{ formatTimestamp(ingestStatus?.order_sync?.last_sync_at) }}</div>
                </div>
                <div class="oa-kv-item">
                  <div class="oa-kv-label">最近窗口对账</div>
                  <div class="oa-kv-value">{{ formatTimestamp(ingestStatus?.order_sync?.last_reconcile_at) }}</div>
                </div>
              </div>
            </section>

            <section class="oa-status-card">
              <div class="oa-status-head">
                <span class="oa-status-title">
                  <span class="oa-status-dot is-ok" />
                  config_center 元数据缓存
                </span>
                <el-tag size="small" type="success" effect="plain">60s 内存刷新</el-tag>
              </div>
              <div class="oa-kv-list">
                <div class="oa-kv-item">
                  <div class="oa-kv-label">已缓存游戏数</div>
                  <div class="oa-kv-value">{{ formatInt(ingestStatus?.meta_cache?.game_count) }}</div>
                </div>
                <div class="oa-kv-item">
                  <div class="oa-kv-label">已缓存渠道包数</div>
                  <div class="oa-kv-value">{{ formatInt(ingestStatus?.meta_cache?.channel_app_count) }}</div>
                </div>
                <div class="oa-kv-item">
                  <div class="oa-kv-label">最近刷新时间</div>
                  <div class="oa-kv-value">{{ formatTimestamp(ingestStatus?.meta_cache?.loaded_at) }}</div>
                </div>
                <div class="oa-kv-item">
                  <div class="oa-kv-label">独立小维表</div>
                  <div class="oa-kv-value">零建表（直连只读库）</div>
                </div>
              </div>
            </section>
          </div>
        </div>
      </template>
    </section>
  </main>
</template>
