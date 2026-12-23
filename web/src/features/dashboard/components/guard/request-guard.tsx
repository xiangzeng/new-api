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
import { RefreshCw, Settings2, ShieldAlert } from 'lucide-react'
import { useCallback, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  getRequestGuardConfig,
  getRequestGuardOverview,
} from '@/features/dashboard/api'
import {
  REQUEST_GUARD_QUERY_KEY,
  REQUEST_GUARD_TIME_RANGES,
} from '@/features/dashboard/lib/request-guard'
import type { RequestGuardTimeRange } from '@/features/dashboard/types'
import { cn } from '@/lib/utils'

import { GuardConfigPanel } from './guard-config-panel'
import { GuardEventsTable } from './guard-events-table'
import { GuardOverviewPanel } from './guard-overview-panel'

type GuardView = 'posture' | 'config'

/**
 * Admin-only Request Guard tab inside Dashboard (Scheme A: top-to-bottom narrative flow):
 * - One-glance status banner + two defense-line mode cards + 4 plain KPI cards + 4 risk bars
 * - Human review workbench defaulting to flagged high-risk events
 * - Secondary tab housing upstream keys, AI knowledge base, sampling switch, thresholds & policies
 */
export function RequestGuard() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [view, setView] = useState<GuardView>('posture')
  const [range, setRange] = useState<RequestGuardTimeRange>('24h')
  const [focusTarget, setFocusTarget] = useState<'kb' | null>(null)

  const configQuery = useQuery({
    queryKey: [...REQUEST_GUARD_QUERY_KEY, 'config'],
    queryFn: getRequestGuardConfig,
    select: (res) => (res.success ? res.data : undefined),
    staleTime: 30_000,
  })

  const overviewQuery = useQuery({
    queryKey: [...REQUEST_GUARD_QUERY_KEY, 'overview', range],
    queryFn: () => getRequestGuardOverview(range),
    select: (res) => (res.success ? res.data : undefined),
    refetchInterval: 60_000,
    staleTime: 30_000,
  })

  const handleRefresh = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: REQUEST_GUARD_QUERY_KEY })
  }, [queryClient])

  const handleJumpToKB = useCallback(() => {
    setFocusTarget('kb')
    setView('config')
  }, [])

  const handleFocusHandled = useCallback(() => {
    setFocusTarget(null)
  }, [])

  const isFetching = configQuery.isFetching || overviewQuery.isFetching
  const canEdit = Boolean(
    configQuery.data?.can_edit ?? overviewQuery.data?.can_edit
  )
  const currentNode =
    configQuery.data?.node_name ?? overviewQuery.data?.node_name ?? ''
  const samplingEnabled = Boolean(
    configQuery.data?.config?.second_stage_evidence_sampling_enabled
  )

  return (
    <div className='space-y-3 sm:space-y-4'>
      {/* Sub-navigation & global controls */}
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <Tabs value={view} onValueChange={(v) => setView(v as GuardView)}>
          <TabsList>
            <TabsTrigger value='posture' className='gap-1.5 text-xs'>
              <ShieldAlert className='size-3.5' />
              {t('Safety Overview & Review')}
            </TabsTrigger>
            <TabsTrigger value='config' className='gap-1.5 text-xs'>
              <Settings2 className='size-3.5' />
              {t('Rules, Upstream Keys & AI Knowledge')}
            </TabsTrigger>
          </TabsList>
        </Tabs>

        <div className='flex flex-wrap items-center gap-2'>
          {view === 'posture' && (
            <NativeSelect
              size='sm'
              aria-label={t('Time range')}
              value={range}
              onChange={(e) =>
                setRange(e.target.value as RequestGuardTimeRange)
              }
            >
              {REQUEST_GUARD_TIME_RANGES.map((r) => (
                <NativeSelectOption key={r.value} value={r.value}>
                  {t(r.labelKey)}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          )}
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={handleRefresh}
            disabled={isFetching}
          >
            <RefreshCw className={cn(isFetching && 'animate-spin')} />
            {t('Refresh')}
          </Button>
        </div>
      </div>

      {view === 'posture' ? (
        <>
          <GuardOverviewPanel
            overviewData={overviewQuery.data}
            configData={configQuery.data}
            loading={overviewQuery.isLoading}
          />
          <GuardEventsTable
            range={range}
            config={configQuery.data?.config}
            canEdit={canEdit}
            currentNode={currentNode}
            samplingEnabled={samplingEnabled}
            onJumpToKB={handleJumpToKB}
          />
        </>
      ) : (
        <GuardConfigPanel
          configData={configQuery.data}
          loading={configQuery.isLoading}
          focusTarget={focusTarget}
          onFocusHandled={handleFocusHandled}
        />
      )}
    </div>
  )
}
