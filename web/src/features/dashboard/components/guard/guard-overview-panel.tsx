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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import {
  Activity,
  CheckCircle2,
  KeyRound,
  PlugZap,
  Shield,
  ShieldAlert,
  ShieldCheck,
  XCircle,
} from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { IconBadge } from '@/components/ui/icon-badge'
import { Skeleton } from '@/components/ui/skeleton'
import {
  testRequestGuardJev,
  updateRequestGuardConfig,
} from '@/features/dashboard/api'
import {
  REQUEST_GUARD_DIMENSIONS,
  REQUEST_GUARD_PRIMARY_MODES,
  REQUEST_GUARD_QUERY_KEY,
  REQUEST_GUARD_SECOND_STAGE_MODES,
  extractHostLabel,
  formatPercent,
  formatScore,
} from '@/features/dashboard/lib/request-guard'
import type {
  RequestGuardConfig,
  RequestGuardConfigData,
  RequestGuardJevTestResult,
  RequestGuardMode,
  RequestGuardOverviewData,
  RequestGuardSecondStageMode,
} from '@/features/dashboard/types'
import { cn } from '@/lib/utils'

interface GuardOverviewPanelProps {
  overviewData?: RequestGuardOverviewData
  configData?: RequestGuardConfigData
  loading: boolean
}

