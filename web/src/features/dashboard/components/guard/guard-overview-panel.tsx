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
  AlertTriangle,
  CheckCircle2,
  PlugZap,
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
  formatPercent,
  formatScore,
  primaryModeBadgeMeta,
  secondStageModeBadgeMeta,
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

  const totalProviders =
    circuit?.total_providers ?? (keyConfigured ? 1 : 0)
  const openProviders = circuit?.open_providers ?? (circuit?.open ? 1 : 0)
  const healthyProviders =
    circuit?.healthy_providers ??
    Math.max(0, totalProviders - openProviders)

  const isTrialMode =
    currentSecondStageMode === 'shadow_async' ||
    currentSecondStageMode === 'shadow_sync'
  const aiActive = currentSecondStageMode !== 'off'
  const aiAllDown =
    aiActive && (!keyConfigured || Boolean(circuit?.open))
  const aiPartialDown =
    aiActive && !aiAllDown && openProviders > 0
  const allOff =
    currentPrimaryMode === 'off' && currentSecondStageMode === 'off'

  const modeMutation = useMutation({
    mutationFn: (nextConfig: RequestGuardConfig) =>
      updateRequestGuardConfig(nextConfig),
    onSuccess: (res) => {
      if (!res.success) return
      toast.success(t('Guard mode updated'))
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
          t('AI service connected ({{ms}}ms)', {
            ms: res.data.result.latency_ms,
          })
        )
      } else {
        toast.error(
          t('AI connectivity test failed: {{error}}', {
            error: res.data.result.error || t('Unknown error'),
          })
        )
      }
      void queryClient.invalidateQueries({ queryKey: REQUEST_GUARD_QUERY_KEY })
    },
  })

  const handlePrimaryModeChange = (mode: RequestGuardMode) => {
    if (!canEdit || !config || mode === currentPrimaryMode) return
    modeMutation.mutate({
      ...config,
      enabled: mode !== 'off',
      mode,
    })
  }

  const applySecondStageMode = (mode: RequestGuardSecondStageMode) => {
    if (!canEdit || !config) return
    modeMutation.mutate({
      ...config,
      second_stage_enabled: mode !== 'off',
      second_stage_mode: mode,
    })
  }

  const handleSecondStageModeChange = (mode: RequestGuardSecondStageMode) => {
    if (!canEdit || !config || mode === currentSecondStageMode) return
    if (mode === 'enforce') {
      setConfirmEnforceOpen(true)
      return
    }
    applySecondStageMode(mode)
  }

  const p95Ms = overview?.second_stage_latency_p95_ms ?? 0
  const p50Ms = overview?.second_stage_latency_p50_ms ?? 0
  const totalReviewed = overview?.second_stage_total_count ?? 0

  // Top hero status banner content
  const banner = (() => {
    if (aiAllDown) {
      return {
        tone: 'error' as const,
        headline: !keyConfigured
          ? t('AI review key is not configured (requests pass through)')
          : t('AI review service is unavailable (auto-bypassed, users unaffected)'),
        sub: !keyConfigured
          ? t(
              'Rule filtering is still running. Add an official key or third-party pool in the config tab to activate AI review.'
            )
          : t(
              'All AI nodes tripped after consecutive failures. Rule filtering is still active; test connectivity or add a backup key.'
            ),
      }
    }
    if (aiPartialDown) {
      return {
        tone: 'warn' as const,
        headline: t(
          'Guard is running, but {{open}} of {{total}} AI nodes tripped',
          { open: openProviders, total: totalProviders }
        ),
        sub: t(
          'Traffic has failed over to healthy backup nodes. Check the failed key or pool when convenient.'
        ),
      }
    }
    if (allOff) {
      return {
        tone: 'warn' as const,
        headline: t('All request guards are turned off'),
        sub: t(
          'No requests are being checked or blocked right now. Enable Rule Filtering or AI Review below to restore protection.'
        ),
      }
    }
    if (currentSecondStageMode === 'enforce') {
      return {
        tone: 'ok' as const,
        headline:
          currentPrimaryMode === 'enforce'
            ? t('Both defense lines are actively blocking · System healthy')
            : t('AI review is actively blocking · Rule filter is {{state}}', {
                state:
                  currentPrimaryMode === 'observe'
                    ? t('log only')
                    : t('off'),
              }),
        sub: t(
          'Violations and high-risk abuse are rejected immediately (HTTP 403, unbilled). AI response speed: {{ms}}ms.',
          { ms: p95Ms }
        ),
      }
    }
    if (isTrialMode) {
      return {
        tone: 'ok' as const,
        headline: t(
          'Guard running normally · AI review is in Trial Run (log only, no block)'
        ),
        sub:
          currentPrimaryMode === 'enforce'
            ? t(
                'Rule filtering is blocking blacklists and abnormal retries; AI is scoring suspicious requests in the background ({{ms}}ms, not blocking users).',
                { ms: p95Ms }
              )
            : t(
                'Both lines are currently observing without rejecting any requests ({{ms}}ms).',
                { ms: p95Ms }
              ),
      }
    }
    return {
      tone: 'ok' as const,
      headline: t('Only Rule Filtering is enabled · AI Review is off'),
      sub: t(
        'Currently blocking blacklists and abnormal empty-response retries only. Enable Trial Run below to let AI detect jailbreaks, NSFW, and bulk scraping.'
      ),
    }
  })()

  const bannerHealthBadge = (() => {
    if (!keyConfigured) {
      return {
        label: t('AI Key Missing'),
        variant: 'destructive' as const,
      }
    }
    if (circuit?.open) {
      return {
        label: t('AI Nodes {{h}}/{{t}} Fault', {
          h: healthyProviders,
          t: totalProviders,
        }),
        variant: 'destructive' as const,
      }
    }
    if (openProviders > 0) {
      return {
        label: t('AI Nodes {{h}}/{{t}} Degraded', {
          h: healthyProviders,
          t: totalProviders,
        }),
        variant: 'warning' as const,
      }
    }
    return {
      label:
        p95Ms > 0
          ? t('AI Nodes {{h}}/{{t}} Healthy · {{ms}}ms', {
              h: healthyProviders,
              t: totalProviders,
              ms: p95Ms,
            })
          : t('AI Nodes {{h}}/{{t}} Healthy', {
              h: healthyProviders,
              t: totalProviders,
            }),
      variant: 'outline' as const,
    }
  })()

  const primaryBadge = primaryModeBadgeMeta(currentPrimaryMode)
  const secondStageBadge = secondStageModeBadgeMeta(currentSecondStageMode)

  const blockedRuleAndList = overview?.blocked_count ?? 0
  const blockedAI = overview?.second_stage_block_count ?? 0
  const blockedRateLimit = overview?.rate_limited_count ?? 0
  const blockedTotal = blockedRuleAndList + blockedRateLimit
  const ruleOnlyBlocked = Math.max(0, blockedRuleAndList - blockedAI)

  const aiHighRiskCount = isTrialMode
    ? (overview?.shadow_flag_count ?? 0)
    : (overview?.second_stage_block_count ?? 0)

  let aiSpeedValue = t('No data')
  let aiSpeedHint = t('Waiting for first AI review sample')
  if (aiAllDown) {
    aiSpeedValue = t('Unavailable')
    aiSpeedHint = t('Auto-bypassed so normal users are unaffected')
  } else if (p95Ms > 0) {
    aiSpeedValue = `${p95Ms}ms`
    aiSpeedHint = t('95% finish within {{sec}}s (median {{p50}}ms)', {
      sec: Math.max(0.1, Math.round(p95Ms / 100) / 10).toFixed(1),
      p50: p50Ms,
    })
  }

  const kpiCards = [
    {
      key: 'blocked',
      label: t('Actually Blocked'),
      tag: blockedTotal > 0 ? t('Active') : t('0 Rejected'),
      tagVariant: (blockedTotal > 0 ? 'destructive' : 'secondary') as
        | 'destructive'
        | 'secondary',
      emphasis: true,
      value: t('{{n}} reqs', { n: blockedTotal.toLocaleString() }),
      valueClass: blockedTotal > 0 ? 'text-destructive' : undefined,
      hint: t('Rules/Blacklist {{rule}} · AI {{ai}} · Limit/502 {{rl}}', {
        rule: ruleOnlyBlocked,
        ai: blockedAI,
        rl: blockedRateLimit,
      }),
    },
    {
      key: 'ai_high_risk',
      label: t('AI Flagged High-Risk'),
      tag: isTrialMode ? t('Trial · Not Blocked') : t('Blocked'),
      tagVariant: (isTrialMode ? 'warning' : 'destructive') as
        | 'warning'
        | 'destructive',
      emphasis: isTrialMode && aiHighRiskCount > 0,
      value: t('{{n}} reqs', { n: aiHighRiskCount.toLocaleString() }),
      valueClass: aiHighRiskCount > 0 ? 'text-warning' : undefined,
      hint: isTrialMode
        ? t('Flagged for human review only; all passed through')
        : t('Synchronously rejected (HTTP 403, unbilled)'),
    },
    {
      key: 'ai_reviewed',
      label: t('AI Reviews Run'),
      tag: t('Cache saved {{pct}}', {
        pct: formatPercent(overview?.second_stage_cache_hit_rate),
      }),
      tagVariant: 'secondary' as const,
      emphasis: false,
      value: t('{{n}} times', { n: totalReviewed.toLocaleString() }),
      hint: t('Selected from {{gray}} suspicious requests', {
        gray: (overview?.gray_tagged_count ?? 0).toLocaleString(),
      }),
    },
    {
      key: 'ai_speed',
      label: t('AI Review Speed'),
      tag: aiAllDown ? t('Fault') : t('Healthy'),
      tagVariant: (aiAllDown ? 'destructive' : 'outline') as
        | 'destructive'
        | 'outline',
      emphasis: false,
      value: aiSpeedValue,
      valueClass: aiAllDown ? 'text-destructive' : undefined,
      hint: aiSpeedHint,
    },
  ]

  const maxDimHits = Math.max(
    1,
    ...(overview?.dimensions ?? []).map((d) => d.hit_count)
  )

  return (
    <div className='space-y-3 sm:space-y-4'>
      {/* 1. Hero One-Glance Status Banner */}
      <div
        className={cn(
          'rounded-lg border p-3.5 sm:p-4',
          banner.tone === 'error' &&
            'border-destructive/60 bg-destructive/5',
          banner.tone === 'warn' &&
            'border-amber-500/50 bg-amber-500/5',
          banner.tone === 'ok' &&
            'border-emerald-500/35 bg-emerald-500/5'
        )}
      >
        <div className='flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between'>
          <div className='flex min-w-0 items-start gap-2.5'>
            {banner.tone === 'error' && (
              <XCircle className='text-destructive mt-0.5 size-5 shrink-0' />
            )}
            {banner.tone === 'warn' && (
              <AlertTriangle className='mt-0.5 size-5 shrink-0 text-amber-500' />
            )}
            {banner.tone === 'ok' && (
              <ShieldCheck className='mt-0.5 size-5 shrink-0 text-emerald-500' />
            )}
            <div className='min-w-0 space-y-0.5'>
              <p className='text-sm font-semibold sm:text-base'>
                {banner.headline}
              </p>
              <p className='text-muted-foreground text-xs sm:text-[13px]'>
                {banner.sub}
              </p>
            </div>
          </div>

          <div className='flex shrink-0 flex-wrap items-center gap-2'>
            <Badge variant={bannerHealthBadge.variant} className='tabular-nums'>
              {bannerHealthBadge.label}
            </Badge>
            <Button
              type='button'
              variant='outline'
              size='sm'
              className='h-8 text-xs'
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
                : t('Test AI Connection')}
            </Button>
          </div>
        </div>

        {testResult && (
          <div
            className={cn(
              'mt-3 flex flex-wrap items-center justify-between gap-2 rounded-md border px-3 py-1.5 text-xs',
              testResult.ok
                ? 'border-emerald-500/30 bg-background/80'
                : 'border-destructive/40 bg-background/80'
            )}
          >
            <span className='flex items-center gap-1.5 font-medium'>
              {testResult.ok ? (
                <CheckCircle2 className='size-3.5 text-emerald-500' />
              ) : (
                <XCircle className='text-destructive size-3.5' />
              )}
              {testResult.ok
                ? t('Connection OK: {{name}} responded in {{ms}}ms', {
                    name: testResult.provider_name || t('Default AI Node'),
                    ms: testResult.latency_ms,
                  })
                : t('Connection failed: {{error}}', {
                    error: testResult.error || t('Unknown error'),
                  })}
            </span>
            {testResult.ok && (
              <span className='text-muted-foreground tabular-nums'>
                {t('Model: {{model}}', {
                  model: testResult.response_model || testResult.model,
                })}
              </span>
            )}
          </div>
        )}
      </div>

      {/* 2. Two Defense-Line Control Cards (Side by Side) */}
      <div className='grid gap-3 lg:grid-cols-2'>
        {/* Line 1: Fast Rule Filtering */}
        <div className='flex flex-col gap-2.5 rounded-lg border p-3.5 sm:p-4'>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <span className='text-sm font-semibold'>
              {t('Line 1: Fast Rule Filtering')}
            </span>
            <Badge variant={primaryBadge.variant}>
              {t(primaryBadge.labelKey)}
            </Badge>
          </div>
          <p className='text-muted-foreground text-xs leading-relaxed'>
            {t(
              REQUEST_GUARD_PRIMARY_MODES.find(
                (m) => m.value === currentPrimaryMode
              )?.descKey ?? ''
            )}
          </p>
          <div className='mt-auto flex flex-wrap items-center gap-1.5 pt-1'>
            {REQUEST_GUARD_PRIMARY_MODES.map((m) => {
              const active = currentPrimaryMode === m.value
              return (
                <Button
                  key={m.value}
                  type='button'
                  size='sm'
                  variant={active ? 'default' : 'outline'}
                  className='h-7 px-3 text-xs'
                  disabled={!canEdit || modeMutation.isPending || !config}
                  onClick={() => handlePrimaryModeChange(m.value)}
                >
                  {t(m.plainLabelKey)}
                </Button>
              )
            })}
            {!canEdit && (
              <Badge variant='secondary' className='ml-auto text-[11px]'>
                {t('Read-only (Root only)')}
              </Badge>
            )}
          </div>
        </div>

        {/* Line 2: AI Content Review (Jev) */}
        <div className='flex flex-col gap-2.5 rounded-lg border p-3.5 sm:p-4'>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <span className='text-sm font-semibold'>
              {t('Line 2: AI Content Review (Jev)')}
            </span>
            <Badge variant={secondStageBadge.variant}>
              {t(secondStageBadge.labelKey)}
            </Badge>
          </div>
          <p className='text-muted-foreground text-xs leading-relaxed'>
            {t(
              'Uses AI to catch jailbreaks, explicit NSFW, high-risk abuse, and bulk scraping. Trial Run is recommended for 1–2 days before switching to Full Blocking.'
            )}
          </p>
          <div className='mt-auto flex flex-wrap items-center gap-1.5 pt-1'>
            {REQUEST_GUARD_SECOND_STAGE_MODES.map((m) => {
              const active = currentSecondStageMode === m.value
              let variant: 'outline' | 'destructive' | 'default' = 'outline'
              if (active) {
                variant = m.value === 'enforce' ? 'destructive' : 'default'
              }
              return (
                <Button
                  key={m.value}
                  type='button'
                  size='sm'
                  variant={variant}
                  className='h-7 px-3 text-xs'
                  disabled={!canEdit || modeMutation.isPending || !config}
                  onClick={() => handleSecondStageModeChange(m.value)}
                >
                  {t(m.plainLabelKey)}
                </Button>
              )
            })}
          </div>
        </div>
      </div>

      {/* 3. Four Plain-Language Effect KPI Cards */}
      <div className='grid grid-cols-2 gap-2.5 sm:gap-3 lg:grid-cols-4'>
        {kpiCards.map((card) => (
          <div
            key={card.key}
            className={cn(
              'rounded-lg border p-3 sm:p-3.5',
              card.emphasis && 'border-foreground/30 bg-muted/30'
            )}
          >
            <div className='flex items-center justify-between gap-2'>
              <span className='text-muted-foreground text-xs font-medium'>
                {card.label}
              </span>
              <Badge
                variant={card.tagVariant}
                className='h-5 shrink-0 px-1.5 text-[10px]'
              >
                {card.tag}
              </Badge>
            </div>
            {loading ? (
              <Skeleton className='mt-2 h-7 w-20' />
            ) : (
              <div
                className={cn(
                  'mt-1.5 text-xl font-bold tabular-nums sm:text-2xl',
                  card.valueClass
                )}
              >
                {card.value}
              </div>
            )}
            <div className='text-muted-foreground mt-1 text-[11px] leading-snug'>
              {loading ? '' : card.hint}
            </div>
          </div>
        ))}
      </div>

      {/* 4. Simplified 4 Risk Category Bars */}
      <div className='rounded-lg border p-3.5 sm:p-4'>
        <div className='mb-3 flex flex-wrap items-center justify-between gap-2'>
          <div className='flex items-center gap-2'>
            <IconBadge tone='warning' size='sm'>
              <Activity />
            </IconBadge>
            <span className='text-sm font-semibold'>
              {t('Risk Types Detected by AI')}
            </span>
          </div>
          <span className='text-muted-foreground text-xs'>
            {t('{{count}} AI reviews in the selected window', {
              count: totalReviewed,
            })}
          </span>
        </div>

        {loading ? (
          <div className='grid gap-3 sm:grid-cols-2 lg:grid-cols-4'>
            {REQUEST_GUARD_DIMENSIONS.map((d) => (
              <Skeleton key={d.key} className='h-24 w-full rounded-md' />
            ))}
          </div>
        ) : (
          <div className='grid gap-3 sm:grid-cols-2 lg:grid-cols-4'>
            {REQUEST_GUARD_DIMENSIONS.map((dimMeta) => {
              const stat = overview?.dimensions?.find(
                (d) => d.key === dimMeta.key
              )
              const hitCount = stat?.hit_count ?? 0
              const threshold = stat?.threshold ?? dimMeta.calibratedDefault
              const barPct =
                hitCount > 0
                  ? Math.max(4, Math.min(100, Math.round((hitCount / maxDimHits) * 100)))
                  : 0

              return (
                <div
                  key={dimMeta.key}
                  className='bg-muted/20 rounded-md border p-3'
                >
                  <div className='flex items-center justify-between gap-2'>
                    <span className='text-[13px] font-semibold'>
                      {t(dimMeta.shortLabelKey)}
                    </span>
                    <Badge
                      variant='outline'
                      className='text-muted-foreground font-mono text-[10px]'
                    >
                      {threshold > 0
                        ? t('Limit {{n}}', { n: formatScore(threshold) })
                        : t('Off')}
                    </Badge>
                  </div>
                  <p className='text-muted-foreground mt-0.5 text-[11px]'>
                    {t(dimMeta.plainDescKey)}
                  </p>
                  <div className='mt-2.5 flex items-baseline justify-between'>
                    <span className='text-xl font-bold tabular-nums'>
                      {hitCount.toLocaleString()}
                    </span>
                    <span className='text-muted-foreground text-[11px]'>
                      {t('over limit')}
                    </span>
                  </div>
                  <div className='bg-muted mt-1.5 h-1.5 w-full overflow-hidden rounded-full'>
                    <div
                      className={cn(
                        'h-full rounded-full transition-all',
                        dimMeta.barClassName
                      )}
                      style={{ width: `${barPct}%` }}
                    />
                  </div>
                </div>
              )
            })}
          </div>
        )}
      </div>

      {/* Confirmation dialog before switching AI review to Full Blocking */}
      <AlertDialog
        open={confirmEnforceOpen}
        onOpenChange={setConfirmEnforceOpen}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle className='flex items-center gap-2'>
              <ShieldAlert className='text-destructive size-5' />
              {t('Switch AI Review to Full Blocking?')}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t(
                'In Full Blocking mode, requests exceeding AI limits will be immediately rejected (HTTP 403, unbilled). Please confirm the AI connection is healthy and trial results look accurate.'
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
              {t('Confirm Full Blocking')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}
