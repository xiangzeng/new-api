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
  ChevronLeft,
  ChevronRight,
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
  getRequestGuardEvents,
  quickActionRequestGuard,
} from '@/features/dashboard/api'
import {
  REQUEST_GUARD_DECISION_OPTIONS,
  REQUEST_GUARD_DIMENSIONS,
  REQUEST_GUARD_QUERY_KEY,
  REQUEST_GUARD_RISK_TAG_OPTIONS,
  decisionBadgeVariant,
  decisionLabelKey,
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

interface GuardEventsTableProps {
  range: RequestGuardTimeRange
  config?: RequestGuardConfig
  canEdit: boolean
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
        {t('No Jev review')}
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
}: GuardEventsTableProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()

  const [decision, setDecision] = useState<RequestGuardDecisionFilter>('')
  const [riskTag, setRiskTag] = useState('')
  const [scoreDim, setScoreDim] = useState<RequestGuardDimensionKey | ''>('')
  const [minScoreStr, setMinScoreStr] = useState('')
  const [userInput, setUserInput] = useState('')
  const [tokenIdInput, setTokenIdInput] = useState('')
  const [groupInput, setGroupInput] = useState('')
  const [page, setPage] = useState(1)
  const [selectedEvent, setSelectedEvent] =
    useState<RequestGuardEventItem | null>(null)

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

  const quickActionMutation = useMutation({
    mutationFn: (payload: RequestGuardQuickActionPayload) =>
      quickActionRequestGuard(payload),
    onSuccess: (res, variables) => {
      if (!res.success) return
      if (res.data?.already_exists) {
        toast.info(t('Target is already in the list'))
      } else {
        toast.success(
          t('Updated guard list ({{action}}: {{value}})', {
            action: variables.action,
            value: variables.value,
          })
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

  return (
    <div className='overflow-hidden rounded-lg border'>
      {/* Header & filter bar */}
      <div className='space-y-2.5 border-b px-3 py-2.5 sm:px-4'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <div className='flex items-center gap-2'>
            <IconBadge tone='info' size='sm'>
              <SlidersHorizontal />
            </IconBadge>
            <span className='text-sm font-semibold'>
              {t('Intercept & Shadow Review Workbench')}
            </span>
            <Badge variant='secondary' className='tabular-nums'>
              {total}
            </Badge>
          </div>
          <span className='text-muted-foreground text-xs'>
            {t('Request prompt content is never stored or displayed')}
          </span>
        </div>

        <div className='flex flex-wrap items-center gap-2'>
          <NativeSelect
            size='sm'
            aria-label={t('Decision')}
            value={decision}
            onChange={(e) => {
              setDecision(e.target.value as RequestGuardDecisionFilter)
              resetPage()
            }}
          >
            {REQUEST_GUARD_DECISION_OPTIONS.map((opt) => (
              <NativeSelectOption key={opt.value} value={opt.value}>
                {t(opt.labelKey)}
              </NativeSelectOption>
            ))}
          </NativeSelect>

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
            aria-label={t('Score dimension')}
            value={scoreDim}
            onChange={(e) => {
              setScoreDim(e.target.value as RequestGuardDimensionKey | '')
              resetPage()
            }}
          >
            <NativeSelectOption value=''>
              {t('All dimensions')}
            </NativeSelectOption>
            {REQUEST_GUARD_DIMENSIONS.map((d) => (
              <NativeSelectOption key={d.key} value={d.key}>
                {t(d.labelKey)}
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

          <Input
            className='h-7 w-36 text-xs'
            placeholder={t('Username or User ID')}
            value={userInput}
            onChange={(e) => {
              setUserInput(e.target.value)
              resetPage()
            }}
          />
          <Input
            className='h-7 w-28 text-xs'
            placeholder={t('Token ID')}
            value={tokenIdInput}
            onChange={(e) => {
              setTokenIdInput(e.target.value)
              resetPage()
            }}
          />
          <Input
            className='h-7 w-28 text-xs'
            placeholder={t('Group')}
            value={groupInput}
            onChange={(e) => {
              setGroupInput(e.target.value)
              resetPage()
            }}
          />
        </div>
      </div>

      {/* Events list */}
      {eventsQuery.isLoading && (
        <div className='divide-y'>
          {['s1', 's2', 's3', 's4', 's5'].map((key) => (
            <div key={key} className='px-4 py-3'>
              <Skeleton className='h-12 w-full' />
            </div>
          ))}
        </div>
      )}
      {!eventsQuery.isLoading && items.length === 0 && (
        <div className='text-muted-foreground px-4 py-12 text-center text-sm'>
          {t('No matching request guard events in the selected window')}
        </div>
      )}
      {!eventsQuery.isLoading && items.length > 0 && (
        <div className='divide-y'>
          {items.map((ev) => (
            <div
              key={ev.id}
              className='hover:bg-muted/30 flex flex-col gap-2.5 px-3 py-2.5 transition-colors sm:px-4 lg:flex-row lg:items-center'
            >
              {/* Time + Decision + User/Token/Group */}
              <div className='min-w-0 flex-1 space-y-1'>
                <div className='flex flex-wrap items-center gap-1.5 text-xs'>
                  <Badge variant={decisionBadgeVariant(ev.decision)}>
                    {t(decisionLabelKey(ev.decision))}
                  </Badge>
                  {ev.second_stage?.decision === 'shadow_flag' && (
                    <Badge variant='warning'>{t('Shadow flag')}</Badge>
                  )}
                  {ev.is_empty_502_cooldown && (
                    <Badge variant='destructive'>{t('502 Cooldown')}</Badge>
                  )}
                  {ev.is_empty_502_fingerprint && (
                    <Badge variant='destructive'>{t('502 Repeat')}</Badge>
                  )}
                  <span className='text-muted-foreground font-mono tabular-nums'>
                    {shortTime(ev.created_at)}
                  </span>
                  <span className='font-medium'>
                    {ev.username || `#${ev.user_id}`}
                    <span className='text-muted-foreground ml-1 font-normal'>
                      (U:{ev.user_id}
                      {ev.token_id > 0 ? ` · T:${ev.token_id}` : ''})
                    </span>
                  </span>
                  {ev.group && (
                    <Badge variant='outline' className='text-[11px]'>
                      {ev.group}
                    </Badge>
                  )}
                  {ev.model && (
                    <span className='text-muted-foreground truncate font-mono'>
                      {ev.model}
                    </span>
                  )}
                </div>

                {/* Request shape & matched rules */}
                <div className='flex flex-wrap items-center gap-1.5 text-[11px]'>
                  <span className='bg-muted/60 text-muted-foreground rounded px-1.5 py-0.5 font-mono'>
                    {ev.shape.body_skipped
                      ? t('Body skipped')
                      : `${ev.shape.stream ? 'stream' : 'non-stream'} · ${ev.shape.message_count}msg · ${ev.shape.tools_count}tools · ~${ev.shape.est_input_tokens}tok`}
                  </span>
                  {ev.risk_tags.slice(0, 3).map((tag) => (
                    <Badge
                      key={tag}
                      variant='outline'
                      className='h-4 px-1.5 text-[10px]'
                    >
                      {t(riskTagLabelKey(tag))}
                    </Badge>
                  ))}
                  {ev.risk_tags.length > 3 && (
                    <span className='text-muted-foreground'>
                      +{ev.risk_tags.length - 3}
                    </span>
                  )}
                  {ev.matched_rules.slice(0, 2).map((rule) => (
                    <code
                      key={rule}
                      className='bg-destructive/10 text-destructive rounded px-1 py-0.5 font-mono text-[10px]'
                    >
                      {rule}
                    </code>
                  ))}
                </div>
              </div>

              {/* Compact 4-dim Jev score progress bars */}
              <div className='w-full shrink-0 lg:w-64'>
                <DimensionScoreBars event={ev} config={config} compact />
              </div>

              {/* Actions */}
              <div className='flex shrink-0 items-center gap-1.5'>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  className='h-7 px-2 text-xs'
                  onClick={() => setSelectedEvent(ev)}
                >
                  <Eye className='size-3.5' />
                  {t('Details')}
                </Button>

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
                          aria-label={t('Quick actions')}
                        />
                      }
                    >
                      <MoreHorizontal className='size-4' />
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align='end' className='w-56'>
                      <DropdownMenuGroup>
                        <DropdownMenuLabel>
                          {t('Add to Exempt')}
                        </DropdownMenuLabel>
                        {ev.user_id > 0 && (
                          <DropdownMenuItem
                            onClick={() =>
                              triggerQuickAction({
                                action: 'add_exempt',
                                target_type: 'user',
                                value: String(ev.user_id),
                                remove_conflict: true,
                              })
                            }
                          >
                            <ShieldCheck className='size-3.5 text-emerald-500' />
                            {t('Exempt User #{{id}}', { id: ev.user_id })}
                          </DropdownMenuItem>
                        )}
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
                        <DropdownMenuLabel>
                          {t('Add to Blacklist')}
                        </DropdownMenuLabel>
                        {ev.user_id > 0 && (
                          <DropdownMenuItem
                            onClick={() =>
                              triggerQuickAction({
                                action: 'add_blacklist',
                                target_type: 'user',
                                value: String(ev.user_id),
                                remove_conflict: true,
                              })
                            }
                          >
                            <Ban className='text-destructive size-3.5' />
                            {t('Blacklist User #{{id}}', { id: ev.user_id })}
                          </DropdownMenuItem>
                        )}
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
                          {t('Add to Fail-Closed Watchlist')}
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
                            <ShieldOff className='text-warning size-3.5' />
                            {t('Fail-Closed User #{{id}}', { id: ev.user_id })}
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
                            <ShieldOff className='text-warning size-3.5' />
                            {t('Fail-Closed Token #{{id}}', {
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
                            <ShieldOff className='text-warning size-3.5' />
                            {t('Fail-Closed Group {{group}}', {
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

      {/* Event Detail Sheet (structured metadata only, no request prompt content) */}
      <Sheet
        open={selectedEvent != null}
        onOpenChange={(open) => !open && setSelectedEvent(null)}
      >
        <SheetContent className='w-full gap-0 overflow-y-auto sm:max-w-xl'>
          {selectedEvent && (
            <>
              <SheetHeader className='border-b pr-12'>
                <SheetTitle className='flex flex-wrap items-center gap-2 text-base'>
                  <Badge variant={decisionBadgeVariant(selectedEvent.decision)}>
                    {t(decisionLabelKey(selectedEvent.decision))}
                  </Badge>
                  {selectedEvent.second_stage?.decision === 'shadow_flag' && (
                    <Badge variant='warning'>{t('Shadow flag')}</Badge>
                  )}
                  <span className='font-mono text-xs font-normal'>
                    {selectedEvent.request_id}
                  </span>
                </SheetTitle>
                <SheetDescription>
                  {formatTimestampToDate(selectedEvent.created_at)} ·{' '}
                  {selectedEvent.username || `#${selectedEvent.user_id}`} (U:
                  {selectedEvent.user_id} / T:{selectedEvent.token_id})
                </SheetDescription>
              </SheetHeader>

              <div className='space-y-4 p-4 text-xs'>
                {/* Basic metadata */}
                <div className='grid grid-cols-2 gap-2 rounded-md border p-3'>
                  <div>
                    <span className='text-muted-foreground'>{t('Model')}</span>
                    <div className='mt-0.5 font-mono'>
                      {selectedEvent.model || '-'}
                    </div>
                  </div>
                  <div>
                    <span className='text-muted-foreground'>
                      {t('Group / Protocol')}
                    </span>
                    <div className='mt-0.5'>
                      {selectedEvent.group || '-'} ·{' '}
                      {selectedEvent.protocol || '-'}
                    </div>
                  </div>
                  <div>
                    <span className='text-muted-foreground'>
                      {t('Content Hash (prefix)')}
                    </span>
                    <div className='mt-0.5 font-mono'>
                      {selectedEvent.content_hash || '-'}
                    </div>
                  </div>
                  <div>
                    <span className='text-muted-foreground'>
                      {t('Client / Node')}
                    </span>
                    <div className='mt-0.5'>
                      {selectedEvent.client_tag || '-'} ·{' '}
                      {selectedEvent.node_name || '-'}
                    </div>
                  </div>
                </div>

                {/* Request shape */}
                <div className='space-y-2 rounded-md border p-3'>
                  <div className='font-semibold'>{t('Request Shape')}</div>
                  <div className='grid grid-cols-3 gap-2 tabular-nums'>
                    <div>
                      <span className='text-muted-foreground'>Stream</span>
                      <div>{selectedEvent.shape.stream ? 'Yes' : 'No'}</div>
                    </div>
                    <div>
                      <span className='text-muted-foreground'>
                        {t('Messages')}
                      </span>
                      <div>
                        {selectedEvent.shape.message_count} (U:
                        {selectedEvent.shape.user_message_count} / A:
                        {selectedEvent.shape.assistant_message_count})
                      </div>
                    </div>
                    <div>
                      <span className='text-muted-foreground'>
                        {t('System / Tools')}
                      </span>
                      <div>
                        {selectedEvent.shape.system_count} /{' '}
                        {selectedEvent.shape.tools_count}
                      </div>
                    </div>
                    <div>
                      <span className='text-muted-foreground'>
                        {t('Text chars')}
                      </span>
                      <div>{selectedEvent.shape.total_text_chars}</div>
                    </div>
                    <div>
                      <span className='text-muted-foreground'>
                        {t('Est. input tokens')}
                      </span>
                      <div>{selectedEvent.shape.est_input_tokens}</div>
                    </div>
                    <div>
                      <span className='text-muted-foreground'>
                        {t('Recent 502 (U/T)')}
                      </span>
                      <div>
                        {selectedEvent.recent_empty_502_user} /{' '}
                        {selectedEvent.recent_empty_502_token}
                      </div>
                    </div>
                  </div>
                </div>

                {/* Risk tags & matched rules */}
                <div className='space-y-2 rounded-md border p-3'>
                  <div className='font-semibold'>
                    {t('Risk Tags & Matched Rules')}
                  </div>
                  <div className='flex flex-wrap gap-1.5'>
                    {selectedEvent.risk_tags.length === 0 ? (
                      <span className='text-muted-foreground'>-</span>
                    ) : (
                      selectedEvent.risk_tags.map((tag) => (
                        <Badge key={tag} variant='outline'>
                          {t(riskTagLabelKey(tag))}
                        </Badge>
                      ))
                    )}
                  </div>
                  {selectedEvent.matched_rules.length > 0 && (
                    <div className='flex flex-wrap gap-1.5 pt-1'>
                      {selectedEvent.matched_rules.map((rule) => (
                        <code
                          key={rule}
                          className='bg-destructive/10 text-destructive rounded px-1.5 py-0.5 font-mono'
                        >
                          {rule}
                        </code>
                      ))}
                    </div>
                  )}
                </div>

                {/* Jev 4-dimension scores */}
                <div className='space-y-2 rounded-md border p-3'>
                  <div className='flex flex-wrap items-center justify-between gap-2'>
                    <span className='font-semibold'>
                      {t('Jev 4-Dimension Scores')}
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
                    <p className='text-muted-foreground pt-1 font-mono'>
                      {t('Reason')}: {selectedEvent.second_stage.reason}
                    </p>
                  )}
                </div>

                {/* Quick actions in Sheet */}
                {canEdit && (
                  <div className='space-y-2 rounded-md border p-3'>
                    <div className='font-semibold'>{t('Quick Actions')}</div>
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
                            {t('Exempt User #{{id}}', {
                              id: selectedEvent.user_id,
                            })}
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
                            {t('Blacklist User #{{id}}', {
                              id: selectedEvent.user_id,
                            })}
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
                            {t('Fail-Closed User #{{id}}', {
                              id: selectedEvent.user_id,
                            })}
                          </Button>
                        </>
                      )}
                      {selectedEvent.token_id > 0 && (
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
                                target_type: 'token',
                                value: String(selectedEvent.token_id),
                                remove_conflict: true,
                              })
                            }
                          >
                            {t('Exempt Token #{{id}}', {
                              id: selectedEvent.token_id,
                            })}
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
                                target_type: 'token',
                                value: String(selectedEvent.token_id),
                                remove_conflict: true,
                              })
                            }
                          >
                            {t('Blacklist Token #{{id}}', {
                              id: selectedEvent.token_id,
                            })}
                          </Button>
                        </>
                      )}
                      {selectedEvent.content_hash && (
                        <Button
                          type='button'
                          size='sm'
                          variant='destructive'
                          className='h-7 text-xs'
                          disabled={quickActionMutation.isPending}
                          onClick={() =>
                            triggerQuickAction({
                              action: 'add_blacklist',
                              target_type: 'content_hash',
                              value: selectedEvent.content_hash ?? '',
                            })
                          }
                        >
                          {t('Blacklist Hash')}
                        </Button>
                      )}
                      {selectedEvent.group && (
                        <Button
                          type='button'
                          size='sm'
                          variant='secondary'
                          className='h-7 text-xs'
                          disabled={quickActionMutation.isPending}
                          onClick={() =>
                            triggerQuickAction({
                              action: 'add_fail_closed',
                              target_type: 'group',
                              value: selectedEvent.group,
                            })
                          }
                        >
                          {t('Fail-Closed Group {{group}}', {
                            group: selectedEvent.group,
                          })}
                        </Button>
                      )}
                    </div>
                  </div>
                )}
              </div>
            </>
          )}
        </SheetContent>
      </Sheet>
    </div>
  )
}
