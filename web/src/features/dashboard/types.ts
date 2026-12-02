/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import type { TimeGranularity } from '@/lib/time'

// ============================================================================
// Quota & Usage Data Types
// ============================================================================

export interface QuotaDataItem {
  id?: number
  user_id?: number
  username?: string
  model_name?: string
  created_at: number
  token_used?: number
  count?: number
  quota?: number
}

export interface FlowQuotaDataItem {
  user_id?: number
  username?: string
  node_name?: string
  use_group?: string
  token_id?: number
  token_name?: string
  channel_id?: number
  channel_name?: string
  model_name?: string
  token_used?: number
  count?: number
  quota?: number
}

export type FlowMetric = 'quota' | 'tokens' | 'requests'

export type FlowOverflowMode = 'aggregate' | 'hide'

export type FlowRole = 'user' | 'admin' | 'root'

export type FlowNodeKind =
  | 'user'
  | 'node'
  | 'token'
  | 'group'
  | 'model'
  | 'channel'

export interface FlowNodeFilter {
  kind: FlowNodeKind
  id: string
}

export interface FlowLinkSelection {
  source: string
  target: string
}

export interface FlowBuildOptions {
  role?: FlowRole
  selectedUsers?: string[]
  selectedNodes?: FlowNodeFilter[]
  activeNode?: FlowNodeFilter
  activeLink?: FlowLinkSelection
  colorPalette?: readonly string[]
  visibleStages?: FlowNodeKind[]
  topNodeLimit?: number
  overflowMode?: FlowOverflowMode
  // When true, sensitive node labels (users, tokens, nodes, groups, channels)
  // are partially masked in the rendered graph while keeping node identity so
  // the Sankey shape stays intact.
  maskSensitive?: boolean
  // Resolves the label for a token whose record no longer exists (deleted).
  // Lets the caller inject a localized string such as "Deleted (123)".
  deletedTokenLabel?: (tokenId: number) => string
  otherNodeLabel?: (kind: FlowNodeKind) => string
}

export interface DashboardFlowNode {
  id: string
  label: string
  kind: FlowNodeKind
  value: number
  requests: number
  quota: number
  tokens: number
  color: string
  colorKey: string
  highlighted?: boolean
  dimmed?: boolean
}

export interface DashboardFlowLink {
  source: string
  target: string
  value: number
  requests: number
  quota: number
  tokens: number
  sourceLabel: string
  targetLabel: string
  color: string
  linkColor: string
  linkAlpha: number
  hoverColor: string
  colorKey: string
  share: number
  highlighted?: boolean
  dimmed?: boolean
}

export interface DashboardFlowGraph {
  nodes: DashboardFlowNode[]
  links: DashboardFlowLink[]
}

export interface FlowUserFilterOption {
  value: string
  label: string
  valueLabel: string
  valueRaw: number
  color: string
}

export interface FlowNodeFilterOption {
  kind: FlowNodeKind
  value: string
  label: string
  valueLabel: string
  valueRaw: number
  color: string
}

export interface FlowFilterOptions {
  users: FlowUserFilterOption[]
  nodes: FlowNodeFilterOption[]
}

export interface FlowSummary {
  quota: number
  tokens: number
  requests: number
}

export interface ProcessedFlowData {
  summary: FlowSummary
  flow: DashboardFlowGraph
  filterOptions: FlowFilterOptions
}

// ============================================================================
// Uptime Monitoring Types
// ============================================================================

export interface UptimeMonitor {
  name: string
  uptime: number
  status: number
  group?: string
}

export interface UptimeGroupResult {
  categoryName: string
  monitors: UptimeMonitor[]
}

// ============================================================================
// Dashboard Filter Types
// ============================================================================

export interface DashboardFilters {
  start_timestamp?: Date
  end_timestamp?: Date
  time_granularity?: TimeGranularity
  username?: string
}

export type ConsumptionDistributionChartType = 'bar' | 'area'

export type ModelAnalyticsChartTab = 'trend' | 'proportion' | 'top'

export interface DashboardChartPreferences {
  consumptionDistributionChart: ConsumptionDistributionChartType
  modelAnalyticsChart: ModelAnalyticsChartTab
  defaultTimeRangeDays: number
  defaultTimeGranularity: TimeGranularity
}

// User analytics selections are held by the dashboard parent so they survive
// switching between dashboard sub-sections, matching the model/flow filters.
export interface UserChartsFilters {
  timeGranularity: TimeGranularity
  selectedRange: number
  topUserLimit: number
}

// ============================================================================
// API Info Types
// ============================================================================

export interface ApiInfoItem {
  url: string
  route: string
  description: string
  color: string
}

export interface PingStatus {
  latency: number | null
  testing: boolean
  error: boolean
}

export type PingStatusMap = Record<string, PingStatus>

// ============================================================================
// Chart Types
// ============================================================================

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type VChartSpec = Record<string, any>

export interface ProcessedChartData {
  spec_pie: VChartSpec
  spec_line: VChartSpec
  spec_area: VChartSpec
  spec_model_line: VChartSpec
  spec_rank_bar: VChartSpec
  totalQuotaDisplay: string
  totalCountDisplay: string
}

