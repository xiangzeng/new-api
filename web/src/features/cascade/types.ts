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
export type CascadeHealthState = 'healthy' | 'cooling' | 'probing'

export type CascadeChannelHealth = {
  channel_id: number
  state: CascadeHealthState
  consecutive_failures: number
  recovery_successes: number
  tripped_at?: number
  cooldown_remaining?: number
  last_error?: string
  last_error_at?: number
}

export type CascadeChannelMetricsWindow = {
  attempts: number
  faults: number
  error_rate: number
  trips: number
  restores: number
  avg_latency_ms: number
  avg_ttft_ms: number
  /** 参与缓存统计的请求数（仅聊天类）；为 0 时下面几项无意义 */
  cache_samples: number
  /** 归一后的总输入 token（未缓存 + 命中 + 写入） */
  cache_input_tokens: number
  cache_read_tokens: number
  cache_write_tokens: number
  /** 按 token 加权：命中 / 总输入 */
  cache_hit_rate: number
  /** 按 token 加权：写入 / 总输入（OpenAI 语义恒为 0） */
  cache_write_rate: number
}

export type CascadeChannelMetrics = {
  '1h': CascadeChannelMetricsWindow
  '24h': CascadeChannelMetricsWindow
}

export type CascadeChannel = {
  id: number
  name: string
  type: number
  status: number
  priority: number
  weight: number
  health?: CascadeChannelHealth
  metrics?: CascadeChannelMetrics
  /** 近 60 秒在本分组被选中的次数（滚动窗口，选中即记账，各分组独立计数） */
  rpm: number
  /** 近 60 秒在全部分组被选中的次数合计（上游实际承受的总压力） */
  rpm_total: number
  /** 本分组的 RPM 水位线，0 = 不限流 */
  rpm_watermark: number
  /** 每日额度上限（quota 单位），0 = 不限；与 RPM 水位线二选一 */
  daily_quota_cap: number
  /** 今天（服务器本地时间 0 点起）累计消耗（quota 单位） */
  today_used_quota: number
  /** 该渠道在本分组生效的客户端画像准入策略 */
  client_routing_policy?: EffectiveChannelClientRoutingPolicy
  /** 该渠道在本分组近 1h 的客户端画像构成 */
  client_profile_stats?: ChannelClientProfileSummary
}

export type ClientRoutingMode = 'off' | 'shadow' | 'enforce'

export type ClientProfile =
  | 'codex_cli'
  | 'claude_code'
  | 'opencode'
  | 'cursor_cline'
  | 'chat_client'
  | 'script_unknown'

export type RiskDetourTag =
  | 'distillation'
  | 'risk_shape'
  | 'suspect_ua'
  | 'jailbreak'
  | 'explicit_nsfw'
  | 'high_risk_abuse'

export type ClientRoutingWindow = '15m' | '1h' | 'today'

export type EffectiveChannelClientRoutingPolicy = {
  scope: 'none' | 'channel' | 'group'
  mode: ClientRoutingMode
  channel_mode: ClientRoutingMode
  allowed_client_profiles: ClientProfile[]
  blocked_risk_tags?: RiskDetourTag[]
}

export type ChannelClientProfileSummary = {
  total: number
  detoured: number
  shadow_detoured: number
  counts: Record<string, number>
}

export type ClientRoutingFlowDest = {
  channel_id: number
  count: number
}

export type ClientRoutingProfileFlowRow = {
  profile: ClientProfile
  total: number
  detoured: number
  shadow_detoured: number
  destinations: ClientRoutingFlowDest[]
}

export type ClientRoutingGroupStats = {
  group: string
  total_requests: number
  total_detoured: number
  total_shadow_detoured: number
  channels: Record<string, ChannelClientProfileSummary>
  flows: ClientRoutingProfileFlowRow[]
}

export type ClientRoutingSample = {
  timestamp: number
  request_id?: string
  group: string
  model?: string
  request_path: string
  masked_ua: string
  client_profile: ClientProfile
  matched_rule: string
  mode: ClientRoutingMode
  skipped_channels?: number[]
  would_skip_channels?: number[]
  final_channel_id: number
  detour: boolean
  detour_reason?: string
  matched_risk_tags?: RiskDetourTag[]
  fallback_bypass?: boolean
}

export type ClientRoutingStatsResponse = {
  success: boolean
  message?: string
  data?: {
    window: ClientRoutingWindow
    node_scope: string
    global_mode: ClientRoutingMode
    groups: Record<string, ClientRoutingGroupStats>
    samples: ClientRoutingSample[]
  }
}

export type CascadeGroup = {
  name: string
  /** 该分组已从分组倍率配置中删除，但渠道 group 字段仍残留组名 */
  orphan?: boolean
  channels: CascadeChannel[]
}

export type CascadeSetting = {
  enabled: boolean
  failure_threshold: number
  cooldown_seconds: number
  probe_enabled: boolean
  probe_interval_seconds: number
  recovery_success_count: number
  max_attempts_per_request: number
  watermark_enabled: boolean
  /** 跨节点共享 RPM：开启后 RPM 与水位线按全部节点合计 */
  shared_rpm_enabled?: boolean
  incomplete_stream_as_fault: boolean
  extra_fault_status_codes: number[]
  extra_fault_keywords: string[]
  ignore_fault_keywords: string[]
  capacity_detour_keywords: string[]
  /** 客户端画像分流全局模式 */
  client_routing_mode?: ClientRoutingMode
  /** 全泳道空候选时是否兜底放行进受限渠道 */
  client_routing_fallback_on_empty?: boolean
}

export type CascadeOverviewResponse = {
  success: boolean
  message?: string
  data?: {
    groups: CascadeGroup[]
    setting: CascadeSetting
    /** 当前计入全站 RPM 的其他进程数（未开启跨节点共享时为 0） */
    shared_rpm_peers?: number
  }
}

export type CascadeActionResponse = {
  success: boolean
  message?: string
}

export type CascadePurgeGroupResponse = {
  success: boolean
  message?: string
  data?: {
    updated: number
    skipped: { id: number; name: string }[]
  }
}

export type CascadeResetAffinityResponse = {
  success: boolean
  message?: string
  data?: {
    deleted: number
  }
}

export type CascadeHealthEventType = 'trip' | 'restore' | 'manual_reset'

export type CascadeHealthEvent = {
  id: number
  channel_id: number
  event: CascadeHealthEventType
  reason?: string
  created_at: number
}

export type CascadeHealthEventsResponse = {
  success: boolean
  message?: string
  data?: {
    events: CascadeHealthEvent[]
    trip_count_24h: number
    trip_count_7d: number
  }
}
