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
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { ShieldAlert } from 'lucide-react'
import { useDeferredValue, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { IconBadge } from '@/components/ui/icon-badge'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Skeleton } from '@/components/ui/skeleton'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { getUsageMonitorEvents } from '@/features/dashboard/api'
import {
  ANOMALY_RULE_LABEL_KEYS,
  ANOMALY_SEVERITIES,
  ANOMALY_SEVERITY_LABEL_KEYS,
  USAGE_MONITOR_QUERY_KEY,
} from '@/features/dashboard/lib/usage-monitor'
import type {
  AnomalySeverityFilter,
  AnomalyStatusFilter,
} from '@/features/dashboard/types'

import { AlertRow } from './alert-row'

const PAGE_SIZE = 10

const STATUS_TABS: { value: AnomalyStatusFilter; labelKey: string }[] = [
  { value: 'open', labelKey: 'Unhandled' },
  { value: 'resolved', labelKey: 'Handled' },
  { value: 'false_positive', labelKey: 'False positive' },
  { value: 'all', labelKey: 'All' },
]

interface AlertListProps {
  onOpenUser: (userId: number) => void
}

export function AlertList(props: AlertListProps) {
  const { t } = useTranslation()
  const [status, setStatus] = useState<AnomalyStatusFilter>('open')
  // Info alerts are dashboard-only context; the list starts at warnings so it stays short.
  const [severity, setSeverity] = useState<AnomalySeverityFilter>('warn_up')
  const [rule, setRule] = useState('')
  const [keyword, setKeyword] = useState('')
  const [page, setPage] = useState(1)
  const deferredKeyword = useDeferredValue(keyword.trim())

  const query = {
    status,
    severity,
    rule,
    keyword: deferredKeyword,
    p: page,
    page_size: PAGE_SIZE,
  }
  const eventsQuery = useQuery({
    queryKey: [...USAGE_MONITOR_QUERY_KEY, 'events', query],
    queryFn: () => getUsageMonitorEvents(query),
    select: (res) => (res.success ? res.data : undefined),
    placeholderData: keepPreviousData,
    refetchInterval: 60_000,
  })
  const events = eventsQuery.data?.items ?? []
  const total = eventsQuery.data?.total ?? 0
  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE))

  const resetPage = () => setPage(1)

  return (
    <div className='overflow-hidden rounded-lg border'>
      <div className='flex flex-wrap items-center gap-2 border-b px-3 py-2 sm:px-4'>
        <IconBadge tone='destructive' size='sm'>
          <ShieldAlert />
        </IconBadge>
        <span className='text-sm font-semibold'>{t('Alerts')}</span>
        <Tabs
          value={status}
          onValueChange={(value) => {
            setStatus(value as AnomalyStatusFilter)
            resetPage()
          }}
        >
          <TabsList>
            {STATUS_TABS.map((tab) => (
              <TabsTrigger
                key={tab.value}
                value={tab.value}
                className='px-2.5 text-xs'
              >
                {t(tab.labelKey)}
                {tab.value === status && total > 0 ? ` ${total}` : ''}
              </TabsTrigger>
            ))}
          </TabsList>
        </Tabs>
        <div className='ml-auto flex flex-wrap items-center gap-2'>
          <NativeSelect
            size='sm'
            aria-label={t('Severity')}
            value={severity}
            onChange={(e) => {
              setSeverity(e.target.value as AnomalySeverityFilter)
              resetPage()
            }}
          >
            <NativeSelectOption value='warn_up'>
              {t('Warnings and above')}
            </NativeSelectOption>
            <NativeSelectOption value=''>
              {t('All severities')}
            </NativeSelectOption>
            {ANOMALY_SEVERITIES.map((s) => (
              <NativeSelectOption key={s} value={s}>
                {t(ANOMALY_SEVERITY_LABEL_KEYS[s])}
              </NativeSelectOption>
            ))}
          </NativeSelect>
          <NativeSelect
            size='sm'
            aria-label={t('Rule')}
            value={rule}
            onChange={(e) => {
              setRule(e.target.value)
              resetPage()
            }}
          >
            <NativeSelectOption value=''>{t('All rules')}</NativeSelectOption>
            {Object.entries(ANOMALY_RULE_LABEL_KEYS).map(
              ([value, labelKey]) => (
                <NativeSelectOption key={value} value={value}>
                  {t(labelKey)}
                </NativeSelectOption>
              )
            )}
          </NativeSelect>
          <Input
            className='h-7 w-40'
            placeholder={t('Search username')}
            aria-label={t('Search username')}
            value={keyword}
            onChange={(e) => {
              setKeyword(e.target.value)
              resetPage()
            }}
          />
        </div>
      </div>

      {eventsQuery.isLoading && (
        <div className='space-y-2 p-4'>
          <Skeleton className='h-6 w-full' />
          <Skeleton className='h-6 w-full' />
        </div>
      )}
      {!eventsQuery.isLoading && events.length === 0 && (
        <div className='text-muted-foreground px-4 py-8 text-center text-sm'>
          {status === 'open' ? t('No pending alerts') : t('No alerts')}
        </div>
      )}
      <div className='divide-y'>
        {events.map((event) => (
          <AlertRow
            key={event.id}
            event={event}
            onOpenUser={props.onOpenUser}
          />
        ))}
      </div>

      {total > PAGE_SIZE && (
        <div className='text-muted-foreground flex items-center justify-end gap-2 border-t px-4 py-2 text-xs'>
          <span>
            {t('Page {{current}} of {{total}}', {
              current: page,
              total: totalPages,
            })}
          </span>
          <Button
            variant='outline'
            size='sm'
            disabled={page <= 1}
            onClick={() => setPage(page - 1)}
          >
            {t('Previous page')}
          </Button>
          <Button
            variant='outline'
            size='sm'
            disabled={page >= totalPages}
            onClick={() => setPage(page + 1)}
          >
            {t('Next page')}
          </Button>
        </div>
      )}
    </div>
  )
}
