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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Loader2, Power, PowerOff, Search, WalletCards } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { getCurrencyLabel } from '@/lib/currency'
import { formatQuota, parseQuotaFromDollars } from '@/lib/format'

import {
  BATCH_MANAGE_MAX,
  batchAddApiKeyQuota,
  batchUpdateApiKeyStatus,
  getTokenQuotaSummary,
  lookupApiKeys,
} from '../../api'
import {
  API_KEY_STATUS,
  API_KEY_STATUSES,
  ERROR_MESSAGES,
  TOKEN_QUOTA_SUMMARY_QUERY_KEY,
} from '../../constants'
import { getEffectiveKeyStatus } from '../../lib/delivery'
import type { TokenBatchResult } from '../../types'
import { useApiKeys } from '../api-keys-provider'

type BatchManageDialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
}

type BusyAction = 'lookup' | 'enable' | 'disable' | 'quota' | null

/**
 * Manage a precise set of keys: locate them by pasted keys / names (or start
 * from the table selection), then enable, disable or add quota to all of them.
 * Adding quota is capped so the unused quota on keys never exceeds the wallet.
 */
export function BatchManageDialog(props: BatchManageDialogProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const { batchManageTargets, setBatchManageTargets, triggerRefresh } =
    useApiKeys()
  const [pasteText, setPasteText] = useState('')
  const [unmatched, setUnmatched] = useState<string[]>([])
  const [addAmount, setAddAmount] = useState(0)
  const [busy, setBusy] = useState<BusyAction>(null)

  const { data: summaryData } = useQuery({
    queryKey: TOKEN_QUOTA_SUMMARY_QUERY_KEY,
    queryFn: getTokenQuotaSummary,
    enabled: props.open,
    staleTime: 0,
  })
  const summary = summaryData?.success ? summaryData.data : undefined

  const targets = batchManageTargets
  const targetIds = targets.map((target) => target.id)
  const limitedCount = targets.filter(
    (target) => !target.unlimited_quota
  ).length
  const addQuota = parseQuotaFromDollars(addAmount)
  const totalAdd = addQuota * limitedCount
  const available = summary
    ? Math.max(summary.wallet_quota - summary.allocated_quota, 0)
    : 0
  const overCap = summary !== undefined && totalAdd > available

  const closeAfterChange = (result: TokenBatchResult) => {
    toast.success(
      t('{{changed}} key(s) updated, {{skipped}} skipped', {
        changed: result.changed,
        skipped: result.skipped,
      })
    )
    triggerRefresh()
    void queryClient.invalidateQueries({
      queryKey: TOKEN_QUOTA_SUMMARY_QUERY_KEY,
    })
    setAddAmount(0)
    props.onOpenChange(false)
  }

  const handleLookup = async () => {
    const items = pasteText
      .split(/\r?\n/)
      .map((line) => line.trim())
      .filter(Boolean)
    if (items.length === 0) return
    if (items.length > BATCH_MANAGE_MAX) {
      toast.error(
        t('At most {{max}} lines at a time', { max: BATCH_MANAGE_MAX })
      )
      return
    }
    setBusy('lookup')
    try {
      const res = await lookupApiKeys(items)
      if (!res.success || !res.data) {
        toast.error(res.message || t(ERROR_MESSAGES.UNEXPECTED))
        return
      }
      setBatchManageTargets(res.data.items)
      setUnmatched(res.data.unmatched)
    } catch {
      toast.error(t(ERROR_MESSAGES.UNEXPECTED))
    } finally {
      setBusy(null)
    }
  }

  const handleStatus = async (status: number) => {
    setBusy(status === API_KEY_STATUS.ENABLED ? 'enable' : 'disable')
    try {
      const res = await batchUpdateApiKeyStatus(targetIds, status)
      if (res.success && res.data) {
        closeAfterChange(res.data)
      } else {
        toast.error(res.message || t(ERROR_MESSAGES.STATUS_UPDATE_FAILED))
      }
    } catch {
      toast.error(t(ERROR_MESSAGES.UNEXPECTED))
    } finally {
      setBusy(null)
    }
  }

  const handleAddQuota = async () => {
    setBusy('quota')
    try {
      const res = await batchAddApiKeyQuota(targetIds, addQuota)
      if (res.success && res.data && 'changed' in res.data) {
        closeAfterChange(res.data)
        return
      }
      toast.error(res.message || t(ERROR_MESSAGES.UPDATE_FAILED))
      // The server rejected over the cap: refresh the numbers shown here
      void queryClient.invalidateQueries({
        queryKey: TOKEN_QUOTA_SUMMARY_QUERY_KEY,
      })
    } catch {
      toast.error(t(ERROR_MESSAGES.UNEXPECTED))
    } finally {
      setBusy(null)
    }
  }

  const hasTargets = targets.length > 0
  const isBusy = busy !== null

  return (
    <Dialog
      open={props.open}
      onOpenChange={(open) => {
        if (!open) {
          setPasteText('')
          setUnmatched([])
          setAddAmount(0)
        }
        props.onOpenChange(open)
      }}
      title={t('Manage keys in bulk')}
      description={t(
        'Locate keys by pasting full keys or names, then disable, enable or add quota to all of them.'
      )}
      contentClassName='sm:max-w-2xl'
    >
      <div className='space-y-5'>
        <section className='space-y-2'>
          <Label htmlFor='batch-manage-paste'>
            {t('Paste keys or names, one per line')}
          </Label>
          <Textarea
            id='batch-manage-paste'
            rows={4}
            value={pasteText}
            onChange={(e) => setPasteText(e.target.value)}
            placeholder={'sk-xxxxxxxx\nshop-001'}
            className='font-mono text-xs'
          />
          <div className='flex items-center justify-between gap-3'>
            <p className='text-muted-foreground text-xs'>
              {unmatched.length > 0
                ? t('{{count}} line(s) not found: {{lines}}', {
                    count: unmatched.length,
                    lines: unmatched.slice(0, 5).join(', '),
                  })
                : t('Only your own keys can be matched')}
            </p>
            <Button
              size='sm'
              variant='outline'
              onClick={handleLookup}
              disabled={isBusy || !pasteText.trim()}
            >
              {busy === 'lookup' ? (
                <Loader2 className='size-4 animate-spin' aria-hidden='true' />
              ) : (
                <Search className='size-4' aria-hidden='true' />
              )}
              {t('Locate')}
            </Button>
          </div>
        </section>

        <section className='space-y-2'>
          <h3 className='text-sm font-medium'>
            {t('Target keys ({{count}})', { count: targets.length })}
          </h3>
          {hasTargets ? (
            <ul className='divide-border max-h-56 divide-y overflow-y-auto rounded-md border text-sm'>
              {targets.map((target) => {
                const statusConfig =
                  API_KEY_STATUSES[getEffectiveKeyStatus(target)]
                return (
                  <li
                    key={target.id}
                    className='flex items-center gap-3 px-3 py-2'
                  >
                    <span className='min-w-0 flex-1 truncate font-medium'>
                      {target.name}
                    </span>
                    <code className='text-muted-foreground hidden font-mono text-xs sm:inline'>
                      {target.key}
                    </code>
                    {statusConfig && (
                      <StatusBadge
                        label={t(statusConfig.label)}
                        variant={statusConfig.variant}
                        copyable={false}
                      />
                    )}
                    <span className='w-24 shrink-0 text-right tabular-nums'>
                      {target.unlimited_quota
                        ? t('Unlimited')
                        : formatQuota(target.remain_quota)}
                    </span>
                  </li>
                )
              })}
            </ul>
          ) : (
            <p className='text-muted-foreground rounded-md border border-dashed px-3 py-6 text-center text-sm'>
              {t('No keys selected yet')}
            </p>
          )}
        </section>

        <section className='flex flex-wrap items-center gap-2'>
          <Button
            variant='outline'
            onClick={() => handleStatus(API_KEY_STATUS.DISABLED)}
            disabled={!hasTargets || isBusy}
            className='text-destructive hover:text-destructive'
          >
            {busy === 'disable' ? (
              <Loader2 className='size-4 animate-spin' aria-hidden='true' />
            ) : (
              <PowerOff className='size-4' aria-hidden='true' />
            )}
            {t('Disable all')}
          </Button>
          <Button
            variant='outline'
            onClick={() => handleStatus(API_KEY_STATUS.ENABLED)}
            disabled={!hasTargets || isBusy}
          >
            {busy === 'enable' ? (
              <Loader2 className='size-4 animate-spin' aria-hidden='true' />
            ) : (
              <Power className='size-4' aria-hidden='true' />
            )}
            {t('Enable all')}
          </Button>
          <span className='text-muted-foreground text-xs'>
            {t('Expired or used-up keys are skipped when enabling')}
          </span>
        </section>

        <section className='space-y-2 rounded-md border p-3'>
          <div className='flex items-center gap-2 text-sm font-medium'>
            <WalletCards className='size-4' aria-hidden='true' />
            {t('Add quota to each key')}
          </div>
          {summary && (
            <p className='text-muted-foreground text-xs'>
              {t(
                'Wallet {{wallet}} · unused quota on keys {{allocated}} · can still allocate {{available}}',
                {
                  wallet: formatQuota(summary.wallet_quota),
                  allocated: formatQuota(summary.allocated_quota),
                  available: formatQuota(available),
                }
              )}
            </p>
          )}
          <div className='flex flex-wrap items-center gap-2'>
            <Input
              type='number'
              min={0}
              step={0.01}
              value={addAmount || ''}
              onChange={(e) =>
                setAddAmount(
                  Math.max(Number.parseFloat(e.target.value) || 0, 0)
                )
              }
              placeholder={t('Amount per key ({{currency}})', {
                currency: getCurrencyLabel(),
              })}
              aria-label={t('Amount per key ({{currency}})', {
                currency: getCurrencyLabel(),
              })}
              aria-invalid={overCap}
              className='w-48'
            />
            <Button
              onClick={handleAddQuota}
              disabled={
                !hasTargets ||
                isBusy ||
                addQuota <= 0 ||
                limitedCount === 0 ||
                overCap
              }
            >
              {busy === 'quota' && (
                <Loader2 className='size-4 animate-spin' aria-hidden='true' />
              )}
              {t('Add quota')}
            </Button>
          </div>
          <p
            className={
              overCap
                ? 'text-destructive text-xs'
                : 'text-muted-foreground text-xs'
            }
          >
            {overCap
              ? t(
                  'Total {{total}} exceeds what can still be allocated ({{available}}). Top up or lower the amount.',
                  {
                    total: formatQuota(totalAdd),
                    available: formatQuota(available),
                  }
                )
              : t(
                  'Total {{total}} across {{count}} limited key(s); unlimited keys are skipped and not counted',
                  { total: formatQuota(totalAdd), count: limitedCount }
                )}
          </p>
        </section>
      </div>
    </Dialog>
  )
}
