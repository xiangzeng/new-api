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
import { useTranslation } from 'react-i18next'

import type {
  MonitorDailyQuota,
  MonitorFamilyCompare,
  MonitorHourQuota,
  MonitorWeekdayQuota,
} from '@/features/dashboard/types'
import { formatQuota } from '@/lib/format'
import { cn } from '@/lib/utils'

const WEEKDAY_LABEL_KEYS = ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun']

function ChartCard(props: {
  title: string
  legend?: React.ReactNode
  children: React.ReactNode
  className?: string
}) {
  return (
    <div className={cn('rounded-lg border p-3', props.className)}>
      <div className='mb-2 flex items-center gap-2 text-xs'>
        <span className='font-semibold'>{props.title}</span>
        {props.legend && (
          <span className='text-muted-foreground ml-auto'>{props.legend}</span>
        )}
      </div>
      {props.children}
    </div>
  )
}

function LegendSwatch(props: { className: string; label: string }) {
  return (
    <span className='ml-2 inline-flex items-center gap-1'>
      <span
        className={cn('inline-block size-2 rounded-[2px]', props.className)}
      />
      {props.label}
    </span>
  )
}

function barHeight(value: number, max: number): string {
  if (max <= 0 || value <= 0) return '0%'
  return `${Math.max(3, (value / max) * 100)}%`
}

export function WeekdayChart(props: { weekdays: MonitorWeekdayQuota[] }) {
  const { t } = useTranslation()
  const max = Math.max(0, ...props.weekdays.map((d) => d.median))
  return (
    <ChartCard
      title={t('Which days of the week')}
      legend={t('Median of the last 4 weeks')}
    >
      <div className='flex h-20 items-end gap-2 border-b'>
        {props.weekdays.map((day) => (
          <div
            key={day.weekday}
            className='flex h-full flex-1 items-end'
            title={`${t(WEEKDAY_LABEL_KEYS[day.weekday - 1])} ${formatQuota(day.median)} · ${t('max')} ${formatQuota(day.max)}`}
          >
            <div
              className={cn(
                'w-full rounded-t-[2px]',
                day.today ? 'bg-foreground/75' : 'bg-muted-foreground/35'
              )}
              style={{ height: barHeight(day.median, max) }}
            />
          </div>
        ))}
      </div>
      <div className='text-muted-foreground mt-1 flex gap-2 text-[10px]'>
        {props.weekdays.map((day) => (
          <span
            key={day.weekday}
            className={cn(
              'flex-1 text-center',
              day.today && 'text-foreground font-semibold'
            )}
          >
            {t(WEEKDAY_LABEL_KEYS[day.weekday - 1])}
          </span>
        ))}
      </div>
    </ChartCard>
  )
}

export function HourChart(props: { hours: MonitorHourQuota[] }) {
  const { t } = useTranslation()
  const max = Math.max(0, ...props.hours.flatMap((h) => [h.usual, h.today]))
  return (
    <ChartCard
      title={t('Hours of the day')}
      legend={
        <>
          <LegendSwatch className='bg-muted-foreground/35' label={t('Usual')} />
          <LegendSwatch className='bg-destructive' label={t('Today')} />
        </>
      }
    >
      <div className='flex h-20 items-end gap-px border-b'>
        {props.hours.map((hour) => (
          <div
            key={hour.hour}
            className='relative h-full flex-1'
            title={`${hour.hour}:00 · ${t('Usual')} ${formatQuota(hour.usual)} · ${t('Today')} ${formatQuota(hour.today)}`}
          >
            <div
              className='bg-muted-foreground/25 absolute inset-x-0 bottom-0'
              style={{ height: barHeight(hour.usual, max) }}
            />
            <div
              className='bg-destructive absolute inset-x-[25%] bottom-0'
              style={{ height: barHeight(hour.today, max) }}
            />
          </div>
        ))}
      </div>
      <div className='text-muted-foreground mt-1 flex justify-between text-[10px]'>
        <span>0</span>
        <span>6</span>
        <span>12</span>
        <span>18</span>
        <span>23</span>
      </div>
    </ChartCard>
  )
}

