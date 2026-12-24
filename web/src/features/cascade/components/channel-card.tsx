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
import { GripVertical, History, RotateCcw, ShieldCheck } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { DropdownMenuItem, DropdownMenuSeparator } from '@/components/ui/dropdown-menu'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { ChannelRowActionsLayoutContext } from '@/features/channels/components/channel-row-actions-context'
import { ChannelRowActions } from '@/features/channels/components/data-table-row-actions'
import type { Channel } from '@/features/channels/types'
import { cn } from '@/lib/utils'

import {
  CLIENT_PROFILE_LIST,
  getClientProfileMeta,
} from '../lib/client-profiles'
import { formatMs, formatPercent } from '../lib/format'
import { isDailyQuotaReached } from '../lib/limits'
import type {
  CascadeChannel,
  CascadeChannelMetrics,
  ClientRoutingMode,
  EffectiveChannelClientRoutingPolicy,
} from '../types'
import { ClientRoutingDialog } from './client-routing-dialog'
import { HealthEventsDialog } from './health-events-dialog'
import { LimitRow } from './limit-row'
import { UsedQuotaRow } from './used-quota-row'

const CHANNEL_STATUS_ENABLED = 1

function formatErrorRate(rate: number): string {
  return `${(rate * 100).toFixed(rate >= 0.1 ? 0 : 1)}%`
}

function errorRateClass(rate: number): string {
  if (rate >= 0.2) return 'text-red-600 dark:text-red-400'
  if (rate >= 0.05) return 'text-amber-600 dark:text-amber-400'
  return ''
}

// 近 1h 紧凑指标行；1h/24h 全量明细在「健康时间线」弹窗里看，
// 这里不再挂 tooltip——卡片本就窄，悬停弹窗会糊住上半张卡。无指标数据时不渲染。
function MetricsRow({ metrics }: { metrics?: CascadeChannelMetrics }) {
  const { t } = useTranslation()
  if (!metrics) return null
  const hour = metrics['1h']

  return (
    <div className='text-muted-foreground mt-1.5 text-xs'>
      {hour.attempts === 0 && hour.trips === 0 && hour.restores === 0 ? (
        <span>{t('No traffic in last hour')}</span>
      ) : (
        <span>
          {t('Err')}{' '}
          <span className={errorRateClass(hour.error_rate)}>
            {formatErrorRate(hour.error_rate)}
          </span>
          {hour.trips > 0 && ` · ${t('Trips')} ${hour.trips}`}
          {hour.avg_ttft_ms > 0 &&
            ` · ${t('TTFT')} ${formatMs(hour.avg_ttft_ms)}`}
          {hour.avg_ttft_ms === 0 &&
            hour.avg_latency_ms > 0 &&
            ` · ${t('Latency')} ${formatMs(hour.avg_latency_ms)}`}
        </span>
      )}
    </div>
  )
}

// 缓存命中配色：≥85% 绿、60–85% 黄、<60% 红——低于 60% 基本等于在按全价烧钱
function cacheHitClass(rate: number): string {
  if (rate >= 0.85) return 'text-emerald-600 dark:text-emerald-400'
  if (rate >= 0.6) return 'text-amber-600 dark:text-amber-400'
  return 'text-red-600 dark:text-red-400'
}

// 近 1h 缓存行：按 token 加权的命中率 / 写入率，悬停给样本数与未缓存占比（弹窗朝下，
// 不糊住上半张卡）。近 1h 没有聊天类流量时不渲染；命中 0% 也照常显示——那正说明
// 这条渠道在按全价计费，是调编排时最该看的信号。
function CacheRow({ metrics }: { metrics?: CascadeChannelMetrics }) {
  const { t } = useTranslation()
  if (!metrics) return null
  const hour = metrics['1h']
  if (!hour.cache_samples) return null
  const uncached = Math.max(0, 1 - hour.cache_hit_rate - hour.cache_write_rate)

  return (
    <Tooltip>
      <TooltipTrigger
        render={<div className='text-muted-foreground mt-1 text-xs' />}
      >
        {t('Cache')}{' '}
        <span className={cacheHitClass(hour.cache_hit_rate)}>
          {t('Hit')} {formatPercent(hour.cache_hit_rate)}
        </span>
        {hour.cache_write_rate > 0 &&
          ` · ${t('Write')} ${formatPercent(hour.cache_write_rate)}`}
      </TooltipTrigger>
      <TooltipContent side='bottom' align='start'>
        {t('Last 1h')} · {t('Requests')} {hour.cache_samples.toLocaleString()} ·{' '}
        {t('Hit')} {formatPercent(hour.cache_hit_rate, 1)} / {t('Write')}{' '}
        {formatPercent(hour.cache_write_rate, 1)} / {t('Uncached')}{' '}
        {formatPercent(uncached, 1)}
      </TooltipContent>
    </Tooltip>
  )
}

