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
import { Copy, Download, FileText } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { copyToClipboard } from '@/lib/copy-to-clipboard'
import dayjs from '@/lib/dayjs'

import {
  buildDeliveryCsv,
  buildDeliveryTextBundle,
  downloadTextFile,
  type DeliveryContext,
} from '../../lib/delivery'
import { useApiKeys } from '../api-keys-provider'

type BatchCreatedDialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
}

/** Shown after a batch create: the new keys are listed once with ways to hand them over */
export function BatchCreatedDialog(props: BatchCreatedDialogProps) {
  const { t } = useTranslation()
  const { createdKeys, deliveryEndpoints, keyQueryUrl } = useApiKeys()
  const ctx: DeliveryContext = {
    endpoints: deliveryEndpoints,
    queryUrl: keyQueryUrl,
    t,
  }
  const filePrefix = `api-keys-${dayjs().format('YYYYMMDD-HHmmss')}`

  const handleCopyAll = async () => {
    const ok = await copyToClipboard(buildDeliveryTextBundle(createdKeys, ctx))
    if (ok) {
      toast.success(t('Copied {{count}} key(s)', { count: createdKeys.length }))
    } else {
      toast.error(t('Failed to copy keys'))
    }
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={t('Created {{count}} API keys', { count: createdKeys.length })}
      description={t(
        'Copy or download the delivery info now. Full keys can also be fetched later from the list.'
      )}
      contentClassName='sm:max-w-xl'
      footer={
        <>
          <Button
            variant='outline'
            onClick={() =>
              downloadTextFile(
                `${filePrefix}.txt`,
                buildDeliveryTextBundle(createdKeys, ctx)
              )
            }
          >
            <FileText className='size-4' aria-hidden='true' />
            {t('Download TXT')}
          </Button>
          <Button
            variant='outline'
            onClick={() =>
              downloadTextFile(
                `${filePrefix}.csv`,
                buildDeliveryCsv(createdKeys, ctx)
              )
            }
          >
            <Download className='size-4' aria-hidden='true' />
            {t('Download CSV')}
          </Button>
          <Button onClick={handleCopyAll}>
            <Copy className='size-4' aria-hidden='true' />
            {t('Copy all delivery info')}
          </Button>
        </>
      }
    >
      <ul className='divide-border max-h-80 divide-y overflow-y-auto rounded-md border text-sm'>
        {createdKeys.map((item) => (
          <li
            key={item.key}
            className='flex items-center justify-between gap-3 px-3 py-2'
          >
            <span className='shrink-0 font-medium'>{item.name}</span>
            <code className='text-muted-foreground truncate font-mono text-xs'>
              {item.key}
            </code>
          </li>
        ))}
      </ul>
    </Dialog>
  )
}
