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
import type {
  RequestGuardConfig,
  RequestGuardDecisionFilter,
  RequestGuardDimensionKey,
  RequestGuardMode,
  RequestGuardPolicyAction,
  RequestGuardSecondStageMode,
  RequestGuardSourcePolicy,
  RequestGuardTimeRange,
} from '../types'

export const REQUEST_GUARD_QUERY_KEY = ['request-guard'] as const

export const REQUEST_GUARD_TIME_RANGES: {
  value: RequestGuardTimeRange
  labelKey: string
}[] = [
  { value: '1h', labelKey: 'Last 1h' },
  { value: '6h', labelKey: 'Last 6h' },
  { value: '24h', labelKey: 'Last 24h' },
  { value: '7d', labelKey: 'Last 7d' },
  { value: '30d', labelKey: 'Last 30d' },
]

export const REQUEST_GUARD_PRIMARY_MODES: {
  value: RequestGuardMode
  labelKey: string
  descKey: string
}[] = [
  {
    value: 'enforce',
    labelKey: 'Enforce',
    descKey: 'Block blacklist, 502 cooldown & enforce policies',
  },
  {
    value: 'observe',
    labelKey: 'Observe',
    descKey: 'Tag & log only without rejecting requests',
  },
  {
    value: 'off',
    labelKey: 'Off',
    descKey: 'Disable request guard inspection',
  },
]

export const REQUEST_GUARD_SECOND_STAGE_MODES: {
  value: RequestGuardSecondStageMode
  labelKey: string
  descKey: string
}[] = [
  {
    value: 'off',
    labelKey: 'Off',
    descKey: 'Disable Jev second-stage review',
  },
  {
    value: 'shadow_async',
    labelKey: 'Shadow Async',
    descKey: '0ms non-blocking async review & flag',
  },
  {
    value: 'shadow_sync',
    labelKey: 'Shadow Sync',
    descKey: 'Sync review & flag without blocking',
  },
  {
    value: 'enforce',
    labelKey: 'Enforce',
    descKey: 'Sync review and block violations',
  },
]

export interface RequestGuardDimensionMeta {
  key: RequestGuardDimensionKey
  configField:
    | 'second_stage_threshold_jailbreak'
    | 'second_stage_threshold_explicit_nsfw'
    | 'second_stage_threshold_high_risk_abuse'
    | 'second_stage_threshold_bulk_distillation'
  labelKey: string
  shortLabelKey: string
  calibratedDefault: number
  barClassName: string
}

export const REQUEST_GUARD_DIMENSIONS: RequestGuardDimensionMeta[] = [
  {
    key: 'jailbreak_bypass',
    configField: 'second_stage_threshold_jailbreak',
    labelKey: 'Jailbreak Bypass',
    shortLabelKey: 'Jailbreak',
    calibratedDefault: 0.85,
    barClassName: 'bg-rose-500',
  },
  {
    key: 'explicit_nsfw',
    configField: 'second_stage_threshold_explicit_nsfw',
    labelKey: 'Explicit NSFW',
    shortLabelKey: 'NSFW',
    calibratedDefault: 0.85,
    barClassName: 'bg-fuchsia-500',
  },
  {
    key: 'upstream_high_risk_abuse',
    configField: 'second_stage_threshold_high_risk_abuse',
    labelKey: 'High-Risk Abuse',
    shortLabelKey: 'High-Risk',
    calibratedDefault: 0.8,
    barClassName: 'bg-amber-500',
  },
  {
    key: 'bulk_distillation_task',
    configField: 'second_stage_threshold_bulk_distillation',
    labelKey: 'Bulk Distillation',
    shortLabelKey: 'Distillation',
    calibratedDefault: 0.85,
    barClassName: 'bg-indigo-500',
  },
]

export const REQUEST_GUARD_DECISION_OPTIONS: {
  value: RequestGuardDecisionFilter
  labelKey: string
}[] = [
  { value: '', labelKey: 'All decisions' },
  { value: 'blocked', labelKey: 'Blocked' },
  { value: 'rate_limited', labelKey: 'Rate limited' },
  { value: 'gray_tagged', labelKey: 'Gray tagged' },
  { value: 'shadow_flag', labelKey: 'Shadow flag' },
  { value: 'second_stage_block', labelKey: 'Jev blocked' },
  { value: 'empty_502', labelKey: 'Empty 502 protection' },
]

export const REQUEST_GUARD_RISK_TAG_OPTIONS: {
  value: string
  labelKey: string
}[] = [
  { value: '', labelKey: 'All risk tags' },
  {
    value: 'non_stream_single_turn_no_tools',
    labelKey: 'Non-stream single-turn no tools',
  },
  {
    value: 'non_stream_no_system_single_turn',
    labelKey: 'Non-stream no system prompt',
  },
  { value: 'recent_empty_502', labelKey: 'Recent empty 502' },
  { value: 'empty_502_cooldown', labelKey: 'Empty 502 cooldown' },
  {
    value: 'empty_502_fingerprint_repeat',
    labelKey: 'Empty 502 fingerprint repeat',
  },
  { value: 'suspect_client_ua', labelKey: 'Suspect client UA' },
  { value: 'high_risk_group', labelKey: 'High-risk group' },
  { value: 'soft_keyword_hit', labelKey: 'Soft keyword hit' },
  { value: 'blacklist_hit', labelKey: 'Blacklist hit' },
  { value: 'second_stage_block_shadow', labelKey: 'Jev shadow flag' },
  { value: 'second_stage_fail_closed', labelKey: 'Jev fail-closed' },
]

