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
import type { TFunction } from 'i18next'

import type {
  RequestGuardConfig,
  RequestGuardDecisionFilter,
  RequestGuardDimensionKey,
  RequestGuardEventItem,
  RequestGuardMode,
  RequestGuardPolicyAction,
  RequestGuardSecondStageMode,
  RequestGuardShape,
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
  plainLabelKey: string
  badgeKey: string
  descKey: string
}[] = [
  {
    value: 'enforce',
    labelKey: 'Enforce',
    plainLabelKey: 'Enable Blocking',
    badgeKey: 'On · Blocking',
    descKey:
      'Blocks blacklisted requests, stops abnormal empty-response retries, and flags suspicious patterns for AI review.',
  },
  {
    value: 'observe',
    labelKey: 'Observe',
    plainLabelKey: 'Log Only',
    badgeKey: 'On · Log Only',
    descKey: 'Only records suspicious requests without blocking any user.',
  },
  {
    value: 'off',
    labelKey: 'Off',
    plainLabelKey: 'Off',
    badgeKey: 'Off',
    descKey: 'Stops all rule-based request filtering.',
  },
]

export const REQUEST_GUARD_SECOND_STAGE_MODES: {
  value: RequestGuardSecondStageMode
  labelKey: string
  plainLabelKey: string
  badgeKey: string
  descKey: string
}[] = [
  {
    value: 'off',
    labelKey: 'Off',
    plainLabelKey: 'Off',
    badgeKey: 'Off',
    descKey: 'AI content review is disabled.',
  },
  {
    value: 'shadow_async',
    labelKey: 'Shadow Async',
    plainLabelKey: 'Trial Run (No Block)',
    badgeKey: 'Trial · Log Only (No Block)',
    descKey:
      'AI scores suspicious requests in the background without blocking users. Recommended for 1–2 days before turning on full blocking.',
  },
  {
    value: 'shadow_sync',
    labelKey: 'Shadow Sync',
    plainLabelKey: 'Sync Trial (No Block)',
    badgeKey: 'Sync Trial (No Block)',
    descKey:
      'AI waits to score suspicious requests before forwarding, without blocking users.',
  },
  {
    value: 'enforce',
    labelKey: 'Enforce',
    plainLabelKey: 'Enforce review actions',
    badgeKey: 'Review actions active',
    descKey:
      'Each risk uses its configured action. Blocking takes priority when multiple risks match.',
  },
]

export interface RequestGuardDimensionMeta {
  key: RequestGuardDimensionKey
  actionField:
    | 'second_stage_action_jailbreak'
    | 'second_stage_action_explicit_nsfw'
    | 'second_stage_action_high_risk_abuse'
    | 'second_stage_action_bulk_distillation'
  configField:
    | 'second_stage_threshold_jailbreak'
    | 'second_stage_threshold_explicit_nsfw'
    | 'second_stage_threshold_high_risk_abuse'
    | 'second_stage_threshold_bulk_distillation'
  labelKey: string
  shortLabelKey: string
  plainDescKey: string
  calibratedDefault: number
  barClassName: string
}

export const REQUEST_GUARD_DIMENSIONS: RequestGuardDimensionMeta[] = [
  {
    key: 'jailbreak_bypass',
    actionField: 'second_stage_action_jailbreak',
    configField: 'second_stage_threshold_jailbreak',
    labelKey: 'Jailbreak Bypass',
    shortLabelKey: 'Jailbreak',
    plainDescKey: 'Attempts to bypass safety guardrails',
    calibratedDefault: 0.85,
    barClassName: 'bg-rose-500',
  },
  {
    key: 'explicit_nsfw',
    actionField: 'second_stage_action_explicit_nsfw',
    configField: 'second_stage_threshold_explicit_nsfw',
    labelKey: 'Explicit NSFW',
    shortLabelKey: 'NSFW',
    plainDescKey: 'Explicit sexual or harmful adult content',
    calibratedDefault: 0.85,
    barClassName: 'bg-fuchsia-500',
  },
  {
    key: 'upstream_high_risk_abuse',
    actionField: 'second_stage_action_high_risk_abuse',
    configField: 'second_stage_threshold_high_risk_abuse',
    labelKey: 'High-Risk Abuse',
    shortLabelKey: 'High-Risk',
    plainDescKey: 'Attacks, scams, or severe policy abuse',
    calibratedDefault: 0.8,
    barClassName: 'bg-amber-500',
  },
  {
    key: 'bulk_distillation_task',
    actionField: 'second_stage_action_bulk_distillation',
    configField: 'second_stage_threshold_bulk_distillation',
    labelKey: 'Bulk Distillation',
    shortLabelKey: 'Distillation',
    plainDescKey: 'Automated scripts scraping or labeling in bulk',
    calibratedDefault: 0.85,
    barClassName: 'bg-indigo-500',
  },
]

