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
import { useNavigate } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Skeleton } from '@/components/ui/skeleton'
import { getUsageMonitorProfile } from '@/features/dashboard/api'
import {
  MONITOR_DAY_TYPE_LABEL_KEYS,
  USAGE_MONITOR_QUERY_KEY,
  formatRPM,
  formatShare,
  openAlertTotal,
} from '@/features/dashboard/lib/usage-monitor'
import type {
  AnomalySeverityCounts,
  MonitorProfileData,
} from '@/features/dashboard/types'
import { formatQuota, formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

import {
  DailyTrendChart,
  FamilyCompareChart,
  HourChart,
  WeekdayChart,
} from './profile-charts'

interface UserProfileSheetProps {
  userId: number | null
  openAlerts?: AnomalySeverityCounts
  onClose: () => void
}

export function UserProfileSheet(props: UserProfileSheetProps) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const userId = props.userId

  const profileQuery = useQuery({
    queryKey: [...USAGE_MONITOR_QUERY_KEY, 'profile', userId],
    queryFn: () => getUsageMonitorProfile(userId ?? 0),
    select: (res) => (res.success ? res.data : undefined),
    enabled: userId != null,
  })
  const data = profileQuery.data
  const summary = data?.profile.summary
  const alerts = openAlertTotal(props.openAlerts)

  return (
    <Sheet
      open={userId != null}
      onOpenChange={(open) => !open && props.onClose()}
    >
      <SheetContent className='w-full gap-0 sm:max-w-2xl'>
        <SheetHeader className='border-b pr-12'>
          <SheetTitle className='flex flex-wrap items-center gap-2'>
            {summary?.username ?? `#${userId ?? ''}`}
            <span className='text-muted-foreground text-sm font-normal'>
              #{userId}
            </span>
            {alerts > 0 && (
              <Badge
                variant={props.openAlerts?.critical ? 'destructive' : 'warning'}
              >
                {t('{{count}} open alerts', { count: alerts })}
              </Badge>
            )}
            {summary && (
              <Button
                variant='outline'
                size='sm'
                className='ml-auto'
                onClick={() =>
                  void navigate({
                    to: '/usage-logs/$section',
                    params: { section: 'common' },
                    search: { username: summary.username },
                  })
                }
              >
                {t('View usage logs')} →
              </Button>
            )}
          </SheetTitle>
          <SheetDescription>
            {summary
              ? t(
                  'Registered {{date}} · active {{days}} of the last {{total}} days · {{tokens}} keys used',
                  {
                    date: formatTimestampToDate(summary.created_at).slice(
                      0,
                      10
                    ),
                    days: summary.active_days,
                    total: data?.profile.daily.length
                      ? data.profile.daily.length - 1
                      : 28,
                    tokens: data?.profile.tokens?.length ?? 0,
                  }
                )
              : ' '}
          </SheetDescription>
        </SheetHeader>

        <div className='flex-1 space-y-3 overflow-y-auto p-4'>
          {profileQuery.isLoading || !data ? (
            <div className='space-y-3'>
              <Skeleton className='h-16 w-full' />
              <Skeleton className='h-32 w-full' />
              <Skeleton className='h-32 w-full' />
            </div>
          ) : (
            <ProfileBody data={data} />
          )}
        </div>
      </SheetContent>
    </Sheet>
  )
}

