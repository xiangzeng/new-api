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

// ============================================================================
// Request Guard (Stage 1 + Stage 2 Jev) Types
// ============================================================================

export type RequestGuardMode = 'enforce' | 'observe' | 'off'

export type RequestGuardSecondStageMode =
  | 'off'
  | 'shadow_async'
  | 'shadow_sync'
  | 'enforce'

export type RequestGuardPolicyAction =
  | 'observe'
  | 'rate_limit'
  | 'gray_block'
  | 'block'

export type RequestGuardTimeRange = '1h' | '6h' | '24h' | '3d' | '7d' | '30d'

export type RequestGuardDimensionKey =
  | 'jailbreak_bypass'
  | 'explicit_nsfw'
  | 'upstream_high_risk_abuse'
  | 'bulk_distillation_task'

export interface RequestGuardJevCustomRule {
  id: string
  dimension: RequestGuardDimensionKey
  polarity: 'true' | 'false'
  text: string
  enabled: boolean
}

export interface RequestGuardEvidencePeerNode {
  node_prefix: string
  base_url: string
}

export interface RequestGuardEvidenceSample {
  request_id: string
  content_hash?: string
  content_hash_prefix?: string
  system_excerpt?: string
  user_excerpt?: string
  captured_at: number
  first_seen_at?: number
  last_seen_at?: number
  expires_at: number
  hit_count?: number
  node_name?: string
  nodes?: string[]
  decision?: string
  capture_reason?: string
  capture_reasons?: string[]
  model?: string
  redacted?: boolean
}

export interface RequestGuardEventEvidenceData {
  available: boolean
  sampling_enabled: boolean
  current_node: string
  resolved_node?: string
  from_peer?: boolean
  peer_error?: string
  sample?: RequestGuardEvidenceSample | null
}

export interface RequestGuardSourcePolicy {
  name: string
  enabled: boolean
  priority: number
  groups: string[]
  user_ids: number[]
  token_ids: number[]
  user_agents: string[]
  model_prefixes: string[]
  only_risk_shape: boolean
  action: RequestGuardPolicyAction
  rpm_limit: number
  gray_block_percent: number
}

export interface RequestGuardConfig {
  enabled: boolean
  mode: RequestGuardMode
  max_inspect_body_bytes: number
  max_regex_scan_bytes: number
  max_excerpt_bytes: number

  exempt_user_ids: number[]
  exempt_token_ids: number[]

  whitelist_enabled: boolean
  whitelist_anthropic_beta_keywords: string[]
  whitelist_user_agent_prefixes: string[]
  whitelist_system_prefixes: string[]
  whitelist_require_safe_shape: boolean

  blacklist_user_ids: number[]
  blacklist_token_ids: number[]
  blacklist_user_agents: string[]
  blacklist_content_hashes: string[]
  blacklist_keywords: string[]
  blacklist_regexes: string[]

  soft_keywords: string[]
  suspect_user_agents: string[]
  high_risk_groups: string[]
  flag_non_stream_single_turn_no_tool: boolean
  non_stream_single_turn_min_chars: number

  empty_502_keywords: string[]
  empty_502_max_retries_normal: number
  empty_502_max_retries_risk: number
  empty_502_window_seconds: number
  empty_502_gray_threshold: number
  empty_502_cooldown_threshold: number
  empty_502_cooldown_risk_only: boolean
  empty_502_count_risk_only: boolean
  empty_502_cooldown_per_token: boolean
  empty_502_cooldown_hold_seconds: number
  empty_502_fingerprint_window_seconds: number
  empty_502_fingerprint_block_threshold: number
  empty_502_channel_window_seconds?: number
  empty_502_channel_alert_threshold?: number
  empty_502_channel_trip_threshold?: number

  source_policies: RequestGuardSourcePolicy[]

  second_stage_enabled: boolean
  second_stage_mode: RequestGuardSecondStageMode
  second_stage_enforce_groups?: string[]
  second_stage_violation_cooldown_enabled?: boolean
  second_stage_violation_window_seconds?: number
  second_stage_violation_cooldown_risk_only?: boolean
  second_stage_violation_cooldown_per_token?: boolean
  second_stage_violation_cooldown_steps?: {
    count: number
    hold_seconds: number
  }[]
  second_stage_endpoint: string
  second_stage_model: string
  second_stage_timeout_ms: number
  second_stage_cache_ttl_seconds: number
  second_stage_sample_rate: number
  second_stage_always_review_recent_502: boolean
  second_stage_trigger_tags: string[]
  second_stage_min_excerpt_chars: number
  second_stage_action_jailbreak: 'block' | 'detour'
  second_stage_action_explicit_nsfw: 'block' | 'detour'
  second_stage_action_high_risk_abuse: 'block' | 'detour'
  second_stage_action_bulk_distillation: 'block' | 'detour'
  second_stage_threshold_jailbreak: number
  second_stage_threshold_explicit_nsfw: number
  second_stage_threshold_high_risk_abuse: number
  second_stage_threshold_bulk_distillation: number
  second_stage_block_on_risk_level_block: boolean
  second_stage_risk_level_block_confidence: number
  second_stage_circuit_fail_threshold: number
  second_stage_circuit_open_seconds: number
  second_stage_fail_closed_groups: string[]
  second_stage_fail_closed_token_ids: number[]
  second_stage_fail_closed_user_ids: number[]
  second_stage_evidence_sampling_enabled?: boolean
  second_stage_evidence_ttl_seconds?: number
  second_stage_evidence_max_bytes?: number
  second_stage_evidence_peer_nodes?: RequestGuardEvidencePeerNode[]
  second_stage_custom_rules?: RequestGuardJevCustomRule[]
}

