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
import React, { useState, useCallback, useRef, useEffect, useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import useDialogState from '@/hooks/use-dialog'
import { useStatus } from '@/hooks/use-status'

import { BATCH_KEYS_CHUNK, fetchTokenKey, fetchTokenKeysBatch } from '../api'
import { ERROR_MESSAGES } from '../constants'
import {
  DELIVERY_ENDPOINTS_STORAGE_KEY,
  getDeliveryEndpointOptions,
  getKeyQueryUrl,
  resolveSelectedEndpoints,
  type DeliveryEndpoint,
  type DeliveryKey,
} from '../lib/delivery'
import type { ApiKey, ApiKeysDialogType } from '../types'

function loadSavedEndpointUrls(): string[] {
  try {
    const raw = localStorage.getItem(DELIVERY_ENDPOINTS_STORAGE_KEY)
    const parsed: unknown = raw ? JSON.parse(raw) : []
    return Array.isArray(parsed)
      ? parsed.filter((url): url is string => typeof url === 'string')
      : []
  } catch {
    return []
  }
}

type ApiKeysContextType = {
  open: ApiKeysDialogType | null
  setOpen: (str: ApiKeysDialogType | null) => void
  currentRow: ApiKey | null
  setCurrentRow: React.Dispatch<React.SetStateAction<ApiKey | null>>
  refreshTrigger: number
  triggerRefresh: () => void
  resolvedKey: string
  setResolvedKey: React.Dispatch<React.SetStateAction<string>>
  resolveRealKey: (id: number) => Promise<string | null>
  resolveRealKeysBatch: (ids: number[]) => Promise<Record<number, string>>
  resolvedKeys: Record<number, string>
  loadingKeys: Record<number, boolean>
  copiedKeyId: number | null
  markKeyCopied: (id: number) => void
  // Delivery info handed to key buyers
  deliveryEndpointOptions: DeliveryEndpoint[]
  deliveryEndpoints: DeliveryEndpoint[]
  setDeliveryEndpointUrls: (urls: string[]) => void
  keyQueryUrl: string
  createdKeys: DeliveryKey[]
  setCreatedKeys: React.Dispatch<React.SetStateAction<DeliveryKey[]>>
  batchManageTargets: ApiKey[]
  setBatchManageTargets: React.Dispatch<React.SetStateAction<ApiKey[]>>
}

const ApiKeysContext = React.createContext<ApiKeysContextType | null>(null)

export function ApiKeysProvider({ children }: { children: React.ReactNode }) {
  const { t } = useTranslation()
  const [open, setOpen] = useDialogState<ApiKeysDialogType>(null)
  const [currentRow, setCurrentRow] = useState<ApiKey | null>(null)
  const [refreshTrigger, setRefreshTrigger] = useState(0)
  const [resolvedKey, setResolvedKey] = useState('')

  const [resolvedKeys, setResolvedKeys] = useState<Record<number, string>>({})
  const [loadingKeys, setLoadingKeys] = useState<Record<number, boolean>>({})
  const pendingRequests = useRef<Record<number, Promise<string | null>>>({})

  const [copiedKeyId, setCopiedKeyId] = useState<number | null>(null)
  const copiedTimerRef = useRef<ReturnType<typeof setTimeout>>(undefined)

  const [createdKeys, setCreatedKeys] = useState<DeliveryKey[]>([])
  const [batchManageTargets, setBatchManageTargets] = useState<ApiKey[]>([])

  const { status } = useStatus()
  const origin = typeof window === 'undefined' ? '' : window.location.origin
  const deliveryEndpointOptions = useMemo(
    () => getDeliveryEndpointOptions(status, origin),
    [status, origin]
  )
  const [savedEndpointUrls, setSavedEndpointUrls] = useState<string[]>(
    loadSavedEndpointUrls
  )
  const deliveryEndpoints = useMemo(
    () => resolveSelectedEndpoints(deliveryEndpointOptions, savedEndpointUrls),
    [deliveryEndpointOptions, savedEndpointUrls]
  )
  const setDeliveryEndpointUrls = useCallback((urls: string[]) => {
    setSavedEndpointUrls(urls)
    try {
      localStorage.setItem(DELIVERY_ENDPOINTS_STORAGE_KEY, JSON.stringify(urls))
    } catch {
      /* empty */
    }
  }, [])
  const serverAddress =
    typeof status?.server_address === 'string' && status.server_address
      ? status.server_address
      : origin
  const keyQueryUrl = getKeyQueryUrl(serverAddress)

  useEffect(() => {
    return () => clearTimeout(copiedTimerRef.current)
  }, [])

  const markKeyCopied = useCallback((id: number) => {
    setCopiedKeyId(id)
    clearTimeout(copiedTimerRef.current)
    copiedTimerRef.current = setTimeout(() => setCopiedKeyId(null), 2000)
  }, [])

  const triggerRefresh = useCallback(() => {
    setRefreshTrigger((prev) => prev + 1)
  }, [])

  const resolveRealKey = useCallback(
    async (id: number): Promise<string | null> => {
      if (resolvedKeys[id]) return resolvedKeys[id]
      if (id in pendingRequests.current) return pendingRequests.current[id]

      const request = (async () => {
        setLoadingKeys((prev) => ({ ...prev, [id]: true }))
        try {
          const res = await fetchTokenKey(id)
          if (res.success && res.data?.key) {
            const fullKey = `sk-${res.data.key}`
            setResolvedKeys((prev) => ({ ...prev, [id]: fullKey }))
            return fullKey
          }
          toast.error(res.message || t(ERROR_MESSAGES.UNEXPECTED))
          return null
        } catch {
          toast.error(t(ERROR_MESSAGES.UNEXPECTED))
          return null
        } finally {
          delete pendingRequests.current[id]
          setLoadingKeys((prev) => {
            const next = { ...prev }
            delete next[id]
            return next
          })
        }
      })()

      pendingRequests.current[id] = request
      return request
    },
    [resolvedKeys, t]
  )

  const resolveRealKeysBatch = useCallback(
    async (ids: number[]): Promise<Record<number, string>> => {
      const uncachedIds = ids.filter((id) => !resolvedKeys[id])
      if (uncachedIds.length === 0) {
        const result: Record<number, string> = {}
        for (const id of ids) result[id] = resolvedKeys[id]
        return result
      }

      for (const id of uncachedIds) {
        setLoadingKeys((prev) => ({ ...prev, [id]: true }))
      }

      try {
        // The server returns at most BATCH_KEYS_CHUNK keys per request
        const newKeys: Record<number, string> = {}
        for (let i = 0; i < uncachedIds.length; i += BATCH_KEYS_CHUNK) {
          const res = await fetchTokenKeysBatch(
            uncachedIds.slice(i, i + BATCH_KEYS_CHUNK)
          )
          if (!res.success || !res.data?.keys) {
            toast.error(res.message || t(ERROR_MESSAGES.UNEXPECTED))
            return {}
          }
          for (const [idStr, key] of Object.entries(res.data.keys)) {
            newKeys[Number(idStr)] = `sk-${key}`
          }
        }
        setResolvedKeys((prev) => ({ ...prev, ...newKeys }))

        const result: Record<number, string> = { ...newKeys }
        for (const id of ids) {
          if (resolvedKeys[id]) result[id] = resolvedKeys[id]
        }
        return result
      } catch {
        toast.error(t(ERROR_MESSAGES.UNEXPECTED))
        return {}
      } finally {
        for (const id of uncachedIds) {
          setLoadingKeys((prev) => {
            const next = { ...prev }
            delete next[id]
            return next
          })
        }
      }
    },
    [resolvedKeys, t]
  )

  return (
    <ApiKeysContext
      value={{
        open,
        setOpen,
        currentRow,
        setCurrentRow,
        refreshTrigger,
        triggerRefresh,
        resolvedKey,
        setResolvedKey,
        resolveRealKey,
        resolveRealKeysBatch,
        resolvedKeys,
        loadingKeys,
        copiedKeyId,
        markKeyCopied,
        deliveryEndpointOptions,
        deliveryEndpoints,
        setDeliveryEndpointUrls,
        keyQueryUrl,
        createdKeys,
        setCreatedKeys,
        batchManageTargets,
        setBatchManageTargets,
      }}
    >
      {children}
    </ApiKeysContext>
  )
}

// eslint-disable-next-line react-refresh/only-export-components
export const useApiKeys = () => {
  const apiKeysContext = React.useContext(ApiKeysContext)

  if (!apiKeysContext) {
    throw new Error('useApiKeys has to be used within <ApiKeysContext>')
  }

  return apiKeysContext
}