export const REQUEST_GUARD_DECISION_OPTIONS: {
  value: RequestGuardDecisionFilter
  labelKey: string
}[] = [
  { value: 'flagged', labelKey: 'Focus (Blocked / AI High-Risk)' },
  { value: 'blocked', labelKey: 'Blocked Only' },
  { value: '', labelKey: 'All Suspicious Records' },
  { value: 'rate_limited', labelKey: 'Rate limited' },
  { value: 'gray_tagged', labelKey: 'Gray tagged' },
  { value: 'shadow_flag', labelKey: 'AI High-Risk (Unblocked)' },
  { value: 'risk_level_block', labelKey: 'Jev risk_level=block' },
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
  { value: 'recent_distillation', labelKey: 'Recent distillation (15 min)' },
  { value: 'distillation', labelKey: 'Bulk Distillation' },
  { value: 'jailbreak', labelKey: 'Jailbreak' },
  { value: 'explicit_nsfw', labelKey: 'Explicit content' },
  { value: 'high_risk_abuse', labelKey: 'High-risk misuse' },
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
    case 'detour':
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
    case 'detour':
      return 'Tagged for routing'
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

export function primaryModeBadgeMeta(mode: RequestGuardMode): {
  labelKey: string
  variant: 'default' | 'warning' | 'secondary'
} {
  if (mode === 'enforce') return { labelKey: 'On · Blocking', variant: 'default' }
  if (mode === 'observe') return { labelKey: 'On · Log Only', variant: 'warning' }
  return { labelKey: 'Off', variant: 'secondary' }
}

export function secondStageModeBadgeMeta(mode: RequestGuardSecondStageMode): {
  labelKey: string
  variant: 'destructive' | 'warning' | 'secondary'
} {
  if (mode === 'enforce') {
    return { labelKey: 'Review actions active', variant: 'destructive' }
  }
  if (mode === 'shadow_async') {
    return { labelKey: 'Trial · Log Only (No Block)', variant: 'warning' }
  }
  if (mode === 'shadow_sync') {
    return { labelKey: 'Sync Trial (No Block)', variant: 'warning' }
  }
  return { labelKey: 'Off', variant: 'secondary' }
}

export function formatPlainRequestShape(
  shape: RequestGuardShape,
  t: TFunction
): string {
  if (shape.body_skipped) {
    return t('Request body too large, content scan skipped')
  }
  const parts: string[] = []
  if (shape.stream) {
    if (shape.message_count > 1) {
      parts.push(
        t('Streaming multi-turn ({{n}} messages)', { n: shape.message_count })
      )
    } else {
      parts.push(t('Streaming single-turn'))
    }
  } else if (shape.message_count <= 1) {
    parts.push(t('Single-turn non-streaming'))
  } else {
    parts.push(
      t('Non-streaming ({{n}} messages)', { n: shape.message_count })
    )
  }

  if (shape.tools_count > 0) {
    parts.push(t('{{n}} tools', { n: shape.tools_count }))
  } else {
    parts.push(t('No tools'))
  }

  if (shape.est_input_tokens > 0) {
    const est = shape.est_input_tokens.toLocaleString()
    if (shape.total_text_chars > 0 && shape.total_text_chars < 50) {
      parts.push(t('~{{n}} tokens (very short)', { n: est }))
    } else {
      parts.push(t('~{{n}} tokens', { n: est }))
    }
  } else if (shape.total_text_chars > 0 && shape.total_text_chars < 50) {
    parts.push(t('Very short request'))
  }
  return parts.join(' · ')
}

export function buildPlainVerdictReason(
  event: RequestGuardEventItem,
  config: RequestGuardConfig | undefined,
  t: TFunction
): string {
  if (event.is_empty_502_fingerprint) {
    return t(
      'Same request repeatedly returned empty upstream responses; duplicate retry blocked.'
    )
  }
  if (event.is_empty_502_cooldown) {
    return t(
      'This token triggered too many empty upstream responses recently and is temporarily rate-limited.'
    )
  }
  if (
    event.risk_tags.includes('blacklist_hit') ||
    event.matched_rules.some((r) => r.startsWith('blacklist_'))
  ) {
    return t('Matched a blacklist rule and was rejected directly.')
  }
  if (event.risk_tags.includes('second_stage_fail_closed')) {
    return t(
      'AI review service was unavailable on a strict-watch channel; request paused for safety.'
    )
  }

  const ss = event.second_stage
  if (ss?.decision === 'detour') {
    return t('AI tagged this request for channel admission checks.')
  }
  if (ss?.scores) {
    let topDim: RequestGuardDimensionMeta | null = null
    let topScore = -1
    let topThreshold = 0
    for (const meta of REQUEST_GUARD_DIMENSIONS) {
      const score = ss.scores[meta.key] ?? 0
      const th = getDimensionThreshold(config, meta.key)
      const hit = th > 0 && score >= th
      const curTopHit = topDim !== null && topThreshold > 0 && topScore >= topThreshold
      if (
        (hit && !curTopHit) ||
        (hit === curTopHit && score > topScore)
      ) {
        topDim = meta
        topScore = score
        topThreshold = th
      }
    }

    if (topDim && topThreshold > 0 && topScore >= topThreshold) {
      const params = {
        dim: t(topDim.shortLabelKey),
        score: formatScore(topScore),
        threshold: formatScore(topThreshold),
      }
      if (event.decision === 'blocked' || ss.decision === 'block') {
        return t(
          'AI flagged {{dim}} (score {{score}}, above limit {{threshold}}) and blocked this request.',
          params
        )
      }
      return t(
        'AI flagged {{dim}} as high risk (score {{score}}, above limit {{threshold}}); allowed during trial run.',
        params
      )
    }

    if (event.decision === 'blocked') {
      return t('Blocked by security rule or source policy.')
    }
    if (event.decision === 'rate_limited') {
      return t('Rate-limited by source frequency policy.')
    }
    return t('AI reviewed and found no score above the alert limit; allowed.')
  }

  if (event.decision === 'blocked') {
    return t('Blocked by security rule or source policy.')
  }
  if (event.decision === 'rate_limited') {
    return t('Rate-limited by source frequency policy.')
  }
  const minChars = config?.second_stage_min_excerpt_chars ?? 50
  if (
    minChars > 0 &&
    event.shape.total_text_chars > 0 &&
    event.shape.total_text_chars < minChars
  ) {
    return t(
      'Suspicious shape, text shorter than {{n}} chars so AI review was skipped; allowed.',
      { n: minChars }
    )
  }
  return t('Suspicious shape logged for observation; allowed normally.')
}
