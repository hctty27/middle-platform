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
