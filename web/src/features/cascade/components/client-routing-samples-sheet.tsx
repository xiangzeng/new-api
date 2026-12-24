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
import { RefreshCw } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Spinner } from '@/components/ui/spinner'
import { cn } from '@/lib/utils'

import { getCascadeClientRoutingStats } from '../api'
import {
  CLIENT_PROFILE_LIST,
  RISK_TAG_LABELS,
  getClientProfileMeta,
} from '../lib/client-profiles'
import type { CascadeChannel, ClientRoutingWindow } from '../types'

type ClientRoutingSamplesSheetProps = {
  group: string
  channels: CascadeChannel[]
  windowRange: ClientRoutingWindow
  initialProfile?: string
  open: boolean
  onOpenChange: (open: boolean) => void
}

function formatSampleTime(ts: number): string {
  const d = new Date(ts * 1000)
  return d.toLocaleTimeString([], {
    hour12: false,
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  })
}

export function ClientRoutingSamplesSheet({
  group,
  channels,
  windowRange,
  initialProfile = '',
  open,
  onOpenChange,
}: ClientRoutingSamplesSheetProps) {
  const { t } = useTranslation()
  const [profile, setProfile] = useState(initialProfile)
  const [channelId, setChannelId] = useState(0)
  const [onlyDetour, setOnlyDetour] = useState(false)

  useEffect(() => {
    if (open) {
      setProfile(initialProfile)
    }
  }, [open, initialProfile])

  const channelNames = new Map(channels.map((ch) => [ch.id, ch.name]))

  const statsQuery = useQuery({
    queryKey: [
      'cascade',
      'client-routing-stats',
      'samples',
      group,
      windowRange,
      profile,
      channelId,
      onlyDetour,
    ],
    queryFn: () =>
      getCascadeClientRoutingStats({
        window: windowRange,
        group,
        ...(profile ? { profile } : {}),
        ...(channelId > 0 ? { channel_id: channelId } : {}),
        ...(onlyDetour ? { only_detour: true } : {}),
        sample_limit: 80,
      }),
    enabled: open,
  })

  const samples = statsQuery.data?.data?.samples ?? []

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent side='right' className='w-full sm:max-w-xl'>
        <SheetHeader className='border-b pb-3'>
          <SheetTitle>{t('Recent Client Routing Samples')}</SheetTitle>
          <SheetDescription className='font-mono text-xs'>
            {t('Group')}: {group}
            {profile ? ` · ${profile}` : ''}
          </SheetDescription>
        </SheetHeader>

        <div className='flex flex-1 flex-col gap-3 overflow-hidden px-4 pb-4'>
          <div className='flex flex-wrap items-center gap-2'>
            <select
              value={profile}
              onChange={(e) => setProfile(e.target.value)}
              className='bg-background border-input h-8 rounded-md border px-2 text-xs'
            >
              <option value=''>{t('All profiles')}</option>
              {CLIENT_PROFILE_LIST.map((item) => (
                <option key={item.key} value={item.key}>
                  {t(item.labelKey)}
                </option>
              ))}
            </select>
            <select
              value={channelId}
              onChange={(e) => setChannelId(Number(e.target.value) || 0)}
              className='bg-background border-input h-8 rounded-md border px-2 text-xs'
            >
              <option value={0}>{t('All channels')}</option>
              {channels.map((ch) => (
                <option key={ch.id} value={ch.id}>
                  #{ch.id} {ch.name}
                </option>
              ))}
            </select>
            <label className='flex cursor-pointer items-center gap-1.5 text-xs'>
              <Checkbox
                checked={onlyDetour}
                onCheckedChange={(val) => setOnlyDetour(val === true)}
              />
              <span>{t('Detour / shadow only')}</span>
            </label>
            <Button
              type='button'
              variant='outline'
              size='sm'
              className='ml-auto h-8 px-2 text-xs'
              onClick={() => statsQuery.refetch()}
              disabled={statsQuery.isFetching}
            >
              <RefreshCw
                className={cn(
                  'size-3',
                  statsQuery.isFetching && 'animate-spin'
                )}
              />
              {t('Refresh')}
            </Button>
          </div>

          <div className='flex-1 space-y-2 overflow-y-auto pr-1'>
            {statsQuery.isLoading && (
              <div className='flex justify-center py-10'>
                <Spinner />
              </div>
            )}
            {!statsQuery.isLoading && samples.length === 0 && (
              <p className='text-muted-foreground py-10 text-center text-xs'>
                {t('No matching routing samples yet')}
              </p>
            )}
            {samples.map((sample) => {
              const meta = getClientProfileMeta(sample.client_profile)
              const isEnforceDetour =
                sample.detour || (sample.skipped_channels?.length ?? 0) > 0
              const isShadowDetour =
                !isEnforceDetour &&
                (sample.would_skip_channels?.length ?? 0) > 0
              const skippedIds = isEnforceDetour
                ? sample.skipped_channels ?? []
                : sample.would_skip_channels ?? []
              const finalName = sample.final_channel_id
                ? `#${sample.final_channel_id} ${channelNames.get(sample.final_channel_id) ?? ''}`.trim()
                : t('No available channel')
              const sampleKey =
                sample.request_id ||
                `${sample.timestamp}-${sample.client_profile}-${sample.final_channel_id}-${sample.matched_rule}-${sample.masked_ua}`

              return (
                <div
                  key={sampleKey}
                  className={cn(
                    'bg-card space-y-1.5 rounded-md border p-3 text-xs',
                    isEnforceDetour && 'border-l-primary border-l-2',
                    isShadowDetour &&
                      'border-l-2 border-l-amber-500 border-dashed'
                  )}
                >
                  <div className='flex flex-wrap items-center justify-between gap-2'>
                    <div className='flex flex-wrap items-center gap-1.5'>
                      <span className='text-muted-foreground font-mono text-[11px]'>
                        {formatSampleTime(sample.timestamp)}
                      </span>
                      <Badge variant='outline' className='gap-1'>
                        <span
                          className={cn(
                            'size-2 rounded-[2px]',
                            meta.dotClass
                          )}
                        />
                        {t(meta.labelKey)}
                      </Badge>
                      <span className='bg-muted text-muted-foreground rounded px-1.5 py-0.5 font-mono text-[10px]'>
                        {sample.matched_rule}
                      </span>
                    </div>
                    {isEnforceDetour && (
                      <Badge variant='default'>
                        {sample.final_channel_id ? t('Detoured') : t('No available channel')}
                      </Badge>
                    )}
                    {isShadowDetour && (
                      <Badge
                        variant='outline'
                        className='border-dashed border-amber-500/60 text-amber-700 dark:text-amber-300'
                      >
                        {t('Shadow observe')}
                      </Badge>
                    )}
                    {!isEnforceDetour && !isShadowDetour && (
                      <Badge variant='secondary'>{t('Allowed')}</Badge>
                    )}
                  </div>

                  {!!sample.matched_risk_tags?.length && (
                    <div className='flex flex-wrap items-center gap-1'>
                      {sample.matched_risk_tags.map((tag) => (
                        <Badge key={tag} variant='outline'>
                          {t(RISK_TAG_LABELS[tag] ?? tag)}
                        </Badge>
                      ))}
                    </div>
                  )}
                  <div className='text-muted-foreground font-mono text-[11px]'>
                    {sample.request_path}
                    {sample.model ? ` · ${sample.model}` : ''}
                  </div>

                  <div className='font-mono text-[11px] break-all'>
                    UA: {sample.masked_ua || '-'}
                  </div>

                  <div className='text-muted-foreground flex flex-wrap items-center justify-between gap-2 text-[11px]'>
                    <span>
                      {skippedIds.length > 0
                        ? `${isEnforceDetour ? t('Skipped') : t('Would skip')} ${skippedIds.map((id) => `#${id}`).join(', ')} → `
                        : `${t('No skip')} → `}
                      <span className='text-foreground font-medium'>
                        {finalName}
                      </span>
                    </span>
                    {sample.detour_reason && (
                      <span className='bg-muted rounded px-1.5 py-0.5 font-mono text-[10px]'>
                        {sample.detour_reason}
                      </span>
                    )}
                    {sample.fallback_bypass && (
                      <span className='rounded border border-amber-500/50 px-1.5 py-0.5 font-mono text-[10px] text-amber-700 dark:text-amber-300'>
                        fallback_bypass
                      </span>
                    )}
                  </div>
                </div>
              )
            })}
          </div>

          <div className='bg-muted/40 text-muted-foreground rounded-md border border-dashed px-3 py-2 text-[11px]'>
            {t(
              'Keeps only the latest 300 masked in-memory samples. Request bodies, prompts, and API keys are never recorded.'
            )}
          </div>
        </div>
      </SheetContent>
    </Sheet>
  )
}
