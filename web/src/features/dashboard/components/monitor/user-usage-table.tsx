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
import { Activity } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { IconBadge } from '@/components/ui/icon-badge'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Skeleton } from '@/components/ui/skeleton'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import {
  MONITOR_DAY_TYPE_LABEL_KEYS,
  deviationLevel,
  filterMonitorUsers,
  formatRPM,
  openAlertTotal,
  openWarnAlertTotal,
} from '@/features/dashboard/lib/usage-monitor'
import type {
  AnomalySeverityCounts,
  MonitorUserSummary,
} from '@/features/dashboard/types'
import { formatQuota } from '@/lib/format'
import { cn } from '@/lib/utils'

import { FamilyChip } from './labels'
import { MiniBars } from './mini-bars'

type SortKey = 'deviation' | 'today' | 'usual' | 'rpm' | 'alerts'

const DEVIATION_CLASSES = {
  none: 'text-muted-foreground',
  notice: 'bg-warning/15 text-warning',
  high: 'bg-destructive/15 text-destructive',
} as const

const DEVIATION_RANK = { none: 0, notice: 1, high: 2 } as const

interface UserUsageTableProps {
  users: MonitorUserSummary[]
  openAlertsByUser: Record<string, AnomalySeverityCounts>
  loading: boolean
  onOpenUser: (userId: number) => void
}

export function UserUsageTable(props: UserUsageTableProps) {
  const { t } = useTranslation()
  const [flaggedOnly, setFlaggedOnly] = useState(true)
  const [keyword, setKeyword] = useState('')
  const [sortKey, setSortKey] = useState<SortKey>('deviation')

  const rows = useMemo(() => {
    const filtered = filterMonitorUsers(props.users, props.openAlertsByUser, {
      flaggedOnly,
      keyword,
    })
    const value = (u: MonitorUserSummary): number => {
      if (sortKey === 'today') return u.today
      if (sortKey === 'usual') return u.usual_day
      if (sortKey === 'rpm') {
        return u.activity?.baseline_rpm
          ? u.activity.peak_rpm / u.activity.baseline_rpm
          : 0
      }
      if (sortKey === 'alerts') {
        return openWarnAlertTotal(props.openAlertsByUser[String(u.user_id)])
      }
      return DEVIATION_RANK[deviationLevel(u)]
    }
    return [...filtered].sort(
      (a, b) =>
        value(b) - value(a) ||
        b.excess_over_max - a.excess_over_max ||
        b.today - a.today
    )
  }, [props.users, props.openAlertsByUser, flaggedOnly, keyword, sortKey])

  const sortableHead = (key: SortKey, label: string, className?: string) => (
    <TableHead className={className}>
      <button
        type='button'
        className={cn(
          'hover:text-foreground',
          sortKey === key && 'text-foreground font-semibold'
        )}
        onClick={() => setSortKey(key)}
      >
        {label}
        {sortKey === key && ' ↓'}
      </button>
    </TableHead>
  )

  return (
    <div className='overflow-hidden rounded-lg border'>
      <div className='flex flex-wrap items-center gap-2 border-b px-3 py-2 sm:px-4'>
        <IconBadge tone='info' size='sm'>
          <Activity />
        </IconBadge>
        <span className='text-sm font-semibold'>{t('User usage')}</span>
        <span className='text-muted-foreground text-xs'>
          {t('Last 7 days (Beijing time)')}
        </span>
        <div className='ml-auto flex items-center gap-3'>
          <div className='flex items-center gap-1.5'>
            <Checkbox
              id='usage-monitor-flagged-only'
              checked={flaggedOnly}
              onCheckedChange={(checked) => setFlaggedOnly(Boolean(checked))}
            />
            <Label
              htmlFor='usage-monitor-flagged-only'
              className='text-xs font-normal'
            >
              {t('Only users that need attention')}
            </Label>
          </div>
          <Input
            className='h-7 w-40'
            placeholder={t('Search username')}
            aria-label={t('Search username')}
            value={keyword}
            onChange={(e) => setKeyword(e.target.value)}
          />
        </div>
      </div>

      {props.loading ? (
        <div className='space-y-2 p-4'>
          <Skeleton className='h-6 w-full' />
          <Skeleton className='h-6 w-full' />
          <Skeleton className='h-6 w-full' />
        </div>
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{t('User')}</TableHead>
              <TableHead>{t('Daily spend, last 7 days')}</TableHead>
              {sortableHead('today', t('Today so far'), 'text-right')}
              {sortableHead('usual', t('Usual day'), 'text-right')}
              {sortableHead('deviation', t('Above usual max'), 'text-right')}
              {sortableHead('rpm', t('RPM (30 min)'), 'text-right')}
              <TableHead>{t('Main models today')}</TableHead>
              <TableHead>{t('Usual models')}</TableHead>
              {sortableHead('alerts', t('Alerts'), 'text-right')}
            </TableRow>
          </TableHeader>
          <TableBody>
            {rows.map((user) => (
              <UserRow
                key={user.user_id}
                user={user}
                openAlerts={props.openAlertsByUser[String(user.user_id)]}
                onOpen={() => props.onOpenUser(user.user_id)}
              />
            ))}
          </TableBody>
        </Table>
      )}

      {!props.loading && rows.length === 0 && (
        <div className='text-muted-foreground flex flex-col items-center gap-2 px-4 py-8 text-sm'>
          {flaggedOnly
            ? t('No users need attention right now')
            : t('No usage in the last 7 days')}
          {flaggedOnly && (
            <Button
              variant='outline'
              size='sm'
              onClick={() => setFlaggedOnly(false)}
            >
              {t('Show all active users')}
            </Button>
          )}
        </div>
      )}
    </div>
  )
}

