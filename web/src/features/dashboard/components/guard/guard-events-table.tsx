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
import {
  keepPreviousData,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import {
  Ban,
  BookOpen,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Copy,
  Download,
  Eye,
  MoreHorizontal,
  ShieldCheck,
  ShieldOff,
  SlidersHorizontal,
} from 'lucide-react'
import { useDeferredValue, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { IconBadge } from '@/components/ui/icon-badge'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Skeleton } from '@/components/ui/skeleton'
import {
  exportRequestGuardEvidence,
  getRequestGuardEventEvidence,
  getRequestGuardEvents,
  quickActionRequestGuard,
} from '@/features/dashboard/api'
import {
  REQUEST_GUARD_DIMENSIONS,
  REQUEST_GUARD_QUERY_KEY,
  REQUEST_GUARD_RISK_TAG_OPTIONS,
  buildPlainVerdictReason,
  formatPlainRequestShape,
  formatScore,
  getDimensionThreshold,
  riskTagLabelKey,
  scoreToneClass,
} from '@/features/dashboard/lib/request-guard'
import type {
  RequestGuardConfig,
  RequestGuardDecisionFilter,
  RequestGuardDimensionKey,
  RequestGuardEventItem,
  RequestGuardQuickActionPayload,
  RequestGuardTimeRange,
} from '@/features/dashboard/types'
import { formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

const PAGE_SIZE = 15

const MIN_SCORE_OPTIONS = [
  { value: '', labelKey: 'Any score' },
  { value: '0.4', labelKey: '≥ 0.40' },
  { value: '0.6', labelKey: '≥ 0.60' },
  { value: '0.7', labelKey: '≥ 0.70' },
  { value: '0.8', labelKey: '≥ 0.80' },
  { value: '0.85', labelKey: '≥ 0.85' },
  { value: '0.9', labelKey: '≥ 0.90' },
] as const

const QUICK_DECISION_TABS: {
  value: RequestGuardDecisionFilter
  labelKey: string
}[] = [
  { value: 'flagged', labelKey: 'Focus (Blocked / AI High-Risk)' },
  { value: 'risk_level_block', labelKey: 'Jev risk_level=block' },
  { value: 'empty_502', labelKey: 'Empty 502 protection' },
  { value: 'blocked', labelKey: 'Blocked Only' },
  { value: '', labelKey: 'All Suspicious Records' },
]

interface GuardEventsTableProps {
  range: RequestGuardTimeRange
  config?: RequestGuardConfig
  canEdit: boolean
  currentNode?: string
  samplingEnabled?: boolean
  onJumpToKB?: () => void
}

function shortTime(ts: number): string {
  return formatTimestampToDate(ts).slice(5, 19)
}

function DimensionScoreBars({
  event,
  config,
  compact = false,
}: {
  event: RequestGuardEventItem
  config?: RequestGuardConfig
  compact?: boolean
}) {
  const { t } = useTranslation()
  const ss = event.second_stage
  if (!ss) {
    return (
      <span className='text-muted-foreground text-xs'>
        {t('Not sent for AI review')}
      </span>
    )
  }

  return (
    <div className={cn('grid gap-1.5', compact ? 'grid-cols-2' : 'grid-cols-1')}>
      {REQUEST_GUARD_DIMENSIONS.map((dim) => {
        const score = ss.scores?.[dim.key] ?? 0
        const threshold = getDimensionThreshold(config, dim.key)
        const pct = Math.max(0, Math.min(100, Math.round(score * 100)))
        const thresholdPct =
          threshold > 0 ? Math.min(100, Math.round(threshold * 100)) : 0
        const hit = threshold > 0 && score >= threshold

        return (
          <div key={dim.key} className='space-y-0.5'>
            <div className='flex items-center justify-between gap-1 text-[11px]'>
              <span className='text-muted-foreground truncate'>
                {t(compact ? dim.shortLabelKey : dim.labelKey)}
              </span>
              <span
                className={cn(
                  'font-mono tabular-nums',
                  hit && 'text-destructive font-semibold'
                )}
              >
                {formatScore(score)}
                {!compact && threshold > 0 && (
                  <span className='text-muted-foreground font-normal'>
                    /{formatScore(threshold)}
                  </span>
                )}
              </span>
            </div>
            <div className='bg-muted relative h-1.5 w-full overflow-hidden rounded-full'>
              <div
                className={cn(
                  'h-full rounded-full transition-all',
                  scoreToneClass(score, threshold)
                )}
                style={{ width: `${pct}%` }}
              />
              {thresholdPct > 0 && (
                <div
                  className='bg-foreground/60 absolute inset-y-0 w-px'
                  style={{ left: `${thresholdPct}%` }}
                />
              )}
            </div>
          </div>
        )
      })}
    </div>
  )
}

export function GuardEventsTable({
  range,
  config,
  canEdit,
  currentNode = '',
  samplingEnabled = false,
  onJumpToKB,
}: GuardEventsTableProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()

  const [decision, setDecision] = useState<RequestGuardDecisionFilter>('flagged')
  const [riskTag, setRiskTag] = useState('')
  const [scoreDim, setScoreDim] = useState<RequestGuardDimensionKey | ''>('')
  const [minScoreStr, setMinScoreStr] = useState('')
  const [showMoreFilters, setShowMoreFilters] = useState(false)
  const [userInput, setUserInput] = useState('')
  const [tokenIdInput, setTokenIdInput] = useState('')
  const [groupInput, setGroupInput] = useState('')
  const [page, setPage] = useState(1)
  const [selectedEvent, setSelectedEvent] =
    useState<RequestGuardEventItem | null>(null)
  const [exporting, setExporting] = useState(false)

  const deferredUser = useDeferredValue(userInput.trim())
  const deferredToken = useDeferredValue(tokenIdInput.trim())
  const deferredGroup = useDeferredValue(groupInput.trim())

  const parsedUserId = /^\d+$/.test(deferredUser)
    ? Number.parseInt(deferredUser, 10)
    : undefined
  const parsedUsername =
    deferredUser && !parsedUserId ? deferredUser : undefined
  const parsedTokenId = /^\d+$/.test(deferredToken)
    ? Number.parseInt(deferredToken, 10)
    : undefined
  const parsedMinScore = minScoreStr ? Number.parseFloat(minScoreStr) : 0

  const query = {
    range,
    decision,
    risk_tag: riskTag,
    score_dim: scoreDim,
    min_score: parsedMinScore > 0 ? parsedMinScore : undefined,
    user_id: parsedUserId,
    username: parsedUsername,
    token_id: parsedTokenId,
    group: deferredGroup || undefined,
    p: page,
    page_size: PAGE_SIZE,
  }

  const eventsQuery = useQuery({
    queryKey: [...REQUEST_GUARD_QUERY_KEY, 'events', query],
    queryFn: () => getRequestGuardEvents(query),
    select: (res) => (res.success ? res.data : undefined),
    placeholderData: keepPreviousData,
    refetchInterval: 60_000,
  })

  const selectedRequestId = selectedEvent?.request_id ?? ''
  const evidenceQuery = useQuery({
    queryKey: [...REQUEST_GUARD_QUERY_KEY, 'evidence', selectedRequestId],
    queryFn: () => getRequestGuardEventEvidence(selectedRequestId),
    select: (res) => (res.success ? res.data : undefined),
    enabled: Boolean(selectedRequestId),
    staleTime: 30_000,
  })

  const quickActionMutation = useMutation({
    mutationFn: (payload: RequestGuardQuickActionPayload) =>
      quickActionRequestGuard(payload),
    onSuccess: (res, variables) => {
      if (!res.success) return
      if (res.data?.already_exists) {
        toast.info(t('Already in the list'))
      } else if (variables.action === 'add_exempt') {
        toast.success(
          t('Added to Exempt list: #{{value}}', { value: variables.value })
        )
      } else if (variables.action === 'add_blacklist') {
        toast.success(
          t('Added to Blacklist: {{value}}', { value: variables.value })
        )
      } else {
        toast.success(
          t('Added to Strict Watch: {{value}}', { value: variables.value })
        )
      }
      void queryClient.invalidateQueries({ queryKey: REQUEST_GUARD_QUERY_KEY })
    },
  })

  const items = eventsQuery.data?.items ?? []
  const total = eventsQuery.data?.total ?? 0
  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE))

  const resetPage = () => setPage(1)

  const triggerQuickAction = (payload: RequestGuardQuickActionPayload) => {
    quickActionMutation.mutate(payload)
  }

  const renderEventStatusBadge = (ev: RequestGuardEventItem) => {
    if (ev.decision === 'blocked') {
      return <Badge variant='destructive'>{t('Blocked')}</Badge>
    }
    if (ev.decision === 'rate_limited') {
      return <Badge variant='destructive'>{t('Rate limited')}</Badge>
    }
    if (ev.second_stage?.decision === 'detour') {
      return <Badge variant='warning'>{t('Tagged for routing')}</Badge>
    }
    if (ev.second_stage?.decision === 'shadow_flag') {
      return <Badge variant='warning'>{t('AI High-Risk (Unblocked)')}</Badge>
    }
    return <Badge variant='secondary'>{t('Suspicious (Allowed)')}</Badge>
  }

  const evidenceNodeMismatch = Boolean(
    selectedEvent &&
      selectedEvent.node_name &&
      currentNode &&
      selectedEvent.node_name !== currentNode
  )

  const handleExportEvidence = async () => {
    if (exporting) return
    setExporting(true)
    try {
      const { blob, filename, warnings, total } =
        await exportRequestGuardEvidence({
          range,
          include_peers: true,
          limit: 500,
        })
      const url = URL.createObjectURL(blob)
      const anchor = document.createElement('a')
      anchor.href = url
      anchor.download = filename
      document.body.appendChild(anchor)
      anchor.click()
      anchor.remove()
      URL.revokeObjectURL(url)
      if (warnings) {
        toast.warning(
          t('Exported {{count}} samples with warnings: {{warnings}}', {
            count: total ?? 0,
            warnings,
          })
        )
      } else {
        toast.success(
          t('Exported {{count}} deduplicated review samples (JSONL)', {
            count: total ?? 0,
          })
        )
      }
    } catch {
      toast.error(t('Failed to export review samples'))
    } finally {
      setExporting(false)
    }
  }

  let decisionModeLabel = t('All suspicious')
  if (decision === 'flagged') {
    decisionModeLabel = t('Default: Focus view')
  } else if (decision === 'blocked') {
    decisionModeLabel = t('Blocked only')
  } else if (decision === 'risk_level_block') {
    decisionModeLabel = t('Jev risk_level=block')
  } else if (decision === 'empty_502') {
    decisionModeLabel = t('Empty 502 protection')
  }

  const evidenceBadgeLabel = samplingEnabled
    ? t('Admins visible · auto-expires')
    : t('Sampling disabled')

  let evidenceEmptyMessage = t(
    'Short-term sampling is off by default. To check for false alarms, enable it temporarily under "Rules, Upstream Keys & AI Knowledge".'
  )
  if (evidenceQuery.data?.peer_error) {
    evidenceEmptyMessage = t(
      'Peer node lookup failed ({{error}}). Sample may still exist on "{{node}}".',
      {
        error: evidenceQuery.data.peer_error,
        node:
          evidenceQuery.data.resolved_node ||
          selectedEvent?.node_name ||
          'peer',
      }
    )
  } else if (evidenceNodeMismatch && selectedEvent) {
    evidenceEmptyMessage = t(
      'This request was handled by node "{{node}}". No sample returned — configure Peer Nodes ("hk" / "us") under "Rules, Upstream Keys & AI Knowledge" to fetch samples across nodes.',
      { node: selectedEvent.node_name }
    )
  } else if (samplingEnabled) {
    evidenceEmptyMessage = t(
      'No sample found for this record (either expired or only low-risk requests were not captured).'
    )
  }

  return (
    <div className='overflow-hidden rounded-lg border'>
      {/* Header, purpose callout & filters */}
      <div className='space-y-2.5 border-b px-3 py-3 sm:px-4'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <div className='flex items-center gap-2'>
            <IconBadge tone='info' size='sm'>
              <SlidersHorizontal />
            </IconBadge>
            <span className='text-sm font-semibold'>
              {t('Manual Review of Flagged Records')}
            </span>
            <Badge variant='secondary' className='tabular-nums'>
              {total}
            </Badge>
          </div>
          <div className='flex flex-wrap items-center gap-2'>
            <Button
              type='button'
              size='sm'
              variant='outline'
              className='h-7 gap-1.5 text-xs'
              disabled={exporting}
              onClick={() => void handleExportEvidence()}
            >
              <Download className='size-3.5' />
              {exporting
                ? t('Exporting...')
                : t('Export Review Samples (JSONL)')}
            </Button>
            <Badge variant='outline' className='text-[11px]'>
              {decisionModeLabel}
            </Badge>
          </div>
        </div>

        {/* Purpose hint for non-technical admins */}
        <div className='bg-muted/40 text-muted-foreground rounded-md border border-dashed px-3 py-2 text-xs leading-relaxed'>
          <strong className='text-foreground'>
            {t('What is this list for?')}
          </strong>{' '}
          {t(
            'Use it to spot-check requests that were blocked or flagged high-risk by AI (chat content is not stored permanently). If it is a false alarm, click "Exempt". If it is clearly abusive, click "Blacklist".'
          )}
        </div>

        {/* Segmented quick view + simple filters */}
        <div className='flex flex-wrap items-center gap-2'>
          <div className='bg-muted inline-flex flex-wrap items-center gap-0.5 rounded-md border p-0.5'>
            {QUICK_DECISION_TABS.map((tab) => {
              const active = decision === tab.value
              return (
                <button
                  key={tab.value || 'all'}
                  type='button'
                  className={cn(
                    'rounded px-2.5 py-1 text-xs transition-colors',
                    active
                      ? 'bg-background text-foreground font-semibold shadow-xs'
                      : 'text-muted-foreground hover:text-foreground'
                  )}
                  onClick={() => {
                    setDecision(tab.value)
                    resetPage()
                  }}
                >
                  {t(tab.labelKey)}
                </button>
              )
            })}
          </div>

          <NativeSelect
            size='sm'
            aria-label={t('Risk type')}
            value={scoreDim}
            onChange={(e) => {
              setScoreDim(e.target.value as RequestGuardDimensionKey | '')
              resetPage()
            }}
          >
            <NativeSelectOption value=''>
              {t('All risk types')}
            </NativeSelectOption>
            {REQUEST_GUARD_DIMENSIONS.map((d) => (
              <NativeSelectOption key={d.key} value={d.key}>
                {t(d.shortLabelKey)}
              </NativeSelectOption>
            ))}
          </NativeSelect>

          <Input
            className='h-7 w-36 text-xs'
            placeholder={t('Username / User ID')}
            value={userInput}
            onChange={(e) => {
              setUserInput(e.target.value)
              resetPage()
            }}
          />
          <Input
            className='h-7 w-24 text-xs'
            placeholder={t('Token ID')}
            value={tokenIdInput}
            onChange={(e) => {
              setTokenIdInput(e.target.value)
              resetPage()
            }}
          />
          <Input
            className='h-7 w-24 text-xs'
            placeholder={t('Group')}
            value={groupInput}
            onChange={(e) => {
              setGroupInput(e.target.value)
              resetPage()
            }}
          />
          <Button
            type='button'
            variant='ghost'
            size='sm'
            className='h-7 gap-1 px-2 text-xs'
            onClick={() => setShowMoreFilters((v) => !v)}
          >
            {t('More filters')}
            <ChevronDown
              className={cn(
                'size-3.5 transition-transform',
                showMoreFilters && 'rotate-180'
              )}
            />
          </Button>
        </div>

        {showMoreFilters && (
          <div className='flex flex-wrap items-center gap-2 border-t pt-2'>
            <NativeSelect
              size='sm'
              aria-label={t('Risk tag')}
              value={riskTag}
              onChange={(e) => {
                setRiskTag(e.target.value)
                resetPage()
              }}
            >
              {REQUEST_GUARD_RISK_TAG_OPTIONS.map((opt) => (
                <NativeSelectOption key={opt.value} value={opt.value}>
                  {t(opt.labelKey)}
                </NativeSelectOption>
              ))}
            </NativeSelect>

            <NativeSelect
              size='sm'
              aria-label={t('Min score')}
              value={minScoreStr}
              onChange={(e) => {
                setMinScoreStr(e.target.value)
                resetPage()
              }}
            >
              {MIN_SCORE_OPTIONS.map((opt) => (
                <NativeSelectOption key={opt.value} value={opt.value}>
                  {t(opt.labelKey)}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </div>
        )}
      </div>

      {/* Events list */}
      {eventsQuery.isLoading && (
        <div className='divide-y'>
          {['s1', 's2', 's3', 's4', 's5'].map((key) => (
            <div key={key} className='px-4 py-3'>
              <Skeleton className='h-14 w-full' />
            </div>
          ))}
        </div>
      )}
      {!eventsQuery.isLoading && items.length === 0 && (
        <div className='text-muted-foreground px-4 py-12 text-center text-sm'>
          {t('No matching records in the selected window')}
        </div>
      )}
      {!eventsQuery.isLoading && items.length > 0 && (
        <div className='divide-y'>
          {items.map((ev) => (
            <div
              key={ev.id}
              className='hover:bg-muted/30 flex flex-col gap-2.5 px-3 py-3 transition-colors sm:px-4 lg:flex-row lg:items-center'
            >
              {/* Plain-language summary */}
              <div className='min-w-0 flex-1 space-y-1'>
                <div className='flex flex-wrap items-center gap-1.5 text-xs'>
                  {renderEventStatusBadge(ev)}
                  <span className='text-muted-foreground font-mono tabular-nums'>
                    {shortTime(ev.created_at)}
                  </span>
                  <span className='font-semibold'>
                    {ev.username || `#${ev.user_id}`}
                  </span>
                  <span className='text-muted-foreground text-[11px]'>
                    {ev.token_id > 0
                      ? t('Token #{{id}}', { id: ev.token_id })
                      : ''}
                    {ev.group ? ` · ${ev.group}` : ''}
                    {ev.model ? ` · ${ev.model}` : ''}
                  </span>
                </div>

                <div className='text-xs'>
                  <span className='font-medium'>{t('Reason:')} </span>
                  <span className='text-muted-foreground'>
                    {buildPlainVerdictReason(ev, config, t)}
                  </span>
                </div>

                <div className='text-muted-foreground text-[11px]'>
                  <span>{t('Request shape:')} </span>
                  {formatPlainRequestShape(ev.shape, t)}
                </div>
              </div>

              {/* Compact 4-dim score bars */}
              <div className='w-full shrink-0 lg:w-56'>
                <DimensionScoreBars event={ev} config={config} compact />
              </div>

              {/* Plain-language actions */}
              <div className='flex shrink-0 flex-wrap items-center gap-1.5'>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  className='h-7 px-2.5 text-xs'
                  onClick={() => setSelectedEvent(ev)}
                >
                  <Eye className='size-3.5' />
                  {canEdit && samplingEnabled
                    ? t('Details / Sample')
                    : t('Details')}
                </Button>

                {canEdit && ev.user_id > 0 && (
                  <>
                    <Button
                      type='button'
                      variant='outline'
                      size='sm'
                      className='h-7 px-2.5 text-xs'
                      disabled={quickActionMutation.isPending}
                      onClick={() =>
                        triggerQuickAction({
                          action: 'add_exempt',
                          target_type: 'user',
                          value: String(ev.user_id),
                          remove_conflict: true,
                        })
                      }
                    >
                      {t('Exempt')}
                    </Button>
                    <Button
                      type='button'
                      variant='destructive'
                      size='sm'
                      className='h-7 px-2.5 text-xs'
                      disabled={quickActionMutation.isPending}
                      onClick={() =>
                        triggerQuickAction({
                          action: 'add_blacklist',
                          target_type: 'user',
                          value: String(ev.user_id),
                          remove_conflict: true,
                        })
                      }
                    >
                      {t('Blacklist')}
                    </Button>
                  </>
                )}

                {canEdit && (
                  <DropdownMenu>
                    <DropdownMenuTrigger
                      render={
                        <Button
                          type='button'
                          variant='ghost'
                          size='icon'
                          className='size-7'
                          disabled={quickActionMutation.isPending}
                          aria-label={t('More actions')}
                        />
                      }
                    >
                      <MoreHorizontal className='size-4' />
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align='end' className='w-56'>
                      <DropdownMenuGroup>
                        <DropdownMenuLabel>{t('Exempt')}</DropdownMenuLabel>
                        {ev.token_id > 0 && (
                          <DropdownMenuItem
                            onClick={() =>
                              triggerQuickAction({
                                action: 'add_exempt',
                                target_type: 'token',
                                value: String(ev.token_id),
                                remove_conflict: true,
                              })
                            }
                          >
                            <ShieldCheck className='size-3.5 text-emerald-500' />
                            {t('Exempt Token #{{id}}', { id: ev.token_id })}
                          </DropdownMenuItem>
                        )}
                      </DropdownMenuGroup>

                      <DropdownMenuSeparator />

                      <DropdownMenuGroup>
                        <DropdownMenuLabel>{t('Blacklist')}</DropdownMenuLabel>
                        {ev.token_id > 0 && (
                          <DropdownMenuItem
                            onClick={() =>
                              triggerQuickAction({
                                action: 'add_blacklist',
                                target_type: 'token',
                                value: String(ev.token_id),
                                remove_conflict: true,
                              })
                            }
                          >
                            <Ban className='text-destructive size-3.5' />
                            {t('Blacklist Token #{{id}}', { id: ev.token_id })}
                          </DropdownMenuItem>
                        )}
                        {ev.content_hash && (
                          <DropdownMenuItem
                            onClick={() =>
                              triggerQuickAction({
                                action: 'add_blacklist',
                                target_type: 'content_hash',
                                value: ev.content_hash ?? '',
                              })
                            }
                          >
                            <Ban className='text-destructive size-3.5' />
                            {t('Blacklist Hash {{hash}}', {
                              hash: ev.content_hash.slice(0, 12),
                            })}
                          </DropdownMenuItem>
                        )}
                      </DropdownMenuGroup>

                      <DropdownMenuSeparator />

                      <DropdownMenuGroup>
                        <DropdownMenuLabel>
                          {t('Strict Watch')}
                        </DropdownMenuLabel>
                        {ev.user_id > 0 && (
                          <DropdownMenuItem
                            onClick={() =>
                              triggerQuickAction({
                                action: 'add_fail_closed',
                                target_type: 'user',
                                value: String(ev.user_id),
                              })
                            }
                          >
                            <ShieldOff className='size-3.5 text-amber-500' />
                            {t('Strict Watch User #{{id}}', { id: ev.user_id })}
                          </DropdownMenuItem>
                        )}
                        {ev.token_id > 0 && (
                          <DropdownMenuItem
                            onClick={() =>
                              triggerQuickAction({
                                action: 'add_fail_closed',
                                target_type: 'token',
                                value: String(ev.token_id),
                              })
                            }
                          >
                            <ShieldOff className='size-3.5 text-amber-500' />
                            {t('Strict Watch Token #{{id}}', {
                              id: ev.token_id,
                            })}
                          </DropdownMenuItem>
                        )}
                        {ev.group && (
                          <DropdownMenuItem
                            onClick={() =>
                              triggerQuickAction({
                                action: 'add_fail_closed',
                                target_type: 'group',
                                value: ev.group,
                              })
                            }
                          >
                            <ShieldOff className='size-3.5 text-amber-500' />
                            {t('Strict Watch Group {{group}}', {
                              group: ev.group,
                            })}
                          </DropdownMenuItem>
                        )}
                      </DropdownMenuGroup>
                    </DropdownMenuContent>
                  </DropdownMenu>
                )}
              </div>
            </div>
          ))}
        </div>
      )}

      {/* Pagination */}
      {total > PAGE_SIZE && (
        <div className='flex items-center justify-between border-t px-3 py-2 text-xs sm:px-4'>
          <span className='text-muted-foreground tabular-nums'>
            {t('Page {{page}} of {{totalPages}} · {{total}} records', {
              page,
              totalPages,
              total,
            })}
          </span>
          <div className='flex items-center gap-1'>
            <Button
              type='button'
              variant='outline'
              size='sm'
              className='h-7 px-2'
              disabled={page <= 1}
              onClick={() => setPage((p) => Math.max(1, p - 1))}
            >
              <ChevronLeft className='size-3.5' />
            </Button>
            <Button
              type='button'
              variant='outline'
              size='sm'
              className='h-7 px-2'
              disabled={page >= totalPages}
              onClick={() => setPage((p) => Math.min(totalPages, p + 1))}
            >
              <ChevronRight className='size-3.5' />
            </Button>
          </div>
        </div>
      )}

      {/* Review & Evidence Detail Drawer */}
      <Sheet
        open={selectedEvent != null}
        onOpenChange={(open) => !open && setSelectedEvent(null)}
      >
        <SheetContent className='w-full gap-0 overflow-y-auto sm:max-w-xl'>
          {selectedEvent && (
            <>
              <SheetHeader className='border-b pr-12'>
                <SheetTitle className='flex flex-wrap items-center gap-2 text-base'>
                  {renderEventStatusBadge(selectedEvent)}
                  <span>
                    {selectedEvent.username || `#${selectedEvent.user_id}`}
                  </span>
                </SheetTitle>
                <SheetDescription>
                  {formatTimestampToDate(selectedEvent.created_at)}
                  {selectedEvent.token_id > 0
                    ? ` · ${t('Token #{{id}}', { id: selectedEvent.token_id })}`
                    : ''}
                  {selectedEvent.group ? ` · ${selectedEvent.group}` : ''}
                  {selectedEvent.model ? ` · ${selectedEvent.model}` : ''}
                </SheetDescription>
              </SheetHeader>

              <div className='space-y-3.5 p-4 text-xs'>
                {/* Plain-language verdict */}
                <div className='bg-muted/30 space-y-1.5 rounded-md border p-3'>
                  <div className='font-semibold'>{t('Plain Summary')}</div>
                  <div className='text-[13px]'>
                    {buildPlainVerdictReason(selectedEvent, config, t)}
                  </div>
                  <div className='text-muted-foreground'>
                    {t('Request shape:')}{' '}
                    {formatPlainRequestShape(selectedEvent.shape, t)}
                  </div>
                </div>

                {/* Short-term evidence sample (All admins visible, Redis + daily archive TTL) */}
                <div className='space-y-2 rounded-md border p-3'>
                  <div className='flex flex-wrap items-center justify-between gap-2'>
                    <span className='font-semibold'>
                      {t('Short-Term Sample Excerpt')}
                    </span>
                    <div className='flex items-center gap-1.5'>
                      {evidenceQuery.data?.available &&
                        evidenceQuery.data.sample && (
                          <Button
                            type='button'
                            size='sm'
                            variant='ghost'
                            className='h-6 gap-1 px-2 text-[11px]'
                            onClick={() => {
                              const sample = evidenceQuery.data?.sample
                              if (!sample) return
                              const text = [
                                sample.system_excerpt
                                  ? `System:\n${sample.system_excerpt}`
                                  : '',
                                sample.user_excerpt
                                  ? `User:\n${sample.user_excerpt}`
                                  : '',
                              ]
                                .filter(Boolean)
                                .join('\n\n')
                              void navigator.clipboard
                                ?.writeText(text)
                                .then(() => toast.success(t('Copied excerpt')))
                            }}
                          >
                            <Copy className='size-3' />
                            {t('Copy')}
                          </Button>
                        )}
                      <Badge variant='outline' className='text-[10px]'>
                        {evidenceBadgeLabel}
                      </Badge>
                    </div>
                  </div>

                  {evidenceQuery.isLoading && (
                    <Skeleton className='h-20 w-full' />
                  )}

                  {!evidenceQuery.isLoading &&
                    evidenceQuery.data?.available &&
                    evidenceQuery.data.sample && (
                      <div className='space-y-2'>
                        <div className='flex flex-wrap items-center gap-1.5 text-[11px]'>
                          {evidenceQuery.data.from_peer && (
                            <Badge variant='secondary' className='text-[10px]'>
                              {t('Fetched from peer: {{node}}', {
                                node:
                                  evidenceQuery.data.resolved_node ||
                                  evidenceQuery.data.sample.node_name ||
                                  'peer',
                              })}
                            </Badge>
                          )}
                          {(evidenceQuery.data.sample.hit_count ?? 1) > 1 && (
                            <Badge variant='outline' className='text-[10px]'>
                              {t('Deduplicated hits: {{count}}', {
                                count: evidenceQuery.data.sample.hit_count,
                              })}
                            </Badge>
                          )}
                          {evidenceQuery.data.sample.redacted && (
                            <Badge variant='outline' className='text-[10px]'>
                              {t('Redacted')}
                            </Badge>
                          )}
                          {(
                            evidenceQuery.data.sample.capture_reasons ??
                            (evidenceQuery.data.sample.capture_reason
                              ? [evidenceQuery.data.sample.capture_reason]
                              : [])
                          ).map((reason) => (
                            <Badge
                              key={reason}
                              variant='outline'
                              className='font-mono text-[10px]'
                            >
                              {reason}
                            </Badge>
                          ))}
                        </div>
                        {evidenceQuery.data.sample.system_excerpt && (
                          <div className='space-y-1'>
                            <div className='text-muted-foreground flex items-center justify-between text-[11px]'>
                              <span className='font-medium'>System</span>
                              <span className='tabular-nums'>
                                {t('{{count}} chars', {
                                  count:
                                    evidenceQuery.data.sample.system_excerpt
                                      .length,
                                })}
                              </span>
                            </div>
                            <pre className='bg-muted/40 max-h-48 overflow-auto rounded border border-dashed p-2.5 font-mono text-[11px] whitespace-pre-wrap break-words'>
                              {evidenceQuery.data.sample.system_excerpt}
                            </pre>
                          </div>
                        )}
                        {evidenceQuery.data.sample.user_excerpt && (
                          <div className='space-y-1'>
                            <div className='text-muted-foreground flex items-center justify-between text-[11px]'>
                              <span className='font-medium'>User</span>
                              <span className='tabular-nums'>
                                {t('{{count}} chars', {
                                  count:
                                    evidenceQuery.data.sample.user_excerpt
                                      .length,
                                })}
                              </span>
                            </div>
                            <pre className='bg-muted/40 max-h-72 overflow-auto rounded border border-dashed p-2.5 font-mono text-[11px] whitespace-pre-wrap break-words'>
                              {evidenceQuery.data.sample.user_excerpt}
                            </pre>
                          </div>
                        )}
                        <div className='text-muted-foreground text-[11px]'>
                          {t('Auto-deletes at {{time}} (Redis + local archive)', {
                            time: formatTimestampToDate(
                              evidenceQuery.data.sample.expires_at
                            ),
                          })}
                        </div>
                      </div>
                    )}

                  {!evidenceQuery.isLoading &&
                    !evidenceQuery.data?.available && (
                      <p className='text-muted-foreground leading-relaxed'>
                        {evidenceEmptyMessage}
                      </p>
                    )}
                </div>

                {/* Quick actions & KB tuning */}
                {canEdit && (
                  <div className='space-y-2 rounded-md border p-3'>
                    <div className='font-semibold'>
                      {t('Quick Actions & AI Tuning')}
                    </div>
                    <div className='flex flex-wrap gap-1.5'>
                      {selectedEvent.user_id > 0 && (
                        <>
                          <Button
                            type='button'
                            size='sm'
                            variant='outline'
                            className='h-7 text-xs'
                            disabled={quickActionMutation.isPending}
                            onClick={() =>
                              triggerQuickAction({
                                action: 'add_exempt',
                                target_type: 'user',
                                value: String(selectedEvent.user_id),
                                remove_conflict: true,
                              })
                            }
                          >
                            {t('False alarm → Exempt')}
                          </Button>
                          <Button
                            type='button'
                            size='sm'
                            variant='destructive'
                            className='h-7 text-xs'
                            disabled={quickActionMutation.isPending}
                            onClick={() =>
                              triggerQuickAction({
                                action: 'add_blacklist',
                                target_type: 'user',
                                value: String(selectedEvent.user_id),
                                remove_conflict: true,
                              })
                            }
                          >
                            {t('Confirmed abuse → Blacklist')}
                          </Button>
                          <Button
                            type='button'
                            size='sm'
                            variant='secondary'
                            className='h-7 text-xs'
                            disabled={quickActionMutation.isPending}
                            onClick={() =>
                              triggerQuickAction({
                                action: 'add_fail_closed',
                                target_type: 'user',
                                value: String(selectedEvent.user_id),
                              })
                            }
                          >
                            {t('Strict Watch User #{{id}}', {
                              id: selectedEvent.user_id,
                            })}
                          </Button>
                        </>
                      )}
                      {onJumpToKB && (
                        <Button
                          type='button'
                          size='sm'
                          variant='outline'
                          className='h-7 gap-1 text-xs'
                          onClick={() => {
                            setSelectedEvent(null)
                            onJumpToKB()
                          }}
                        >
                          <BookOpen className='size-3.5' />
                          {t('Add Rule to AI Knowledge')}
                        </Button>
                      )}
                    </div>
                  </div>
                )}

                {/* Detailed 4-dimension scores */}
                <div className='space-y-2 rounded-md border p-3'>
                  <div className='flex flex-wrap items-center justify-between gap-2'>
                    <span className='font-semibold'>
                      {t('AI 4-Dimension Scores')}
                    </span>
                    {selectedEvent.second_stage && (
                      <div className='flex items-center gap-1.5'>
                        <Badge variant='outline'>
                          {selectedEvent.second_stage.risk_level || '-'}
                        </Badge>
                        <Badge variant='secondary' className='tabular-nums'>
                          {selectedEvent.second_stage.cached
                            ? t('Cached')
                            : t('Live')}{' '}
                          · {selectedEvent.second_stage.latency_ms}ms
                        </Badge>
                      </div>
                    )}
                  </div>
                  <DimensionScoreBars event={selectedEvent} config={config} />
                  {selectedEvent.second_stage?.reason && (
                    <p className='text-muted-foreground pt-1 font-mono text-[11px]'>
                      {selectedEvent.second_stage.reason}
                    </p>
                  )}
                </div>

                {/* Technical metadata (kept in drawer for deep debugging) */}
                <div className='space-y-2.5 rounded-md border p-3'>
                  <div className='font-semibold'>
                    {t('Technical Metadata')}
                  </div>
                  <div className='grid grid-cols-2 gap-2'>
                    <div>
                      <span className='text-muted-foreground'>
                        {t('Request ID')}
                      </span>
                      <div className='mt-0.5 truncate font-mono text-[11px]'>
                        {selectedEvent.request_id}
                      </div>
                    </div>
                    <div>
                      <span className='text-muted-foreground'>
                        {t('Content Hash')}
                      </span>
                      <div className='mt-0.5 font-mono text-[11px]'>
                        {selectedEvent.content_hash || '-'}
                      </div>
                    </div>
                    <div>
                      <span className='text-muted-foreground'>
                        {t('Protocol / Node')}
                      </span>
                      <div className='mt-0.5 text-[11px]'>
                        {selectedEvent.protocol || '-'} ·{' '}
                        {selectedEvent.node_name || '-'}
                      </div>
                    </div>
                    <div>
                      <span className='text-muted-foreground'>
                        {t('Client / Decision')}
                      </span>
                      <div className='mt-0.5 font-mono text-[11px]'>
                        {selectedEvent.client_tag || '-'} ·{' '}
                        {selectedEvent.decision}
                      </div>
                    </div>
                    <div>
                      <span className='text-muted-foreground'>
                        {t('Messages / Tools')}
                      </span>
                      <div className='mt-0.5 tabular-nums text-[11px]'>
                        {selectedEvent.shape.message_count} /{' '}
                        {selectedEvent.shape.tools_count} (
                        {selectedEvent.shape.stream ? 'stream' : 'non-stream'})
                      </div>
                    </div>
                    <div>
                      <span className='text-muted-foreground'>
                        {t('Recent 502 (U/T)')}
                      </span>
                      <div className='mt-0.5 tabular-nums text-[11px]'>
                        {selectedEvent.recent_empty_502_user} /{' '}
                        {selectedEvent.recent_empty_502_token}
                      </div>
                    </div>
                  </div>
                  {(selectedEvent.risk_tags.length > 0 ||
                    selectedEvent.matched_rules.length > 0) && (
                    <div className='flex flex-wrap gap-1 pt-1'>
                      {selectedEvent.risk_tags.map((tag) => (
                        <Badge
                          key={tag}
                          variant='outline'
                          className='text-[10px]'
                        >
                          {t(riskTagLabelKey(tag))}
                        </Badge>
                      ))}
                      {selectedEvent.matched_rules.map((rule) => (
                        <code
                          key={rule}
                          className='bg-destructive/10 text-destructive rounded px-1.5 py-0.5 font-mono text-[10px]'
                        >
                          {rule}
                        </code>
                      ))}
                    </div>
                  )}
                </div>
              </div>
            </>
          )}
        </SheetContent>
      </Sheet>
    </div>
  )
}
