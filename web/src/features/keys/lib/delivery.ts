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

import { formatQuotaWithCurrency, getCurrencyLabel } from '@/lib/currency'
import dayjs from '@/lib/dayjs'
import { quotaUnitsToDollars } from '@/lib/format'

import { API_KEY_STATUS, API_KEY_STATUSES } from '../constants'
import type { ApiKey } from '../types'

// ============================================================================
// Delivery info: what a reseller hands to the buyer of a key
// ============================================================================

/** A base URL the site serves, as configured in the console "API info" list */
export type DeliveryEndpoint = {
  url: string
  label: string
}

/** A key with its full secret, ready to be handed over */
export type DeliveryKey = Pick<
  ApiKey,
  | 'name'
  | 'remain_quota'
  | 'used_quota'
  | 'unlimited_quota'
  | 'daily_quota_limit'
  | 'expired_time'
> & {
  key: string
  effectiveStatus?: number
}

export type DeliveryContext = {
  endpoints: DeliveryEndpoint[]
  queryUrl: string
  t: TFunction
}

export const DELIVERY_ENDPOINTS_STORAGE_KEY = 'api-keys-delivery-endpoints'

type StatusLike = {
  server_address?: unknown
  api_info_enabled?: unknown
  api_info?: unknown
}

function trimTrailingSlash(url: string): string {
  return url.trim().replace(/\/+$/, '')
}

/**
 * Base URLs a reseller may hand out: the console "API info" lines when enabled,
 * otherwise the server address (or the current origin).
 */
export function getDeliveryEndpointOptions(
  rawStatus: unknown,
  fallbackOrigin: string
): DeliveryEndpoint[] {
  const status =
    rawStatus && typeof rawStatus === 'object'
      ? (rawStatus as StatusLike)
      : undefined
  const options: DeliveryEndpoint[] = []
  const seen = new Set<string>()
  const apiInfo = status?.api_info
  if (status?.api_info_enabled !== false && Array.isArray(apiInfo)) {
    for (const item of apiInfo) {
      if (!item || typeof item !== 'object') continue
      const record = item as Record<string, unknown>
      if (typeof record.url !== 'string' || !record.url.trim()) continue
      const url = trimTrailingSlash(record.url)
      if (seen.has(url)) continue
      seen.add(url)
      const label = typeof record.route === 'string' ? record.route.trim() : ''
      options.push({ url, label })
    }
  }
  if (options.length > 0) return options

  const serverAddress =
    typeof status?.server_address === 'string' && status.server_address.trim()
      ? status.server_address
      : fallbackOrigin
  return [{ url: trimTrailingSlash(serverAddress), label: '' }]
}

/** Keep the saved choice when it still names offered lines; default to the first line */
export function resolveSelectedEndpoints(
  options: DeliveryEndpoint[],
  savedUrls: string[]
): DeliveryEndpoint[] {
  const saved = new Set(savedUrls)
  const selected = options.filter((option) => saved.has(option.url))
  if (selected.length > 0) return selected
  return options.slice(0, 1)
}

/** Public page where a buyer checks the balance of a key without signing in */
export function getKeyQueryUrl(serverAddress: string): string {
  return `${trimTrailingSlash(serverAddress)}/key-query`
}

// ============================================================================
// Effective status
// ============================================================================

type StatusFields = Pick<
  ApiKey,
  | 'status'
  | 'expired_time'
  | 'remain_quota'
  | 'unlimited_quota'
  | 'daily_quota_limit'
  | 'daily_used_quota'
>

/**
 * Whether a key can be used right now. The stored status stays "enabled" after
 * a key runs out or expires (the server only blocks it), so derive it here.
 */
export function getEffectiveKeyStatus(
  apiKey: StatusFields,
  nowSeconds: number = Math.floor(Date.now() / 1000)
): number {
  if (apiKey.status === API_KEY_STATUS.DISABLED) return API_KEY_STATUS.DISABLED
  if (
    apiKey.status === API_KEY_STATUS.EXPIRED ||
    (apiKey.expired_time > 0 && apiKey.expired_time < nowSeconds)
  ) {
    return API_KEY_STATUS.EXPIRED
  }
  if (
    !apiKey.unlimited_quota &&
    (apiKey.status === API_KEY_STATUS.EXHAUSTED || apiKey.remain_quota <= 0)
  ) {
    return API_KEY_STATUS.EXHAUSTED
  }
  const dailyLimit = apiKey.daily_quota_limit ?? 0
  if (dailyLimit > 0 && (apiKey.daily_used_quota ?? 0) >= dailyLimit) {
    return API_KEY_STATUS.DAILY_EXHAUSTED
  }
  return API_KEY_STATUS.ENABLED
}

