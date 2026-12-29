<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { McpApiKey, McpAuditLog } from '../../types/mcpMonitor'

const props = defineProps<{
  isSso: boolean
  loading: boolean
  tableNotReady: string
  keys: McpApiKey[]
  audits: McpAuditLog[]
  gameNameMap: Record<number, string>
  fmtTime: (raw: string | null | undefined) => string
}>()

const auditStatusFilter = ref<'all' | 'ok' | 'abnormal'>('all')
const auditKeyFilter = ref<string>('all')
const auditKeyword = ref('')
const auditPage = ref(1)
const auditPageSize = ref(20)

watch([auditStatusFilter, auditKeyFilter, auditKeyword], () => { auditPage.value = 1 })

const auditKeyOptions = computed(() => {
  const seen = new Map<string, string>()
  for (const k of props.keys) {
    if (k.name) seen.set(k.name, k.name)
  }
  for (const l of props.audits) {
    if (l.key_name) seen.set(l.key_name, l.key_name)
  }
  return Array.from(seen.values())
})

const filteredAudits = computed(() => {
  const kw = auditKeyword.value.trim().toLowerCase()
  return props.audits.filter(l => {
    if (auditStatusFilter.value === 'ok' && l.status !== 'ok') return false
    if (auditStatusFilter.value === 'abnormal' && l.status === 'ok') return false
    if (auditKeyFilter.value !== 'all' && l.key_name !== auditKeyFilter.value) return false
    if (kw) {
      const hay = `${l.sso_user_id || ''} ${l.tool_name || ''} ${l.args_summary || ''} ${l.error_msg || ''} ${l.key_name || ''}`.toLowerCase()
      if (!hay.includes(kw)) return false
    }
    return true
  })
})

const pagedAudits = computed(() => {
  const start = (auditPage.value - 1) * auditPageSize.value
  return filteredAudits.value.slice(start, start + auditPageSize.value)
})
</script>

<template>
  <el-alert v-if="tableNotReady" type="warning" show-icon :closable="false" style="flex-shrink: 0;" :title="tableNotReady" />
  <section class="aw-panel aw-panel--compact aw-panel-fill">
    <div class="aw-panel-head" style="flex-wrap: wrap;">
      <div>
        <div class="aw-panel-title">MCP 调用审计（{{ filteredAudits.length }} / 最近 {{ audits.length }} 条）</div>
        <div class="aw-panel-sub">展示最近 200 条调用记录，可按 Key、SSO ID、工具、参数或状态筛选。</div>
      </div>
      <div class="aw-toolbar">
        <el-select v-model="auditKeyFilter" size="small" style="width: 140px;">
          <el-option value="all" label="全部 Key" />
          <el-option v-for="name in auditKeyOptions" :key="name" :value="name" :label="name" />
        </el-select>
        <el-input v-model="auditKeyword" size="small" clearable :placeholder="isSso ? 'SSO ID / 工具 / 参数 / 错误' : '搜索工具 / 参数 / 错误'" style="width: 210px;" />
        <el-radio-group v-model="auditStatusFilter" size="small">
          <el-radio-button value="all">全部</el-radio-button>
          <el-radio-button value="ok">仅成功</el-radio-button>
          <el-radio-button value="abnormal">仅异常</el-radio-button>
        </el-radio-group>
      </div>
    </div>
    <div class="aw-panel-body aw-table-fill">
      <el-table :data="pagedAudits" v-loading="loading" size="small" stripe height="100%" style="width: 100%;">
        <el-table-column label="时间" width="160"><template #default="{ row }">{{ fmtTime(row.created_at) }}</template></el-table-column>
        <el-table-column v-if="isSso" label="SSO ID" width="110"><template #default="{ row }">{{ row.sso_user_id || '—' }}</template></el-table-column>
        <el-table-column prop="key_name" label="Key" width="125" show-overflow-tooltip />
        <el-table-column prop="tool_name" label="工具" width="180"><template #default="{ row }"><span class="aw-mono">{{ row.tool_name }}</span></template></el-table-column>
        <el-table-column label="游戏" width="100" show-overflow-tooltip>
          <template #default="{ row }">{{ row.game_id ? (gameNameMap[row.game_id] || `#${row.game_id}`) : '—' }}</template>
        </el-table-column>
        <el-table-column label="状态" width="95">
          <template #default="{ row }">
            <el-tag size="small" :type="row.status === 'ok' ? 'success' : row.status === 'denied' || row.status === 'rate_limited' ? 'warning' : 'danger'">{{ row.status }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column prop="duration_ms" label="耗时ms" width="78" align="right" />
        <el-table-column prop="args_summary" label="参数摘要" min-width="240" show-overflow-tooltip />
        <el-table-column prop="error_msg" label="错误" min-width="160" show-overflow-tooltip />
        <template #empty>
          <div class="aw-empty">
            <div class="aw-empty-title">暂无匹配的调用记录</div>
            <div class="aw-empty-desc">客户端通过 MCP 调用查询或监控工具后，每次调用的耗时、参数摘要与状态会实时记录在此。</div>
          </div>
        </template>
      </el-table>
    </div>
    <div class="aw-table-footer">
      <el-pagination
        v-model:current-page="auditPage"
        v-model:page-size="auditPageSize"
        :page-sizes="[20, 50, 100]"
        :total="filteredAudits.length"
        size="small"
        layout="total, sizes, prev, pager, next"
        background
      />
    </div>
  </section>
</template>
