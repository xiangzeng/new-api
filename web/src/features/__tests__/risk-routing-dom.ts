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
import { Window } from 'happy-dom'

export async function setupRiskRoutingDOM() {
  const restore: (() => void)[] = []
  const dom = new Window({ url: 'http://localhost/' })
  for (const key of [
    'window',
    'document',
    'navigator',
    'HTMLElement',
    'HTMLButtonElement',
    'HTMLInputElement',
    'SVGElement',
    'Node',
    'Element',
    'Event',
    'KeyboardEvent',
    'PointerEvent',
    'CustomEvent',
    'MutationObserver',
    'ResizeObserver',
    'requestAnimationFrame',
    'cancelAnimationFrame',
    'getComputedStyle',
    'localStorage',
    'sessionStorage',
    'location',
    'HTMLFormElement',
    'IS_REACT_ACT_ENVIRONMENT',
  ] as const) {
    const original = Object.getOwnPropertyDescriptor(globalThis, key)
    Object.defineProperty(globalThis, key, {
      configurable: true,
      value: key === 'IS_REACT_ACT_ENVIRONMENT' ? true : dom[key],
    })
    restore.push(() => {
      if (original) Object.defineProperty(globalThis, key, original)
      else Reflect.deleteProperty(globalThis, key)
    })
  }

  const { act } = await import('react')
  const { createRoot } = await import('react-dom/client')
  const { QueryClient, QueryClientProvider } =
    await import('@tanstack/react-query')
  const { createInstance } = await import('i18next')
  const { I18nextProvider } = await import('react-i18next')
  const i18n = createInstance()
  await i18n.init({ lng: 'en', resources: {} })
  const { api } = await import('@/lib/api')
  const previousAdapter = api.defaults.adapter

  const queryClient = new QueryClient()
  const container = document.createElement('div')
  const root = createRoot(container)
  return {
    act,
    api,
    root,
    container,
    queryClient,
    QueryClientProvider,
    I18nextProvider,
    i18n,
    async close() {
      await act(async () => root.unmount())
      api.defaults.adapter = previousAdapter
      queryClient.clear()
      await dom.happyDOM.close()
      for (const reset of restore) reset()
    },
  }
}