function ClientPolicyBadge({
  policy,
}: {
  policy?: EffectiveChannelClientRoutingPolicy
}) {
  const { t } = useTranslation()
  if (!policy || policy.mode === 'off') return null
  const profiles = policy.allowed_client_profiles
  const riskCount = policy.blocked_risk_tags?.length ?? 0
  const labels: string[] = []
  if (profiles.length) {
    const first = t(getClientProfileMeta(profiles[0]).shortKey)
    const label = profiles.length > 1 ? `${first} +${profiles.length - 1}` : first
    labels.push(t('Only {{label}}', { label }))
  }
  if (riskCount) labels.push(t('Reject {{total}} risks', { total: riskCount }))
  if (!labels.length) return null
  const shadow = policy.mode === 'shadow'
  const label = labels.join(' · ')
  return (
    <Badge
      variant={shadow ? 'outline' : 'default'}
      className={cn(
        'h-auto max-w-full whitespace-normal px-1.5 py-0.5 text-[10px]',
        shadow && 'border-dashed border-amber-500/60 text-amber-700 dark:text-amber-300'
      )}
    >
      {shadow ? t('Observe {{label}}', { label }) : label}
    </Badge>
  )
}

function ClientPurityStrip({ channel }: { channel: CascadeChannel }) {
  const { t } = useTranslation()
  const stats = channel.client_profile_stats
  const policy = channel.client_routing_policy
  const hasPolicy =
    policy &&
    policy.mode !== 'off' &&
    (policy.allowed_client_profiles.length > 0 || !!policy.blocked_risk_tags?.length)
  if (!stats && !hasPolicy) return null

  const total = stats?.total ?? 0
  const detoured = stats?.detoured ?? 0
  const shadowDetoured = stats?.shadow_detoured ?? 0
  const counts = stats?.counts ?? {}

  if (total === 0) {
    return (
      <div className='text-muted-foreground mt-2 border-t border-dashed pt-1.5 text-[11px]'>
        <div className='flex items-center justify-between'>
          <span>{t('Traffic purity (1h)')}</span>
          <span>
            {detoured > 0
              ? `${t('Detoured')} ${detoured}`
              : t('No traffic yet')}
          </span>
        </div>
      </div>
    )
  }

  const nonZero = CLIENT_PROFILE_LIST.map((meta) => ({
    meta,
    count: counts[meta.key] ?? 0,
  })).filter((item) => item.count > 0)

  let rightText = ''
  if (policy?.mode === 'enforce' && detoured > 0) {
    rightText = `${t('Detoured')} ${formatPercent(detoured / (total + detoured))}`
  } else if (policy?.mode === 'shadow' && shadowDetoured > 0) {
    rightText = `${t('Would detour')} ${formatPercent(shadowDetoured / total)}`
  } else if (hasPolicy && policy.allowed_client_profiles.length > 0) {
    const allowedSet = new Set(policy.allowed_client_profiles)
    const pureCount = nonZero
      .filter((item) => allowedSet.has(item.meta.key))
      .reduce((acc, item) => acc + item.count, 0)
    rightText = `${t('Purity')} ${formatPercent(pureCount / total)}`
  } else {
    const top = [...nonZero].sort((a, b) => b.count - a.count)[0]
    rightText = top
      ? `${t(top.meta.shortKey)} ${formatPercent(top.count / total)}`
      : ''
  }

  const summaryText = [...nonZero]
    .sort((a, b) => b.count - a.count)
    .slice(0, 3)
    .map((item) => `${t(item.meta.shortKey)} ${formatPercent(item.count / total)}`)
    .join(' · ')

  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <div className='mt-2 cursor-help border-t border-dashed pt-1.5' />
        }
      >
        <div className='text-muted-foreground mb-1 flex items-center justify-between text-[11px]'>
          <span>
            {t('Traffic (1h · {{count}})', { count: total.toLocaleString() })}
          </span>
          <span className='text-foreground font-mono font-medium'>
            {rightText}
          </span>
        </div>
        <div className='bg-muted flex h-1.5 overflow-hidden rounded-full'>
          {nonZero.map((item) => (
            <span
              key={item.meta.key}
              className={cn(
                'h-full border-r border-background last:border-r-0',
                item.meta.barClass
              )}
              style={{ width: `${(item.count / total) * 100}%` }}
            />
          ))}
        </div>
        <div className='text-muted-foreground mt-1 truncate text-[10px]'>
          {summaryText}
        </div>
      </TooltipTrigger>
      <TooltipContent side='bottom' align='start' className='space-y-1 text-xs'>
        {nonZero.map((item) => (
          <div
            key={item.meta.key}
            className='flex items-center justify-between gap-4'
          >
            <span className='inline-flex items-center gap-1.5'>
              <span
                className={cn('size-2 rounded-[2px]', item.meta.dotClass)}
              />
              {t(item.meta.labelKey)}
            </span>
            <span className='font-mono'>
              {item.count.toLocaleString()} ({formatPercent(item.count / total, 1)})
            </span>
          </div>
        ))}
        {detoured > 0 && (
          <div className='border-t border-current/20 pt-1 text-[10px]'>
            {t('Enforce detoured {{count}} requests', {
              count: detoured.toLocaleString(),
            })}
          </div>
        )}
        {shadowDetoured > 0 && (
          <div className='border-t border-current/20 pt-1 text-[10px]'>
            {t('Shadow would detour {{count}} requests', {
              count: shadowDetoured.toLocaleString(),
            })}
          </div>
        )}
      </TooltipContent>
    </Tooltip>
  )
}

