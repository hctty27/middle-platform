export interface AnalyticsApiResponse<T> {
  code: number
  message: string
  data: T
}

export interface MetricDefinition {
  key: string
  name: string
  short_name: string
  group: 'realtime' | 'scale' | 'revenue' | 'quality' | string
  unit: 'count' | 'yuan' | 'percent' | 'minutes' | string
  formula: string
  description: string
  caveat?: string
}

export interface MetricCatalogPayload {
  metrics: MetricDefinition[]
  timezone: string
}

export interface GameOption {
  id: number
  code: string
  name: string
  market_type: string
  status: number
}

export interface ChannelAppOption {
  id: number
  game_id: number
  code: string
  name: string
  status: number
}

export interface ServerOption {
  server_id: string
  server_name: string
  open_time?: string
}

export interface EnvOption {
  value: string
  label: string
}

export interface FilterOptionsPayload {
  games: GameOption[]
  channel_apps: ChannelAppOption[]
  servers: ServerOption[]
  envs: EnvOption[]
  timezone: string
}

export interface CommonQueryFilter {
  game_id: number
  env?: string
  channel_app_ids?: number[]
  server_ids?: string[]
}

export interface RealtimeSnapshot {
  ccu: number
  pcu: number
  acu: number
  dau: number
  new_reg: number
  effective_create: number
  revenue_cent: number
  paid_orders: number
  paying_users: number
  pay_rate: number
  arpu: number
  arppu: number
  avg_online_minutes: number
}

export interface RealtimeDeltas {
  ccu: number | null
  pcu: number | null
  acu: number | null
  dau: number | null
  new_reg: number | null
  revenue_cent: number | null
  paid_orders: number | null
  paying_users: number | null
}

export interface OSBreakdown {
  ios: number
  android: number
  pc: number
  h5: number
  other: number
  total: number
}

export interface TopServerRow {
  server_id: string
  server_name: string
  ccu: number
  pcu: number
  revenue_cent: number
  paid_orders: number
}

export interface RealtimeOverviewPayload {
  date: string
  compare_date: string
  compare_mode: 'same_time' | 'full_day' | string
  dau_compare_mode: 'full_day' | string
  as_of: string
  latest_online_slot: string
  today: RealtimeSnapshot
  compare: RealtimeSnapshot
  deltas: RealtimeDeltas
  os_breakdown: OSBreakdown
  top_servers: TopServerRow[]
  channel_filter_note?: string
}

export type RealtimeCompareType = 'yesterday' | '7d_ago' | 'none'

export interface CCUTrendPoint {
  slot: string
  current: number | null
  compare: number | null
}

export interface HourlyTrendPoint {
  hour: string
  current_new_reg: number | null
  compare_new_reg: number | null
  current_revenue_cent: number | null
  compare_revenue_cent: number | null
  current_paid_orders: number | null
  compare_paid_orders: number | null
  current_paying_users: number | null
  compare_paying_users: number | null
}

export interface RealtimeTrendPayload {
  date: string
  compare_date: string
  compare_type: RealtimeCompareType | string
  ccu_series: CCUTrendPoint[]
  hourly_series: HourlyTrendPoint[]
  channel_filter_note?: string
}

export interface OverviewRow {
  stat_date: string
  dau: number
  new_reg: number
  rolling_reg: number
  rolling_dau: number
  new_roles: number
  effective_create: number
  effective_create_rate: number
  revenue_cent: number
  paid_orders: number
  paying_users: number
  new_paying_users: number
  new_reg_paying_users: number
  new_reg_revenue_cent: number
  new_reg_pay_rate: number
  pay_rate: number
  arpu: number
  arppu: number
  pcu: number
  acu: number
  total_online_sec: number
  avg_online_minutes: number
}

