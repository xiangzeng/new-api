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

import type { MonitorUserSummary } from '../../types'
import {
  deviationLevel,
  evidenceEntries,
  evidenceLists,
  filterMonitorUsers,
  parseEvidence,
} from '../usage-monitor'

function user(overrides: Partial<MonitorUserSummary>): MonitorUserSummary {
  return {
    user_id: 1,
    username: 'user',
    role: 1,
    created_at: 0,
    active_days: 20,
    baseline_ready: true,
    day_type: 'weekday',
    last7: [],
    today: 0,
    usual_day: 0,
    usual_day_max: 0,
    usual_so_far: 0,
    deviation: 1,
    deviating: false,
    today_families: [],
    usual_families: [],
    new_families: [],
    ...overrides,
  }
}

describe('deviationLevel', () => {
  test('flagged deviation is high', () => {
    assert.equal(
      deviationLevel(user({ deviation: 4.8, deviating: true })),
      'high'
    )
  })

  test('large ratio below the flag threshold is elevated', () => {
    assert.equal(deviationLevel(user({ deviation: 1.6 })), 'elevated')
  })

  test('without a baseline the ratio is ignored', () => {
    assert.equal(
      deviationLevel(user({ baseline_ready: false, deviation: 9 })),
      'none'
    )
  })
})

describe('filterMonitorUsers', () => {
  const users = [
    user({ user_id: 1, username: 'steady' }),
    user({ user_id: 2, username: 'victim', deviating: true }),
    user({ user_id: 3, username: 'shifted', new_families: ['claude-sonnet'] }),
    user({ user_id: 4, username: 'alerted' }),
  ]
  const openAlerts = { '4': { warn: 1 } }

  test('flagged-only keeps deviating, new-family and alerted users', () => {
    const result = filterMonitorUsers(users, openAlerts, {
      flaggedOnly: true,
      keyword: '',
    })
    assert.deepEqual(
      result.map((u) => u.user_id),
      [2, 3, 4]
    )
  })

  test('keyword matches username case-insensitively or exact id', () => {
    const byName = filterMonitorUsers(users, openAlerts, {
      flaggedOnly: false,
      keyword: 'STEAD',
    })
    assert.deepEqual(
      byName.map((u) => u.user_id),
      [1]
    )
    const byId = filterMonitorUsers(users, openAlerts, {
      flaggedOnly: false,
      keyword: '3',
    })
    assert.deepEqual(
      byId.map((u) => u.user_id),
      [3]
    )
  })
})

describe('evidence formatting', () => {
  test('malformed or non-object evidence yields an empty object', () => {
    assert.deepEqual(parseEvidence('not json'), {})
    assert.deepEqual(parseEvidence('[1,2]'), {})
    assert.deepEqual(parseEvidence(''), {})
  })

  test('known scalar fields are formatted as money and percentages', () => {
    const entries = evidenceEntries(
      parseEvidence(
        '{"recent_usd":96.4,"rare_share":0.92,"dominant_model":"claude-sonnet-4-6","target_user_id":0,"unknown":"x"}'
      )
    )
    assert.deepEqual(
      entries.map((e) => [e.key, e.value]),
      [
        ['recent_usd', '$96.40'],
        ['dominant_model', 'claude-sonnet-4-6'],
        ['rare_share', '92%'],
      ]
    )
  })

  test('model and token lists become labelled items', () => {
    const lists = evidenceLists(
      parseEvidence(
        '{"recent_models":[{"model":"claude-sonnet","usd":88,"share":0.92}],"tokens":[{"token_id":3521,"usd":103}]}'
      )
    )
    assert.deepEqual(lists, [
      {
        key: 'recent_models',
        items: [{ label: 'claude-sonnet', usd: 88, share: 0.92 }],
      },
      {
        key: 'tokens',
        items: [{ label: '#3521', usd: 103, share: undefined }],
      },
    ])
  })
})