export function GuardOverviewPanel({
  overviewData,
  configData,
  loading,
}: GuardOverviewPanelProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [confirmEnforceOpen, setConfirmEnforceOpen] = useState(false)
  const [testResult, setTestResult] =
    useState<RequestGuardJevTestResult | null>(null)

  const canEdit = Boolean(configData?.can_edit ?? overviewData?.can_edit)
  const config = configData?.config
  const overview = overviewData?.overview
  const circuit = configData?.jev_circuit ?? overviewData?.jev_circuit

  const currentPrimaryMode: RequestGuardMode =
    config && !config.enabled
      ? 'off'
      : (config?.mode ?? overviewData?.mode ?? 'enforce')

  const currentSecondStageMode: RequestGuardSecondStageMode =
    config && !config.second_stage_enabled
      ? 'off'
      : (config?.second_stage_mode ??
        overviewData?.second_stage_mode ??
        'shadow_async')

  const keyConfigured =
    configData?.jev_api_key_configured ??
    overviewData?.jev_api_key_configured ??
    false
  const keySource =
    configData?.jev_api_key_source ?? overviewData?.jev_api_key_source ?? ''
  const keyMasked =
    configData?.jev_api_key_masked ?? overviewData?.jev_api_key_masked ?? ''
  const providers =
    configData?.jev_providers ?? overviewData?.jev_providers ?? []
  const enabledProviders = providers.filter(
    (p) => p.enabled && p.api_key_configured
  )

  const modeMutation = useMutation({
    mutationFn: (nextConfig: RequestGuardConfig) =>
      updateRequestGuardConfig(nextConfig),
    onSuccess: (res) => {
      if (!res.success) return
      toast.success(t('Request guard mode updated'))
      void queryClient.invalidateQueries({ queryKey: REQUEST_GUARD_QUERY_KEY })
    },
  })

  const jevTestMutation = useMutation({
    mutationFn: () => testRequestGuardJev(),
    onSuccess: (res) => {
      if (!res.success || !res.data) return
      setTestResult(res.data.result)
      if (res.data.result.ok) {
        toast.success(
          t('Jev connectivity check passed ({{ms}}ms)', {
            ms: res.data.result.latency_ms,
          })
        )
      } else {
        toast.error(
          t('Jev connectivity check failed: {{error}}', {
            error: res.data.result.error || t('Unknown error'),
          })
        )
      }
      void queryClient.invalidateQueries({ queryKey: REQUEST_GUARD_QUERY_KEY })
    },
  })

  const handlePrimaryModeChange = (mode: RequestGuardMode) => {
    if (!canEdit || !config || mode === currentPrimaryMode) return
    const nextConfig: RequestGuardConfig = {
      ...config,
      enabled: mode !== 'off',
      mode,
    }
    modeMutation.mutate(nextConfig)
  }

  const applySecondStageMode = (mode: RequestGuardSecondStageMode) => {
    if (!canEdit || !config) return
    const nextConfig: RequestGuardConfig = {
      ...config,
      second_stage_enabled: mode !== 'off',
      second_stage_mode: mode,
    }
    modeMutation.mutate(nextConfig)
  }

  const handleSecondStageModeChange = (mode: RequestGuardSecondStageMode) => {
    if (!canEdit || !config || mode === currentSecondStageMode) return
    if (mode === 'enforce') {
      setConfirmEnforceOpen(true)
      return
    }
    applySecondStageMode(mode)
  }

  const keySourceLabel = (source: string): string => {
    if (source === 'providers') {
      return t('{{count}} upstream pool', { count: enabledProviders.length })
    }
    if (source === 'option') return t('Saved in DB')
    if (source === 'env') return t('From ENV')
    return t('Configured')
  }

  const primaryModeButtonVariant = (
    active: boolean,
    mode: RequestGuardMode
  ): 'default' | 'secondary' | 'ghost' => {
    if (!active) return 'ghost'
    return mode === 'enforce' ? 'default' : 'secondary'
  }

  const secondStageModeButtonVariant = (
    active: boolean,
    mode: RequestGuardSecondStageMode
  ): 'destructive' | 'secondary' | 'ghost' => {
    if (!active) return 'ghost'
    return mode === 'enforce' ? 'destructive' : 'secondary'
  }

  const providerDotClass = (
    enabled: boolean,
    configured: boolean,
    circuitOpen?: boolean
  ): string => {
    if (!enabled || !configured) return 'bg-muted-foreground/40'
    if (circuitOpen) return 'bg-destructive'
    return 'bg-emerald-500'
  }

  const statItems = [
    {
      key: 'blocked',
      title: t('Blocked requests'),
      value: overview?.blocked_count ?? 0,
      valueClassName: overview?.blocked_count ? 'text-destructive' : undefined,
      hint: t('Rate limited: {{rate}} · Jev blocked: {{jev}}', {
        rate: overview?.rate_limited_count ?? 0,
        jev: overview?.second_stage_block_count ?? 0,
      }),
    },
    {
      key: 'gray',
      title: t('Gray-zone tagged'),
      value: overview?.gray_tagged_count ?? 0,
      valueClassName: overview?.gray_tagged_count ? 'text-warning' : undefined,
      hint: t('Total guard events: {{count}}', {
        count: overview?.total_events ?? 0,
      }),
    },
    {
      key: 'shadow',
      title: t('Shadow flags'),
      value: overview?.shadow_flag_count ?? 0,
      valueClassName: overview?.shadow_flag_count ? 'text-warning' : undefined,
      hint: t('Jev reviewed: {{count}}', {
        count: overview?.second_stage_total_count ?? 0,
      }),
    },
    {
      key: 'empty502',
      title: t('Empty 502 cooldown'),
      value: overview?.empty_502_cooldown_count ?? 0,
      valueClassName: overview?.empty_502_cooldown_count
        ? 'text-destructive'
        : undefined,
      hint: t('Fingerprint repeat: {{fp}} · Retry capped: {{cap}}', {
        fp: overview?.empty_502_fingerprint_count ?? 0,
        cap: overview?.empty_502_retry_capped_count ?? 0,
      }),
    },
    {
      key: 'cache',
      title: t('Jev cache hit rate'),
      value: formatPercent(overview?.second_stage_cache_hit_rate),
      hint: t('{{cached}} / {{total}} cached', {
        cached: overview?.second_stage_cached_count ?? 0,
        total: overview?.second_stage_total_count ?? 0,
      }),
    },
    {
      key: 'latency',
      title: t('Jev P95 latency'),
      value: `${overview?.second_stage_latency_p95_ms ?? 0}ms`,
      hint: t('P50: {{p50}}ms · Uncached P95: {{uncached}}ms', {
        p50: overview?.second_stage_latency_p50_ms ?? 0,
        uncached: overview?.second_stage_uncached_p95_ms ?? 0,
      }),
    },
  ]

  const totalReviewed = overview?.second_stage_total_count ?? 0
  const maxDimHits = Math.max(
    1,
    ...(overview?.dimensions ?? []).map((d) =>
      Math.max(d.hit_count, d.high_count)
    )
  )

  return (
    <div className='space-y-3 sm:space-y-4'>
      {/* Mode switch & Jev health card */}
      <div className='grid gap-3 lg:grid-cols-12'>
        {/* Primary + Second-stage mode quick switchers */}
        <div className='rounded-lg border p-3 sm:p-4 lg:col-span-7'>
          <div className='mb-3 flex flex-wrap items-center justify-between gap-2'>
            <div className='flex items-center gap-2'>
              <IconBadge tone='primary' size='sm'>
                <Shield />
              </IconBadge>
              <span className='text-sm font-semibold'>
                {t('Guard Mode Control')}
              </span>
            </div>
            {!canEdit && (
              <Badge variant='outline' className='text-xs'>
                {t('Read-only (Root required to edit)')}
              </Badge>
            )}
          </div>

          <div className='space-y-3'>
            <div className='flex flex-col gap-1.5 sm:flex-row sm:items-center sm:justify-between'>
              <div>
                <div className='text-xs font-medium'>
                  {t('Stage 1 Screening Mode')}
                </div>
                <div className='text-muted-foreground text-xs'>
                  {t(
                    REQUEST_GUARD_PRIMARY_MODES.find(
                      (m) => m.value === currentPrimaryMode
                    )?.descKey ?? ''
                  )}
                </div>
              </div>
              <div className='inline-flex shrink-0 items-center gap-1 rounded-md border p-0.5'>
                {REQUEST_GUARD_PRIMARY_MODES.map((m) => {
                  const active = currentPrimaryMode === m.value
                  return (
                    <Button
                      key={m.value}
                      type='button'
                      size='sm'
                      variant={primaryModeButtonVariant(active, m.value)}
                      className='h-7 px-2.5 text-xs'
                      disabled={!canEdit || modeMutation.isPending || !config}
                      onClick={() => handlePrimaryModeChange(m.value)}
                    >
                      {t(m.labelKey)}
                    </Button>
                  )
                })}
              </div>
            </div>

            <div className='border-t pt-3'>
              <div className='flex flex-col gap-1.5 sm:flex-row sm:items-center sm:justify-between'>
                <div>
                  <div className='text-xs font-medium'>
                    {t('Stage 2 Jev Review Mode')}
                  </div>
                  <div className='text-muted-foreground text-xs'>
                    {t(
                      REQUEST_GUARD_SECOND_STAGE_MODES.find(
                        (m) => m.value === currentSecondStageMode
                      )?.descKey ?? ''
                    )}
                  </div>
                </div>
                <div className='inline-flex shrink-0 flex-wrap items-center gap-1 rounded-md border p-0.5'>
                  {REQUEST_GUARD_SECOND_STAGE_MODES.map((m) => {
                    const active = currentSecondStageMode === m.value
                    return (
                      <Button
                        key={m.value}
                        type='button'
                        size='sm'
                        variant={secondStageModeButtonVariant(active, m.value)}
                        className='h-7 px-2.5 text-xs'
                        disabled={!canEdit || modeMutation.isPending || !config}
                        onClick={() => handleSecondStageModeChange(m.value)}
                      >
                        {t(m.labelKey)}
                      </Button>
                    )
                  })}
                </div>
              </div>
            </div>
          </div>
        </div>

        {/* Jev API Key status & connectivity probe */}
        <div className='rounded-lg border p-3 sm:p-4 lg:col-span-5'>
          <div className='mb-3 flex flex-wrap items-center justify-between gap-2'>
            <div className='flex items-center gap-2'>
              <IconBadge tone={keyConfigured ? 'success' : 'warning'} size='sm'>
                <KeyRound />
              </IconBadge>
              <span className='text-sm font-semibold'>
                {t('Jev Second-Stage Status')}
              </span>
            </div>
            <Button
              type='button'
              variant='outline'
              size='sm'
              className='h-7 text-xs'
              disabled={jevTestMutation.isPending || !keyConfigured}
              onClick={() => jevTestMutation.mutate()}
            >
              <PlugZap
                className={cn(
                  'size-3.5',
                  jevTestMutation.isPending && 'animate-pulse'
                )}
              />
              {jevTestMutation.isPending
                ? t('Testing...')
                : t('Connectivity Check')}
            </Button>
          </div>

          <div className='space-y-2 text-xs'>
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <span className='text-muted-foreground'>{t('Jev API Key')}</span>
              {keyConfigured ? (
                <div className='flex items-center gap-1.5'>
                  <code className='bg-muted rounded px-1.5 py-0.5 font-mono text-xs'>
                    {keyMasked || '***'}
                  </code>
                  <Badge variant='secondary' className='text-[11px]'>
                    {keySourceLabel(keySource)}
                  </Badge>
                </div>
              ) : (
                <Badge variant='warning'>{t('Not configured')}</Badge>
              )}
            </div>

            <div className='flex flex-wrap items-center justify-between gap-2'>
              <span className='text-muted-foreground'>
                {t('Circuit Breaker')}
              </span>
              {circuit?.open && (
                <Badge variant='destructive'>
                  {t('All upstreams open (failures: {{count}})', {
                    count: circuit.consecutive_failures,
                  })}
                </Badge>
              )}
              {!circuit?.open && (circuit?.open_providers ?? 0) > 0 && (
                <Badge variant='warning'>
                  {t('{{healthy}}/{{total}} healthy ({{open}} tripped)', {
                    healthy: circuit?.healthy_providers ?? 0,
                    total: circuit?.total_providers ?? 0,
                    open: circuit?.open_providers ?? 0,
                  })}
                </Badge>
              )}
              {!circuit?.open && (circuit?.open_providers ?? 0) === 0 && (
                <Badge variant='outline' className='gap-1'>
                  <ShieldCheck className='size-3 text-emerald-500' />
                  {(circuit?.total_providers ?? 0) > 1
                    ? t('{{count}}/{{count}} Healthy', {
                        count: circuit?.total_providers ?? 0,
                      })
                    : t('Healthy')}
                </Badge>
              )}
            </div>

            {providers.length > 0 && (
              <div className='space-y-1 pt-1'>
                {providers.slice(0, 4).map((p, idx) => (
                  <div
                    key={p.id}
                    className='bg-muted/30 flex items-center justify-between gap-2 rounded px-2 py-1 text-[11px]'
                  >
                    <div className='flex min-w-0 items-center gap-1.5'>
                      <span
                        className={cn(
                          'size-1.5 shrink-0 rounded-full',
                          providerDotClass(
                            p.enabled,
                            p.api_key_configured,
                            p.circuit?.open
                          )
                        )}
                      />
                      <span className='text-muted-foreground font-mono'>
                        #{idx + 1}
                      </span>
                      <span className='truncate font-medium'>{p.name}</span>
                      <span className='text-muted-foreground hidden truncate font-mono sm:inline'>
                        {extractHostLabel(p.resolved_endpoint)}
                      </span>
                    </div>
                    <code className='text-muted-foreground shrink-0 font-mono'>
                      {p.api_key_configured
                        ? p.api_key_masked || '***'
                        : t('No key')}
                    </code>
                  </div>
                ))}
                {providers.length > 4 && (
                  <div className='text-muted-foreground text-right text-[11px]'>
                    {t('+{{count}} more upstreams', {
                      count: providers.length - 4,
                    })}
                  </div>
                )}
              </div>
            )}

            <div className='flex flex-wrap items-center justify-between gap-2'>
              <span className='text-muted-foreground'>{t('Timeout')}</span>
              <span className='font-mono tabular-nums'>
                {config?.second_stage_timeout_ms ?? 2000}ms ·{' '}
                {config?.second_stage_model ?? 'jev-latest'}
              </span>
            </div>

            {testResult && (
              <div
                className={cn(
                  'mt-2 rounded-md border px-2.5 py-2 text-xs',
                  testResult.ok
                    ? 'border-emerald-500/30 bg-emerald-500/5'
                    : 'border-destructive/30 bg-destructive/5'
                )}
              >
                <div className='flex items-center justify-between gap-2 font-medium'>
                  <span className='flex items-center gap-1.5'>
                    {testResult.ok ? (
                      <CheckCircle2 className='size-3.5 text-emerald-500' />
                    ) : (
                      <XCircle className='text-destructive size-3.5' />
                    )}
                    {testResult.ok
                      ? t('Connected ({{ms}}ms)', { ms: testResult.latency_ms })
                      : t('Check failed ({{ms}}ms)', {
                          ms: testResult.latency_ms,
                        })}
                  </span>
                  {testResult.risk_level && (
                    <Badge variant='outline' className='text-[11px]'>
                      {testResult.risk_level}
                    </Badge>
                  )}
                </div>
                {testResult.error ? (
                  <p className='text-destructive mt-1 break-all'>
                    {testResult.error}
                  </p>
                ) : (
                  <p className='text-muted-foreground mt-1 tabular-nums'>
                    {testResult.provider_name
                      ? `${testResult.provider_name} · `
                      : ''}
                    {t('Tokens: {{in}} in / {{out}} out · Model: {{model}}', {
                      in: testResult.input_tokens ?? 0,
                      out: testResult.output_tokens ?? 0,
                      model: testResult.response_model || testResult.model,
                    })}
                  </p>
                )}
              </div>
            )}
          </div>
        </div>
      </div>

      {/* 6 KPI Stat Cards */}
      <div className='grid grid-cols-2 gap-2 sm:gap-3 lg:grid-cols-3 xl:grid-cols-6'>
        {statItems.map((item) => (
          <div key={item.key} className='rounded-lg border px-3 py-2.5 sm:px-4'>
            <div className='text-muted-foreground text-xs'>{item.title}</div>
            {loading ? (
              <Skeleton className='mt-1.5 h-7 w-16' />
            ) : (
              <div
                className={cn(
                  'mt-0.5 text-xl font-semibold tabular-nums sm:text-2xl',
                  item.valueClassName
                )}
              >
                {item.value}
              </div>
            )}
            <div className='text-muted-foreground mt-0.5 truncate text-xs'>
              {loading ? '' : item.hint}
            </div>
          </div>
        ))}
      </div>

      {/* 4-Dimension Hit Distribution */}
      <div className='rounded-lg border p-3 sm:p-4'>
        <div className='mb-3 flex flex-wrap items-center justify-between gap-2'>
          <div className='flex items-center gap-2'>
            <IconBadge tone='warning' size='sm'>
              <Activity />
            </IconBadge>
            <span className='text-sm font-semibold'>
              {t('Jev 4-Dimension Hit Distribution')}
            </span>
          </div>
          <span className='text-muted-foreground text-xs'>
            {t('Evaluated against active thresholds · {{count}} Jev reviews', {
              count: totalReviewed,
            })}
          </span>
        </div>

        {loading ? (
          <div className='grid gap-3 sm:grid-cols-2 lg:grid-cols-4'>
            {REQUEST_GUARD_DIMENSIONS.map((d) => (
              <Skeleton key={d.key} className='h-20 w-full rounded-md' />
            ))}
          </div>
        ) : (
          <div className='grid gap-3 sm:grid-cols-2 lg:grid-cols-4'>
            {REQUEST_GUARD_DIMENSIONS.map((dimMeta) => {
              const stat = overview?.dimensions?.find(
                (d) => d.key === dimMeta.key
              )
              const hitCount = stat?.hit_count ?? 0
              const highCount = stat?.high_count ?? 0
              const midCount = stat?.mid_count ?? 0
              const threshold = stat?.threshold ?? dimMeta.calibratedDefault
              const barPct =
                totalReviewed > 0
                  ? Math.min(100, Math.round((hitCount / maxDimHits) * 100))
                  : 0

              return (
                <div
                  key={dimMeta.key}
                  className='bg-muted/20 rounded-md border p-3'
                >
                  <div className='flex items-center justify-between gap-2'>
                    <span className='text-xs font-semibold'>
                      {t(dimMeta.labelKey)}
                    </span>
                    <Badge variant='outline' className='font-mono text-[11px]'>
                      {threshold > 0
                        ? `≥ ${formatScore(threshold)}`
                        : t('Disabled')}
                    </Badge>
                  </div>
                  <div className='mt-2 flex items-baseline justify-between'>
                    <span className='text-xl font-semibold tabular-nums'>
                      {hitCount}
                    </span>
                    <span className='text-muted-foreground text-[11px] tabular-nums'>
                      {t('Avg {{avg}} · Max {{max}}', {
                        avg: formatScore(stat?.avg_score),
                        max: formatScore(stat?.max_score),
                      })}
                    </span>
                  </div>
                  <div className='bg-muted mt-2 h-1.5 w-full overflow-hidden rounded-full'>
                    <div
                      className={cn(
                        'h-full rounded-full transition-all',
                        dimMeta.barClassName
                      )}
                      style={{ width: `${barPct}%` }}
                    />
                  </div>
                  <div className='text-muted-foreground mt-1.5 flex items-center justify-between text-[11px] tabular-nums'>
                    <span>{t('≥0.70: {{n}}', { n: highCount })}</span>
                    <span>{t('0.40–0.70: {{n}}', { n: midCount })}</span>
                  </div>
                </div>
              )
            })}
          </div>
        )}
      </div>

      {/* Confirmation dialog before enabling Jev enforce mode */}
      <AlertDialog
        open={confirmEnforceOpen}
        onOpenChange={setConfirmEnforceOpen}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle className='flex items-center gap-2'>
              <ShieldAlert className='text-destructive size-5' />
              {t('Enable Jev Enforce Mode?')}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t(
                'In Enforce mode, requests hitting Jev second-stage thresholds will be synchronously blocked (HTTP 403, unbilled). Confirm your Jev API Key is healthy and thresholds are calibrated.'
              )}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t('Cancel')}</AlertDialogCancel>
            <AlertDialogAction
              variant='destructive'
              onClick={() => {
                setConfirmEnforceOpen(false)
                applySecondStageMode('enforce')
              }}
            >
              {t('Switch to Enforce')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}
