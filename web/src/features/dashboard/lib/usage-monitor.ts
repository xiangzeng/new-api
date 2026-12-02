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
  AnomalyEventStatus,
  AnomalySeverity,
  AnomalySeverityCounts,
  MonitorDayType,
  MonitorDeviationLevel,
  MonitorUserSummary,
} from '../types'

/** Root react-query key; invalidating it refreshes every monitor view. */
export const USAGE_MONITOR_QUERY_KEY = ['usage-monitor'] as const

export const MONITOR_DAY_TYPE_LABEL_KEYS: Record<MonitorDayType, string> = {
  weekday: 'weekday',
  weekend: 'weekend day',
  all: 'day',
}

// ============================================================================
// Usage monitor (anti-abuse) helpers — labels, deviation levels, evidence
// ============================================================================

export const ANOMALY_RULE_LABEL_KEYS: Record<string, string> = {
  takeover: 'Suspected takeover',
  rpm_spike: 'RPM spike',
  distill_like: 'Distillation-like requests',
  daily_spike: 'Spending far above usual',
  window_spike: 'Short-term usage spike',
  model_shift: 'Model mix shift',
  token_shift: 'New key became primary',
  cold_start: 'New or dormant account spending',
  admin_op: 'High-risk admin operation',
  new_ip_login: 'Login from new IP',
  key_view_after_new_ip: 'Key viewed after new-IP login',
}

export const ANOMALY_SEVERITY_LABEL_KEYS: Record<AnomalySeverity, string> = {
  critical: 'Critical',
  warn: 'Warning',
  info: 'Info',
}

export const ANOMALY_SEVERITIES: AnomalySeverity[] = [
  'critical',
  'warn',
  'info',
]

export const ANOMALY_STATUS: Record<
  'open' | 'resolved' | 'falsePositive',
  AnomalyEventStatus
> = {
  open: 0,
  resolved: 1,
  falsePositive: 2,
}

export function anomalyRuleLabelKey(rule: string): string {
  return ANOMALY_RULE_LABEL_KEYS[rule] ?? rule
}

export function openAlertTotal(counts?: AnomalySeverityCounts): number {
  if (!counts) return 0
  return (counts.critical ?? 0) + (counts.warn ?? 0) + (counts.info ?? 0)
}

/** Open alerts that matter: warnings and critical ones (info only shows on the dashboard). */
export function openWarnAlertTotal(counts?: AnomalySeverityCounts): number {
  if (!counts) return 0
  return (counts.critical ?? 0) + (counts.warn ?? 0)
}

export function deviationLevel(
  user: Pick<MonitorUserSummary, 'deviation_level'>
): MonitorDeviationLevel {
  return user.deviation_level ?? 'none'
}

/**
 * A user needs attention when spending is above their own normal ceiling,
 * request rhythm changed (RPM spike / distillation-like), or warnings are open.
 * Info-only alerts and model-mix changes alone do not count.
 */
export function isFlaggedUser(
  user: MonitorUserSummary,
  openAlerts?: AnomalySeverityCounts
): boolean {
  return (
    deviationLevel(user) !== 'none' ||
    Boolean(user.activity?.rpm_spike) ||
    Boolean(user.activity?.distill_like) ||
    openWarnAlertTotal(openAlerts) > 0
  )
}

export function filterMonitorUsers(
  users: MonitorUserSummary[],
  openAlertsByUser: Record<string, AnomalySeverityCounts>,
  options: { flaggedOnly: boolean; keyword: string }
): MonitorUserSummary[] {
  const keyword = options.keyword.trim().toLowerCase()
  return users.filter((user) => {
    if (
      options.flaggedOnly &&
      !isFlaggedUser(user, openAlertsByUser[String(user.user_id)])
    ) {
      return false
    }
    if (!keyword) return true
    return (
      user.username.toLowerCase().includes(keyword) ||
      String(user.user_id) === keyword
    )
  })
}

export function parseEvidence(raw: string | null | undefined) {
  if (!raw) return {}
  try {
    const parsed: unknown = JSON.parse(raw)
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return parsed as Record<string, unknown>
    }
  } catch {
    // Evidence is diagnostic only; malformed JSON shows nothing.
  }
  return {}
}

