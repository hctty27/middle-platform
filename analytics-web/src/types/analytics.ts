declare global {
  interface Window {
    __ANALYTICS_CONFIG__?: {
      apiBase?: string
      authMode?: 'hmac' | 'sso'
    }
  }
}

export interface ApiEnvelope<T> {
  code: number
  message: string
  data: T
}

export interface GameOption {
  id: number
  name: string
  code: string
}

export interface EnvOption {
  value: string
  label: string
}

export interface RegionOption extends GameOption {
  game_id: number
  env_type: string
}

export interface ServerGroupOption extends GameOption {
  game_id: number
  region_id: number
}

export interface ChannelAppOption extends GameOption {
  prod_server_group_id: number
  test_server_group_id: number
}

export interface ServerIdentity {
  server_key: string
  env: 'prod' | 'test'
  region_id: number
  server_group_id: number
  server_id: string
  server_name: string
}

export interface ServerOption extends ServerIdentity {
  open_time?: string
}

export interface ScopeOptions {
  games: GameOption[]
  regions: RegionOption[]
  serverGroups: ServerGroupOption[]
}

export interface FilterOptionsPayload {
  games: GameOption[]
  regions: RegionOption[]
  server_groups: ServerGroupOption[]
  envs: EnvOption[]
  channel_apps: ChannelAppOption[]
  servers: ServerOption[]
  servers_truncated?: boolean
  max_lookback_days?: number | null
  min_query_date?: string
}

export interface CommonFilter {
  game_id: number
  env: 'prod' | 'all' | 'test'
  region_ids?: number[]
  server_group_ids?: number[]
  channel_app_ids?: number[]
  server_ids?: string[]
  server_ranges?: string[]
}

export interface GlobalContextState {
  gameId: number | null
  env: 'prod' | 'all'
  regionIds: number[]
  serverGroupIds: number[]
  channelAppIds: number[]
  serverIds: string[]
  serverRanges?: string[]
  dateRange: [string, string]
}

export interface OverviewRow {
  stat_date: string
  dau: number
  new_reg: number
  old_active: number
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
  old_revenue_cent: number
  new_reg_pay_rate: number
  new_reg_arpu: number
  new_reg_arppu: number
  ret_10m_users: number
  ret_30m_users: number
  ret_10m_rate: number
  ret_30m_rate: number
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
  old_active: number | null
  rolling_reg: number | null
  new_roles: number | null
  effective_create: number | null
  effective_create_rate: number | null
  revenue_cent: number | null
  paid_orders: number | null
  paying_users: number | null
  new_paying_users: number | null
  new_reg_paying_users: number | null
  new_reg_revenue_cent: number | null
  old_revenue_cent: number | null
  new_reg_pay_rate: number | null
  new_reg_arpu: number | null
  new_reg_arppu: number | null
  ret_10m_rate: number | null
  ret_30m_rate: number | null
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
  entity_type?: EntityType
  current: OverviewRow
  previous: OverviewRow
  deltas: OverviewDeltas
  channel_filter_note?: string
  compare_restricted_note?: string
}

export interface OverviewDailyPayload {
  start_date: string
  end_date: string
  entity_type?: EntityType
  summary: OverviewRow
  rows: OverviewRow[]
  channel_filter_note?: string
}

export type CohortType = 'new_reg' | 'rolling_reg' | 'all_create'
export type EntityType = 'open_id' | 'role_id'
export type RetentionType = 'active' | 'paying_active' | 'paying_repurchase'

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
  cohort_type: CohortType
  entity_type: EntityType
  retention_type: RetentionType
  horizons: number[]
  summary: RetentionCohortRow
  rows: RetentionCohortRow[]
}

export interface RetentionPayBucketRow {
  bucket_key: string
  bucket_label: string
  cohort_size: number
  share_pct: number
  cells: RetentionCell[]
}

export interface RetentionPayBucketPayload {
  start_date: string
  end_date: string
  cohort_type: CohortType
  entity_type: EntityType
  retention_type: RetentionType
  horizons: number[]
  summary: RetentionPayBucketRow
  rows: RetentionPayBucketRow[]
}

export type ProductGranularity = 'summary' | 'daily'
export type ProductSortBy = 'revenue' | 'orders' | 'payers'
export type SortOrder = 'desc' | 'asc'

export interface ProductRevenueRow {
  stat_date?: string
  product_id: string
  product_name: string
  paid_orders: number
  order_share_pct: number
  paying_users: number
  payer_share_pct: number
  orders_per_payer: number
  revenue_cent: number
  revenue_share_pct: number
  avg_order_yuan: number
}

export interface ProductChartSlice {
  label: string
  product_id?: string
  revenue_cent: number
  revenue_share_pct: number
  paid_orders: number
  order_share_pct: number
  is_others?: boolean
  item_count?: number
}

export interface ProductRevenuePayload {
  start_date: string
  end_date: string
  granularity: ProductGranularity
  keyword?: string
  sort_by: ProductSortBy
  sort_order: SortOrder
  page: number
  page_size: number
  total: number
  summary: ProductRevenueRow
  rows: ProductRevenueRow[]
  top_chart: {
    bar: ProductChartSlice[]
    pie: ProductChartSlice[]
  }
}

