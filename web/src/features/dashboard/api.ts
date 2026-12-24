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
import { api } from '@/lib/api'

import type {
  AnomalyEvent,
  AnomalyEventPage,
  AnomalyEventQuery,
  AnomalyEventStatus,
  FlowQuotaDataItem,
  MonitorOverviewData,
  MonitorProfileData,
  QuotaDataItem,
  RequestGuardConfigData,
  RequestGuardConfigUpdatePayload,
  RequestGuardEventEvidenceData,
  RequestGuardEventPage,
  RequestGuardEventQuery,
  RequestGuardJevTestResponse,
  RequestGuardOverviewData,
  RequestGuardQuickActionPayload,
  RequestGuardTimeRange,
  UptimeGroupResult,
} from './types'

// ============================================================================
// Dashboard APIs
// ============================================================================

// ----------------------------------------------------------------------------
// Quota & Usage Data
// ----------------------------------------------------------------------------

// Get user quota data within a time range
// Admin users get all users' data by default.
export async function getUserQuotaDates(
  params: {
    start_timestamp: number
    end_timestamp: number
    default_time?: string
    username?: string
  },
  isAdmin = false
) {
  const endpoint = isAdmin ? '/api/data' : '/api/data/self'
  const res = await api.get<{ success: boolean; data: QuotaDataItem[] }>(
    endpoint,
    { params }
  )
  return res.data
}

// ----------------------------------------------------------------------------
// System Monitoring
// ----------------------------------------------------------------------------

export async function getUserQuotaDataByUsers(params: {
  start_timestamp: number
  end_timestamp: number
}) {
  const res = await api.get<{ success: boolean; data: QuotaDataItem[] }>(
    '/api/data/users',
    { params }
  )
  return res.data
}

export async function getFlowQuotaDates(
  params: {
    start_timestamp: number
    end_timestamp: number
    default_time?: string
    username?: string
  },
  isAdmin = false
) {
  const endpoint = isAdmin ? '/api/data/flow' : '/api/data/flow/self'
  const res = await api.get<{
    success: boolean
    data?: FlowQuotaDataItem[]
    message?: string
  }>(endpoint, { params })
  return res.data
}

// Get uptime monitoring status for all services
export async function getUptimeStatus() {
  const res = await api.get<{ success: boolean; data: UptimeGroupResult[] }>(
    '/api/uptime/status'
  )
  return res.data
}

// ----------------------------------------------------------------------------
// Usage Monitor (anti-abuse, admin only)
// ----------------------------------------------------------------------------

interface UsageMonitorResponse<T> {
  success: boolean
  message?: string
  data?: T
}

const ANOMALY_STATUS_QUERY: Record<AnomalyEventQuery['status'], string> = {
  open: '0',
  resolved: '1',
  false_positive: '2',
  all: 'all',
}

export async function getUsageMonitorOverview() {
  const res = await api.get<UsageMonitorResponse<MonitorOverviewData>>(
    '/api/usage_anomaly/overview'
  )
  return res.data
}

export async function getUsageMonitorEvents(query: AnomalyEventQuery) {
  const res = await api.get<UsageMonitorResponse<AnomalyEventPage>>(
    '/api/usage_anomaly/events',
    {
      params: {
        ...query,
        status: ANOMALY_STATUS_QUERY[query.status],
        severity:
          query.severity === 'warn_up'
            ? 'critical,warn'
            : query.severity || undefined,
        rule: query.rule || undefined,
        keyword: query.keyword || undefined,
        user_id: query.user_id || undefined,
      },
    }
  )
  return res.data
}

export async function getUsageMonitorProfile(userId: number) {
  const res = await api.get<UsageMonitorResponse<MonitorProfileData>>(
    `/api/usage_anomaly/users/${userId}`
  )
  return res.data
}

export async function handleUsageMonitorEvent(
  id: number,
  body: { status: AnomalyEventStatus; note: string }
) {
  const res = await api.put<UsageMonitorResponse<AnomalyEvent>>(
    `/api/usage_anomaly/events/${id}`,
    body
  )
  return res.data
}

// ----------------------------------------------------------------------------
// Request Guard (Stage 1 + Stage 2 Jev, admin read / root write)
// ----------------------------------------------------------------------------

export async function getRequestGuardConfig() {
  const res = await api.get<UsageMonitorResponse<RequestGuardConfigData>>(
    '/api/request_guard/config'
  )
  return res.data
}

export async function updateRequestGuardConfig(
  body: RequestGuardConfigUpdatePayload
) {
  const res = await api.put<UsageMonitorResponse<RequestGuardConfigData>>(
    '/api/request_guard/config',
    body
  )
  return res.data
}

export async function getRequestGuardOverview(range: RequestGuardTimeRange) {
  const res = await api.get<UsageMonitorResponse<RequestGuardOverviewData>>(
    '/api/request_guard/overview',
    { params: { range } }
  )
  return res.data
}

export async function getRequestGuardEvents(query: RequestGuardEventQuery) {
  const res = await api.get<UsageMonitorResponse<RequestGuardEventPage>>(
    '/api/request_guard/events',
    {
      params: {
        range: query.range,
        decision: query.decision || undefined,
        risk_tag: query.risk_tag || undefined,
        score_dim: query.score_dim || undefined,
        min_score:
          query.min_score && query.min_score > 0 ? query.min_score : undefined,
        user_id: query.user_id || undefined,
        username: query.username || undefined,
        token_id: query.token_id || undefined,
        group: query.group || undefined,
        model: query.model || undefined,
        content_hash: query.content_hash || undefined,
        p: query.p,
        page_size: query.page_size,
      },
    }
  )
  return res.data
}

export async function getRequestGuardEventEvidence(requestId: string) {
  const res = await api.get<
    UsageMonitorResponse<RequestGuardEventEvidenceData>
  >(`/api/request_guard/events/${encodeURIComponent(requestId)}/evidence`)
  return res.data
}

export async function exportRequestGuardEvidence(params: {
  range: string
  reason?: string
  include_peers?: boolean
  limit?: number
}) {
  const res = await api.get<Blob>('/api/request_guard/evidence/export', {
    params: {
      range: params.range,
      reason: params.reason || undefined,
      include_peers: params.include_peers ?? true,
      limit: params.limit ?? 500,
      format: 'jsonl',
    },
    responseType: 'blob',
  })
  const disposition = String(res.headers['content-disposition'] ?? '')
  const match = disposition.match(/filename="?([^"]+)"?/)
  const filename = match?.[1] || `request-guard-evidence-${Date.now()}.jsonl`
  const warnings = String(res.headers['x-evidence-export-warnings'] ?? '').trim()
  const totalHeader = Number.parseInt(
    String(res.headers['x-evidence-export-total'] ?? ''),
    10
  )
  return {
    blob: res.data,
    filename,
    warnings,
    total: Number.isFinite(totalHeader) ? totalHeader : undefined,
  }
}

export async function testRequestGuardJev(body?: {
  provider_id?: string
  jev_api_key?: string
  base_url?: string
  endpoint?: string
  model?: string
  timeout_ms?: number
}) {
  const res = await api.post<UsageMonitorResponse<RequestGuardJevTestResponse>>(
    '/api/request_guard/jev/test',
    body ?? {}
  )
  return res.data
}

export async function quickActionRequestGuard(
  body: RequestGuardQuickActionPayload
) {
  const res = await api.post<
    UsageMonitorResponse<{
      config: RequestGuardConfigData['config']
      already_exists: boolean
    }>
  >('/api/request_guard/quick_action', body)
  return res.data
}