export interface OverviewDeltas {
  dau: number | null
  new_reg: number | null
  rolling_reg: number | null
  new_roles: number | null
  effective_create: number | null
  effective_create_rate: number | null
  revenue_cent: number | null
  paid_orders: number | null
  paying_users: number | null
  new_paying_users: number | null
  pay_rate: number | null
  arpu: number | null
  arppu: number | null
  pcu: number | null
  acu: number | null
  avg_online_minutes: number | null
}

export interface OverviewSummaryPayload {
  start_date: string
  end_date: string
  prev_start_date: string
  prev_end_date: string
  current: OverviewRow
  previous: OverviewRow
  deltas: OverviewDeltas
  channel_filter_note?: string
}

export interface OverviewDailyPayload {
  start_date: string
  end_date: string
  summary: OverviewRow
  rows: OverviewRow[]
  channel_filter_note?: string
}

export type CohortType = 'new_reg' | 'rolling_reg' | 'all_create'

export interface RetentionCell {
  day: number
  retained: number
  base: number
  rate: number | null
  matured: boolean
}

export interface RetentionCohortRow {
  cohort_date: string
  cohort_size: number
  cells: RetentionCell[]
}

export interface RetentionCohortPayload {
  start_date: string
  end_date: string
  cohort_type: CohortType | string
  horizons: number[]
  summary: RetentionCohortRow
  rows: RetentionCohortRow[]
}

export interface LTVCell {
  day: number
  revenue_cent: number
  base: number
  ltv_yuan: number | null
  matured: boolean
}

export interface LTVCohortRow {
  cohort_date: string
  cohort_size: number
  paying_users: number
  pay_rate: number
  cells: LTVCell[]
  total: LTVCell
}

export interface LTVCohortPayload {
  start_date: string
  end_date: string
  cohort_type: CohortType | string
  horizons: number[]
  summary: LTVCohortRow
  rows: LTVCohortRow[]
}

export interface ChannelRevenueRow {
  channel_app_id: number
  channel_app_code: string
  channel_app_name: string
  dau: number
  new_reg: number
  rolling_reg: number
  revenue_cent: number
  revenue_share: number
  paid_orders: number
  paying_users: number
  new_paying_users: number
  new_reg_paying_users: number
  new_reg_pay_rate: number
  pay_rate: number
  arpu: number
  arppu: number
}

export interface ChannelRevenuePayload {
  start_date: string
  end_date: string
  summary: ChannelRevenueRow
  rows: ChannelRevenueRow[]
}

export type PayTierMode = 'order' | 'user'

export interface PayTierRow {
  tier_key: string
  label: string
  orders: number
  paying_users: number
  revenue_cent: number
  order_share: number
  user_share: number
  revenue_share: number
  avg_order_yuan: number
}

export interface PayTierSummary {
  total_orders: number
  total_paying_users: number
  total_revenue_cent: number
  avg_order_yuan: number
}

export interface PayTiersPayload {
  start_date: string
  end_date: string
  mode: PayTierMode | string
  summary: PayTierSummary
  rows: PayTierRow[]
}

export interface MonthlyTotalRow {
  month: string
  dau: number
  new_reg: number
  revenue_cent: number
  paid_orders: number
  paying_users: number
  pay_rate: number
  arpu: number
  arppu: number
}

export interface MonthlyChannelRow {
  month: string
  channel_app_id: number
  channel_app_code: string
  channel_app_name: string
  dau: number
  new_reg: number
  revenue_cent: number
  revenue_share: number
  paid_orders: number
  paying_users: number
  pay_rate: number
  arpu: number
  arppu: number
}

export interface MonthlyRevenuePayload {
  start_month: string
  end_month: string
  monthly_totals: MonthlyTotalRow[]
  rows: MonthlyChannelRow[]
}

export type BehaviorScope = 'created' | 'active'

export interface OnlineDurationSummary {
  total_active_user_days: number
  recorded_user_days: number
  unrecorded_user_days: number
  total_online_sec: number
  avg_online_minutes: number
  recorded_avg_minutes: number
  median_online_minutes: number
  p90_online_minutes: number
  avg_daily_logins: number
}

