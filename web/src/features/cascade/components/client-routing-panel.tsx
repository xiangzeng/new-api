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
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { cn } from '@/lib/utils'

import { getCascadeClientRoutingStats } from '../api'
import {
  CLIENT_PROFILE_LIST,
  getClientProfileMeta,
} from '../lib/client-profiles'
import { formatPercent } from '../lib/format'
import type {
  CascadeChannel,
  ClientRoutingMode,
  ClientRoutingWindow,
} from '../types'

type ClientRoutingPanelProps = {
  group: string
  channels: CascadeChannel[]
  windowRange: ClientRoutingWindow
  onWindowChange: (window: ClientRoutingWindow) => void
  onSelectProfile: (profile: string) => void
}

const WINDOW_OPTIONS: { value: ClientRoutingWindow; labelKey: string }[] = [
  { value: '15m', labelKey: '15m' },
  { value: '1h', labelKey: '1h' },
  { value: 'today', labelKey: 'Today' },
]

function modeBadge(mode: ClientRoutingMode | undefined, t: (k: string) => string) {
  if (mode === 'enforce') {
    return <Badge variant='default'>{t('Enforce')}</Badge>
  }
  if (mode === 'shadow') {
    return (
      <Badge
        variant='outline'
        className='border-dashed border-amber-500/60 text-amber-700 dark:text-amber-300'
      >
        {t('Shadow observe')}
      </Badge>
    )
  }
  return <Badge variant='outline'>{t('Off')}</Badge>
}