export function FamilyCompareChart(props: {
  families: MonitorFamilyCompare[]
  baselineDays: number
}) {
  const { t } = useTranslation()
  return (
    <ChartCard
      title={t('Usual model families')}
      legend={
        <>
          <LegendSwatch
            className='bg-muted-foreground/35'
            label={t('Last {{count}} days', { count: props.baselineDays })}
          />
          <LegendSwatch className='bg-foreground/75' label={t('Today')} />
        </>
      }
    >
      {props.families.length === 0 ? (
        <div className='text-muted-foreground text-xs'>{t('No data')}</div>
      ) : (
        <div className='grid grid-cols-[minmax(0,9rem)_1fr_1fr] items-center gap-x-3 gap-y-1.5 text-xs'>
          {props.families.map((f) => (
            <FamilyRow key={f.family} family={f} />
          ))}
        </div>
      )}
    </ChartCard>
  )
}

function FamilyRow(props: { family: MonitorFamilyCompare }) {
  const { t } = useTranslation()
  const f = props.family
  return (
    <>
      <span
        className={cn('truncate', f.new && 'text-destructive font-medium')}
        title={f.family}
      >
        {f.family}
        {f.new && ` · ${t('new')}`}
      </span>
      <ShareBar share={f.base_share} className='bg-muted-foreground/35' />
      <ShareBar
        share={f.today_share}
        className={f.new ? 'bg-destructive' : 'bg-foreground/75'}
      />
    </>
  )
}

function ShareBar(props: { share: number; className: string }) {
  return (
    <div className='flex items-center gap-1.5'>
      <div className='bg-muted h-2 flex-1 rounded-sm'>
        <div
          className={cn('h-2 rounded-sm', props.className)}
          style={{ width: `${Math.round(props.share * 100)}%` }}
        />
      </div>
      <span className='text-muted-foreground w-8 text-right tabular-nums'>
        {Math.round(props.share * 100)}%
      </span>
    </div>
  )
}

export function DailyTrendChart(props: {
  daily: MonitorDailyQuota[]
  usualWorkday: number
  usualWeekend: number
}) {
  const { t } = useTranslation()
  const width = 500
  const height = 90
  const daily = props.daily
  if (daily.length === 0) return null
  const max = Math.max(
    1,
    props.usualWorkday,
    props.usualWeekend,
    ...daily.map((d) => d.quota)
  )
  const x = (i: number) =>
    daily.length === 1 ? width / 2 : (i / (daily.length - 1)) * width
  const y = (v: number) => height - 4 - (v / max) * (height - 12)
  const points = daily.map((d, i) => `${x(i)},${y(d.quota)}`)
  const last = daily.length - 1
  const todayAbove =
    daily[last].quota > props.usualWorkday &&
    daily[last].quota > props.usualWeekend

  return (
    <ChartCard
      title={t('Daily spend, last {{count}} days', { count: daily.length - 1 })}
      legend={t('Dashed line = usual weekday')}
    >
      <svg
        viewBox={`0 0 ${width} ${height}`}
        className='h-auto w-full'
        role='img'
        aria-label={t('Daily spend trend')}
      >
        <line
          x1='0'
          x2={width}
          y1={y(props.usualWorkday)}
          y2={y(props.usualWorkday)}
          className='stroke-muted-foreground/60'
          strokeDasharray='4 4'
        />
        <polyline
          points={points.slice(0, last + 1).join(' ')}
          fill='none'
          className='stroke-muted-foreground'
          strokeWidth='1.5'
          vectorEffect='non-scaling-stroke'
        />
        {last > 0 && (
          <line
            x1={x(last - 1)}
            y1={y(daily[last - 1].quota)}
            x2={x(last)}
            y2={y(daily[last].quota)}
            className={todayAbove ? 'stroke-destructive' : 'stroke-foreground'}
            strokeWidth='2'
            vectorEffect='non-scaling-stroke'
          />
        )}
        {daily.map((d, i) => (
          <circle
            key={d.date}
            cx={x(i)}
            cy={y(d.quota)}
            r={i === last ? 3 : 1.5}
            className={
              i === last && todayAbove
                ? 'fill-destructive'
                : 'fill-muted-foreground'
            }
          >
            <title>{`${d.date} ${formatQuota(d.quota)}`}</title>
          </circle>
        ))}
      </svg>
      <div className='text-muted-foreground mt-1 flex justify-between text-[10px]'>
        <span>{daily[0].date.slice(5)}</span>
        <span>{daily[Math.floor(last / 2)].date.slice(5)}</span>
        <span>{t('Today')}</span>
      </div>
    </ChartCard>
  )
}