interface UserRowProps {
  user: MonitorUserSummary
  openAlerts?: AnomalySeverityCounts
  onOpen: () => void
}

function UserRow(props: UserRowProps) {
  const { t } = useTranslation()
  const user = props.user
  const level = deviationLevel(user)
  const alerts = openWarnAlertTotal(props.openAlerts)
  const infoAlerts = openAlertTotal(props.openAlerts) - alerts
  const activity = user.activity
  const newFamilies = new Set(user.new_families ?? [])
  const highlightRow = level === 'high' || (props.openAlerts?.critical ?? 0) > 0

  return (
    <TableRow
      className={cn('cursor-pointer', highlightRow && 'bg-destructive/5')}
      onClick={props.onOpen}
    >
      <TableCell className='whitespace-nowrap'>
        <button
          type='button'
          className='font-medium hover:underline'
          onClick={(e) => {
            e.stopPropagation()
            props.onOpen()
          }}
        >
          {user.username}
        </button>
        <span className='text-muted-foreground ml-1 text-xs'>
          #{user.user_id}
        </span>
        {!user.baseline_ready && (
          <Badge variant='outline' className='ml-1.5'>
            {t('New or dormant')}
          </Badge>
        )}
      </TableCell>
      <TableCell>
        <MiniBars
          bars={user.last7.map((day, index) => {
            const isToday = index === user.last7.length - 1
            let tone: 'normal' | 'current' | 'alert' = 'normal'
            if (isToday) tone = level === 'high' ? 'alert' : 'current'
            return {
              key: day.date,
              value: day.quota,
              title: `${day.date} ${formatQuota(day.quota)}`,
              tone,
            }
          })}
        />
      </TableCell>
      <TableCell className='text-right tabular-nums'>
        {formatQuota(user.today)}
      </TableCell>
      <TableCell className='text-right tabular-nums'>
        {user.baseline_ready ? (
          <>
            <div>{formatQuota(user.usual_day)}</div>
            <div className='text-muted-foreground text-[11px]'>
              {t('At this time, max {{value}}', {
                value: formatQuota(user.usual_max_so_far),
              })}
            </div>
          </>
        ) : (
          <span className='text-muted-foreground text-xs'>
            {t('Not enough history')}
          </span>
        )}
      </TableCell>
      <TableCell className='text-right'>
        <span
          className={cn(
            'inline-block rounded-full px-2 text-xs leading-5 tabular-nums',
            level !== 'none' && 'font-semibold',
            DEVIATION_CLASSES[level]
          )}
          title={t(
            'Today so far minus the highest usual {{dayType}} at this time',
            { dayType: t(MONITOR_DAY_TYPE_LABEL_KEYS[user.day_type]) }
          )}
        >
          {user.excess_over_max > 0
            ? `+${formatQuota(user.excess_over_max)}`
            : t('Within usual range')}
        </span>
      </TableCell>
      <TableCell className='text-right whitespace-nowrap tabular-nums'>
        {activity && activity.peak_rpm > 0 ? (
          <>
            <div
              className={cn(
                activity.rpm_spike && 'text-destructive font-semibold'
              )}
            >
              {formatRPM(activity.peak_rpm)}
            </div>
            <div className='text-muted-foreground text-[11px]'>
              {activity.baseline_ready
                ? `${t('Usual')} ${formatRPM(activity.baseline_rpm)}`
                : t('Not enough history')}
            </div>
            {activity.distill_like && (
              <Badge variant='warning' className='mt-0.5'>
                {t('Distillation-like')}
              </Badge>
            )}
          </>
        ) : (
          <span className='text-muted-foreground'>—</span>
        )}
      </TableCell>
      <TableCell>
        <div className='flex max-w-44 flex-wrap gap-1'>
          {(user.today_families ?? []).map((f) => (
            <FamilyChip
              key={f.name}
              name={f.name}
              share={f.share}
              highlight={newFamilies.has(f.name)}
            />
          ))}
        </div>
      </TableCell>
      <TableCell>
        <div className='flex max-w-44 flex-wrap gap-1'>
          {(user.usual_families ?? []).map((f) => (
            <FamilyChip key={f.name} name={f.name} share={f.share} />
          ))}
        </div>
      </TableCell>
      <TableCell
        className={cn(
          'text-right font-semibold tabular-nums',
          (props.openAlerts?.critical ?? 0) > 0 && 'text-destructive',
          !(props.openAlerts?.critical ?? 0) && alerts > 0 && 'text-warning',
          alerts === 0 && 'text-muted-foreground font-normal'
        )}
        title={
          infoAlerts > 0
            ? t('{{count}} info alerts not counted', { count: infoAlerts })
            : undefined
        }
      >
        {alerts}
      </TableCell>
    </TableRow>
  )
}
