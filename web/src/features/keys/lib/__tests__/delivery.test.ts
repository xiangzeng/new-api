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
import assert from 'node:assert/strict'
import { describe, test } from 'node:test'

import type { TFunction } from 'i18next'

import { API_KEY_STATUS } from '../../constants'
import {
  buildBatchKeyNames,
  buildDeliveryCsv,
  buildDeliveryText,
  getDeliveryEndpointOptions,
  getEffectiveKeyStatus,
  resolveSelectedEndpoints,
  type DeliveryContext,
  type DeliveryKey,
} from '../delivery'

const t = ((key: string, options?: Record<string, unknown>) =>
  key.replaceAll(/\{\{(\w+)\}\}/g, (_, name: string) =>
    String(options?.[name] ?? '')
  )) as TFunction

const QUOTA_PER_USD = 500000

const ctx: DeliveryContext = {
  endpoints: [
    { url: 'https://www.example.com', label: 'Main' },
    { url: 'https://us.example.com', label: 'US direct' },
  ],
  queryUrl: 'https://www.example.com/key-query',
  t,
}

const limitedKey: DeliveryKey = {
  name: 'shop-001',
  key: 'sk-abc123',
  remain_quota: 10 * QUOTA_PER_USD,
  used_quota: 0,
  unlimited_quota: false,
  daily_quota_limit: 0,
  expired_time: -1,
}

const statusBase = {
  status: API_KEY_STATUS.ENABLED as number,
  expired_time: -1,
  remain_quota: 100,
  unlimited_quota: false,
  daily_quota_limit: 0,
  daily_used_quota: 0,
}

describe('getDeliveryEndpointOptions', () => {
  test('uses the console API info lines without trailing slashes and duplicates', () => {
    const options = getDeliveryEndpointOptions(
      {
        server_address: 'https://fallback.example.com',
        api_info_enabled: true,
        api_info: [
          { url: 'https://www.example.com/', route: 'Main' },
          { url: 'https://us.example.com/', route: 'US direct' },
          { url: 'https://www.example.com', route: 'Duplicate' },
        ],
      },
      'https://origin.example.com'
    )
    assert.deepEqual(options, [
      { url: 'https://www.example.com', label: 'Main' },
      { url: 'https://us.example.com', label: 'US direct' },
    ])
  })

  test('falls back to the server address when the API info panel is off', () => {
    const options = getDeliveryEndpointOptions(
      {
        server_address: 'https://fallback.example.com/',
        api_info_enabled: false,
        api_info: [{ url: 'https://www.example.com', route: 'Main' }],
      },
      'https://origin.example.com'
    )
    assert.deepEqual(options, [
      { url: 'https://fallback.example.com', label: '' },
    ])
  })

  test('falls back to the page origin without any status', () => {
    assert.deepEqual(
      getDeliveryEndpointOptions(null, 'https://origin.example.com'),
      [{ url: 'https://origin.example.com', label: '' }]
    )
  })
})

describe('resolveSelectedEndpoints', () => {
  test('keeps saved lines that are still offered', () => {
    assert.deepEqual(
      resolveSelectedEndpoints(ctx.endpoints, [
        'https://us.example.com',
        'https://gone.example.com',
      ]),
      [{ url: 'https://us.example.com', label: 'US direct' }]
    )
  })

  test('defaults to the first line when nothing saved is offered', () => {
    assert.deepEqual(
      resolveSelectedEndpoints(ctx.endpoints, ['https://gone.example.com']),
      [ctx.endpoints[0]]
    )
  })
})

describe('getEffectiveKeyStatus', () => {
  const now = 1_700_000_000

  test('reports a drained key as exhausted even while its stored status is enabled', () => {
    assert.equal(
      getEffectiveKeyStatus({ ...statusBase, remain_quota: 0 }, now),
      API_KEY_STATUS.EXHAUSTED
    )
  })

  test('reports a key past its expiry as expired', () => {
    assert.equal(
      getEffectiveKeyStatus({ ...statusBase, expired_time: now - 1 }, now),
      API_KEY_STATUS.EXPIRED
    )
  })

  test('reports a key at its daily limit as daily exhausted', () => {
    assert.equal(
      getEffectiveKeyStatus(
        { ...statusBase, daily_quota_limit: 50, daily_used_quota: 50 },
        now
      ),
      API_KEY_STATUS.DAILY_EXHAUSTED
    )
  })

  test('keeps an unlimited key with zero remain enabled', () => {
    assert.equal(
      getEffectiveKeyStatus(
        { ...statusBase, remain_quota: 0, unlimited_quota: true },
        now
      ),
      API_KEY_STATUS.ENABLED
    )
  })
})

describe('buildDeliveryText', () => {
  test('lists the key, every selected base URL, quota, validity and lookup page', () => {
    const text = buildDeliveryText(limitedKey, ctx)
    assert.deepEqual(text.split('\n'), [
      'API Key: sk-abc123',
      'Base URL (Main): https://www.example.com',
      'Base URL (US direct): https://us.example.com',
      'OpenAI-compatible clients: append /v1 to the Base URL',
      'Available quota: $10',
      'Validity: Never expires',
      'Balance lookup: https://www.example.com/key-query',
    ])
  })

  test('adds the daily limit line only when a daily limit is set', () => {
    const text = buildDeliveryText(
      { ...limitedKey, daily_quota_limit: 2 * QUOTA_PER_USD },
      ctx
    )
    assert.ok(text.includes('Daily limit: $2'))
    assert.ok(!buildDeliveryText(limitedKey, ctx).includes('Daily limit'))
  })

  test('shows unlimited keys as unlimited instead of an amount', () => {
    const text = buildDeliveryText(
      { ...limitedKey, unlimited_quota: true, remain_quota: 0 },
      ctx
    )
    assert.ok(text.includes('Available quota: Unlimited'))
  })
})

describe('buildDeliveryCsv', () => {
  test('quotes cells with commas or quotes and neutralizes formula-like names', () => {
    const csv = buildDeliveryCsv(
      [
        { ...limitedKey, name: 'a,"b"' },
        { ...limitedKey, name: '=HYPERLINK("x")', key: 'sk-def456' },
      ],
      ctx
    )
    const rows = csv.split('\r\n')
    assert.equal(rows.length, 3)
    assert.ok(rows[1].startsWith('"a,""b""",sk-abc123,'))
    assert.ok(rows[2].startsWith(`"'=HYPERLINK(""x"")",sk-def456,`))
    assert.ok(rows[1].includes(',10,0,,'))
  })
})

describe('buildBatchKeyNames', () => {
  test('numbers names with at least three digits', () => {
    assert.deepEqual(buildBatchKeyNames('shop', 3), [
      'shop-001',
      'shop-002',
      'shop-003',
    ])
  })

  test('widens the number when the count needs more digits', () => {
    const names = buildBatchKeyNames('shop', 1000)
    assert.equal(names[0], 'shop-0001')
    assert.equal(names[999], 'shop-1000')
  })
})