type ChannelCardProps = {
  channel: CascadeChannel
  /** 所在泳道的分组名：RPM 水位线按分组独立设置 */
  group: string
  globalClientRoutingMode?: ClientRoutingMode
  fullChannel?: Channel
  index: number
  recoveryTarget: number
  isDragging: boolean
  onDragStart: () => void
  onDragEnter: () => void
  onDragEnd: () => void
  onRestore: (channelId: number) => void
  restorePending: boolean
}

function HealthBadge({
  channel,
  recoveryTarget,
}: {
  channel: CascadeChannel
  recoveryTarget: number
}) {
  const { t } = useTranslation()

  if (channel.status !== CHANNEL_STATUS_ENABLED) {
    return (
      <Badge variant='outline' className='text-muted-foreground'>
        {t('Disabled')}
      </Badge>
    )
  }
  const health = channel.health
  if (health?.state === 'cooling') {
    return (
      <Badge
        variant='outline'
        className='border-red-500/40 text-red-600 dark:text-red-400'
      >
        {t('Cooling')}
        {typeof health.cooldown_remaining === 'number'
          ? ` · ${health.cooldown_remaining}s`
          : ''}
      </Badge>
    )
  }
  if (health?.state === 'probing') {
    return (
      <Badge
        variant='outline'
        className='border-amber-500/40 text-amber-600 dark:text-amber-400'
      >
        {t('Recovering')} {health.recovery_successes}/{recoveryTarget}
      </Badge>
    )
  }
  return (
    <Badge
      variant='outline'
      className='border-emerald-500/40 text-emerald-600 dark:text-emerald-400'
    >
      {t('Healthy')}
    </Badge>
  )
}

