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

const bunTestModule = 'bun:test'
const { test } = (await import(bunTestModule)) as {
  test: typeof import('node:test').test
}

test('risk-only policy can add a second tag and reset both admission lists', async () => {
  const dom = await setupRiskRoutingDOM()
  const {
    act,
    api,
    root,
    queryClient,
    QueryClientProvider,
    I18nextProvider,
    i18n,
  } = dom
  const { ClientRoutingDialog } = await import('../client-routing-dialog')
  const requests: unknown[] = []
  api.defaults.adapter = async (config) => {
    assert.equal(config.url, '/api/cascade/client_routing_policy')
    requests.push(JSON.parse(config.data))
    return {
      data: { success: true },
      status: 200,
      statusText: 'OK',
      headers: {},
      config,
    }
  }
  try {
    await act(async () => {
      root.render(
        <I18nextProvider i18n={i18n}>
          <QueryClientProvider client={queryClient}>
            <ClientRoutingDialog
              open
              onOpenChange={() => {}}
              channelId={74}
              channelName='test'
              globalMode='enforce'
              group='codex'
              policy={{
                mode: 'enforce',
                channel_mode: 'enforce',
                scope: 'channel',
                allowed_client_profiles: [],
                blocked_risk_tags: ['distillation'],
              }}
            />
          </QueryClientProvider>
        </I18nextProvider>
      )
    })
    const risks = [
      ...document.querySelectorAll<HTMLElement>('fieldset [role="checkbox"]'),
    ]
    assert.equal(risks.length, 6)
    assert.equal(risks[0].getAttribute('aria-checked'), 'true')
    await act(async () => risks[1].closest('label')?.click())
    assert.equal(risks[1].getAttribute('aria-checked'), 'true')
    const buttons = [...document.querySelectorAll('button')]
    for (const label of ['Save', 'Reset to unrestricted']) {
      const button = buttons.find((b) => b.textContent === label)
      assert.ok(button)
      await act(async () => button.click())
    }
    const base = {
      scope: 'channel',
      channel_id: 74,
      group: 'codex',
      allowed_client_profiles: [],
    }
    assert.deepEqual(requests, [
      {
        policies: [
          {
            ...base,
            mode: 'enforce',
            blocked_risk_tags: ['distillation', 'risk_shape'],
          },
        ],
      },
      { policies: [{ ...base, mode: 'off', blocked_risk_tags: [] }] },
    ])
  } finally {
    await dom.close()
  }
})
