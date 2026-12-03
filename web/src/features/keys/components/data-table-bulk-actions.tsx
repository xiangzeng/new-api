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
import type { Table } from '@tanstack/react-table'
import {
  Copy,
  Trash2,
  Loader2,
  ClipboardList,
  Download,
  ListChecks,
} from 'lucide-react'
import { useState, useCallback } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { DataTableBulkActions as BulkActionsToolbar } from '@/components/data-table'
import { Button } from '@/components/ui/button'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { copyToClipboard } from '@/lib/copy-to-clipboard'
import dayjs from '@/lib/dayjs'

import {
  buildDeliveryCsv,
  buildDeliveryTextBundle,
  downloadTextFile,
  getEffectiveKeyStatus,
  type DeliveryKey,
} from '../lib/delivery'
import type { ApiKey } from '../types'
import { ApiKeysMultiDeleteDialog } from './api-keys-multi-delete-dialog'
import { useApiKeys } from './api-keys-provider'

type DataTableBulkActionsProps<TData> = {
  table: Table<TData>
}

export function DataTableBulkActions<TData>({
  table,
}: DataTableBulkActionsProps<TData>) {
  const { t } = useTranslation()
  const {
    resolveRealKeysBatch,
    deliveryEndpoints,
    keyQueryUrl,
    setBatchManageTargets,
    setOpen,
  } = useApiKeys()
  const [showDeleteConfirm, setShowDeleteConfirm] = useState(false)
  const [isCopying, setIsCopying] = useState(false)
  const [deliveryBusy, setDeliveryBusy] = useState<'copy' | 'csv' | null>(null)
  const selectedRows = table.getFilteredSelectedRowModel().rows

  // Selected rows with their full keys, in table order
  const resolveDeliveryKeys = useCallback(async (): Promise<DeliveryKey[]> => {
    const apiKeys = selectedRows.map((row) => row.original as ApiKey)
    const keysMap = await resolveRealKeysBatch(apiKeys.map((k) => k.id))
    return apiKeys.flatMap((apiKey) => {
      const realKey = keysMap[apiKey.id]
      if (!realKey) return []
      return [
        {
          ...apiKey,
          key: realKey,
          effectiveStatus: getEffectiveKeyStatus(apiKey),
        },
      ]
    })
  }, [selectedRows, resolveRealKeysBatch])

  const handleDelivery = useCallback(
    async (mode: 'copy' | 'csv') => {
      if (selectedRows.length === 0) return
      setDeliveryBusy(mode)
      try {
        const keys = await resolveDeliveryKeys()
        if (keys.length === 0) return
        const ctx = { endpoints: deliveryEndpoints, queryUrl: keyQueryUrl, t }
        if (mode === 'csv') {
          downloadTextFile(
            `api-keys-${dayjs().format('YYYYMMDD-HHmmss')}.csv`,
            buildDeliveryCsv(keys, ctx)
          )
          return
        }
        const ok = await copyToClipboard(buildDeliveryTextBundle(keys, ctx))
        if (ok) {
          toast.success(t('Copied {{count}} key(s)', { count: keys.length }))
        } else {
          toast.error(t('Failed to copy keys'))
        }
      } catch {
        toast.error(t('Failed to copy keys'))
      } finally {
        setDeliveryBusy(null)
      }
    },
    [selectedRows, resolveDeliveryKeys, deliveryEndpoints, keyQueryUrl, t]
  )

  const handleBatchCopy = useCallback(async () => {
    if (selectedRows.length === 0) return

    setIsCopying(true)
    try {
      const ids = selectedRows.map((row) => (row.original as ApiKey).id)
      const keysMap = await resolveRealKeysBatch(ids)

      const lines: string[] = []
      for (const row of selectedRows) {
        const apiKey = row.original as ApiKey
        const realKey = keysMap[apiKey.id]
        if (realKey) {
          lines.push(`${apiKey.name}\t${realKey}`)
        }
      }

      if (lines.length > 0) {
        const ok = await copyToClipboard(lines.join('\n'))
        if (ok) {
          toast.success(t('Copied {{count}} key(s)', { count: lines.length }))
        } else {
          toast.error(t('Failed to copy keys'))
        }
      }
    } catch {
      toast.error(t('Failed to copy keys'))
    } finally {
      setIsCopying(false)
    }
  }, [selectedRows, resolveRealKeysBatch, t])

  return (
    <>
      <BulkActionsToolbar table={table} entityName='API key'>
        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant='outline'
                size='icon'
                className='size-8'
                onClick={handleBatchCopy}
                disabled={isCopying}
                aria-label={t('Copy selected keys')}
              />
            }
          >
            {isCopying ? (
              <Loader2 className='size-4 animate-spin' />
            ) : (
              <Copy className='size-4' />
            )}
          </TooltipTrigger>
          <TooltipContent>
            <p>{t('Copy selected keys')}</p>
          </TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant='outline'
                size='icon'
                className='size-8'
                onClick={() => handleDelivery('copy')}
                disabled={deliveryBusy !== null}
                aria-label={t('Copy delivery info')}
              />
            }
          >
            {deliveryBusy === 'copy' ? (
              <Loader2 className='size-4 animate-spin' />
            ) : (
              <ClipboardList className='size-4' />
            )}
          </TooltipTrigger>
          <TooltipContent>
            <p>{t('Copy delivery info')}</p>
          </TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant='outline'
                size='icon'
                className='size-8'
                onClick={() => handleDelivery('csv')}
                disabled={deliveryBusy !== null}
                aria-label={t('Export CSV')}
              />
            }
          >
            {deliveryBusy === 'csv' ? (
              <Loader2 className='size-4 animate-spin' />
            ) : (
              <Download className='size-4' />
            )}
          </TooltipTrigger>
          <TooltipContent>
            <p>{t('Export CSV')}</p>
          </TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant='outline'
                size='icon'
                className='size-8'
                onClick={() => {
                  setBatchManageTargets(
                    selectedRows.map((row) => row.original as ApiKey)
                  )
                  setOpen('batch-manage')
                }}
                aria-label={t('Manage in bulk')}
              />
            }
          >
            <ListChecks className='size-4' />
          </TooltipTrigger>
          <TooltipContent>
            <p>{t('Disable, enable or add quota')}</p>
          </TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant='destructive'
                size='icon'
                onClick={() => setShowDeleteConfirm(true)}
                className='size-8'
                aria-label={t('Delete selected API keys')}
              />
            }
          >
            <Trash2 />
            <span className='sr-only'>{t('Delete selected API keys')}</span>
          </TooltipTrigger>
          <TooltipContent>
            <p>{t('Delete selected API keys')}</p>
          </TooltipContent>
        </Tooltip>
      </BulkActionsToolbar>

      <ApiKeysMultiDeleteDialog
        open={showDeleteConfirm}
        onOpenChange={setShowDeleteConfirm}
        table={table}
      />
    </>
  )
}