export interface RequestGuardCircuitStatus {
  open: boolean
  open_until_ms?: number
  consecutive_failures: number
  total_providers?: number
  healthy_providers?: number
  open_providers?: number
}

export interface RequestGuardJevProviderView {
  id: string
  name: string
  enabled: boolean
  base_url: string
  resolved_endpoint: string
  model: string
  api_key_configured: boolean
  api_key_masked: string
  source: string
  circuit?: RequestGuardCircuitStatus
}

export interface RequestGuardJevProviderInput {
  id: string
  name: string
  enabled: boolean
  base_url: string
  model: string
  api_key: string
  clear_api_key?: boolean
}

export interface RequestGuardConfigData {
  config: RequestGuardConfig
  defaults?: RequestGuardConfig
  can_edit: boolean
  node_name?: string
  jev_api_key_configured: boolean
  jev_api_key_source: string
  jev_api_key_masked: string
  jev_providers?: RequestGuardJevProviderView[]
  jev_circuit?: RequestGuardCircuitStatus
}

export interface RequestGuardConfigUpdatePayload extends RequestGuardConfig {
  jev_api_key?: string
  clear_jev_api_key?: boolean
  jev_providers?: RequestGuardJevProviderInput[]
}

export interface RequestGuardDimensionStat {
  key: RequestGuardDimensionKey
  threshold: number
  hit_count: number
  high_count: number
  mid_count: number
  avg_score: number
  max_score: number
}

export interface RequestGuardOverview {
  start_time: number
  end_time: number
  total_events: number
  blocked_count: number
  rate_limited_count: number
  gray_tagged_count: number
  shadow_flag_count: number
  second_stage_block_count: number
  empty_502_cooldown_count: number
  empty_502_fingerprint_count: number
  empty_502_retry_capped_count: number
  second_stage_total_count: number
  second_stage_cached_count: number
  second_stage_cache_hit_rate: number
  second_stage_latency_p50_ms: number
  second_stage_latency_p95_ms: number
  second_stage_uncached_p95_ms: number
  second_stage_latency_samples: number
  dimensions: RequestGuardDimensionStat[]
}

export interface RequestGuardOverviewData {
  range: string
  overview: RequestGuardOverview
  enabled: boolean
  mode: RequestGuardMode
  second_stage_enabled: boolean
  second_stage_mode: RequestGuardSecondStageMode
  can_edit: boolean
  node_name?: string
  jev_api_key_configured: boolean
  jev_api_key_source: string
  jev_api_key_masked: string
  jev_providers?: RequestGuardJevProviderView[]
  jev_circuit?: RequestGuardCircuitStatus
}

export interface RequestGuardShape {
  parsed: boolean
  body_skipped?: boolean
  model?: string
  stream: boolean
  message_count: number
  user_message_count: number
  assistant_message_count: number
  system_count: number
  tools_count: number
  has_tool_result?: boolean
  has_media?: boolean
  total_text_chars: number
  est_input_tokens: number
}

export interface RequestGuardSecondStageVerdict {
  reviewer: string
  decision: 'allow' | 'shadow_flag' | 'block' | string
  risk_level: string
  scores: Partial<Record<RequestGuardDimensionKey, number>>
  cached: boolean
  latency_ms: number
  reason?: string
}

export interface RequestGuardEventItem {
  id: number
  request_id: string
  created_at: number
  user_id: number
  username: string
  token_id: number
  token_name: string
  group: string
  model: string
  protocol: string
  node_name: string
  client_tag?: string
  content_hash?: string
  decision: string
  mode: string
  risk_tags: string[]
  matched_rules: string[]
  policy_name?: string
  shape: RequestGuardShape
  recent_empty_502_user: number
  recent_empty_502_token: number
  empty_502_attempts: number
  empty_502_retry_capped: boolean
  is_empty_502_cooldown: boolean
  is_empty_502_fingerprint: boolean
  second_stage?: RequestGuardSecondStageVerdict | null
}

export interface RequestGuardEventPage {
  page: number
  page_size: number
  total: number
  items: RequestGuardEventItem[] | null
}

export type RequestGuardDecisionFilter =
  | ''
  | 'flagged'
  | 'blocked'
  | 'rate_limited'
  | 'gray_tagged'
  | 'shadow_flag'
  | 'risk_level_block'
  | 'second_stage_block'
  | 'empty_502'

export interface RequestGuardEventQuery {
  range: RequestGuardTimeRange
  decision?: RequestGuardDecisionFilter
  risk_tag?: string
  score_dim?: RequestGuardDimensionKey | ''
  min_score?: number
  user_id?: number
  username?: string
  token_id?: number
  group?: string
  model?: string
  content_hash?: string
  p: number
  page_size: number
}

export interface RequestGuardJevTestResult {
  ok: boolean
  status_code?: number
  latency_ms: number
  provider_id?: string
  provider_name?: string
  endpoint: string
  model: string
  response_model?: string
  risk_level?: string
  risk_level_confidence?: number
  scores?: Record<string, number>
  input_tokens?: number
  output_tokens?: number
  error?: string
}

export interface RequestGuardJevTestResponse {
  result: RequestGuardJevTestResult
  jev_circuit?: RequestGuardCircuitStatus
  jev_providers?: RequestGuardJevProviderView[]
}

export type RequestGuardQuickActionType =
  | 'add_exempt'
  | 'add_blacklist'
  | 'add_fail_closed'

export type RequestGuardQuickActionTarget =
  | 'user'
  | 'token'
  | 'group'
  | 'content_hash'

export interface RequestGuardQuickActionPayload {
  action: RequestGuardQuickActionType
  target_type: RequestGuardQuickActionTarget
  value: string
  remove_conflict?: boolean
}