export interface ProcessedUserChartData {
  spec_user_rank: VChartSpec
  spec_user_trend: VChartSpec
}

// ============================================================================
// Announcement Types
// ============================================================================

export interface AnnouncementItem {
  id?: number
  content: string
  publishDate?: string
  type?: 'default' | 'ongoing' | 'success' | 'warning' | 'error'
  extra?: string
}

// ============================================================================
// FAQ Types
// ============================================================================

export interface FAQItem {
  id?: number
  question: string
  answer: string
}

// ============================================================================
// Usage Monitor (anti-abuse) Types
// ============================================================================

export type AnomalySeverity = 'critical' | 'warn' | 'info'

export type AnomalySeverityCounts = Partial<Record<AnomalySeverity, number>>

/** Which kind of past days the "usual" baseline is computed from. */
export type MonitorDayType = 'weekday' | 'weekend' | 'all'

export interface MonitorDailyQuota {
  date: string
  quota: number
  weekend: boolean
}

export interface MonitorShareEntry {
  name: string
  quota: number
  share: number
}

/** none; notice = above own max by the notice amount; high = by the alert amount. */
export type MonitorDeviationLevel = 'none' | 'notice' | 'high'

/** Today's request rhythm against the user's own last 14 days. */
export interface MonitorActivity {
  baseline_ready: boolean
  /** Highest 30-minute average RPM today. */
  peak_rpm: number
  peak_at: number
  /** p99 of the user's usual 30-minute RPM. */
  baseline_rpm: number
  rpm_spike: boolean
  baseline_streamless: number
  baseline_avg_prompt: number
  distill_like: boolean
  distill_at?: number
  distill_rpm?: number
  distill_streamless?: number
  distill_avg_prompt?: number
  distill_windows?: number
}

export interface MonitorUserSummary {
  user_id: number
  username: string
  role: number
  created_at: number
  active_days: number
  baseline_ready: boolean
  day_type: MonitorDayType
  last7: MonitorDailyQuota[]
  today: number
  usual_day: number
  usual_day_max: number
  usual_so_far: number
  /** Highest same-type day up to the same time: the user's own normal ceiling. */
  usual_max_so_far: number
  /** Today minus usual_max_so_far (today's total when there is no baseline). */
  excess_over_max: number
  deviation_level: MonitorDeviationLevel
  activity?: MonitorActivity | null
  today_families: MonitorShareEntry[] | null
  usual_families: MonitorShareEntry[] | null
  new_families: string[] | null
}

export interface MonitorOverview {
  generated_at: number
  day_type: MonitorDayType
  today_total: number
  usual_so_far_total: number
  active_today: number
  deviating_users: number
  users: MonitorUserSummary[] | null
}

export interface MonitorSeverityStat {
  severity: AnomalySeverity
  count: number
  oldest: number
}

export interface MonitorOverviewData {
  overview: MonitorOverview
  open: Partial<Record<AnomalySeverity, MonitorSeverityStat>>
  today_new: AnomalySeverityCounts
  open_alerts_by_user: Record<string, AnomalySeverityCounts>
}

/** 0 = open, 1 = resolved, 2 = false positive */
export type AnomalyEventStatus = 0 | 1 | 2

export type AnomalyStatusFilter = 'open' | 'resolved' | 'false_positive' | 'all'

export interface AnomalyEvent {
  id: number
  dedupe_key: string
  user_id: number
  username: string
  rule: string
  severity: AnomalySeverity
  summary: string
  evidence: string
  observed_quota: number
  baseline_quota: number
  window_start: number
  window_end: number
  notify_status: number
  notified_at: number
  status: AnomalyEventStatus
  handled_by: string
  handled_at: number
  note: string
  created_at: number
}

export interface AnomalyEventPage {
  page: number
  page_size: number
  total: number
  items: AnomalyEvent[] | null
}

export type AnomalySeverityFilter = AnomalySeverity | '' | 'warn_up'

export interface AnomalyEventQuery {
  status: AnomalyStatusFilter
  /** '' = all levels, 'warn_up' = warning and critical. */
  severity?: AnomalySeverityFilter
  rule?: string
  keyword?: string
  user_id?: number
  p: number
  page_size: number
}

export interface MonitorWeekdayQuota {
  weekday: number
  median: number
  max: number
  today: boolean
}

export interface MonitorHourQuota {
  hour: number
  usual: number
  today: number
}

export interface MonitorFamilyCompare {
  family: string
  base_quota: number
  base_share: number
  today_quota: number
  today_share: number
  new: boolean
}

export interface MonitorTokenUsage {
  token_id: number
  base_quota: number
  today_quota: number
  new: boolean
}

export interface MonitorProfile {
  summary: MonitorUserSummary
  weekdays: MonitorWeekdayQuota[]
  hours: MonitorHourQuota[]
  families: MonitorFamilyCompare[] | null
  today_models: MonitorShareEntry[] | null
  daily: MonitorDailyQuota[]
  usual_workday: number
  usual_weekend: number
  tokens: MonitorTokenUsage[] | null
}

export interface MonitorTokenInfo {
  name: string
  created_time: number
  deleted: boolean
}

export interface MonitorProfileData {
  profile: MonitorProfile
  tokens: Record<string, MonitorTokenInfo>
}