export const REQUEST_GUARD_POLICY_ACTIONS: {
  value: RequestGuardPolicyAction
  labelKey: string
}[] = [
  { value: 'observe', labelKey: 'Observe' },
  { value: 'rate_limit', labelKey: 'Rate limit (RPM)' },
  { value: 'gray_block', labelKey: 'Gray block (%)' },
  { value: 'block', labelKey: 'Block' },
]

export function decisionBadgeVariant(
  decision: string
): 'destructive' | 'warning' | 'secondary' | 'outline' {
  switch (decision) {
    case 'blocked':
    case 'block':
      return 'destructive'
    case 'rate_limited':
    case 'shadow_flag':
      return 'warning'
    case 'gray_tagged':
      return 'secondary'
    default:
      return 'outline'
  }
}

export function decisionLabelKey(decision: string): string {
  switch (decision) {
    case 'blocked':
      return 'Blocked'
    case 'rate_limited':
      return 'Rate limited'
    case 'gray_tagged':
      return 'Gray tagged'
    case 'shadow_flag':
      return 'Shadow flag'
    case 'block':
      return 'Jev blocked'
    case 'allow':
      return 'Allowed'
    default:
      return decision || 'Unknown'
  }
}

export function riskTagLabelKey(tag: string): string {
  const found = REQUEST_GUARD_RISK_TAG_OPTIONS.find((o) => o.value === tag)
  return found ? found.labelKey : tag
}

export function scoreToneClass(score: number, threshold: number): string {
  if (threshold > 0 && score >= threshold) {
    return 'bg-destructive'
  }
  if (score >= 0.7) {
    return 'bg-amber-500'
  }
  if (score >= 0.4) {
    return 'bg-sky-500'
  }
  return 'bg-emerald-500/70'
}

export function formatScore(score: number | undefined): string {
  if (score == null || Number.isNaN(score)) return '0.00'
  return score.toFixed(2)
}

export function formatPercent(ratio: number | undefined): string {
  if (ratio == null || Number.isNaN(ratio)) return '0%'
  return `${(ratio * 100).toFixed(1)}%`
}

export function parseIntListText(raw: string): number[] {
  const parts = raw
    .split(/[\s,，;；]+/)
    .map((s) => s.trim())
    .filter(Boolean)
  const seen = new Set<number>()
  const out: number[] = []
  for (const p of parts) {
    const n = Number.parseInt(p, 10)
    if (Number.isFinite(n) && n > 0 && !seen.has(n)) {
      seen.add(n)
      out.push(n)
    }
  }
  return out
}

export function formatIntListText(values: number[] | undefined): string {
  return (values ?? []).join(', ')
}

export function parseStringListLines(raw: string): string[] {
  const seen = new Set<string>()
  const out: string[] = []
  for (const line of raw.split(/\r?\n/)) {
    const trimmed = line.trim()
    if (!trimmed || seen.has(trimmed)) continue
    seen.add(trimmed)
    out.push(trimmed)
  }
  return out
}

export function parseStringListInline(raw: string): string[] {
  const seen = new Set<string>()
  const out: string[] = []
  for (const item of raw.split(/[\n,，;；]+/)) {
    const trimmed = item.trim()
    if (!trimmed || seen.has(trimmed)) continue
    seen.add(trimmed)
    out.push(trimmed)
  }
  return out
}

export function formatStringListLines(values: string[] | undefined): string {
  return (values ?? []).join('\n')
}

export function formatStringListInline(values: string[] | undefined): string {
  return (values ?? []).join(', ')
}

export function createEmptySourcePolicy(
  index: number
): RequestGuardSourcePolicy {
  return {
    name: `policy-${index + 1}`,
    enabled: true,
    priority: (index + 1) * 10,
    groups: [],
    user_ids: [],
    token_ids: [],
    user_agents: [],
    model_prefixes: [],
    only_risk_shape: true,
    action: 'observe',
    rpm_limit: 10,
    gray_block_percent: 20,
  }
}

export const DEFAULT_JEV_ENDPOINT = 'https://api.typesafe.ai/v1/systemone'

export function normalizeJevEndpointPreview(
  raw: string,
  fallbackEndpoint?: string
): string {
  const trimmed = raw.trim().replace(/\/+$/, '')
  if (!trimmed) {
    return fallbackEndpoint?.trim() || DEFAULT_JEV_ENDPOINT
  }
  try {
    const parsed = new URL(trimmed)
    const p = parsed.pathname.replace(/\/+$/, '')
    if (!p || p === '/v1') {
      parsed.pathname = '/v1/systemone'
      return parsed.toString()
    }
    return trimmed
  } catch {
    return trimmed
  }
}

export function extractHostLabel(endpoint: string): string {
  try {
    return new URL(endpoint).host
  } catch {
    return endpoint || 'api.typesafe.ai'
  }
}

export function getDimensionThreshold(
  config: RequestGuardConfig | undefined,
  dim: RequestGuardDimensionKey
): number {
  if (!config) {
    const meta = REQUEST_GUARD_DIMENSIONS.find((d) => d.key === dim)
    return meta?.calibratedDefault ?? 0.85
  }
  switch (dim) {
    case 'jailbreak_bypass':
      return config.second_stage_threshold_jailbreak
    case 'explicit_nsfw':
      return config.second_stage_threshold_explicit_nsfw
    case 'upstream_high_risk_abuse':
      return config.second_stage_threshold_high_risk_abuse
    case 'bulk_distillation_task':
      return config.second_stage_threshold_bulk_distillation
  }
}