export function ChannelCard({
  channel,
  group,
  globalClientRoutingMode = 'off',
  fullChannel,
  index,
  recoveryTarget,
  isDragging,
  onDragStart,
  onDragEnter,
  onDragEnd,
  onRestore,
  restorePending,
}: ChannelCardProps) {
  const { t } = useTranslation()
  const [eventsOpen, setEventsOpen] = useState(false)
  const [routingDialogOpen, setRoutingDialogOpen] = useState(false)
  const tripped =
    channel.health?.state === 'cooling' || channel.health?.state === 'probing'
  const enabled = channel.status === CHANNEL_STATUS_ENABLED
  // 今日额度已满：级联选路等同禁用到次日 0 点，卡片按禁用样式淡化
  const quotaReached = enabled && isDailyQuotaReached(channel)
  const policyMode = channel.client_routing_policy?.channel_mode ?? 'off'
  let policyMenuBadge = t('Off')
  if (policyMode === 'enforce') {
    policyMenuBadge = t('Enforce')
  } else if (policyMode === 'shadow') {
    policyMenuBadge = t('Shadow')
  }

  return (
    // 卡片内的 tooltip 统一走 delay 0（Base UI 默认 600ms，悬停要空等半秒），
    // 与渠道列表的手感对齐；Provider 不渲染任何 DOM，不影响泳道布局
    <TooltipProvider>
      <div
        draggable
        onDragStart={onDragStart}
        onDragEnter={onDragEnter}
        onDragOver={(e) => e.preventDefault()}
        onDragEnd={onDragEnd}
        className={cn(
          'bg-card w-64 shrink-0 cursor-grab rounded-lg border p-3.5 transition-opacity',
          isDragging && 'opacity-40',
          tripped && 'border-red-500/40',
          (!enabled || quotaReached) && 'opacity-60'
        )}
      >
        <div className='flex items-center gap-2'>
          <span className='bg-primary text-primary-foreground flex size-5 shrink-0 items-center justify-center rounded-full text-xs font-semibold'>
            {index + 1}
          </span>
          <Tooltip>
            <TooltipTrigger
              render={
                <span className='min-w-0 flex-1 truncate text-sm font-medium' />
              }
            >
              {channel.name}
            </TooltipTrigger>
            <TooltipContent>
              #{channel.id} {channel.name}
            </TooltipContent>
          </Tooltip>
          <GripVertical className='text-muted-foreground size-4 shrink-0' />
        </div>
        {/* 编排顺序已与渠道优先级解耦，卡片只显示序号圆标与渠道号；
            已使用量与渠道号同行右对齐，省一行高度 */}
        <div className='text-muted-foreground mt-2 flex items-center justify-between gap-2 text-xs'>
          <span>#{channel.id}</span>
          <UsedQuotaRow fullChannel={fullChannel} />
        </div>
        <div className='mt-2 flex items-center justify-between gap-2'>
          <div className='flex min-w-0 flex-wrap items-center gap-1.5'>
            <HealthBadge channel={channel} recoveryTarget={recoveryTarget} />
            <ClientPolicyBadge policy={channel.client_routing_policy} />
            {quotaReached && (
              <Tooltip>
                <TooltipTrigger render={<span className='flex' />}>
                  <Badge
                    variant='outline'
                    className='border-amber-500/40 text-amber-600 dark:text-amber-400'
                  >
                    {t('Daily cap reached')}
                  </Badge>
                </TooltipTrigger>
                <TooltipContent>
                  {t('Re-enabled automatically at 00:00 (server time)')}
                </TooltipContent>
              </Tooltip>
            )}
          </div>
          <div className='flex shrink-0 items-center'>
            {tripped && (
              <Button
                variant='ghost'
                size='sm'
                className='h-6 px-2 text-xs'
                disabled={restorePending}
                onClick={() => onRestore(channel.id)}
              >
                <RotateCcw className='size-3' />
                {t('Restore Now')}
              </Button>
            )}
            <Tooltip>
              <TooltipTrigger
                render={
                  <Button
                    variant='ghost'
                    size='sm'
                    className='size-6 p-0'
                    onClick={() => setEventsOpen(true)}
                  />
                }
              >
                <History className='size-3' />
              </TooltipTrigger>
              <TooltipContent>{t('Health Timeline')}</TooltipContent>
            </Tooltip>
          </div>
        </div>
        <LimitRow channel={channel} group={group} />
        <MetricsRow metrics={channel.metrics} />
        <CacheRow metrics={channel.metrics} />
        <ClientPurityStrip channel={channel} />
        {eventsOpen && (
          <HealthEventsDialog
            channelId={channel.id}
            channelName={channel.name}
            metrics={channel.metrics}
            open={eventsOpen}
            onOpenChange={setEventsOpen}
          />
        )}
        {routingDialogOpen && (
          <ClientRoutingDialog
            channelId={channel.id}
            channelName={channel.name}
            group={group}
            policy={channel.client_routing_policy}
            globalMode={globalClientRoutingMode}
            open={routingDialogOpen}
            onOpenChange={setRoutingDialogOpen}
          />
        )}
        {/* 操作区屏蔽拖拽，避免误触发卡片排序 */}
        <span
          draggable
          onDragStart={(e) => {
            e.preventDefault()
            e.stopPropagation()
          }}
          className='mt-2 block cursor-default'
        >
          {fullChannel ? (
            <ChannelRowActionsLayoutContext.Provider value='card'>
              <ChannelRowActions
                channel={fullChannel}
                extraMenuItems={
                  <>
                    <DropdownMenuSeparator />
                    <DropdownMenuItem
                      onClick={() => setRoutingDialogOpen(true)}
                      className='flex items-center justify-between gap-2'
                    >
                      <span className='inline-flex items-center gap-1.5'>
                        <ShieldCheck className='size-3.5' />
                        {t('Client Admission Routing')}
                      </span>
                      <Badge
                        variant='outline'
                        className='h-4 px-1 text-[10px] font-normal'
                      >
                        {policyMenuBadge}
                      </Badge>
                    </DropdownMenuItem>
                  </>
                }
              />
            </ChannelRowActionsLayoutContext.Provider>
          ) : (
            <span className='block h-8' />
          )}
        </span>
        {(channel.health?.consecutive_failures ?? 0) > 0 && (
          <div className='text-muted-foreground mt-1 text-xs'>
            {t('Consecutive failures')}: {channel.health?.consecutive_failures}
          </div>
        )}
        {channel.health?.last_error && (
          <Tooltip>
            <TooltipTrigger
              render={
                <div className='text-muted-foreground mt-1 truncate text-xs' />
              }
            >
              {channel.health.last_error}
            </TooltipTrigger>
            <TooltipContent className='max-w-sm break-all'>
              {channel.health.last_error}
            </TooltipContent>
          </Tooltip>
        )}
      </div>
    </TooltipProvider>
  )
}
