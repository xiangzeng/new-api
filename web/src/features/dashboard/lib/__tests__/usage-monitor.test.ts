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
  evidenceNotes,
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
    usual_max_so_far: 0,
    excess_over_max: 0,
    deviation_level: 'none',
    today_families: [],
    usual_families: [],
    new_families: [],
    ...overrides,
  }
}

const quietActivity = {
  baseline_ready: true,
  peak_rpm: 5,
  peak_at: 0,
  baseline_rpm: 5,
  rpm_spike: false,
  baseline_streamless: 0.1,
  baseline_avg_prompt: 80000,
  distill_like: false,
}

describe('deviationLevel', () => {
  test('uses the level computed by the backend', () => {
    assert.equal(deviationLevel(user({ deviation_level: 'high' })), 'high')
    assert.equal(deviationLevel(user({ deviation_level: 'notice' })), 'notice')
    assert.equal(deviationLevel(user({})), 'none')
  })
})

describe('filterMonitorUsers', () => {
  const users = [
    user({ user_id: 1, username: 'steady', activity: quietActivity }),
    user({ user_id: 2, username: 'spender', deviation_level: 'notice' }),
    user({
      user_id: 3,
      username: 'flood',
      activity: { ...quietActivity, peak_rpm: 300, rpm_spike: true },
    }),
    user({ user_id: 4, username: 'alerted' }),
    // A model-mix change and info-only alerts alone are not enough
    user({ user_id: 5, username: 'shifted', new_families: ['claude-sonnet'] }),
    user({
      user_id: 6,
      username: 'distill',
      activity: { ...quietActivity, distill_like: true },
    }),
  ]
  const openAlerts = { '4': { warn: 1 }, '5': { info: 3 } }

  test('attention-only keeps deviation, request-rhythm and warning users', () => {
    const result = filterMonitorUsers(users, openAlerts, {
      flaggedOnly: true,
      keyword: '',
    })
    assert.deepEqual(
      result.map((u) => u.user_id),
      [2, 3, 4, 6]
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

  test('takeover evidence lists what was unusual and the identity signals', () => {
    const notes = evidenceNotes(
      parseEvidence(
        '{"volume_findings":["RPM 46, 5.5x usual"],"identity_signals":[{"kind":"new_token","summary":"new key #3306"},{"kind":"x"}],"rpm_ratio":5.46,"baseline_streamless":0.01}'
      )
    )
    assert.deepEqual(notes, [
      { key: 'volume_findings', items: ['RPM 46, 5.5x usual'] },
      { key: 'identity_signals', items: ['new key #3306'] },
    ])
    const entries = evidenceEntries(
      parseEvidence('{"rpm_ratio":5.46,"baseline_streamless":0.01}')
    )
    assert.deepEqual(
      entries.map((e) => [e.key, e.value]),
      [
        ['rpm_ratio', '5.5×'],
        ['baseline_streamless', '1%'],
      ]
    )
  })
})
