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
import { useEffect, useRef } from 'react'

import { useStatus } from '@/hooks/use-status'

declare global {
  interface Window {
    turnstile?: {
      render: (element: HTMLElement, options: Record<string, unknown>) => void
    }
    CAP_CUSTOM_WASM_URL?: string
    CAP_CUSTOM_HASHWX_URL?: string
    CAP_PAKO_URL?: string
  }
}

interface TurnstileProps {
  siteKey: string
  onVerify: (token: string) => void
  onExpire?: () => void
  className?: string
}

/**
 * 人机验证组件。服务商由 /api/status 的 captcha_provider 决定：
 * - turnstile：Cloudflare Turnstile
 * - cap：自托管 capd，组件脚本和 WASM 都从 capd 的 /assets/ 取，不碰任何外部 CDN
 *
 * token 只能用一次。用完后让父组件换一个 key 重新挂载，拿新 token。
 */
export function Turnstile(props: TurnstileProps) {
  const { status } = useStatus()
  if (status?.captcha_provider === 'cap' && status?.cap_endpoint) {
    return <CapWidget endpoint={status.cap_endpoint} {...props} />
  }
  return <CloudflareTurnstile {...props} />
}

function CloudflareTurnstile({
  siteKey,
  onVerify,
  onExpire,
  className,
}: TurnstileProps) {
  const ref = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    const render = () => {
      if (!ref.current || !window.turnstile) return
      try {
        window.turnstile.render(ref.current, {
          sitekey: siteKey,
          callback: (token: string) => onVerify(token),
          'error-callback': () => onExpire?.(),
          'expired-callback': () => onExpire?.(),
        })
      } catch {
        /* empty */
      }
    }

    if (window.turnstile) {
      render()
      return
    }
    const scriptId = 'cf-turnstile'
    if (document.getElementById(scriptId)) return
    const s = document.createElement('script')
    s.id = scriptId
    s.src =
      'https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit'
    s.async = true
    s.defer = true
    s.onload = () => render()
    document.head.appendChild(s)
  }, [siteKey, onVerify, onExpire])

  return <div ref={ref} className={className} />
}

let capScriptPromise: Promise<void> | null = null

// endpoint 形如 https://example.com/cap/<siteKey>/ ，capd 的静态文件在 https://example.com/cap/assets/
function capAssetBase(endpoint: string): string {
  return endpoint.replace(/[^/]+\/?$/, '')
}

function loadCapWidget(endpoint: string): Promise<void> {
  if (window.customElements?.get('cap-widget')) return Promise.resolve()
  if (capScriptPromise) return capScriptPromise
  const assets = `${capAssetBase(endpoint)}assets/`
  window.CAP_CUSTOM_WASM_URL = `${assets}cap_wasm_bg.wasm`
  window.CAP_CUSTOM_HASHWX_URL = `${assets}hashwx.wasm`
  window.CAP_PAKO_URL = `${assets}pako_inflate.min.js`
  capScriptPromise = new Promise<void>((resolve, reject) => {
    const s = document.createElement('script')
    s.id = 'cap-widget'
    s.src = `${assets}widget.js`
    s.async = true
    s.addEventListener('load', () => resolve())
    s.addEventListener('error', () => {
      capScriptPromise = null
      s.remove()
      reject(new Error('failed to load cap widget'))
    })
    document.head.appendChild(s)
  })
  return capScriptPromise
}

function CapWidget({
  endpoint,
  onVerify,
  onExpire,
  className,
}: TurnstileProps & { endpoint: string }) {
  const ref = useRef<HTMLDivElement | null>(null)
  const callbacks = useRef({ onVerify, onExpire })
  callbacks.current = { onVerify, onExpire }

  useEffect(() => {
    let cancelled = false
    let widget: HTMLElement | null = null
    loadCapWidget(endpoint)
      .then(() => {
        if (cancelled || !ref.current) return
        widget = document.createElement('cap-widget')
        widget.setAttribute('data-cap-api-endpoint', endpoint)
        widget.addEventListener('solve', (e) => {
          const token = (e as CustomEvent<{ token?: string }>).detail?.token
          if (token) callbacks.current.onVerify(token)
        })
        // 过期或出错后组件会回到未验证状态，清掉父组件手里的旧 token
        widget.addEventListener('reset', () => callbacks.current.onExpire?.())
        widget.addEventListener('error', () => callbacks.current.onExpire?.())
        ref.current.appendChild(widget)
      })
      .catch(() => callbacks.current.onExpire?.())
    return () => {
      cancelled = true
      widget?.remove()
    }
  }, [endpoint])

  return <div ref={ref} className={className} />
}
