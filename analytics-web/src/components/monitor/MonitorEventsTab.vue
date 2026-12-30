<script setup lang="ts">
import type { MonitorEvent } from '../../types/mcpMonitor'

const props = defineProps<{
  events: MonitorEvent[]
  loading: boolean
  focusRuleId?: number | null
  targetLabel: (row: MonitorEvent) => string
  fmtTime: (raw: string | null | undefined) => string
  plainSummary: (raw: string | null | undefined) => string
  readableSummary: (raw: string | null | undefined) => string
}>()

function eventRowClass({ row }: { row: MonitorEvent }): string {
  return props.focusRuleId && row.rule_id === props.focusRuleId ? 'aw-row-focus' : ''
}

function eventTagType(t: string): 'danger' | 'success' | 'info' | 'warning' | 'primary' {
  if (t === 'firing') return 'danger'
  if (t === 'recovered') return 'success'
  if (t === 'digest') return 'primary'
  if (t === 'eval_error') return 'warning'
  return 'info'
}
</script>

<template>
  <section class="aw-panel aw-panel--compact aw-panel-fill">
    <div class="aw-panel-head">
      <div class="aw-panel-title">告警与推送历史</div>
    </div>
    <div class="aw-panel-body aw-table-fill">
      <el-table :data="events" v-loading="loading" :row-class-name="eventRowClass" size="small" stripe height="100%" style="width: 100%;">
        <el-table-column label="时间" width="160"><template #default="{ row }">{{ fmtTime(row.created_at) }}</template></el-table-column>
        <el-table-column label="类型" width="95">
          <template #default="{ row }"><el-tag size="small" :type="eventTagType(row.event_type)">{{ row.event_type }}</el-tag></template>
        </el-table-column>
        <el-table-column label="规则名称 / 监控范围" min-width="190">
          <template #default="{ row }">
            {{ row.rule_name }}
            <div class="aw-panel-sub">{{ targetLabel(row) }} · {{ row.env === 'prod' ? '正式服' : row.env === 'test' ? '测试服' : '混合或历史' }}</div>
          </template>
        </el-table-column>
        <el-table-column label="数值 / 阈值" width="130">
          <template #default="{ row }"><span class="aw-mono">{{ row.metric_value ?? '—' }} / {{ row.threshold ?? '—' }}</span></template>
        </el-table-column>
        <el-table-column label="摘要" min-width="280">
          <template #default="{ row }">
            <el-popover
              v-if="plainSummary(row.summary).length > 36 || (row.summary && row.summary.includes('\n'))"
              placement="left"
              :width="380"
              trigger="hover"
              :show-after="200"
            >
              <template #reference>
                <div class="aw-clamp-2" style="font-size: 12px; color: var(--aw-ink-2); cursor: default;">
                  {{ plainSummary(row.summary) || '—' }}
                </div>
              </template>
              <div style="white-space: pre-line; font-size: 12px; line-height: 1.6; color: var(--aw-ink-2); max-height: 320px; overflow: auto;">
                {{ readableSummary(row.summary) }}
              </div>
            </el-popover>
            <div v-else class="aw-clamp-2" style="font-size: 12px; color: var(--aw-ink-2);">
              {{ plainSummary(row.summary) || '—' }}
            </div>
          </template>
        </el-table-column>
        <el-table-column label="飞书推送" width="110">
          <template #default="{ row }">
            <el-tag size="small" :type="row.notify_status === 'sent' ? 'success' : row.notify_status === 'failed' ? 'danger' : 'info'">
              {{ row.notify_status }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column prop="notify_error" label="失败说明" min-width="180" show-overflow-tooltip />
        <template #empty>
          <div class="aw-empty">
            <div class="aw-empty-title">暂无告警与推送记录</div>
            <div class="aw-empty-desc">当监控规则触发告警、恢复或定时战报推送时，事件与飞书送达状态会记录在这里。</div>
          </div>
        </template>
      </el-table>
    </div>
  </section>
</template>
