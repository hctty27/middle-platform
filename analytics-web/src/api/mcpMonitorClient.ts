import { apiClient, unwrap } from './client'
import type {
  McpApiKey,
  McpAuditLog,
  McpRole,
  MonitorEvent,
  MonitorPreviewResult,
  MonitorRule,
  MonitorRuleDraft,
  MonitorTemplateInfo,
  NotifyChannel,
  SchemaGuidePayload
} from '../types/mcpMonitor'

export const mcpMonitorApi = {
  getSchemaGuide: () => unwrap<SchemaGuidePayload>(apiClient.get('/v1/meta/schema-guide')),

  listKeys: () => unwrap<{ keys: McpApiKey[] }>(apiClient.get('/v1/mcp/keys')),
  createKey: (payload: {
    name: string
    role: McpRole
    allowed_game_ids: number[]
    allow_semantic_sql: boolean
    rate_limit_per_min: number
  }) => unwrap<{ key: McpApiKey; raw_key: string }>(apiClient.post('/v1/mcp/keys', payload)),
  updateKey: (id: number, payload: {
    name: string
    role: McpRole
    allowed_game_ids: number[]
    allow_semantic_sql: boolean
    rate_limit_per_min: number
    enabled: boolean
  }) => unwrap<{ key: McpApiKey }>(apiClient.put(`/v1/mcp/keys/${id}`, payload)),
  deleteKey: (id: number) => unwrap<{ deleted: boolean }>(apiClient.delete(`/v1/mcp/keys/${id}`)),
  listAudit: (params?: { key_id?: number; limit?: number }) =>
    unwrap<{ logs: McpAuditLog[] }>(apiClient.get('/v1/mcp/audit', { params })),

  listTemplates: () => unwrap<{ templates: MonitorTemplateInfo[] }>(apiClient.get('/v1/monitor/templates')),
  listChannels: () => unwrap<{ channels: NotifyChannel[] }>(apiClient.get('/v1/monitor/channels')),
  createChannel: (payload: {
    code: string
    name: string
    webhook_url: string
    signing_secret: string
    enabled: boolean
    description: string
  }) => unwrap<{ channel: NotifyChannel }>(apiClient.post('/v1/monitor/channels', payload)),
  updateChannel: (id: number, payload: {
    code: string
    name: string
    webhook_url?: string
    signing_secret?: string
    enabled: boolean
    description: string
  }) => unwrap<{ channel: NotifyChannel }>(apiClient.put(`/v1/monitor/channels/${id}`, payload)),
  deleteChannel: (id: number) => unwrap<{ deleted: boolean }>(apiClient.delete(`/v1/monitor/channels/${id}`)),
  testChannel: (id: number) => unwrap<{ sent: boolean }>(apiClient.post(`/v1/monitor/channels/${id}/test`)),

  listRules: (gameId?: number) =>
    unwrap<{ rules: MonitorRule[] }>(apiClient.get('/v1/monitor/rules', {
      params: gameId && gameId > 0 ? { game_id: gameId } : {}
    })),
  previewRule: (draft: MonitorRuleDraft) =>
    unwrap<MonitorPreviewResult>(apiClient.post('/v1/monitor/rules/preview', draft)),
  createRule: (draft: MonitorRuleDraft) =>
    unwrap<{ rule: MonitorRule }>(apiClient.post('/v1/monitor/rules', draft)),
  updateRule: (id: number, draft: MonitorRuleDraft) =>
    unwrap<{ rule: MonitorRule }>(apiClient.put(`/v1/monitor/rules/${id}`, draft)),
  deleteRule: (id: number) =>
    unwrap<{ deleted: boolean }>(apiClient.delete(`/v1/monitor/rules/${id}`)),
  runRule: (id: number, notify = false) =>
    unwrap<{ event: MonitorEvent }>(apiClient.post(`/v1/monitor/rules/${id}/run`, null, {
      params: { notify: notify ? 'true' : 'false' }
    })),

  listEvents: (params?: { game_id?: number; rule_id?: number; limit?: number }) =>
    unwrap<{ events: MonitorEvent[] }>(apiClient.get('/v1/monitor/events', { params }))
}