function ProfileBody(props: { data: MonitorProfileData }) {
  const { t } = useTranslation()
  const profile = props.data.profile
  const summary = profile.summary
  const last7Total = summary.last7.reduce((sum, d) => sum + d.quota, 0)
  const baselineDays = profile.daily.length - 1
  const baselineTotal = profile.daily
    .slice(0, baselineDays)
    .reduce((sum, d) => sum + d.quota, 0)
  const todayHigh = summary.deviation_level === 'high'
  const activity = summary.activity

  const stats = [
    {
      key: 'today',
      label: t('Today so far'),
      value: formatQuota(summary.today),
      className: todayHigh ? 'text-destructive' : undefined,
    },
    {
      key: 'usual',
      label: t('Usual {{dayType}}, whole day', {
        dayType: t(MONITOR_DAY_TYPE_LABEL_KEYS[summary.day_type]),
      }),
      value: formatQuota(summary.usual_day),
      sub: `${t('At this time, max')} ${formatQuota(summary.usual_max_so_far)}`,
    },
    {
      key: 'rpm',
      label: t('Peak RPM today (30 min)'),
      value: activity ? formatRPM(activity.peak_rpm) : '—',
      sub: activity
        ? `${t('Usual')} ${formatRPM(activity.baseline_rpm)}`
        : undefined,
      className: activity?.rpm_spike ? 'text-destructive' : undefined,
    },
    {
      key: 'last7',
      label: t('Last 7 days total'),
      value: formatQuota(last7Total),
    },
    {
      key: 'avg',
      label: t('Daily average, last {{count}} days', { count: baselineDays }),
      value: formatQuota(baselineDays > 0 ? baselineTotal / baselineDays : 0),
    },
  ]

  return (
    <>
      <div className='grid grid-cols-2 gap-2 sm:grid-cols-5'>
        {stats.map((s) => (
          <div key={s.key} className='rounded-lg border px-3 py-2'>
            <div className='text-muted-foreground truncate text-[11px]'>
              {s.label}
            </div>
            <div
              className={cn(
                'text-base font-semibold tabular-nums',
                s.className
              )}
            >
              {s.value}
            </div>
            {s.sub && (
              <div className='text-muted-foreground text-[11px]'>{s.sub}</div>
            )}
          </div>
        ))}
      </div>

      {activity?.distill_like && (
        <div className='border-warning/40 bg-warning/10 rounded-lg border px-3 py-2 text-xs'>
          {t(
            'Distillation-like requests: {{rpm}} RPM, {{streamless}} non-streaming (usual {{usualStreamless}}), avg input {{prompt}} tokens (usual {{usualPrompt}})',
            {
              rpm: formatRPM(activity.distill_rpm ?? 0),
              streamless: formatShare(activity.distill_streamless ?? 0),
              usualStreamless: formatShare(activity.baseline_streamless),
              prompt: Math.round(activity.distill_avg_prompt ?? 0),
              usualPrompt: Math.round(activity.baseline_avg_prompt),
            }
          )}
        </div>
      )}

      <div className='grid gap-3 sm:grid-cols-2'>
        <WeekdayChart weekdays={profile.weekdays} />
        <HourChart hours={profile.hours} />
      </div>

      <FamilyCompareChart families={profile.families ?? []} baselineDays={14} />
      {(profile.today_models?.length ?? 0) > 0 && (
        <div className='text-muted-foreground -mt-1.5 px-1 text-[11px]'>
          {t('Exact models today')}:{' '}
          {profile.today_models
            ?.map((m) => `${m.name} ${formatQuota(m.quota)}`)
            .join(' · ')}
        </div>
      )}

      <DailyTrendChart
        daily={profile.daily}
        usualWorkday={profile.usual_workday}
        usualWeekend={profile.usual_weekend}
      />

      <TokenTable data={props.data} baselineDays={baselineDays} />
    </>
  )
}

function TokenTable(props: { data: MonitorProfileData; baselineDays: number }) {
  const { t } = useTranslation()
  const tokens = props.data.profile.tokens ?? []
  if (tokens.length === 0) return null
  return (
    <div className='rounded-lg border p-3'>
      <div className='mb-2 text-xs font-semibold'>{t('Keys')}</div>
      <table className='w-full text-xs'>
        <thead>
          <tr className='text-muted-foreground border-b text-left'>
            <th className='py-1 font-normal'>{t('Key')}</th>
            <th className='py-1 font-normal'>{t('Created')}</th>
            <th className='py-1 text-right font-normal'>
              {t('Last {{count}} days', { count: props.baselineDays })}
            </th>
            <th className='py-1 text-right font-normal'>{t('Today')}</th>
          </tr>
        </thead>
        <tbody>
          {tokens.map((token) => {
            const info = props.data.tokens[String(token.token_id)]
            return (
              <tr
                key={token.token_id}
                className={cn(
                  'border-b last:border-0',
                  token.new && 'bg-destructive/5'
                )}
              >
                <td className='py-1.5'>
                  #{token.token_id} {info?.name}
                  {info?.deleted && (
                    <span className='text-muted-foreground'>
                      {' '}
                      · {t('deleted')}
                    </span>
                  )}
                  {token.new && (
                    <Badge variant='destructive' className='ml-1.5'>
                      {t('new')}
                    </Badge>
                  )}
                </td>
                <td
                  className={cn(
                    'py-1.5 tabular-nums',
                    token.new && 'text-destructive'
                  )}
                >
                  {info
                    ? formatTimestampToDate(info.created_time).slice(0, 16)
                    : '-'}
                </td>
                <td className='py-1.5 text-right tabular-nums'>
                  {formatQuota(token.base_quota)}
                </td>
                <td
                  className={cn(
                    'py-1.5 text-right tabular-nums',
                    token.new && 'text-destructive'
                  )}
                >
                  {formatQuota(token.today_quota)}
                </td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}