export interface OnlineDurationBucket {
  key: string
  label: string
  user_days: number
  share: number
  total_online_sec: number
  avg_minutes: number
  avg_logins: number
}

export interface OnlineDurationDailyRow {
  stat_date: string
  active_users: number
  recorded_users: number
  avg_online_minutes: number
  recorded_avg_minutes: number
  avg_logins: number
}

export interface OnlineDurationPayload {
  start_date: string
  end_date: string
  summary: OnlineDurationSummary
  buckets: OnlineDurationBucket[]
  daily: OnlineDurationDailyRow[]
}

export interface LevelDistributionSummary {
  total_roles: number
  active_roles: number
  churned_roles: number
  overall_churn_rate: number
  avg_level: number
  max_level: number
  peak_churn_bucket: string
}

export interface LevelBucketRow {
  bucket_key: string
  bucket_label: string
  min_level: number
  max_level: number
  role_count: number
  role_share: number
  active_roles: number
  churned_roles: number
  churn_rate: number
  churn_share: number
  paying_roles: number
  paying_share: number
}

export interface LevelDistributionPayload {
  start_date: string
  end_date: string
  scope: BehaviorScope | string
  churn_days: number
  bucket_size: number
  summary: LevelDistributionSummary
  total_buckets: number
  page: number
  page_size: number
  chart_rows: LevelBucketRow[]
  rows: LevelBucketRow[]
}

export interface StageFunnelSummary {
  total_roles: number
  progressed_roles: number
  no_stage_roles: number
  progress_rate: number
  max_stage_label: string
  peak_dropoff_stage: string
}

export interface StageFunnelRow {
  stage_id: string
  stage_label: string
  stage_num: number
  is_numeric: boolean
  stopped_roles: number
  reached_roles: number
  reach_rate: number
  step_pass_rate: number
  dropoff_rate: number
  churned_roles: number
  churn_rate: number
}

export interface StageFunnelPayload {
  start_date: string
  end_date: string
  scope: BehaviorScope | string
  churn_days: number
  search: string
  summary: StageFunnelSummary
  total_stages: number
  page: number
  page_size: number
  funnel_chart: StageFunnelRow[]
  rows: StageFunnelRow[]
}

export interface ProfessionRow {
  profession_id: string
  profession_name: string
  role_count: number
  role_share: number
  active_roles: number
  churned_roles: number
  churn_rate: number
  avg_level: number
  paying_roles: number
  pay_rate: number
  revenue_cent: number
  revenue_share: number
  paid_orders: number
  arpu: number
  arppu: number
}

export interface ProfessionStatsPayload {
  start_date: string
  end_date: string
  scope: BehaviorScope | string
  churn_days: number
  summary: ProfessionRow
  rows: ProfessionRow[]
}

export type ExportReportType =
  | 'overview_daily'
  | 'retention_cohort'
  | 'ltv_cohort'
  | 'channel_revenue'
  | 'monthly_revenue'
  | 'behavior_levels'
  | 'behavior_stages'
  | 'behavior_professions'

export interface ExportDownloadResult {
  blob: Blob
  filename: string
  rowCount: number
}

export interface IngestNatsStats {
  enabled: boolean
  healthy: boolean
  received: number
  role_written: number
  server_online_written: number
  server_open_written: number
  dlq_count: number
  write_errors: number
  last_message_at?: string
}

export interface IngestOrderSyncStats {
  enabled: boolean
  watermark_at?: string
  watermark_id: number
  total_synced: number
  sync_errors: number
  last_sync_at?: string
  last_reconcile_at?: string
}

export interface IngestMetaCacheStats {
  game_count: number
  channel_app_count: number
  loaded_at?: string
}

export interface IngestStatusPayload {
  auth_mode: string
  nats?: IngestNatsStats
  order_sync?: IngestOrderSyncStats
  meta_cache?: IngestMetaCacheStats
}
