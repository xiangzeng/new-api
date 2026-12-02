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
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Skeleton } from '@/components/ui/skeleton'
import { MONITOR_DAY_TYPE_LABEL_KEYS } from '@/features/dashboard/lib/usage-monitor'
import type { MonitorOverviewData } from '@/features/dashboard/types'
import { toIntlLocale } from '@/i18n/languages'
import { formatQuota, formatTimestampRelative } from '@/lib/format'
import { cn } from '@/lib/utils'

interface MonitorStatCardsProps {
  data?: MonitorOverviewData
  loading: boolean
}

interface StatItem {
  key: string
  title: string
  value: ReactNode
  hint: string
  valueClassName?: string
}

export function MonitorStatCards(props: MonitorStatCardsProps) {
  const { t, i18n } = useTranslation()
  const data = props.data
  const overview = data?.overview
  const critical = data?.open.critical
  const warn = data?.open.warn

  const usualTotal = overview?.usual_so_far_total ?? 0
  const todayTotal = overview?.today_total ?? 0
  let changeText = ''
  if (usualTotal > 0) {
    const pct = Math.round(((todayTotal - usualTotal) / usualTotal) * 100)
    changeText = ` · ${pct >= 0 ? '+' : ''}${pct}%`
  }

  const items: StatItem[] = [
    {
      key: 'critical',
      title: t('Open critical alerts'),
      value: critical?.count ?? 0,
      valueClassName: critical?.count ? 'text-destructive' : undefined,
      hint: critical?.count
        ? t('Oldest {{time}}', {
            time: formatTimestampRelative(
              critical.oldest,
              'seconds',
              toIntlLocale(i18n.language)
            ),
          })
        : t('Nothing to handle'),
    },
    {
      key: 'warn',
      title: t('Open warnings'),
      value: warn?.count ?? 0,
      valueClassName: warn?.count ? 'text-warning' : undefined,
      hint: t('{{count}} new today', {
        count: (data?.today_new.warn ?? 0) + (data?.today_new.critical ?? 0),
      }),
    },
    {
      key: 'deviating',
      title: t('Users deviating today'),
      value: (
        <>
          {overview?.deviating_users ?? 0}
          <span className='text-muted-foreground ml-1 text-sm font-normal'>
            / {t('{{count}} active', { count: overview?.active_today ?? 0 })}
          </span>
        </>
      ),
      hint: t('Today so far vs. usual at this time'),
    },
    {
      key: 'total',
      title: t('Site spend today'),
      value: formatQuota(todayTotal),
      hint: `${t('Usual {{dayType}} at this time: {{value}}', {
        dayType: t(MONITOR_DAY_TYPE_LABEL_KEYS[overview?.day_type ?? 'all']),
        value: formatQuota(usualTotal),
      })}${changeText}`,
    },
  ]

  return (
    <div className='grid grid-cols-2 gap-2 sm:gap-3 lg:grid-cols-4'>
      {items.map((item) => (
        <div key={item.key} className='rounded-lg border px-3 py-2.5 sm:px-4'>
          <div className='text-muted-foreground text-xs'>{item.title}</div>
          {props.loading ? (
            <Skeleton className='mt-1.5 h-7 w-16' />
          ) : (
            <div
              className={cn(
                'mt-0.5 text-xl font-semibold tabular-nums sm:text-2xl',
                item.valueClassName
              )}
            >
              {item.value}
            </div>
          )}
          <div className='text-muted-foreground mt-0.5 truncate text-xs'>
            {props.loading ? '' : item.hint}
          </div>
        </div>
      ))}
    </div>
  )
}
