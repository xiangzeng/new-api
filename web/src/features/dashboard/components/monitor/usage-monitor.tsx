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
import { RefreshCw } from 'lucide-react'
import { useCallback, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { getUsageMonitorOverview } from '@/features/dashboard/api'
import { USAGE_MONITOR_QUERY_KEY } from '@/features/dashboard/lib/usage-monitor'
import { formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

import { AlertList } from './alert-list'
import { MonitorStatCards } from './monitor-stat-cards'
import { UserProfileSheet } from './user-profile-sheet'
import { UserUsageTable } from './user-usage-table'

/**
 * Admin-only anti-abuse view: open alerts, per-user deviation from their
 * usual habits, and a drill-down profile for each user.
 */
export function UsageMonitor() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [profileUserId, setProfileUserId] = useState<number | null>(null)

  const overviewQuery = useQuery({
    queryKey: [...USAGE_MONITOR_QUERY_KEY, 'overview'],
    queryFn: getUsageMonitorOverview,
    select: (res) => (res.success ? res.data : undefined),
    refetchInterval: 60_000,
    staleTime: 30_000,
  })
  const data = overviewQuery.data

  const handleRefresh = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: USAGE_MONITOR_QUERY_KEY })
  }, [queryClient])

  return (
    <div className='space-y-3 sm:space-y-4'>
      <div className='flex flex-wrap items-center justify-end gap-2'>
        <span className='text-muted-foreground text-xs'>
          {t('Alerts are checked every 10 minutes')}
          {data &&
            ` · ${t('Statistics as of {{time}}', {
              time: formatTimestampToDate(data.overview.generated_at).slice(
                11,
                16
              ),
            })}`}
        </span>
        <Button
          variant='outline'
          size='sm'
          onClick={handleRefresh}
          disabled={overviewQuery.isFetching}
        >
          <RefreshCw
            className={cn(overviewQuery.isFetching && 'animate-spin')}
          />
          {t('Refresh')}
        </Button>
      </div>

      <MonitorStatCards data={data} loading={overviewQuery.isLoading} />

      <AlertList onOpenUser={setProfileUserId} />

      <UserUsageTable
        users={data?.overview.users ?? []}
        openAlertsByUser={data?.open_alerts_by_user ?? {}}
        loading={overviewQuery.isLoading}
        onOpenUser={setProfileUserId}
      />

      <UserProfileSheet
        userId={profileUserId}
        openAlerts={
          profileUserId == null
            ? undefined
            : data?.open_alerts_by_user[String(profileUserId)]
        }
        onClose={() => setProfileUserId(null)}
      />
    </div>
  )
}
