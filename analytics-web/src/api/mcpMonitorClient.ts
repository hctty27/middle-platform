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
  PersonalMcpPayload,
  SchemaGuidePayload
} from '../types/mcpMonitor'

interface MonitorFilter {
  env?: 'prod' | 'all' | 'test'
  game_id?: number
  region_ids?: number[]
  server_group_ids?: number[]
}

function monitorParams({ region_ids, server_group_ids, ...rest }: MonitorFilter) {
  return {
    ...rest,
    ...(region_ids?.length ? { region_ids: region_ids.join(',') } : {}),
    ...(server_group_ids?.length ? { server_group_ids: server_group_ids.join(',') } : {})
  }
}

export const mcpMonitorApi = {
  getSchemaGuide: () => unwrap<SchemaGuidePayload>(apiClient.get('/v1/meta/schema-guide')),

  myKey: () => unwrap<PersonalMcpPayload>(apiClient.post('/v1/mcp/me')),
  resetMyKey: (key_prefix: string) => unwrap<PersonalMcpPayload>(apiClient.post('/v1/mcp/me/reset', { key_prefix })),
  listMyAudit: (params?: { limit?: number }) =>
    unwrap<{ logs: McpAuditLog[] }>(apiClient.get('/v1/mcp/me/audit', { params })),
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
  listChannels: () => unwrap<{ channels: NotifyChannel[]; feishu_app_configured?: boolean }>(apiClient.get('/v1/monitor/channels')),
  createChannel: (payload: {
    code: string
    name: string
    channel_type?: string
    webhook_url?: string
    signing_secret?: string
    sso_user_ids?: number[]
    enabled: boolean
    description: string
  }) => unwrap<{ channel: NotifyChannel }>(apiClient.post('/v1/monitor/channels', payload)),
  updateChannel: (id: number, payload: {
    code: string
    name: string
    webhook_url?: string
    signing_secret?: string
    sso_user_ids?: number[]
    enabled: boolean
    description: string
  }) => unwrap<{ channel: NotifyChannel }>(apiClient.put(`/v1/monitor/channels/${id}`, payload)),
  deleteChannel: (id: number) => unwrap<{ deleted: boolean }>(apiClient.delete(`/v1/monitor/channels/${id}`)),
  testChannel: (id: number) => unwrap<{ sent: boolean }>(apiClient.post(`/v1/monitor/channels/${id}/test`)),

  listRules: (filter: MonitorFilter = {}) =>
    unwrap<{ rules: MonitorRule[] }>(apiClient.get('/v1/monitor/rules', { params: monitorParams(filter) })),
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

  listEvents: (filter: MonitorFilter & { rule_id?: number; limit?: number } = {}) =>
    unwrap<{ events: MonitorEvent[] }>(apiClient.get('/v1/monitor/events', { params: monitorParams(filter) }))
}
