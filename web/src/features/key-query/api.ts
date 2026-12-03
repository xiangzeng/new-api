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
// Public lookups authenticated only by the API key itself. Plain fetch is used on
// purpose: the shared axios client would replace the Authorization header with
// the signed-in user's session and redirect to sign-in on 401.

export type KeyEffectiveStatus =
  | 'enabled'
  | 'disabled'
  | 'expired'
  | 'exhausted'
  | 'daily_exhausted'

export interface KeyUsage {
  name: string
  total_granted: number
  total_used: number
  total_available: number
  unlimited_quota: boolean
  expires_at: number
  daily_quota_limit: number
  daily_used_quota: number
  daily_available: number
  effective_status: KeyEffectiveStatus
}

export interface KeyUsageLog {
  /** Client-side row id: the public log view carries no server ids */
  id: string
  created_at: number
  model_name: string
  prompt_tokens: number
  completion_tokens: number
  quota: number
  use_time: number
  is_stream: boolean
}

export class KeyQueryError extends Error {}

async function getWithKey<T>(path: string, key: string): Promise<T> {
  const res = await fetch(path, {
    headers: { Authorization: `Bearer ${key}` },
    credentials: 'omit',
  })
  let body: unknown = null
  try {
    body = await res.json()
  } catch {
    /* non-JSON error page */
  }
  const record = (body ?? {}) as {
    success?: boolean
    code?: boolean
    message?: string
    data?: T
  }
  const ok = res.ok && (record.success === true || record.code === true)
  if (!ok || record.data === undefined) {
    throw new KeyQueryError(record.message || `HTTP ${res.status}`)
  }
  return record.data
}

export function getKeyUsage(key: string): Promise<KeyUsage> {
  return getWithKey<KeyUsage>('/api/usage/token/', key)
}

export async function getKeyUsageLogs(key: string): Promise<KeyUsageLog[]> {
  const logs = await getWithKey<Omit<KeyUsageLog, 'id'>[]>(
    '/api/log/token',
    key
  )
  return logs.map((log, index) => ({
    ...log,
    id: `${log.created_at}-${index}`,
  }))
}
