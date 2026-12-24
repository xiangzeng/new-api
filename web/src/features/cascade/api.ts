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
  CascadeActionResponse,
  CascadeHealthEventsResponse,
  CascadeOverviewResponse,
  CascadePurgeGroupResponse,
  CascadeResetAffinityResponse,
  ClientProfile,
  ClientRoutingMode,
  ClientRoutingStatsResponse,
  ClientRoutingWindow,
  RiskDetourTag,
} from './types'

export async function getCascadeOverview() {
  const res = await api.get<CascadeOverviewResponse>('/api/cascade/overview')
  return res.data
}

// 保存编排顺序：orders = 各分组内渠道的溢出顺序（影响路由），
// group_sequence = 分组泳道在编排页的展示顺序（纯展示）。两者可单独提交。
export async function saveCascadeOrder(payload: {
  orders?: { group: string; channel_ids: number[] }[]
  group_sequence?: string[]
}) {
  const res = await api.post<CascadeActionResponse>(
    '/api/cascade/order',
    payload
  )
  return res.data
}

// 保存渠道限流方式：rpm（group 分组下的 RPM 水位线，各分组独立）与 daily_quota
// （渠道级每日额度上限，quota 单位）二选一。设 rpm 会清掉渠道的额度上限，设 daily_quota
// 会清掉渠道在全部分组的水位线；两者都 <= 0 = 清除本组水位线与额度上限；未提交的渠道保持原值
export async function saveCascadeWatermark(
  watermarks: {
    channel_id: number
    group: string
    rpm: number
    daily_quota: number
  }[]
) {
  const res = await api.post<CascadeActionResponse>('/api/cascade/watermark', {
    watermarks,
  })
  return res.data
}

export async function resetCascadeChannelHealth(channelId: number) {
  const res = await api.post<CascadeActionResponse>(
    '/api/cascade/reset_health',
    {
      channel_id: channelId,
    }
  )
  return res.data
}

// 清理孤儿分组：把已失效的组名从所有渠道上摘掉（后端只接受非在役分组）
export async function purgeCascadeGroup(group: string) {
  const res = await api.post<CascadePurgeGroupResponse>(
    '/api/cascade/purge_group',
    { group }
  )
  return res.data
}

// 按当前顺序重新落位：清除该分组全部用户的渠道归属，下一条请求按当前编排顺序重新落位
export async function resetCascadeGroupAffinity(group: string) {
  const res = await api.post<CascadeResetAffinityResponse>(
    '/api/cascade/reset_affinity',
    { group }
  )
  return res.data
}

export async function getCascadeHealthEvents(channelId: number) {
  const res = await api.get<CascadeHealthEventsResponse>(
    '/api/cascade/health_events',
    { params: { channel_id: channelId } }
  )
  return res.data
}

export async function updateCascadeSettingOption(
  key: string,
  value: string | boolean | number
) {
  const res = await api.put<CascadeActionResponse>('/api/option/', {
    key: `cascade_setting.${key}`,
    value,
  })
  return res.data
}

export async function getCascadeClientRoutingStats(params: {
  window: ClientRoutingWindow
  group?: string
  channel_id?: number
  profile?: string
  only_detour?: boolean
  sample_limit?: number
}) {
  const res = await api.get<ClientRoutingStatsResponse>(
    '/api/cascade/client_routing_stats',
    { params }
  )
  return res.data
}

export async function saveCascadeClientRoutingPolicy(
  policies: {
    scope: 'channel' | 'group'
    channel_id: number
    group?: string
    mode: ClientRoutingMode
    allowed_client_profiles: ClientProfile[]
    blocked_risk_tags: RiskDetourTag[]
  }[]
) {
  const res = await api.post<CascadeActionResponse>(
    '/api/cascade/client_routing_policy',
    { policies }
  )
  return res.data
}
