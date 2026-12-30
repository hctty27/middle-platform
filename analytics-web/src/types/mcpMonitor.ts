export type McpRole = 'readonly' | 'monitor_admin'

export interface McpApiKey {
  id: number
  name: string
  key_prefix: string
  role: McpRole
  allowed_game_ids: number[]
  allow_semantic_sql: boolean
  rate_limit_per_min: number
  enabled: boolean
  last_used_at: string | null
  last_used_ip: string
  created_by: string
  created_at: string
  updated_at: string
}

export interface PersonalMcpPayload {
  key: Pick<McpApiKey, 'key_prefix' | 'enabled' | 'last_used_at'>
  raw_key?: string
}

export interface McpAuditLog {
  id: number
  sso_user_id?: number | null
  key_id: number
  key_name: string
  tool_name: string
  game_id: number
  args_summary: string
  status: string
  duration_ms: number
  error_msg: string
  client_ip: string
  created_at: string
}

export interface SchemaGuidePayload {
  markdown: string
  allowed_views: string[]
  mcp_enabled: boolean
  semantic_sql_enabled: boolean
}

export type FeishuReachabilityStatus =
  | 'ok'
  | 'out_of_scope'
  | 'no_mobile'
  | 'unconfigured'
  | 'check_failed'
  | 'invalid'

export interface MonitorRecipient {
  sso_user_id: number
  name: string
  feishu_status: FeishuReachabilityStatus
  feishu_message?: string
}

export interface MobileCheckResult {
  mobile: string
  feishu_status: FeishuReachabilityStatus
  feishu_message?: string
}

export interface MonitorTemplateParam {
  name: string
  type: string
  default: unknown
  options?: string[]
  description: string
}

export interface MonitorTemplateInfo {
  code: string
  name: string
  category: string
  description: string
  default_comparator: string
  default_threshold: number
  default_interval_seconds: number
  unit: string
  params: MonitorTemplateParam[]
}

export interface MonitorRule {
  id: number
  name: string
  description: string
  game_id: number
  region_id: number
  server_group_id: number
  env: '' | 'prod' | 'all' | 'test'
  channel_app_ids: number[]
  server_ids: string[]
  rule_type: 'template' | 'semantic_sql'
  template_code: string
  config: Record<string, unknown>
  custom_sql: string
  comparator: 'gt' | 'gte' | 'lt' | 'lte' | 'eq' | 'neq' | 'always'
  threshold: number
  severity: 'info' | 'warning' | 'critical'
  interval_seconds: number
  consecutive_hits: number
  cooldown_minutes: number
  notify_on_recover: boolean
  notify_sso_user_ids: number[]
  notify_extra_mobiles: string[]
  notify_extra_mobile_count?: number
  enabled: boolean
  muted_until: string | null
  state: 'ok' | 'firing'
  consecutive_count: number
  last_eval_at: string | null
  last_value: number | null
  last_summary: string
  last_error: string
  last_fired_at: string | null
  last_notified_at: string | null
  created_by: string
  created_at: string
  updated_at: string
}

export interface MonitorRuleDraft {
  name: string
  description: string
  game_id: number
  region_id: number
  server_group_id: number
  env: '' | 'prod' | 'all' | 'test'
  channel_app_ids: number[]
  server_ids: string[]
  rule_type: 'template' | 'semantic_sql'
  template_code: string
  config: Record<string, unknown>
  custom_sql: string
  comparator: 'gt' | 'gte' | 'lt' | 'lte' | 'eq' | 'neq' | 'always'
  threshold: number
  severity: 'info' | 'warning' | 'critical'
  interval_seconds: number
  consecutive_hits: number
  cooldown_minutes: number
  notify_on_recover: boolean
  notify_sso_user_ids: number[]
  notify_extra_mobiles: string[]
  enabled: boolean
  muted_until?: string | null
}

export interface MonitorPreviewResult {
  metric_value: number
  unit: string
  triggered: boolean
  summary: string
  details?: Array<Record<string, unknown>>
  sql?: string
  duration_ms: number
  backtest_supported: boolean
  backtest_24h_slots: number
  backtest_24h_hits: number
  backtest_24h_peak?: number
  backtest_note?: string
}

export interface MonitorEvent {
  env: '' | 'prod' | 'all' | 'test'
  id: number
  rule_id: number
  rule_name: string
  game_id: number
  region_id: number
  server_group_id: number
  event_type: 'firing' | 'recovered' | 'digest' | 'test' | 'eval_error'
  severity: string
  metric_value: number | null
  threshold: number | null
  summary: string
  details: Array<Record<string, unknown>>
  notify_status: string
  notify_error: string
  created_at: string
}
