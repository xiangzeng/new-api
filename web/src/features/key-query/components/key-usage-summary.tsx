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

import { StatusBadge, type StatusBadgeProps } from '@/components/status-badge'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { formatQuota, formatTimestampToDate } from '@/lib/format'

import type { KeyEffectiveStatus, KeyUsage } from '../api'

const STATUS_DISPLAY: Record<
  KeyEffectiveStatus,
  { label: string; variant: StatusBadgeProps['variant'] }
> = {
  enabled: { label: 'Available', variant: 'success' },
  disabled: { label: 'Disabled', variant: 'neutral' },
  expired: { label: 'Expired', variant: 'warning' },
  exhausted: { label: 'Quota used up', variant: 'danger' },
  daily_exhausted: { label: 'Daily limit reached', variant: 'warning' },
}

type KeyUsageSummaryProps = {
  usage: KeyUsage
}

type StatItem = {
  label: string
  value: string
  hint?: string
}

export function KeyUsageSummary(props: KeyUsageSummaryProps) {
  const { t } = useTranslation()
  const usage = props.usage
  const status =
    STATUS_DISPLAY[usage.effective_status] ?? STATUS_DISPLAY.enabled

  const stats: StatItem[] = [
    {
      label: t('Remaining quota'),
      value: usage.unlimited_quota
        ? t('Unlimited')
        : formatQuota(usage.total_available),
    },
    { label: t('Used quota'), value: formatQuota(usage.total_used) },
    {
      label: t('Total quota'),
      value: usage.unlimited_quota
        ? t('Unlimited')
        : formatQuota(usage.total_granted),
    },
    {
      label: t('Validity'),
      value:
        usage.expires_at > 0
          ? formatTimestampToDate(usage.expires_at)
          : t('Never expires'),
    },
  ]
  if (usage.daily_quota_limit > 0) {
    stats.push({
      label: t('Used today'),
      value: `${formatQuota(usage.daily_used_quota)} / ${formatQuota(usage.daily_quota_limit)}`,
      hint: t('Daily limit resets at 00:00 server time'),
    })
  }

  return (
    <Card>
      <CardHeader className='flex flex-row items-center justify-between gap-3'>
        <CardTitle className='text-base'>{t('Key balance')}</CardTitle>
        <StatusBadge
          label={t(status.label)}
          variant={status.variant}
          copyable={false}
        />
      </CardHeader>
      <CardContent>
        <dl className='grid grid-cols-2 gap-4 sm:grid-cols-3'>
          {stats.map((stat) => (
            <div key={stat.label} className='space-y-1'>
              <dt className='text-muted-foreground text-xs'>{stat.label}</dt>
              <dd className='text-lg font-semibold tabular-nums'>
                {stat.value}
              </dd>
              {stat.hint && (
                <dd className='text-muted-foreground text-xs'>{stat.hint}</dd>
              )}
            </div>
          ))}
        </dl>
      </CardContent>
    </Card>
  )
}