const EVIDENCE_LABEL_KEYS: Record<string, string> = {
  today_usd: 'Spent today',
  usual_max_usd: 'Usual max at this time',
  usual_median_usd: 'Usual median at this time',
  excess_usd: 'Above usual max',
  peak_rpm: 'Peak RPM (30 min)',
  baseline_rpm: 'Usual RPM (p99)',
  rpm_ratio: 'RPM vs usual',
  distill_rpm: 'RPM in window',
  streamless_share: 'Non-streaming share',
  baseline_streamless: 'Usual non-streaming share',
  avg_prompt_tokens: 'Avg input tokens',
  baseline_avg_prompt: 'Usual avg input tokens',
  distill_windows: 'Matching 10-minute windows',
  recent_usd: 'Spent in window',
  median_usd: 'Usual (median)',
  max_usd: 'Usual (max)',
  hist_med_usd: 'Usual same window (median)',
  hist_max_usd: 'Usual same window (max)',
  dominant_model: 'Main model',
  dominant_family: 'Model family',
  rare_share: 'Share on rarely used models',
  global_baseline_share: 'Site-wide share of this family',
  fresh_share: 'Share on new keys',
  active_days: 'Active days',
  ip: 'IP',
  view_ip: 'IP when viewing key',
  known_ip_count: 'Known IP networks',
  preceding_admin: 'Admin who edited this account',
  action: 'Action',
  target_user_id: 'Target user ID',
}

export interface EvidenceEntry {
  key: string
  labelKey: string
  value: string
}

function formatEvidenceValue(key: string, value: unknown): string | null {
  if (value == null || typeof value === 'object') return null
  if (typeof value === 'number') {
    if (key.endsWith('_usd')) return `$${value.toFixed(2)}`
    if (key.endsWith('_share') || key === 'baseline_streamless') {
      return `${Math.round(value * 100)}%`
    }
    if (key === 'rpm_ratio') return `${value.toFixed(1)}×`
  }
  return String(value)
}

/** Known scalar evidence fields, in a stable reading order. */
export function evidenceEntries(
  evidence: Record<string, unknown>
): EvidenceEntry[] {
  const entries: EvidenceEntry[] = []
  for (const [key, labelKey] of Object.entries(EVIDENCE_LABEL_KEYS)) {
    if (key === 'target_user_id' && !evidence[key]) continue
    const value = formatEvidenceValue(key, evidence[key])
    if (value != null && value !== '') entries.push({ key, labelKey, value })
  }
  return entries
}

export interface EvidenceItem {
  label: string
  usd: number
  share?: number
}

const EVIDENCE_LIST_KEYS = ['recent_models', 'models', 'tokens'] as const

/** Model / token breakdown lists attached to usage findings. */
export function evidenceLists(
  evidence: Record<string, unknown>
): { key: string; items: EvidenceItem[] }[] {
  const lists: { key: string; items: EvidenceItem[] }[] = []
  for (const key of EVIDENCE_LIST_KEYS) {
    const raw = evidence[key]
    if (!Array.isArray(raw)) continue
    const items: EvidenceItem[] = []
    for (const entry of raw) {
      if (!entry || typeof entry !== 'object') continue
      const record = entry as Record<string, unknown>
      const label =
        typeof record.model === 'string'
          ? record.model
          : `#${String(record.token_id ?? '?')}`
      items.push({
        label,
        usd: Number(record.usd) || 0,
        share: typeof record.share === 'number' ? record.share : undefined,
      })
    }
    if (items.length > 0) lists.push({ key, items })
  }
  return lists
}

export function formatShare(share: number): string {
  return `${Math.round(share * 100)}%`
}

export function formatRPM(rpm: number): string {
  return rpm >= 10 ? String(Math.round(rpm)) : rpm.toFixed(1)
}

/** Text lines attached to a suspected takeover: what was unusual, and what suggests someone else. */
export function evidenceNotes(
  evidence: Record<string, unknown>
): { key: 'volume_findings' | 'identity_signals'; items: string[] }[] {
  const notes: {
    key: 'volume_findings' | 'identity_signals'
    items: string[]
  }[] = []
  const volume = evidence.volume_findings
  if (Array.isArray(volume)) {
    const items = volume.filter((v): v is string => typeof v === 'string')
    if (items.length > 0) notes.push({ key: 'volume_findings', items })
  }
  const identity = evidence.identity_signals
  if (Array.isArray(identity)) {
    const items: string[] = []
    for (const entry of identity) {
      if (!entry || typeof entry !== 'object') continue
      const summary = (entry as Record<string, unknown>).summary
      if (typeof summary === 'string' && summary) items.push(summary)
    }
    if (items.length > 0) notes.push({ key: 'identity_signals', items })
  }
  return notes
}