export function ClientRoutingPanel({
  group,
  channels,
  windowRange,
  onWindowChange,
  onSelectProfile,
}: ClientRoutingPanelProps) {
  const { t } = useTranslation()
  const channelNames = new Map(channels.map((ch) => [ch.id, ch.name]))

  const statsQuery = useQuery({
    queryKey: ['cascade', 'client-routing-stats', 'group', group, windowRange],
    queryFn: () =>
      getCascadeClientRoutingStats({
        window: windowRange,
        group,
        sample_limit: 1,
      }),
    refetchInterval: 5000,
  })

  const data = statsQuery.data?.data
  const groupStats = data?.groups?.[group]
  const totalReq = groupStats?.total_requests ?? 0
  const totalDetoured = groupStats?.total_detoured ?? 0
  const totalShadow = groupStats?.total_shadow_detoured ?? 0
  const flows = groupStats?.flows ?? []

  return (
    <div className='mt-3 border-t pt-3'>
      <div className='mb-2 flex flex-wrap items-center justify-between gap-2'>
        <div className='flex flex-wrap items-center gap-2'>
          <span className='text-xs font-semibold'>
            {t('Client Routing Overview')}
          </span>
          {modeBadge(data?.global_mode, t)}
          <span className='text-muted-foreground font-mono text-[10px]'>
            {t('local memory')}
          </span>
        </div>
        <div className='flex items-center gap-1'>
          {WINDOW_OPTIONS.map((opt) => (
            <Button
              key={opt.value}
              type='button'
              size='sm'
              variant={windowRange === opt.value ? 'default' : 'ghost'}
              className='h-6 px-2 text-[11px]'
              onClick={() => onWindowChange(opt.value)}
            >
              {t(opt.labelKey)}
            </Button>
          ))}
        </div>
      </div>

      <div className='text-muted-foreground mb-2 flex flex-wrap gap-x-3 gap-y-1 text-[11px]'>
        {CLIENT_PROFILE_LIST.map((item) => (
          <span key={item.key} className='inline-flex items-center gap-1'>
            <span className={cn('size-2 rounded-[2px]', item.dotClass)} />
            {t(item.labelKey)}
          </span>
        ))}
      </div>

      {statsQuery.isLoading && (
        <div className='flex justify-center py-6'>
          <Spinner />
        </div>
      )}

      {!statsQuery.isLoading && flows.length === 0 && (
        <p className='text-muted-foreground py-5 text-center text-xs'>
          {data?.global_mode === 'off'
            ? t(
                'Client routing is currently Off. Switch to Shadow or Enforce in Cascade Settings below to collect traffic stats.'
              )
            : t('No client routing data in this window')}
        </p>
      )}

      {flows.length > 0 && (
        <div className='overflow-x-auto'>
          <div className='min-w-[560px]'>
            <div className='text-muted-foreground grid grid-cols-[minmax(170px,1.2fr)_minmax(110px,0.7fr)_minmax(220px,1.6fr)] gap-3 border-b px-2 py-1 text-[11px] font-medium'>
              <span>{t('Client Profile')}</span>
              <span>{t('Admission Decision')}</span>
              <span>{t('Final Channel Distribution')}</span>
            </div>
            {flows.map((row) => {
              const meta = getClientProfileMeta(row.profile)
              const share = totalReq > 0 ? row.total / totalReq : 0
              return (
                <button
                  key={row.profile}
                  type='button'
                  onClick={() => onSelectProfile(row.profile)}
                  className='hover:bg-muted/60 grid w-full cursor-pointer grid-cols-[minmax(170px,1.2fr)_minmax(110px,0.7fr)_minmax(220px,1.6fr)] items-center gap-3 rounded-md border-b border-border/50 px-2 py-2 text-left text-xs transition-colors last:border-b-0'
                >
                  <div className='space-y-1'>
                    <div className='flex items-center justify-between gap-2'>
                      <span className='inline-flex items-center gap-1.5 font-medium'>
                        <span
                          className={cn(
                            'size-2.5 shrink-0 rounded-[2px]',
                            meta.dotClass
                          )}
                        />
                        {t(meta.labelKey)}
                      </span>
                      <span className='text-muted-foreground font-mono text-[11px]'>
                        {row.total.toLocaleString()} ({formatPercent(share, 1)})
                      </span>
                    </div>
                    <div className='bg-muted h-1.5 overflow-hidden rounded-full'>
                      <div
                        className={cn('h-full rounded-full', meta.barClass)}
                        style={{ width: `${Math.min(100, share * 100)}%` }}
                      />
                    </div>
                  </div>

                  <div className='flex flex-wrap items-center gap-1'>
                    {row.detoured > 0 && (
                      <Badge variant='default' className='text-[10px]'>
                        {t('Detoured')} {formatPercent(row.detoured / row.total)}
                      </Badge>
                    )}
                    {row.detoured === 0 && row.shadow_detoured > 0 && (
                      <Badge
                        variant='outline'
                        className='border-dashed border-amber-500/60 text-[10px] text-amber-700 dark:text-amber-300'
                      >
                        {t('Would detour')}{' '}
                        {formatPercent(row.shadow_detoured / row.total)}
                      </Badge>
                    )}
                    {row.detoured === 0 && row.shadow_detoured === 0 && (
                      <Badge variant='secondary' className='text-[10px]'>
                        {t('Allowed')}
                      </Badge>
                    )}
                  </div>

                  <div className='space-y-1'>
                    {row.destinations.length === 0 ? (
                      <span className='text-muted-foreground text-[11px]'>
                        {t('No available channel (protected 503)')}
                      </span>
                    ) : (
                      row.destinations.map((dest) => {
                        const innerPct =
                          row.total > 0 ? (dest.count / row.total) * 100 : 0
                        return (
                          <div
                            key={dest.channel_id}
                            className='grid grid-cols-[120px_1fr_44px] items-center gap-2 text-[11px]'
                          >
                            <span className='truncate font-mono text-[10.5px]'>
                              #{dest.channel_id}{' '}
                              {channelNames.get(dest.channel_id) ?? ''}
                            </span>
                            <div className='bg-muted h-1.5 overflow-hidden rounded-full'>
                              <div
                                className={cn(
                                  'h-full rounded-full',
                                  meta.barClass
                                )}
                                style={{ width: `${Math.min(100, innerPct)}%` }}
                              />
                            </div>
                            <span className='text-muted-foreground text-right font-mono'>
                              {dest.count.toLocaleString()}
                            </span>
                          </div>
                        )
                      })
                    )}
                  </div>
                </button>
              )
            })}
          </div>
        </div>
      )}

      <div className='bg-muted/40 mt-2 flex flex-wrap items-center justify-between gap-2 rounded-md border px-3 py-1.5 text-[11px]'>
        <span className='text-muted-foreground'>
          {t('Total')}{' '}
          <strong className='text-foreground font-mono'>
            {totalReq.toLocaleString()}
          </strong>{' '}
          · {t('Detoured')}{' '}
          <strong className='text-foreground font-mono'>
            {totalDetoured.toLocaleString()}
          </strong>{' '}
          · {t('Shadow would detour')}{' '}
          <strong className='text-foreground font-mono'>
            {totalShadow.toLocaleString()}
          </strong>{' '}
          ({totalReq > 0 ? formatPercent(totalShadow / totalReq, 1) : '0%'})
        </span>
        <Button
          type='button'
          variant='ghost'
          size='sm'
          className='h-6 px-2 text-[11px]'
          onClick={() => onSelectProfile('')}
        >
          {t('View samples')} →
        </Button>
      </div>
    </div>
  )
}
