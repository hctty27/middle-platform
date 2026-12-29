<script setup lang="ts">
import { computed, ref } from 'vue'
import type { IngestStatusPayload, MetricDefinition } from '../../types/analytics'
import type { SchemaGuidePayload } from '../../types/mcpMonitor'

const props = defineProps<{
  loading: boolean
  metrics: MetricDefinition[]
  ingestStatus: IngestStatusPayload | null
  schemaGuide: SchemaGuidePayload | null
  copyText: (text: string, label?: string) => Promise<void>
}>()

const schemaExpanded = ref(false)
const keyword = ref('')
const groupFilter = ref('all')

const groupLabels: Record<string, string> = {
  all: '全部',
  realtime: '实时监控',
  scale: '规模与活跃',
  retention: '留存分析',
  ltv: '累计 LTV',
  revenue: '营收与付费',
  quality: '用户质量',
  behavior: '行为与流失'
}

const filteredMetrics = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  return props.metrics.filter(m => {
    if (groupFilter.value !== 'all' && m.group !== groupFilter.value) return false
    if (!kw) return true
    return m.name.toLowerCase().includes(kw) ||
      m.key.toLowerCase().includes(kw) ||
      m.formula.toLowerCase().includes(kw) ||
      m.description.toLowerCase().includes(kw)
  })
})

const groupCounts = computed(() => {
  const counts: Record<string, number> = { all: props.metrics.length }
  for (const m of props.metrics) counts[m.group] = (counts[m.group] ?? 0) + 1
  return counts
})
</script>

<template>
  <div v-if="ingestStatus" class="aw-ledger aw-ledger--4 aw-ledger--compact" style="flex-shrink: 0;">
    <div class="aw-ledger-cell">
      <div class="aw-ledger-label">鉴权模式</div>
      <div class="aw-ledger-value aw-ledger-value--sm">{{ ingestStatus.auth_mode }}</div>
    </div>
    <div class="aw-ledger-cell">
      <div class="aw-ledger-label">
        <span class="aw-status-dot" :class="ingestStatus.nats?.enabled ? (ingestStatus.nats.healthy ? 'is-ok' : 'is-danger') : ''" />
        NATS 采集消费
      </div>
      <div class="aw-ledger-value aw-ledger-value--sm">{{ ingestStatus.nats?.enabled ? (ingestStatus.nats.healthy ? '健康' : '异常') : '未启用' }}</div>
      <div class="aw-ledger-meta"><span>角色写入 {{ ingestStatus.nats?.role_written ?? 0 }} · DLQ {{ ingestStatus.nats?.dlq_count ?? 0 }}</span></div>
    </div>
    <div class="aw-ledger-cell">
      <div class="aw-ledger-label">
        <span class="aw-status-dot" :class="ingestStatus.order_sync?.enabled ? 'is-ok' : ''" />
        MySQL 订单同步
      </div>
      <div class="aw-ledger-value aw-ledger-value--sm">{{ ingestStatus.order_sync?.enabled ? '运行中' : '未启用' }}</div>
      <div class="aw-ledger-meta"><span>已同步 {{ ingestStatus.order_sync?.total_synced ?? 0 }} · 错误 {{ ingestStatus.order_sync?.sync_errors ?? 0 }}</span></div>
    </div>
    <div class="aw-ledger-cell">
      <div class="aw-ledger-label">语义视图</div>
      <div class="aw-ledger-value aw-ledger-value--sm">{{ schemaGuide?.allowed_views?.length ?? 4 }} 张</div>
      <div class="aw-ledger-meta"><span>MCP {{ schemaGuide?.mcp_enabled ? '已开启' : '未开启' }}</span></div>
    </div>
  </div>

  <section v-if="schemaGuide" class="aw-panel aw-panel--compact" style="flex-shrink: 0;">
    <div class="aw-panel-head" style="flex-wrap: wrap;">
      <div>
        <div class="aw-panel-title">语义视图字段说明 Markdown（与 MCP <span class="aw-mono">get_schema_guide</span> 同源）</div>
        <div class="aw-panel-sub">Agent 连接 MCP 后会自动读取；如需手动贴给外部工具，可直接一键复制。</div>
      </div>
      <div class="aw-toolbar">
        <el-button size="small" plain @click="schemaExpanded = !schemaExpanded">{{ schemaExpanded ? '收起预览' : '展开预览' }}</el-button>
        <el-button size="small" plain @click="copyText(schemaGuide.markdown, '字段说明 Markdown 已复制')">复制全部字段说明</el-button>
      </div>
    </div>
    <div v-if="schemaExpanded" class="aw-panel-body">
      <pre class="aw-mono" style="margin: 0; padding: 12px; background: #f8fafc; border: 1px solid var(--aw-line); border-radius: 6px; font-size: 12px; max-height: 240px; overflow: auto; white-space: pre-wrap;">{{ schemaGuide.markdown }}</pre>
    </div>
  </section>

  <section class="aw-panel aw-panel--compact aw-panel-fill">
    <div class="aw-panel-head">
      <div class="aw-toolbar">
        <button
          v-for="(label, key) in groupLabels"
          :key="key"
          type="button"
          class="aw-tab-btn"
          :class="{ 'is-active': groupFilter === key }"
          style="border: 1px solid var(--aw-line);"
          @click="groupFilter = key"
        >
          {{ label }}（{{ groupCounts[key] ?? 0 }}）
        </button>
      </div>
      <el-input v-model="keyword" placeholder="搜索指标名 / key / 公式" clearable style="width: 240px;" />
    </div>
    <div class="aw-panel-body aw-table-fill">
      <el-table :data="filteredMetrics" v-loading="loading" size="small" stripe height="100%" style="width: 100%;">
        <el-table-column prop="name" label="指标名称" min-width="150" />
        <el-table-column prop="key" label="标识" min-width="170"><template #default="{ row }"><span class="aw-mono" style="font-size: 12px;">{{ row.key }}</span></template></el-table-column>
        <el-table-column prop="group" label="分类" width="100"><template #default="{ row }">{{ groupLabels[row.group] || row.group }}</template></el-table-column>
        <el-table-column prop="formula" label="计算公式" min-width="280" />
        <el-table-column prop="description" label="口径说明" min-width="240" />
      </el-table>
    </div>
  </section>
</template>
