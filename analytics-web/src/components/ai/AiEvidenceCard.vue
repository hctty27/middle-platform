<script setup lang="ts">
import { computed, ref } from 'vue'
import { ElMessage } from 'element-plus'
import type { AiToolEvidence } from '../../api/aiClient'
import { can } from '../../auth/authStore'
import { saveBlob } from '../../utils/format'

const props = defineProps<{ evidence: AiToolEvidence; allowPin?: boolean }>()
const emit = defineEmits<{ (e: 'pin', evidence: AiToolEvidence): void }>()

const showDetails = ref(false)
const showTable = ref(false)

const isStandard = computed(() => props.evidence.source_type === 'standard_api')
const columns = computed(() => props.evidence.columns ?? [])
const rows = computed(() => props.evidence.rows ?? [])
// 旧版历史只保存前 60 行，row_count 和 truncated 仍沿用查询结果。
const partialSnapshot = computed(() => rows.value.length < (props.evidence.row_count ?? 0))
const hasSQLOrParams = computed(() => Boolean(props.evidence.sql || (props.evidence.params && Object.keys(props.evidence.params).length)))

function copySQL() {
  const text = props.evidence.sql || JSON.stringify(props.evidence.params ?? {}, null, 2)
  navigator.clipboard?.writeText(text).then(
    () => ElMessage.success('已复制执行依据'),
    () => ElMessage.warning('浏览器不支持自动复制')
  )
}

function escapeCSV(val: unknown): string {
  const raw = val === null || val === undefined ? '' : String(val)
  const safe = /^[=+\-@\t\r]/.test(raw) ? `'${raw}` : raw
  return /[",\r\n]/.test(safe) ? `"${safe.replace(/"/g, '""')}"` : safe
}

function exportCSV() {
  if (!columns.value.length) return
  const lines = [
    columns.value.map(escapeCSV).join(','),
    ...rows.value.map(row => columns.value.map(c => escapeCSV(row[c])).join(','))
  ]
  const blob = new Blob(['\uFEFF' + lines.join('\r\n')], { type: 'text/csv;charset=utf-8;' })
  saveBlob(blob, `${props.evidence.tool_name}_${props.evidence.artifact_id || 'result'}.csv`)
}
</script>

<template>
  <div class="aw-ev-card">
    <div class="aw-ev-head">
      <div class="aw-toolbar" style="gap: 6px;">
        <span class="aw-ev-badge" :class="isStandard ? 'is-std' : evidence.error ? 'is-err' : 'is-sql'">
          {{ evidence.error ? '执行失败' : isStandard ? '标准坐标系 API' : '只读语义视图 SQL' }}
        </span>
        <span style="font-weight: 600; font-size: 12.5px; color: var(--aw-ink);">{{ evidence.title }}</span>
        <span v-if="evidence.duration_ms !== undefined" style="font-size: 11.5px; color: var(--aw-ink-3);">
          {{ evidence.duration_ms }}ms
        </span>
        <span v-if="partialSnapshot" style="font-size: 12px; color: var(--aw-warn);">历史快照已截断，仅保留 {{ rows.length }} / {{ evidence.row_count }} 行</span>
        <span v-else-if="evidence.row_count !== undefined && !evidence.error" style="font-size: 11.5px; color: var(--aw-ink-3);">
          {{ evidence.row_count }} 行{{ evidence.truncated ? '（已截断）' : '' }}
        </span>
        <span v-if="allowPin && evidence.source_type === 'semantic_sql'" style="font-size: 12px; color: var(--aw-warn);">钉选后固定 SQL 筛选</span>
      </div>
      <div class="aw-toolbar" style="gap: 4px;">
        <el-button v-if="hasSQLOrParams" size="small" link @click="showDetails = !showDetails">
          {{ showDetails ? '隐藏依据' : evidence.sql ? '查看 SQL' : '查看参数' }}
        </el-button>
        <el-button v-if="rows.length" size="small" link @click="showTable = !showTable">
          {{ showTable ? '隐藏明细表' : '查看明细表' }}
        </el-button>
        <el-button v-if="rows.length && can('report.export')" size="small" link type="primary" @click="exportCSV">{{ partialSnapshot ? `仅导出快照 ${rows.length} 行` : '导出 CSV' }}</el-button>
        <el-button v-if="allowPin && rows.length && !evidence.error && evidence.source_type" size="small" link type="success" @click="emit('pin', evidence)">
          钉选到看板
        </el-button>
      </div>
    </div>

    <div v-if="evidence.error" style="padding: 8px 12px; font-size: 12px; color: var(--aw-danger); background: var(--aw-danger-soft); border-top: 1px solid #fecaca;">
      {{ evidence.error }}
    </div>

    <div v-if="showDetails && hasSQLOrParams" style="padding: 8px 12px; background: #f8fafc; border-top: 1px solid var(--aw-line);">
      <div style="display: flex; justify-content: flex-end; margin-bottom: 4px;">
        <el-button size="small" link @click="copySQL">复制</el-button>
      </div>
      <pre class="aw-mono" style="margin: 0; font-size: 11.5px; white-space: pre-wrap; color: var(--aw-ink-2);">{{ evidence.sql || JSON.stringify(evidence.params, null, 2) }}</pre>
    </div>

    <div v-if="showTable && rows.length" style="border-top: 1px solid var(--aw-line);">
      <el-table :data="rows" size="small" border max-height="260" style="width: 100%;">
        <el-table-column
          v-for="col in columns"
          :key="col"
          :prop="col"
          :label="col"
          min-width="110"
          show-overflow-tooltip
        />
      </el-table>
    </div>
  </div>
</template>

<style scoped>
.aw-ev-card {
  border: 1px solid var(--aw-line);
  border-radius: 6px;
  background: var(--aw-surface);
  overflow: hidden;
}
.aw-ev-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
  padding: 7px 10px;
  background: #fafbfd;
}
.aw-ev-badge {
  font-size: 11px;
  font-weight: 600;
  padding: 1px 6px;
  border-radius: 4px;
}
.aw-ev-badge.is-std {
  color: var(--aw-verify);
  background: var(--aw-verify-soft);
  border: 1px solid #99f6e4;
}
.aw-ev-badge.is-sql {
  color: var(--aw-accent);
  background: var(--aw-accent-soft);
  border: 1px solid #bfdbfe;
}
.aw-ev-badge.is-err {
  color: var(--aw-danger);
  background: var(--aw-danger-soft);
  border: 1px solid #fecaca;
}
</style>
