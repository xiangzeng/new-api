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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ChevronDown, ChevronUp } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import { Textarea } from '@/components/ui/textarea'
import {
  getUsageMonitorEvents,
  handleUsageMonitorEvent,
} from '@/features/dashboard/api'
import {
  ANOMALY_STATUS,
  USAGE_MONITOR_QUERY_KEY,
  anomalyRuleLabelKey,
  evidenceEntries,
  evidenceLists,
  evidenceNotes,
  formatShare,
  parseEvidence,
} from '@/features/dashboard/lib/usage-monitor'
import type {
  AnomalyEvent,
  AnomalyEventStatus,
} from '@/features/dashboard/types'
import { formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

import { SeverityBadge } from './labels'

const STATUS_LABEL_KEYS: Record<AnomalyEventStatus, string> = {
  0: 'Unhandled',
  1: 'Handled',
  2: 'False positive',
}

function shortTime(ts: number): string {
  return formatTimestampToDate(ts).slice(5, 16)
}

interface AlertRowProps {
  event: AnomalyEvent
  onOpenUser: (userId: number) => void
}

export function AlertRow(props: AlertRowProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const event = props.event
  const [expanded, setExpanded] = useState(false)
  const [note, setNote] = useState('')
  const isOpen = event.status === ANOMALY_STATUS.open

  const mutation = useMutation({
    mutationFn: (status: AnomalyEventStatus) =>
      handleUsageMonitorEvent(event.id, { status, note }),
    onSuccess: (res) => {
      // Business failures are already surfaced by the axios response interceptor
      if (!res.success) return
      toast.success(t('Alert updated'))
      setNote('')
      void queryClient.invalidateQueries({ queryKey: USAGE_MONITOR_QUERY_KEY })
    },
  })

  return (
    <div className={cn('px-3 py-2.5 sm:px-4', !isOpen && 'opacity-70')}>
      <div className='flex flex-wrap items-start gap-x-3 gap-y-1 text-sm'>
        <div className='w-12 shrink-0 pt-0.5'>
          <SeverityBadge severity={event.severity} />
        </div>
        <span className='text-muted-foreground w-24 shrink-0 pt-0.5 text-xs tabular-nums'>
          {shortTime(event.created_at)}
        </span>
        <button
          type='button'
          className='w-24 shrink-0 truncate text-left font-medium hover:underline disabled:no-underline'
          disabled={event.user_id <= 0}
          onClick={() => props.onOpenUser(event.user_id)}
          title={event.username}
        >
          {event.username || `#${event.user_id}`}
        </button>
        <span className='w-36 shrink-0 text-xs leading-5'>
          {t(anomalyRuleLabelKey(event.rule))}
        </span>
        <span
          className={cn(
            'text-muted-foreground min-w-0 flex-1 basis-64',
            !expanded && 'line-clamp-2'
          )}
        >
          {event.summary}
        </span>
        <div className='flex shrink-0 items-center gap-1.5'>
          {isOpen ? (
            <>
              <Button
                variant='outline'
                size='sm'
                disabled={mutation.isPending}
                onClick={() => mutation.mutate(ANOMALY_STATUS.resolved)}
              >
                {t('Mark handled')}
              </Button>
              <Button
                variant='outline'
                size='sm'
                disabled={mutation.isPending}
                onClick={() => mutation.mutate(ANOMALY_STATUS.falsePositive)}
              >
                {t('False positive')}
              </Button>
            </>
          ) : (
            <span className='text-muted-foreground text-xs'>
              {t(STATUS_LABEL_KEYS[event.status])} · {event.handled_by}
              {event.note ? ` · ${event.note}` : ''}
            </span>
          )}
          <Button
            variant='ghost'
            size='icon-sm'
            aria-expanded={expanded}
            aria-label={expanded ? t('Collapse') : t('Expand')}
            onClick={() => setExpanded(!expanded)}
          >
            {expanded ? <ChevronUp /> : <ChevronDown />}
          </Button>
        </div>
      </div>

      {expanded && (
        <AlertDetail
          event={event}
          note={note}
          onNoteChange={setNote}
          pending={mutation.isPending}
          onHandle={(status) => mutation.mutate(status)}
          onOpenUser={props.onOpenUser}
        />
      )}
    </div>
  )
}

interface AlertDetailProps {
  event: AnomalyEvent
  note: string
  onNoteChange: (note: string) => void
  pending: boolean
  onHandle: (status: AnomalyEventStatus) => void
  onOpenUser: (userId: number) => void
}

function AlertDetail(props: AlertDetailProps) {
  const { t } = useTranslation()
  const event = props.event
  const evidence = useMemo(
    () => parseEvidence(event.evidence),
    [event.evidence]
  )
  const entries = evidenceEntries(evidence)
  const lists = evidenceLists(evidence)
  const notes = evidenceNotes(evidence)
  const isOpen = event.status === ANOMALY_STATUS.open

  const relatedQuery = useQuery({
    queryKey: [...USAGE_MONITOR_QUERY_KEY, 'related', event.user_id],
    queryFn: () =>
      getUsageMonitorEvents({
        status: 'all',
        user_id: event.user_id,
        p: 1,
        page_size: 8,
      }),
    select: (res) =>
      (res.success ? (res.data?.items ?? []) : []).filter(
        (e) => e.id !== event.id
      ),
    enabled: event.user_id > 0,
  })

  return (
    <div className='bg-muted/40 mt-2 space-y-2.5 rounded-md border border-dashed p-3 text-xs sm:ml-[9.5rem]'>
      <div className='grid grid-cols-1 gap-x-6 gap-y-1 sm:grid-cols-2 lg:grid-cols-3'>
        <span className='text-muted-foreground'>
          {t('Time window')}{' '}
          <span className='text-foreground'>
            {shortTime(event.window_start)}
            {event.window_end !== event.window_start &&
              ` – ${shortTime(event.window_end).slice(6)}`}
          </span>
        </span>
        {entries.map((entry) => (
          <span key={entry.key} className='text-muted-foreground'>
            {t(entry.labelKey)}{' '}
            <span className='text-foreground'>{entry.value}</span>
          </span>
        ))}
      </div>

      {notes.map((note) => (
        <div key={note.key} className='space-y-0.5'>
          <div className='text-muted-foreground'>
            {note.key === 'volume_findings'
              ? t('What was unusual')
              : t('Signs someone else is using it')}
          </div>
          <ul className='list-disc space-y-0.5 pl-4'>
            {note.items.map((item) => (
              <li key={item}>{item}</li>
            ))}
          </ul>
        </div>
      ))}

      {lists.map((list) => (
        <div key={list.key} className='flex flex-wrap items-center gap-1'>
          {list.items.map((item) => (
            <span
              key={item.label}
              className='bg-background rounded border px-1.5 leading-5'
            >
              {item.label} ${item.usd.toFixed(2)}
              {item.share != null && ` · ${formatShare(item.share)}`}
            </span>
          ))}
        </div>
      ))}

      {(relatedQuery.data?.length ?? 0) > 0 && (
        <div className='space-y-1'>
          <div className='text-muted-foreground'>
            {t('Other alerts for this user')}
          </div>
          {relatedQuery.data?.map((related) => (
            <div key={related.id} className='flex gap-2'>
              <SeverityBadge severity={related.severity} />
              <span className='text-muted-foreground tabular-nums'>
                {shortTime(related.created_at)}
              </span>
              <span className='line-clamp-1'>{related.summary}</span>
            </div>
          ))}
        </div>
      )}

      <div className='flex flex-wrap items-center gap-2'>
        {isOpen ? (
          <>
            <Textarea
              className='min-h-8 flex-1 basis-60 py-1 text-xs'
              rows={1}
              maxLength={255}
              placeholder={t('Note (optional), e.g. contacted the customer')}
              aria-label={t('Note')}
              value={props.note}
              onChange={(e) => props.onNoteChange(e.target.value)}
            />
            <Button
              size='sm'
              disabled={props.pending}
              onClick={() => props.onHandle(ANOMALY_STATUS.resolved)}
            >
              {t('Mark handled')}
            </Button>
            <Button
              variant='outline'
              size='sm'
              disabled={props.pending}
              onClick={() => props.onHandle(ANOMALY_STATUS.falsePositive)}
            >
              {t('Mark false positive')}
            </Button>
          </>
        ) : (
          <>
            <span className='text-muted-foreground flex-1'>
              {t('Handled by {{name}} at {{time}}', {
                name: event.handled_by || '-',
                time: formatTimestampToDate(event.handled_at),
              })}
              {event.note && ` · ${event.note}`}
            </span>
            <Button
              variant='outline'
              size='sm'
              disabled={props.pending}
              onClick={() => props.onHandle(ANOMALY_STATUS.open)}
            >
              {t('Reopen')}
            </Button>
          </>
        )}
        {event.user_id > 0 && (
          <Button
            variant='ghost'
            size='sm'
            onClick={() => props.onOpenUser(event.user_id)}
          >
            {t('View user profile')} →
          </Button>
        )}
      </div>
    </div>
  )
}
