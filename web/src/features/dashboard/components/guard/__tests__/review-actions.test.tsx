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

import { setupRiskRoutingDOM } from '@/features/__tests__/risk-routing-dom'

import type { RequestGuardConfigData } from '../../../types'

const bunTestModule = 'bun:test'
const { test } = (await import(bunTestModule)) as {
  test: typeof import('node:test').test
}

test('changing only the distillation action preserves the other actions and disables zero thresholds', async () => {
  const dom = await setupRiskRoutingDOM()
  const {
    act,
    api,
    root,
    queryClient,
    QueryClientProvider,
    I18nextProvider,
    i18n,
    container,
  } = dom
  const { GuardConfigPanel } = await import('../guard-config-panel')
  let saved: Record<string, unknown> = {}
  api.defaults.adapter = async (config) => {
    assert.equal(config.url, '/api/request_guard/config')
    saved = JSON.parse(config.data)
    return {
      data: { success: true },
      status: 200,
      statusText: 'OK',
      headers: {},
      config,
    }
  }
  const configData = {
    can_edit: true,
    jev_api_key_configured: false,
    jev_api_key_source: '',
    jev_api_key_masked: '',
    config: {
      source_policies:
        [] as RequestGuardConfigData['config']['source_policies'],
      second_stage_enabled: true,
      second_stage_mode: 'enforce',
      second_stage_threshold_jailbreak: 0.85,
      second_stage_threshold_explicit_nsfw: 0,
      second_stage_threshold_high_risk_abuse: 0.8,
      second_stage_threshold_bulk_distillation: 0.85,
      second_stage_action_jailbreak: 'block',
      second_stage_action_explicit_nsfw: 'block',
      second_stage_action_high_risk_abuse: 'detour',
      second_stage_action_bulk_distillation: 'block',
    },
  } as RequestGuardConfigData
  try {
    await act(async () => {
      root.render(
        <I18nextProvider i18n={i18n}>
          <QueryClientProvider client={queryClient}>
            <GuardConfigPanel configData={configData} loading={false} />
          </QueryClientProvider>
        </I18nextProvider>
      )
    })
    const actions = [
      ...container.querySelectorAll<HTMLSelectElement>(
        'select[aria-label^="Action for"]'
      ),
    ]
    assert.equal(actions.length, 4)
    assert.equal(actions[1].disabled, true)
    const distillation = actions.find(
      (a) => a.getAttribute('aria-label') === 'Action for Bulk Distillation'
    )
    assert.ok(distillation)
    await act(async () => {
      distillation.value = 'detour'
      distillation.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const save = [...container.querySelectorAll('button')].find(
      (b) => b.textContent === 'Save Config'
    )
    assert.ok(save)
    await act(async () => save.click())
    assert.equal(saved.second_stage_action_bulk_distillation, 'detour')
    assert.equal(saved.second_stage_action_high_risk_abuse, 'detour')
    assert.equal(saved.second_stage_action_jailbreak, 'block')
    assert.equal(saved.second_stage_action_explicit_nsfw, 'block')
    assert.equal(saved.second_stage_threshold_bulk_distillation, 0.85)
  } finally {
    await dom.close()
  }
})