// ============================================================================
// Text and CSV
// ============================================================================

function formatDeliveryQuota(quota: number): string {
  return formatQuotaWithCurrency(quota, {
    digitsLarge: 2,
    digitsSmall: 4,
    abbreviate: false,
  })
}

function formatExpiry(expiredTime: number, t: TFunction): string {
  if (expiredTime <= 0) return t('Never expires')
  return dayjs.unix(expiredTime).format('YYYY-MM-DD HH:mm')
}

/** The block a reseller pastes to a buyer: key, base URLs, quota, expiry, lookup page */
export function buildDeliveryText(
  key: DeliveryKey,
  ctx: DeliveryContext
): string {
  const t = ctx.t
  const lines = [`API Key: ${key.key}`]
  for (const endpoint of ctx.endpoints) {
    const label = endpoint.label
      ? t('Base URL ({{line}})', { line: endpoint.label })
      : 'Base URL'
    lines.push(`${label}: ${endpoint.url}`)
  }
  lines.push(t('OpenAI-compatible clients: append /v1 to the Base URL'))
  const quota = key.unlimited_quota
    ? t('Unlimited')
    : formatDeliveryQuota(key.remain_quota)
  lines.push(`${t('Available quota')}: ${quota}`)
  if ((key.daily_quota_limit ?? 0) > 0) {
    lines.push(
      `${t('Daily limit')}: ${formatDeliveryQuota(key.daily_quota_limit ?? 0)}`
    )
  }
  lines.push(`${t('Validity')}: ${formatExpiry(key.expired_time, t)}`)
  lines.push(`${t('Balance lookup')}: ${ctx.queryUrl}`)
  return lines.join('\n')
}

export function buildDeliveryTextBundle(
  keys: DeliveryKey[],
  ctx: DeliveryContext
): string {
  return keys.map((key) => buildDeliveryText(key, ctx)).join('\n\n')
}

function escapeCsvCell(value: string): string {
  // Spreadsheet apps run cells starting with these as formulas
  const safe = /^[=+\-@]/.test(value) ? `'${value}` : value
  if (/[",\r\n]/.test(safe)) return `"${safe.replaceAll('"', '""')}"`
  return safe
}

function formatCsvAmount(quota: number): string {
  return String(Number(quotaUnitsToDollars(quota).toFixed(6)))
}

/** One row per key, amounts in the site's display currency */
export function buildDeliveryCsv(
  keys: DeliveryKey[],
  ctx: DeliveryContext
): string {
  const t = ctx.t
  const currency = getCurrencyLabel()
  const header = [
    t('Name'),
    'API Key',
    'Base URL',
    `${t('Available quota')} (${currency})`,
    `${t('Used quota')} (${currency})`,
    `${t('Daily limit')} (${currency})`,
    t('Validity'),
    t('Status'),
    t('Balance lookup'),
  ]
  const baseUrls = ctx.endpoints.map((endpoint) => endpoint.url).join(' | ')
  const rows = keys.map((key) => {
    const status =
      key.effectiveStatus === undefined
        ? ''
        : t(API_KEY_STATUSES[key.effectiveStatus]?.label ?? '')
    const daily = key.daily_quota_limit ?? 0
    return [
      key.name,
      key.key,
      baseUrls,
      key.unlimited_quota ? t('Unlimited') : formatCsvAmount(key.remain_quota),
      formatCsvAmount(key.used_quota),
      daily > 0 ? formatCsvAmount(daily) : '',
      formatExpiry(key.expired_time, t),
      status,
      ctx.queryUrl,
    ]
  })
  return [header, ...rows]
    .map((row) => row.map(escapeCsvCell).join(','))
    .join('\r\n')
}

/** Save text as a file; CSV gets a BOM so Excel opens non-ASCII text correctly */
export function downloadTextFile(filename: string, content: string): void {
  const isCsv = filename.toLowerCase().endsWith('.csv')
  const blob = new Blob([isCsv ? `﻿${content}` : content], {
    type: isCsv ? 'text/csv;charset=utf-8' : 'text/plain;charset=utf-8',
  })
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = filename
  document.body.appendChild(link)
  link.click()
  link.remove()
  URL.revokeObjectURL(url)
}

/** Batch-created names: prefix-001, prefix-002 … (width grows with the count) */
export function buildBatchKeyNames(prefix: string, count: number): string[] {
  const width = Math.max(3, String(count).length)
  const base = prefix.trim() || 'key'
  return Array.from(
    { length: count },
    (_, i) => `${base}-${String(i + 1).padStart(width, '0')}`
  )
}