export interface MetricDefinition {
  key: string
  name: string
  short_name: string
  group: string
  unit: string
  formula: string
  description: string
}

export interface MetricCatalogPayload {
  metrics: MetricDefinition[]
  timezone: string
}

export type ExportReportType =
  | 'overview_daily'
  | 'retention_cohort'
  | 'retention_pay_buckets'
  | 'ltv_cohort'
  | 'ltv_pay_buckets'
  | 'channel_revenue'
  | 'monthly_revenue'
  | 'revenue_products'
  | 'behavior_levels'
  | 'behavior_stages'
  | 'behavior_professions'

export type RawTableType = 'v_roles' | 'v_orders' | 'v_daily_activity' | 'v_server_open'
export type RealtimeCompareType = 'yesterday' | '7d_ago' | 'none' | (string & {})
export type PayTierMode = 'order' | 'user'
export type BehaviorScope = 'created' | 'active'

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

export interface RealtimeOverviewPayload {
  date: string
  compare_date: string
  latest_online_slot: string
  today: RealtimeSnapshot
  compare: RealtimeSnapshot
  deltas: {
    ccu: number | null
    pcu: number | null
    acu: number | null
    dau: number | null
    new_reg: number | null
    revenue_cent: number | null
    paid_orders: number | null
    paying_users: number | null
  }
  top_servers: Array<ServerIdentity & {
    ccu: number
    pcu: number
    revenue_cent: number
    paid_orders: number
  }>
  compare_restricted_note?: string
}

export interface RealtimeTrendPayload {
  date: string
  compare_date: string
  ccu_series: Array<{ slot: string; current: number | null; compare: number | null }>
  revenue_5m_series?: Array<{ slot: string; current: number | null; compare: number | null }>
  new_reg_5m_series?: Array<{ slot: string; current: number | null; compare: number | null }>
  compare_restricted_note?: string
}

export interface LTVCell {
  day: number
  revenue_cent: number
  base: number
  ltv_yuan: number | null
  multiple: number | null
  matured: boolean
}

export interface LTVCohortRow {
  cohort_date: string
  cohort_size: number
  paying_users: number
  pay_rate: number
  d0_revenue_cent: number
  cells: LTVCell[]
  total: LTVCell
}

export interface LTVCohortPayload {
  start_date: string
  end_date: string
  cohort_type: CohortType
  entity_type?: EntityType
  horizons: number[]
  summary: LTVCohortRow
  rows: LTVCohortRow[]
}

export interface LTVPayBucketRow {
  bucket_key: string
  bucket_label: string
  cohort_size: number
  share_pct: number
  paying_users: number
  pay_rate: number
  d0_revenue_cent: number
  cells: LTVCell[]
  total: LTVCell
}

export interface LTVPayBucketPayload {
  start_date: string
  end_date: string
  cohort_type: CohortType
  entity_type: EntityType
  horizons: number[]
  summary: LTVPayBucketRow
  rows: LTVPayBucketRow[]
}

export interface ChannelRevenueRow {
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

export interface ChannelRevenuePayload {
  start_date: string
  end_date: string
  summary: ChannelRevenueRow
  rows: ChannelRevenueRow[]
}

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

export interface PayTiersPayload {
  start_date: string
  end_date: string
  mode: PayTierMode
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

export interface MonthlyRevenuePayload {
  start_month: string
  end_month: string
  effective_start_date?: string
  window_note?: string
  monthly_totals: MonthlyTotalRow[]
}

export interface OnlineDurationPayload {
  start_date: string
  end_date: string
  summary: {
    avg_online_minutes: number
    median_online_minutes: number
    p90_online_minutes: number
    avg_daily_logins: number
  }
  buckets: Array<{ key: string; label: string; user_days: number; share: number }>
  daily: Array<{ stat_date: string; active_users: number; avg_online_minutes: number }>
}

export interface LevelDistributionPayload {
  summary: { total_roles: number; active_roles: number; churned_roles: number; overall_churn_rate: number; avg_level: number; max_level: number }
  total_buckets: number
  rows: Array<{ bucket_label: string; role_count: number; role_share: number; active_roles: number; churned_roles: number; churn_rate: number; paying_roles: number; paying_share: number }>
}

export interface StageFunnelPayload {
  summary: { total_roles: number; progressed_roles: number; progress_rate: number; max_stage_label: string; peak_dropoff_stage: string }
  total_stages: number
  rows: Array<{ stage_label: string; stopped_roles: number; reached_roles: number; reach_rate: number; dropoff_rate: number; churn_rate: number }>
}

export interface ProfessionStatsPayload {
  rows: Array<{ profession_name: string; role_count: number; role_share: number; churn_rate: number; paying_roles: number; pay_rate: number; revenue_cent: number; arpu: number; arppu: number }>
}

export interface IngestStatusPayload {
  auth_mode: string
  nats?: { enabled: boolean; healthy: boolean; received: number; role_written: number; dlq_count: number }
  order_sync?: { enabled: boolean; total_synced: number; sync_errors: number; last_sync_at?: string }
  meta_cache?: { game_count: number; channel_app_count: number }
}

export interface ExportDownloadResult {
  blob: Blob
  filename: string
  rowCount: number
}
