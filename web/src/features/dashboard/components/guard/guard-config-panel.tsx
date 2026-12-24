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
  ArrowDown,
  ArrowUp,
  BookOpen,
  Clock,
  KeyRound,
  Lock,
  PlugZap,
  Plus,
  RotateCcw,
  Save,
  Server,
  Trash2,
} from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Slider } from '@/components/ui/slider'
import { Switch } from '@/components/ui/switch'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Textarea } from '@/components/ui/textarea'
import {
  testRequestGuardJev,
  updateRequestGuardConfig,
} from '@/features/dashboard/api'
import {
  REQUEST_GUARD_DIMENSIONS,
  REQUEST_GUARD_POLICY_ACTIONS,
  REQUEST_GUARD_PRIMARY_MODES,
  REQUEST_GUARD_QUERY_KEY,
  REQUEST_GUARD_SECOND_STAGE_MODES,
  createEmptySourcePolicy,
  formatIntListText,
  formatScore,
  formatStringListInline,
  formatStringListLines,
  normalizeJevEndpointPreview,
  parseIntListText,
  parseStringListInline,
  parseStringListLines,
} from '@/features/dashboard/lib/request-guard'
import type {
  RequestGuardConfig,
  RequestGuardConfigData,
  RequestGuardDimensionKey,
  RequestGuardJevCustomRule,
  RequestGuardJevProviderView,
  RequestGuardMode,
  RequestGuardPolicyAction,
  RequestGuardSecondStageMode,
  RequestGuardSourcePolicy,
} from '@/features/dashboard/types'
import { cn } from '@/lib/utils'

interface GuardConfigPanelProps {
  configData?: RequestGuardConfigData
  loading: boolean
  focusTarget?: 'kb' | null
  onFocusHandled?: () => void
}

type ConfigSubTab =
  | 'jev'
  | 'whitelist'
  | 'blacklist'
  | 'empty502'
  | 'policies'

interface JevProviderDraft {
  id: string
  name: string
  enabled: boolean
  base_url: string
  model: string
  api_key_input: string
  api_key_configured: boolean
  api_key_masked: string
  clear_api_key: boolean
  saved: boolean
  circuit_open?: boolean
  circuit_failures?: number
}

function toProviderDrafts(
  views: RequestGuardJevProviderView[] | undefined
): JevProviderDraft[] {
  return (views ?? []).map((p) => ({
    id: p.id,
    name: p.name,
    enabled: p.enabled,
    base_url: p.base_url,
    model: p.model,
    api_key_input: '',
    api_key_configured: p.api_key_configured,
    api_key_masked: p.api_key_masked,
    clear_api_key: false,
    saved: true,
    circuit_open: p.circuit?.open,
    circuit_failures: p.circuit?.consecutive_failures,
  }))
}

export function GuardConfigPanel({
  configData,
  loading,
  focusTarget,
  onFocusHandled,
}: GuardConfigPanelProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [subTab, setSubTab] = useState<ConfigSubTab>('jev')
  const [draft, setDraft] = useState<RequestGuardConfig | null>(null)
  const [peerIds, setPeerIds] = useState<string[]>([])
  const [policyIds, setPolicyIds] = useState<string[]>([])
  const [providerDrafts, setProviderDrafts] = useState<JevProviderDraft[]>([])
  const [providersDirty, setProvidersDirty] = useState(false)
  const [testingProviderId, setTestingProviderId] = useState<string | null>(
    null
  )
  const [jevKeyInput, setJevKeyInput] = useState('')
  const [clearJevKey, setClearJevKey] = useState(false)
  const [dirty, setDirty] = useState(false)
  const [newRuleDim, setNewRuleDim] =
    useState<RequestGuardDimensionKey>('bulk_distillation_task')
  const [newRulePolarity, setNewRulePolarity] = useState<'false' | 'true'>(
    'false'
  )
  const [newRuleText, setNewRuleText] = useState('')

  const canEdit = Boolean(configData?.can_edit)
  const serverConfig = configData?.config
  const serverProviders = configData?.jev_providers
  const defaultConfig = configData?.defaults

  const syncDraftWithKeys = (cfg: RequestGuardConfig) => {
    const cloned = structuredClone(cfg)
    setDraft(cloned)
    setPeerIds((cloned.second_stage_evidence_peer_nodes ?? []).map(() => crypto.randomUUID()))
    setPolicyIds(
      cloned.source_policies.map((_, i) => `pol-${Date.now()}-${i}`)
    )
  }

  useEffect(() => {
    if (serverConfig && !dirty) {
      syncDraftWithKeys(serverConfig)
    }
  }, [serverConfig, dirty])

  useEffect(() => {
    if (serverProviders && !providersDirty) {
      setProviderDrafts(toProviderDrafts(serverProviders))
    }
  }, [serverProviders, providersDirty])

  useEffect(() => {
    if (focusTarget === 'kb') {
      setSubTab('jev')
      const timer = window.setTimeout(() => {
        document
          .querySelector('#guard-kb-section')
          ?.scrollIntoView({ behavior: 'smooth', block: 'center' })
        onFocusHandled?.()
      }, 80)
      return () => window.clearTimeout(timer)
    }
    return undefined
  }, [focusTarget, onFocusHandled])

  const saveMutation = useMutation({
    mutationFn: () => {
      if (!draft) throw new Error('Config not loaded')
      return updateRequestGuardConfig({
        ...draft,
        jev_api_key: jevKeyInput.trim() ? jevKeyInput.trim() : undefined,
        clear_jev_api_key: clearJevKey || undefined,
        jev_providers: providersDirty
          ? providerDrafts.map((p) => ({
              id: p.id,
              name: p.name.trim(),
              enabled: p.enabled,
              base_url: p.base_url.trim(),
              model: p.model.trim(),
              api_key: p.api_key_input.trim(),
              clear_api_key: p.clear_api_key || undefined,
            }))
          : undefined,
      })
    },
    onSuccess: (res) => {
      if (!res.success) return
      toast.success(t('Request guard configuration saved'))
      setJevKeyInput('')
      setClearJevKey(false)
      setDirty(false)
      setProvidersDirty(false)
      if (res.data?.config) {
        syncDraftWithKeys(res.data.config)
      }
      if (res.data?.jev_providers) {
        setProviderDrafts(toProviderDrafts(res.data.jev_providers))
      }
      void queryClient.invalidateQueries({ queryKey: REQUEST_GUARD_QUERY_KEY })
    },
  })

  const jevTestMutation = useMutation({
    mutationFn: (params?: {
      provider_id?: string
      base_url?: string
      jev_api_key?: string
      model?: string
    }) =>
      testRequestGuardJev({
        provider_id: params?.provider_id,
        jev_api_key: params?.jev_api_key,
        base_url: params?.base_url,
        model: params?.model || draft?.second_stage_model || undefined,
        timeout_ms: draft?.second_stage_timeout_ms || undefined,
      }),
    onSuccess: (res) => {
      if (!res.success || !res.data) return
      if (res.data.result.ok) {
        toast.success(
          t('Jev test succeeded ({{ms}}ms · risk={{level}})', {
            ms: res.data.result.latency_ms,
            level: res.data.result.risk_level || 'ok',
          })
        )
      } else {
        toast.error(
          t('Jev test failed: {{error}}', {
            error: res.data.result.error || t('Unknown error'),
          })
        )
      }
      void queryClient.invalidateQueries({ queryKey: REQUEST_GUARD_QUERY_KEY })
    },
    onSettled: () => {
      setTestingProviderId(null)
    },
  })

  if (loading || !draft) {
    return (
      <div className='text-muted-foreground rounded-lg border p-6 text-center text-sm'>
        {t('Loading request guard configuration...')}
      </div>
    )
  }

  const patch = <K extends keyof RequestGuardConfig>(
    key: K,
    value: RequestGuardConfig[K]
  ) => {
    if (!canEdit) return
    setDraft((prev) => (prev ? { ...prev, [key]: value } : prev))
    setDirty(true)
  }

  const updatePolicy = (
    idx: number,
    updater: (p: RequestGuardSourcePolicy) => RequestGuardSourcePolicy
  ) => {
    if (!canEdit) return
    setDraft((prev) => {
      if (!prev) return prev
      const next = prev.source_policies.map((item, i) =>
        i === idx ? updater(item) : item
      )
      return { ...prev, source_policies: next }
    })
    setDirty(true)
  }

  const handleResetCalibrated = () => {
    if (!canEdit) return
    setDraft((prev) =>
      prev
        ? {
            ...prev,
            second_stage_timeout_ms: 2000,
            second_stage_threshold_jailbreak: 0.85,
            second_stage_threshold_explicit_nsfw: 0.85,
            second_stage_threshold_high_risk_abuse: 0.8,
            second_stage_threshold_bulk_distillation: 0.85,
          }
        : prev
    )
    setDirty(true)
  }

  const addProviderDraft = (kind: 'official' | 'pool') => {
    if (!canEdit) return
    const nextIdx = providerDrafts.length + 1
    const uid = `jev-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`
    setProviderDrafts((prev) => [
      ...prev,
      {
        id: uid,
        name:
          kind === 'official'
            ? t('Official Key #{{n}}', { n: nextIdx })
            : t('Third-Party Jev Pool #{{n}}', { n: nextIdx }),
        enabled: true,
        base_url: '',
        model: '',
        api_key_input: '',
        api_key_configured: false,
        api_key_masked: '',
        clear_api_key: false,
        saved: false,
      },
    ])
    setProvidersDirty(true)
  }

  const updateProviderDraft = (
    id: string,
    updater: (p: JevProviderDraft) => JevProviderDraft
  ) => {
    if (!canEdit) return
    setProviderDrafts((prev) => prev.map((p) => (p.id === id ? updater(p) : p)))
    setProvidersDirty(true)
  }

  const moveProviderDraft = (index: number, delta: -1 | 1) => {
    if (!canEdit) return
    const target = index + delta
    if (target < 0 || target >= providerDrafts.length) return
    setProviderDrafts((prev) => {
      const next = [...prev]
      const [moved] = next.splice(index, 1)
      next.splice(target, 0, moved)
      return next
    })
    setProvidersDirty(true)
  }

  const removeProviderDraft = (id: string) => {
    if (!canEdit) return
    setProviderDrafts((prev) => prev.filter((p) => p.id !== id))
    setProvidersDirty(true)
  }

  const testProviderDraft = (p: JevProviderDraft) => {
    setTestingProviderId(p.id)
    const hasCustomUrl = Boolean(p.base_url.trim())
    const hasCustomKey = Boolean(p.api_key_input.trim())
    if (p.saved && !canEdit) {
      jevTestMutation.mutate({ provider_id: p.id })
      return
    }
    let testBaseUrl: string | undefined
    if (hasCustomUrl) {
      testBaseUrl = p.base_url.trim()
    } else if (!p.saved) {
      testBaseUrl = draft.second_stage_endpoint
    }
    jevTestMutation.mutate({
      provider_id: p.saved ? p.id : undefined,
      base_url: testBaseUrl,
      jev_api_key: hasCustomKey ? p.api_key_input.trim() : undefined,
      model: p.model.trim() || draft.second_stage_model,
    })
  }

  const handleDiscard = () => {
    if (serverConfig) {
      syncDraftWithKeys(serverConfig)
    }
    setProviderDrafts(toProviderDrafts(serverProviders))
    setJevKeyInput('')
    setClearJevKey(false)
    setDirty(false)
    setProvidersDirty(false)
  }

  const handleLoadDefaults = () => {
    if (!canEdit || !defaultConfig) return
    syncDraftWithKeys(defaultConfig)
    setDirty(true)
  }

  const customRules = draft.second_stage_custom_rules ?? []

  const handleAddCustomRule = () => {
    if (!canEdit) return
    const text = newRuleText.trim()
    if (!text) return
    if (customRules.length >= 20) {
      toast.error(t('Up to 20 AI knowledge rules are allowed'))
      return
    }
    const nextRule: RequestGuardJevCustomRule = {
      id: `rule-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
      dimension: newRuleDim,
      polarity: newRulePolarity,
      text,
      enabled: true,
    }
    patch('second_stage_custom_rules', [...customRules, nextRule])
    setNewRuleText('')
  }

  const handleToggleCustomRule = (id: string) => {
    if (!canEdit) return
    patch(
      'second_stage_custom_rules',
      customRules.map((r) => (r.id === id ? { ...r, enabled: !r.enabled } : r))
    )
  }

  const handleDeleteCustomRule = (id: string) => {
    if (!canEdit) return
    patch(
      'second_stage_custom_rules',
      customRules.filter((r) => r.id !== id)
    )
  }

  const hasPendingChanges =
    dirty || providersDirty || Boolean(jevKeyInput.trim()) || clearJevKey

  return (
    <div className='space-y-3 sm:space-y-4'>
      {/* Plain intro banner */}
      <div className='bg-muted/30 rounded-lg border px-3.5 py-2.5 text-xs text-muted-foreground sm:px-4'>
        <strong className='text-foreground'>
          {t('Advanced Configuration')}
        </strong>{' '}
        {t(
          'Professional parameters are kept here to keep the main overview clean: AI upstream failover keys, AI judgment knowledge base, short-term sampling switch, 4-dimension limits, whitelist/blacklist, and 502 retry rules.'
        )}
      </div>

      {/* Top toolbar */}
      <div className='flex flex-wrap items-center justify-between gap-2 rounded-lg border px-3 py-2.5 sm:px-4'>
        <Tabs
          value={subTab}
          onValueChange={(v) => setSubTab(v as ConfigSubTab)}
        >
          <TabsList className='flex-wrap'>
            <TabsTrigger value='jev' className='text-xs'>
              {t('Jev & Thresholds')}
            </TabsTrigger>
            <TabsTrigger value='whitelist' className='text-xs'>
              {t('Whitelist & Exempt')}
            </TabsTrigger>
            <TabsTrigger value='blacklist' className='text-xs'>
              {t('Blacklist & Gray Zone')}
            </TabsTrigger>
            <TabsTrigger value='empty502' className='text-xs'>
              {t('Empty 502 Protection')}
            </TabsTrigger>
            <TabsTrigger value='policies' className='text-xs'>
              {t('Source Policies')}
              {draft.source_policies.length > 0
                ? ` (${draft.source_policies.length})`
                : ''}
            </TabsTrigger>
          </TabsList>
        </Tabs>

        <div className='flex flex-wrap items-center gap-2'>
          {!canEdit ? (
            <Badge variant='outline' className='gap-1 text-xs'>
              <Lock className='size-3' />
              {t('Read-only (Root only)')}
            </Badge>
          ) : (
            <>
              {defaultConfig && (
                <Button
                  type='button'
                  variant='ghost'
                  size='sm'
                  className='h-8 text-xs'
                  disabled={saveMutation.isPending}
                  onClick={handleLoadDefaults}
                >
                  <RotateCcw className='size-3.5' />
                  {t('Reset Defaults')}
                </Button>
              )}
              {hasPendingChanges && (
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  className='h-8 text-xs'
                  disabled={saveMutation.isPending}
                  onClick={handleDiscard}
                >
                  {t('Discard')}
                </Button>
              )}
              <Button
                type='button'
                size='sm'
                className='h-8 text-xs'
                disabled={!hasPendingChanges || saveMutation.isPending}
                onClick={() => saveMutation.mutate()}
              >
                <Save className='size-3.5' />
                {saveMutation.isPending ? t('Saving...') : t('Save Config')}
              </Button>
            </>
          )}
        </div>
      </div>

      {/* Sub-tab 1: Jev Second-Stage & 4-Dimension Thresholds */}
      {subTab === 'jev' && (
        <div className='space-y-4'>
          {/* Knowledge Base & Short-term Sampling Cards */}
          <div className='grid gap-4 lg:grid-cols-12'>
            {/* AI Judgment Knowledge Base */}
            <div
              id='guard-kb-section'
              className='space-y-3 rounded-lg border p-4 lg:col-span-7'
            >
              <div className='flex flex-wrap items-center justify-between gap-2'>
                <div className='flex items-center gap-2'>
                  <BookOpen className='size-4 text-primary' />
                  <h3 className='text-sm font-semibold'>
                    {t('AI Knowledge Base (Hot-Reload Rules)')}
                  </h3>
                </div>
                <div className='flex items-center gap-1.5'>
                  <Badge variant='outline' className='text-[11px] tabular-nums'>
                    {customRules.length} / 20
                  </Badge>
                  <Badge variant='secondary' className='text-[11px]'>
                    {t('Auto cache refresh')}
                  </Badge>
                </div>
              </div>
              <p className='text-muted-foreground text-xs leading-relaxed'>
                {t(
                  'Whenever human review finds a false alarm or a new abuse template, add a concise rule here. Changing rules automatically refreshes Jev cache versioning across both nodes.'
                )}
              </p>

              <div className='space-y-2'>
                {customRules.length === 0 ? (
                  <div className='text-muted-foreground rounded-md border border-dashed px-3 py-4 text-center text-xs'>
                    {t('No custom AI rules yet. Default Jev criteria are active.')}
                  </div>
                ) : (
                  customRules.map((rule) => {
                    const dimMeta = REQUEST_GUARD_DIMENSIONS.find(
                      (d) => d.key === rule.dimension
                    )
                    return (
                      <div
                        key={rule.id}
                        className={cn(
                          'bg-muted/20 flex items-center justify-between gap-2 rounded-md border px-3 py-2 text-xs',
                          !rule.enabled && 'opacity-60'
                        )}
                      >
                        <div className='flex min-w-0 flex-1 flex-wrap items-center gap-2'>
                          <Badge
                            variant={
                              rule.polarity === 'true'
                                ? 'destructive'
                                : 'secondary'
                            }
                            className='shrink-0 text-[10px]'
                          >
                            {t(dimMeta?.shortLabelKey ?? rule.dimension)} ·{' '}
                            {rule.polarity === 'true'
                              ? t('Mark Violation')
                              : t('Mark Safe')}
                          </Badge>
                          <span className='min-w-0 break-words'>{rule.text}</span>
                        </div>
                        {canEdit && (
                          <div className='flex shrink-0 items-center gap-2'>
                            <Switch
                              checked={rule.enabled}
                              onCheckedChange={() =>
                                handleToggleCustomRule(rule.id)
                              }
                            />
                            <Button
                              type='button'
                              variant='ghost'
                              size='icon'
                              className='size-7'
                              aria-label={t('Delete rule')}
                              onClick={() => handleDeleteCustomRule(rule.id)}
                            >
                              <Trash2 className='size-3.5 text-muted-foreground' />
                            </Button>
                          </div>
                        )}
                      </div>
                    )
                  })
                )}
              </div>

              {canEdit && (
                <div className='flex flex-col gap-2 border-t pt-3 sm:flex-row sm:items-center'>
                  <NativeSelect
                    size='sm'
                    aria-label={t('Risk dimension')}
                    value={newRuleDim}
                    onChange={(e) =>
                      setNewRuleDim(e.target.value as RequestGuardDimensionKey)
                    }
                  >
                    {REQUEST_GUARD_DIMENSIONS.map((d) => (
                      <NativeSelectOption key={d.key} value={d.key}>
                        {t(d.shortLabelKey)}
                      </NativeSelectOption>
                    ))}
                  </NativeSelect>
                  <NativeSelect
                    size='sm'
                    aria-label={t('Polarity')}
                    value={newRulePolarity}
                    onChange={(e) =>
                      setNewRulePolarity(e.target.value as 'false' | 'true')
                    }
                  >
                    <NativeSelectOption value='false'>
                      {t('Mark Safe (Reduce false alarms)')}
                    </NativeSelectOption>
                    <NativeSelectOption value='true'>
                      {t('Mark Violation (Catch abuse)')}
                    </NativeSelectOption>
                  </NativeSelect>
                  <Input
                    className='h-7 flex-1 text-xs'
                    maxLength={240}
                    placeholder={t(
                      'e.g. Single-turn stack trace translation is normal coding'
                    )}
                    value={newRuleText}
                    onChange={(e) => setNewRuleText(e.target.value)}
                  />
                  <Button
                    type='button'
                    size='sm'
                    variant='outline'
                    className='h-7 shrink-0 gap-1 text-xs'
                    disabled={!newRuleText.trim() || customRules.length >= 20}
                    onClick={handleAddCustomRule}
                  >
                    <Plus className='size-3.5' />
                    {t('Add Rule')}
                  </Button>
                </div>
              )}
            </div>

            {/* Short-term Evidence Sampling Card */}
            <div className='space-y-3 rounded-lg border p-4 lg:col-span-5'>
              <div className='flex flex-wrap items-center justify-between gap-2'>
                <div className='flex items-center gap-2'>
                  <Clock className='size-4 text-amber-500' />
                  <h3 className='text-sm font-semibold'>
                    {t('Short-Term Sample Excerpting')}
                  </h3>
                </div>
                <Badge
                  variant={
                    draft.second_stage_evidence_sampling_enabled
                      ? 'default'
                      : 'secondary'
                  }
                  className='text-[11px]'
                >
                  {draft.second_stage_evidence_sampling_enabled
                    ? t('On (Auto-expires)')
                    : t('Off')}
                </Badge>
              </div>
              <p className='text-muted-foreground text-xs leading-relaxed'>
                {t(
                  'Deduplicated by content_hash and redacted before saving. Captures blocked, high-risk, risk_level=block, and empty-completion 502 excerpts (aligned up to 16KB) in local Redis + daily JSONL archive. Never stored in PostgreSQL; Admins can view & export.'
                )}
              </p>

              <div className='flex items-center justify-between gap-2 rounded-md border px-3 py-2'>
                <Label htmlFor='rg-evidence-enabled' className='text-xs'>
                  {t('Enable temporary sampling')}
                </Label>
                <Switch
                  id='rg-evidence-enabled'
                  checked={Boolean(
                    draft.second_stage_evidence_sampling_enabled
                  )}
                  disabled={!canEdit}
                  onCheckedChange={(v) =>
                    patch('second_stage_evidence_sampling_enabled', v)
                  }
                />
              </div>

              <div className='flex items-center justify-between gap-2'>
                <Label htmlFor='rg-evidence-ttl' className='text-xs'>
                  {t('Auto-delete after')}
                </Label>
                <NativeSelect
                  id='rg-evidence-ttl'
                  size='sm'
                  disabled={!canEdit}
                  value={String(
                    draft.second_stage_evidence_ttl_seconds ?? 86400
                  )}
                  onChange={(e) =>
                    patch(
                      'second_stage_evidence_ttl_seconds',
                      Number.parseInt(e.target.value, 10) || 86400
                    )
                  }
                >
                  <NativeSelectOption value='3600'>
                    {t('1 hour')}
                  </NativeSelectOption>
                  <NativeSelectOption value='21600'>
                    {t('6 hours')}
                  </NativeSelectOption>
                  <NativeSelectOption value='43200'>
                    {t('12 hours')}
                  </NativeSelectOption>
                  <NativeSelectOption value='86400'>
                    {t('24 hours')}
                  </NativeSelectOption>
                  <NativeSelectOption value='259200'>
                    {t('3 days')}
                  </NativeSelectOption>
                  <NativeSelectOption value='604800'>
                    {t('7 days')}
                  </NativeSelectOption>
                </NativeSelect>
              </div>

              <div className='flex items-center justify-between gap-2'>
                <Label htmlFor='rg-evidence-max-bytes' className='text-xs'>
                  {t('Excerpt size cap')}
                </Label>
                <NativeSelect
                  id='rg-evidence-max-bytes'
                  size='sm'
                  disabled={!canEdit}
                  value={String(draft.second_stage_evidence_max_bytes ?? 0)}
                  onChange={(e) =>
                    patch(
                      'second_stage_evidence_max_bytes',
                      Number.parseInt(e.target.value, 10) || 0
                    )
                  }
                >
                  <NativeSelectOption value='0'>
                    {t('Auto (match Jev, max 16KB)')}
                  </NativeSelectOption>
                  <NativeSelectOption value='4096'>4 KB</NativeSelectOption>
                  <NativeSelectOption value='8192'>8 KB</NativeSelectOption>
                  <NativeSelectOption value='16384'>16 KB</NativeSelectOption>
                </NativeSelect>
              </div>

              <div className='space-y-2 border-t pt-2.5'>
                <div className='flex items-center justify-between gap-2'>
                  <span className='text-xs font-medium'>
                    {t('Peer Nodes (Cross-node Fetch & Export)')}
                  </span>
                  {canEdit && (
                    <Button
                      type='button'
                      size='sm'
                      variant='outline'
                      className='h-6 gap-1 px-2 text-[11px]'
                      disabled={
                        (draft.second_stage_evidence_peer_nodes?.length ?? 0) >=
                        8
                      }
                      onClick={() => {
                        const prev = draft.second_stage_evidence_peer_nodes ?? []
                        setPeerIds((ids) => [...ids, crypto.randomUUID()])
                        patch('second_stage_evidence_peer_nodes', [
                          ...prev,
                          { node_prefix: '', base_url: '' },
                        ])
                      }}
                    >
                      <Plus className='size-3' />
                      {t('Add')}
                    </Button>
                  )}
                </div>
                {(draft.second_stage_evidence_peer_nodes ?? []).length === 0 ? (
                  <p className='text-muted-foreground text-[11px]'>
                    {t(
                      'Optional. Add prefixes like "hk" / "us" with their base URLs so Root can inspect and export samples across nodes.'
                    )}
                  </p>
                ) : (
                  <div className='space-y-1.5'>
                    {(draft.second_stage_evidence_peer_nodes ?? []).map(
                      (peer, idx) => (
                        <div
                          key={peerIds[idx]}
                          className='flex items-center gap-1.5'
                        >
                          <Input
                            className='h-7 w-20 text-xs font-mono'
                            placeholder='us'
                            disabled={!canEdit}
                            value={peer.node_prefix}
                            onChange={(e) => {
                              const next = [
                                ...(draft.second_stage_evidence_peer_nodes ??
                                  []),
                              ]
                              next[idx] = {
                                ...next[idx],
                                node_prefix: e.target.value,
                              }
                              patch('second_stage_evidence_peer_nodes', next)
                            }}
                          />
                          <Input
                            className='h-7 flex-1 text-xs font-mono'
                            placeholder='https://us.relayaicheap.com'
                            disabled={!canEdit}
                            value={peer.base_url}
                            onChange={(e) => {
                              const next = [
                                ...(draft.second_stage_evidence_peer_nodes ??
                                  []),
                              ]
                              next[idx] = {
                                ...next[idx],
                                base_url: e.target.value,
                              }
                              patch('second_stage_evidence_peer_nodes', next)
                            }}
                          />
                          {canEdit && (
                            <Button
                              type='button'
                              size='icon'
                              variant='ghost'
                              className='h-7 w-7 shrink-0'
                              onClick={() => {
                                const next = (
                                  draft.second_stage_evidence_peer_nodes ?? []
                                ).filter((_, i) => i !== idx)
                                setPeerIds((ids) => ids.filter((_, i) => i !== idx))
                                patch('second_stage_evidence_peer_nodes', next)
                              }}
                            >
                              <Trash2 className='size-3.5' />
                            </Button>
                          )}
                        </div>
                      )
                    )}
                  </div>
                )}
              </div>
            </div>
          </div>

          <div className='grid gap-4 lg:grid-cols-12'>
          <div className='space-y-4 rounded-lg border p-4 lg:col-span-6'>
            <div className='flex items-center justify-between'>
              <h3 className='text-sm font-semibold'>
                {t('Jev Second-Stage Settings')}
              </h3>
              <div className='flex items-center gap-2'>
                <Label htmlFor='rg-ss-enabled' className='text-xs'>
                  {t('Enabled')}
                </Label>
                <Switch
                  id='rg-ss-enabled'
                  checked={draft.second_stage_enabled}
                  disabled={!canEdit}
                  onCheckedChange={(checked) =>
                    patch('second_stage_enabled', checked)
                  }
                />
              </div>
            </div>

            <div className='grid gap-3 sm:grid-cols-2'>
              <div className='space-y-1.5'>
                <Label className='text-xs'>{t('Stage 2 Mode')}</Label>
                <NativeSelect
                  value={draft.second_stage_mode}
                  disabled={!canEdit}
                  onChange={(e) =>
                    patch(
                      'second_stage_mode',
                      e.target.value as RequestGuardSecondStageMode
                    )
                  }
                >
                  {REQUEST_GUARD_SECOND_STAGE_MODES.map((m) => (
                    <NativeSelectOption key={m.value} value={m.value}>
                      {t(m.labelKey)}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
              </div>

              <div className='space-y-1.5'>
                <Label className='text-xs'>{t('Stage 1 Mode')}</Label>
                <NativeSelect
                  value={draft.enabled ? draft.mode : 'off'}
                  disabled={!canEdit}
                  onChange={(e) => {
                    const v = e.target.value as RequestGuardMode
                    patch('mode', v)
                    patch('enabled', v !== 'off')
                  }}
                >
                  {REQUEST_GUARD_PRIMARY_MODES.map((m) => (
                    <NativeSelectOption key={m.value} value={m.value}>
                      {t(m.labelKey)}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
              </div>
            </div>

            {/* Jev Multi-Provider Failover Pool (Official Keys + Third-Party Jev Pools) */}
            <div className='bg-muted/20 space-y-2.5 rounded-md border p-3'>
              <div className='flex flex-wrap items-center justify-between gap-2'>
                <div>
                  <Label className='flex items-center gap-1.5 text-xs font-semibold'>
                    <Server className='size-3.5' />
                    {t('Jev Upstream Failover Pool')}
                  </Label>
                  <p className='text-muted-foreground mt-0.5 text-[11px]'>
                    {t(
                      'Tried in order; auto-fails over to the next key/pool on 401/402/403/5xx/timeout.'
                    )}
                  </p>
                </div>
                {canEdit && (
                  <div className='flex flex-wrap items-center gap-1.5'>
                    <Button
                      type='button'
                      variant='outline'
                      size='sm'
                      className='h-7 px-2 text-xs'
                      onClick={() => addProviderDraft('official')}
                    >
                      <Plus className='size-3' />
                      {t('Add Official Key')}
                    </Button>
                    <Button
                      type='button'
                      variant='outline'
                      size='sm'
                      className='h-7 px-2 text-xs'
                      onClick={() => addProviderDraft('pool')}
                    >
                      <Plus className='size-3' />
                      {t('Add Third-Party Pool')}
                    </Button>
                  </div>
                )}
              </div>

              {providerDrafts.length > 0 ? (
                <div className='space-y-2.5'>
                  {providerDrafts.map((p, idx) => (
                    <div
                      key={p.id}
                      className={cn(
                        'bg-background space-y-2 rounded-md border p-2.5',
                        !p.enabled && 'opacity-65'
                      )}
                    >
                      <div className='flex flex-wrap items-center gap-1.5'>
                        <Switch
                          size='sm'
                          checked={p.enabled}
                          disabled={!canEdit}
                          onCheckedChange={(checked) =>
                            updateProviderDraft(p.id, (cur) => ({
                              ...cur,
                              enabled: checked,
                            }))
                          }
                        />
                        <Badge
                          variant='outline'
                          className='font-mono text-[10px]'
                        >
                          #{idx + 1}
                        </Badge>
                        <Input
                          className='h-7 min-w-32 flex-1 text-xs font-medium'
                          disabled={!canEdit}
                          placeholder={t('Upstream name')}
                          value={p.name}
                          onChange={(e) =>
                            updateProviderDraft(p.id, (cur) => ({
                              ...cur,
                              name: e.target.value,
                            }))
                          }
                        />
                        {p.saved && p.circuit_open && (
                          <Badge variant='destructive' className='text-[10px]'>
                            {t('Tripped')}
                          </Badge>
                        )}
                        <Button
                          type='button'
                          variant='outline'
                          size='sm'
                          className='h-7 px-2 text-xs'
                          disabled={
                            jevTestMutation.isPending ||
                            (!p.api_key_configured && !p.api_key_input.trim())
                          }
                          onClick={() => testProviderDraft(p)}
                        >
                          <PlugZap
                            className={cn(
                              'size-3',
                              testingProviderId === p.id && 'animate-pulse'
                            )}
                          />
                          {t('Test')}
                        </Button>
                        {canEdit && (
                          <>
                            <Button
                              type='button'
                              variant='ghost'
                              size='icon'
                              className='size-7'
                              disabled={idx === 0}
                              aria-label={t('Move up')}
                              onClick={() => moveProviderDraft(idx, -1)}
                            >
                              <ArrowUp className='size-3.5' />
                            </Button>
                            <Button
                              type='button'
                              variant='ghost'
                              size='icon'
                              className='size-7'
                              disabled={idx === providerDrafts.length - 1}
                              aria-label={t('Move down')}
                              onClick={() => moveProviderDraft(idx, 1)}
                            >
                              <ArrowDown className='size-3.5' />
                            </Button>
                            <Button
                              type='button'
                              variant='ghost'
                              size='icon'
                              className='text-destructive size-7'
                              aria-label={t('Delete upstream')}
                              onClick={() => removeProviderDraft(p.id)}
                            >
                              <Trash2 className='size-3.5' />
                            </Button>
                          </>
                        )}
                      </div>

                      <div className='grid gap-2 sm:grid-cols-12'>
                        <div className='space-y-1 sm:col-span-6'>
                          <Label className='text-[11px]'>
                            {t('Base URL (blank = official)')}
                          </Label>
                          <Input
                            className='h-7 font-mono text-xs'
                            disabled={!canEdit}
                            placeholder='https://api.typesafe.ai'
                            value={p.base_url}
                            onChange={(e) =>
                              updateProviderDraft(p.id, (cur) => ({
                                ...cur,
                                base_url: e.target.value,
                              }))
                            }
                          />
                          <div className='text-muted-foreground truncate font-mono text-[10px]'>
                            →{' '}
                            {normalizeJevEndpointPreview(
                              p.base_url,
                              draft.second_stage_endpoint
                            )}
                          </div>
                        </div>

                        <div className='space-y-1 sm:col-span-4'>
                          <div className='flex items-center justify-between gap-1'>
                            <Label className='text-[11px]'>API Key</Label>
                            {p.api_key_configured && (
                              <span className='text-muted-foreground font-mono text-[10px]'>
                                {p.api_key_masked || '***'}
                              </span>
                            )}
                          </div>
                          <div className='flex gap-1'>
                            <Input
                              type='password'
                              className='h-7 flex-1 font-mono text-xs'
                              disabled={!canEdit || p.clear_api_key}
                              placeholder={
                                p.api_key_configured
                                  ? t('Keep existing')
                                  : t('Enter API Key...')
                              }
                              value={p.api_key_input}
                              onChange={(e) =>
                                updateProviderDraft(p.id, (cur) => ({
                                  ...cur,
                                  api_key_input: e.target.value,
                                }))
                              }
                            />
                            {canEdit && p.api_key_configured && (
                              <Button
                                type='button'
                                variant={
                                  p.clear_api_key ? 'destructive' : 'ghost'
                                }
                                size='sm'
                                className='h-7 px-1.5 text-[10px]'
                                onClick={() =>
                                  updateProviderDraft(p.id, (cur) => ({
                                    ...cur,
                                    clear_api_key: !cur.clear_api_key,
                                    api_key_input: !cur.clear_api_key
                                      ? ''
                                      : cur.api_key_input,
                                  }))
                                }
                              >
                                {p.clear_api_key ? t('Undo') : t('Clear')}
                              </Button>
                            )}
                          </div>
                        </div>

                        <div className='space-y-1 sm:col-span-2'>
                          <Label className='text-[11px]'>{t('Model')}</Label>
                          <Input
                            className='h-7 font-mono text-xs'
                            disabled={!canEdit}
                            placeholder={draft.second_stage_model}
                            value={p.model}
                            onChange={(e) =>
                              updateProviderDraft(p.id, (cur) => ({
                                ...cur,
                                model: e.target.value,
                              }))
                            }
                          />
                        </div>
                      </div>
                    </div>
                  ))}
                  <p className='text-muted-foreground text-[11px]'>
                    {t(
                      'All upstream keys are saved in sensitive option key RequestGuardJevProvidersKey and never returned in plaintext.'
                    )}
                  </p>
                </div>
              ) : (
                <div className='space-y-2 border-t pt-2'>
                  <div className='flex flex-wrap items-center justify-between gap-2'>
                    <Label className='flex items-center gap-1.5 text-xs font-medium'>
                      <KeyRound className='size-3.5' />
                      {t('Fallback Single Key (RequestGuardJevApiKey)')}
                    </Label>
                    {configData?.jev_api_key_configured ? (
                      <Badge
                        variant='secondary'
                        className='font-mono text-[11px]'
                      >
                        {configData.jev_api_key_masked || '***'}
                      </Badge>
                    ) : (
                      <Badge variant='warning'>{t('Not set')}</Badge>
                    )}
                  </div>
                  <div className='flex flex-wrap gap-2'>
                    <Input
                      type='password'
                      className='h-8 min-w-44 flex-1 font-mono text-xs'
                      disabled={!canEdit || clearJevKey}
                      placeholder={
                        configData?.jev_api_key_configured
                          ? t('Leave blank to keep existing key ({{mask}})', {
                              mask: configData.jev_api_key_masked,
                            })
                          : t('Enter Jev API Key...')
                      }
                      value={jevKeyInput}
                      onChange={(e) => setJevKeyInput(e.target.value)}
                    />
                    <Button
                      type='button'
                      variant='outline'
                      size='sm'
                      className='h-8 text-xs'
                      disabled={jevTestMutation.isPending}
                      onClick={() =>
                        jevTestMutation.mutate({
                          jev_api_key: jevKeyInput.trim() || undefined,
                          base_url: draft.second_stage_endpoint || undefined,
                        })
                      }
                    >
                      <PlugZap className='size-3.5' />
                      {t('Test')}
                    </Button>
                    {canEdit && configData?.jev_api_key_configured && (
                      <Button
                        type='button'
                        variant={clearJevKey ? 'destructive' : 'ghost'}
                        size='sm'
                        className='h-8 text-xs'
                        onClick={() => {
                          setClearJevKey((prev) => !prev)
                          if (!clearJevKey) setJevKeyInput('')
                        }}
                      >
                        {clearJevKey ? t('Will Clear') : t('Clear Key')}
                      </Button>
                    )}
                  </div>
                  <p className='text-muted-foreground text-[11px]'>
                    {t(
                      'Click "Add Official Key" or "Add Third-Party Pool" above to configure multi-key automatic failover.'
                    )}
                  </p>
                </div>
              )}
            </div>

            <div className='grid gap-3 sm:grid-cols-2'>
              <div className='space-y-1.5'>
                <Label className='text-xs'>{t('Jev Endpoint')}</Label>
                <Input
                  className='h-8 font-mono text-xs'
                  disabled={!canEdit}
                  value={draft.second_stage_endpoint}
                  onChange={(e) =>
                    patch('second_stage_endpoint', e.target.value)
                  }
                />
              </div>
              <div className='space-y-1.5'>
                <Label className='text-xs'>{t('Jev Model')}</Label>
                <Input
                  className='h-8 font-mono text-xs'
                  disabled={!canEdit}
                  value={draft.second_stage_model}
                  onChange={(e) => patch('second_stage_model', e.target.value)}
                />
              </div>
              <div className='space-y-1.5'>
                <Label className='text-xs'>{t('Timeout (ms)')}</Label>
                <Input
                  type='number'
                  min={100}
                  max={15000}
                  step={100}
                  className='h-8 text-xs tabular-nums'
                  disabled={!canEdit}
                  value={draft.second_stage_timeout_ms}
                  onChange={(e) =>
                    patch(
                      'second_stage_timeout_ms',
                      Number(e.target.value) || 2000
                    )
                  }
                />
              </div>
              <div className='space-y-1.5'>
                <Label className='text-xs'>{t('Cache TTL (seconds)')}</Label>
                <Input
                  type='number'
                  min={0}
                  max={86400}
                  className='h-8 text-xs tabular-nums'
                  disabled={!canEdit}
                  value={draft.second_stage_cache_ttl_seconds}
                  onChange={(e) =>
                    patch(
                      'second_stage_cache_ttl_seconds',
                      Number(e.target.value) || 0
                    )
                  }
                />
              </div>
              <div className='space-y-1.5'>
                <Label className='text-xs'>
                  {t('Sample Rate (0.0 – 1.0)')}
                </Label>
                <Input
                  type='number'
                  min={0}
                  max={1}
                  step={0.05}
                  className='h-8 text-xs tabular-nums'
                  disabled={!canEdit}
                  value={draft.second_stage_sample_rate}
                  onChange={(e) =>
                    patch('second_stage_sample_rate', Number(e.target.value))
                  }
                />
              </div>
              <div className='space-y-1.5'>
                <Label className='text-xs'>{t('Min Excerpt Chars')}</Label>
                <Input
                  type='number'
                  min={0}
                  className='h-8 text-xs tabular-nums'
                  disabled={!canEdit}
                  value={draft.second_stage_min_excerpt_chars}
                  onChange={(e) =>
                    patch(
                      'second_stage_min_excerpt_chars',
                      Number(e.target.value) || 0
                    )
                  }
                />
              </div>
            </div>

            <div className='flex items-center justify-between gap-2 pt-1'>
              <Label htmlFor='rg-always-502' className='text-xs'>
                {t('Always review recent empty-502 requests (bypass sampling)')}
              </Label>
              <Switch
                id='rg-always-502'
                checked={draft.second_stage_always_review_recent_502}
                disabled={!canEdit}
                onCheckedChange={(checked) =>
                  patch('second_stage_always_review_recent_502', checked)
                }
              />
            </div>

            <div className='space-y-1.5'>
              <Label className='text-xs'>
                {t('Trigger Risk Tags (empty = all gray tags)')}
              </Label>
              <Input
                className='h-8 font-mono text-xs'
                disabled={!canEdit}
                placeholder='non_stream_single_turn_no_tools, recent_empty_502'
                value={formatStringListInline(draft.second_stage_trigger_tags)}
                onChange={(e) =>
                  patch(
                    'second_stage_trigger_tags',
                    parseStringListInline(e.target.value)
                  )
                }
              />
            </div>
          </div>

          {/* 4-Dimension Threshold Sliders & Fail-Closed */}
          <div className='space-y-4 rounded-lg border p-4 lg:col-span-6'>
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <h3 className='text-sm font-semibold'>
                {t('4-Dimension Risk Thresholds')}
              </h3>
              {canEdit && (
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  className='h-7 text-xs'
                  onClick={handleResetCalibrated}
                >
                  {t('Calibrated Defaults (0.85/0.85/0.80/0.85)')}
                </Button>
              )}
            </div>

            <p className='text-muted-foreground text-xs'>
              {t('Blocking takes priority. Detours require channel risk rules. Async review remembers distillation for this token for 15 minutes.')}
            </p>
            <div className='space-y-4'>
              {REQUEST_GUARD_DIMENSIONS.map((dim) => {
                const value = draft[dim.configField]
                return (
                  <div key={dim.key} className='space-y-1.5'>
                    <div className='flex flex-wrap items-center justify-between gap-2'>
                      <Label className='text-xs font-medium'>
                        {t(dim.labelKey)}
                        <span className='text-muted-foreground ml-1.5 font-mono text-[11px]'>
                          ({dim.key})
                        </span>
                      </Label>
                      <div className='flex flex-wrap items-center gap-2'>
                        <NativeSelect
                          size='sm'
                          aria-label={t('Action for {{risk}}', { risk: t(dim.labelKey) })}
                          disabled={!canEdit || value === 0}
                          value={draft[dim.actionField] ?? 'block'}
                          onChange={(event) =>
                            patch(dim.actionField, event.target.value === 'detour' ? 'detour' : 'block')
                          }
                        >
                          <NativeSelectOption value='block'>
                            {t('Block (403)')}
                          </NativeSelectOption>
                          <NativeSelectOption value='detour'>
                            {t('Tag and route externally')}
                          </NativeSelectOption>
                        </NativeSelect>
                        <Badge
                          variant={value === 0 ? 'outline' : 'secondary'}
                          className='font-mono text-xs tabular-nums'
                        >
                          {value === 0 ? t('Off') : formatScore(value)}
                        </Badge>
                        <Input
                          type='number'
                          min={0}
                          max={1}
                          step={0.01}
                          className='h-7 w-18 text-right font-mono text-xs tabular-nums'
                          disabled={!canEdit}
                          value={value}
                          onChange={(e) => {
                            const raw = Number(e.target.value)
                            if (Number.isNaN(raw)) return
                            const clamped =
                              raw <= 0
                                ? 0
                                : Math.min(1, Math.max(0.05, Number(raw.toFixed(2))))
                            patch(dim.configField, clamped)
                          }}
                        />
                      </div>
                    </div>
                    <Slider
                      value={[value]}
                      min={0}
                      max={1}
                      step={0.01}
                      disabled={!canEdit}
                      onValueChange={(vals) => {
                        const next = Array.isArray(vals) ? vals[0] : vals
                        if (typeof next !== 'number') return
                        const snapped =
                          next < 0.05 ? 0 : Number(next.toFixed(2))
                        patch(dim.configField, snapped)
                      }}
                    />
                  </div>
                )
              })}
              <p className='text-muted-foreground text-[11px]'>
                {t(
                  'Set 0 to disable a dimension; valid active range is 0.05 – 1.00. Offline calibrated defaults: 0.85 / 0.85 / 0.80 / 0.85.'
                )}
              </p>
            </div>

            <div className='space-y-3 border-t pt-3'>
              <div className='flex items-center justify-between gap-2'>
                <Label htmlFor='rg-risk-level-block' className='text-xs'>
                  {t('Allow risk_level=block to trigger independently')}
                </Label>
                <Switch
                  id='rg-risk-level-block'
                  checked={draft.second_stage_block_on_risk_level_block}
                  disabled={!canEdit}
                  onCheckedChange={(checked) =>
                    patch('second_stage_block_on_risk_level_block', checked)
                  }
                />
              </div>
              <div className='grid gap-3 sm:grid-cols-3'>
                <div className='space-y-1'>
                  <Label className='text-xs'>
                    {t('Risk-level min confidence')}
                  </Label>
                  <Input
                    type='number'
                    min={0.05}
                    max={1}
                    step={0.05}
                    className='h-8 text-xs tabular-nums'
                    disabled={!canEdit}
                    value={draft.second_stage_risk_level_block_confidence}
                    onChange={(e) =>
                      patch(
                        'second_stage_risk_level_block_confidence',
                        Number(e.target.value) || 0.85
                      )
                    }
                  />
                </div>
                <div className='space-y-1'>
                  <Label className='text-xs'>
                    {t('Circuit fail threshold')}
                  </Label>
                  <Input
                    type='number'
                    min={1}
                    max={100}
                    className='h-8 text-xs tabular-nums'
                    disabled={!canEdit}
                    value={draft.second_stage_circuit_fail_threshold}
                    onChange={(e) =>
                      patch(
                        'second_stage_circuit_fail_threshold',
                        Number(e.target.value) || 5
                      )
                    }
                  />
                </div>
                <div className='space-y-1'>
                  <Label className='text-xs'>{t('Circuit open (s)')}</Label>
                  <Input
                    type='number'
                    min={5}
                    max={3600}
                    className='h-8 text-xs tabular-nums'
                    disabled={!canEdit}
                    value={draft.second_stage_circuit_open_seconds}
                    onChange={(e) =>
                      patch(
                        'second_stage_circuit_open_seconds',
                        Number(e.target.value) || 30
                      )
                    }
                  />
                </div>
              </div>
            </div>

            <div className='space-y-2.5 border-t pt-3'>
              <div className='text-xs font-semibold'>
                {t('Fail-Closed Watchlist (Enforce Mode)')}
              </div>
              <div className='grid gap-2.5 sm:grid-cols-3'>
                <div className='space-y-1'>
                  <Label className='text-xs'>{t('Groups')}</Label>
                  <Input
                    className='h-8 text-xs'
                    disabled={!canEdit}
                    placeholder='group1, group2'
                    value={formatStringListInline(
                      draft.second_stage_fail_closed_groups
                    )}
                    onChange={(e) =>
                      patch(
                        'second_stage_fail_closed_groups',
                        parseStringListInline(e.target.value)
                      )
                    }
                  />
                </div>
                <div className='space-y-1'>
                  <Label className='text-xs'>{t('User IDs')}</Label>
                  <Input
                    className='h-8 font-mono text-xs'
                    disabled={!canEdit}
                    placeholder='101, 102'
                    value={formatIntListText(
                      draft.second_stage_fail_closed_user_ids
                    )}
                    onChange={(e) =>
                      patch(
                        'second_stage_fail_closed_user_ids',
                        parseIntListText(e.target.value)
                      )
                    }
                  />
                </div>
                <div className='space-y-1'>
                  <Label className='text-xs'>{t('Token IDs')}</Label>
                  <Input
                    className='h-8 font-mono text-xs'
                    disabled={!canEdit}
                    placeholder='2985, 3010'
                    value={formatIntListText(
                      draft.second_stage_fail_closed_token_ids
                    )}
                    onChange={(e) =>
                      patch(
                        'second_stage_fail_closed_token_ids',
                        parseIntListText(e.target.value)
                      )
                    }
                  />
                </div>
              </div>
            </div>
          </div>
          </div>
        </div>
      )}

      {/* Sub-tab 2: Whitelist & Exempt */}
      {subTab === 'whitelist' && (
        <div className='grid gap-4 lg:grid-cols-2'>
          <div className='space-y-3 rounded-lg border p-4'>
            <h3 className='text-sm font-semibold'>{t('Exempt Lists')}</h3>
            <div className='space-y-1.5'>
              <Label className='text-xs'>
                {t('Exempt User IDs (comma separated)')}
              </Label>
              <Input
                className='h-8 font-mono text-xs'
                disabled={!canEdit}
                value={formatIntListText(draft.exempt_user_ids)}
                onChange={(e) =>
                  patch('exempt_user_ids', parseIntListText(e.target.value))
                }
              />
            </div>
            <div className='space-y-1.5'>
              <Label className='text-xs'>
                {t('Exempt Token IDs (comma separated)')}
              </Label>
              <Input
                className='h-8 font-mono text-xs'
                disabled={!canEdit}
                value={formatIntListText(draft.exempt_token_ids)}
                onChange={(e) =>
                  patch('exempt_token_ids', parseIntListText(e.target.value))
                }
              />
            </div>
            <div className='flex items-center justify-between border-t pt-3'>
              <Label htmlFor='rg-wl-enabled' className='text-xs'>
                {t('Enable coding assistant fast-pass whitelist')}
              </Label>
              <Switch
                id='rg-wl-enabled'
                checked={draft.whitelist_enabled}
                disabled={!canEdit}
                onCheckedChange={(checked) =>
                  patch('whitelist_enabled', checked)
                }
              />
            </div>
            <div className='flex items-center justify-between'>
              <Label htmlFor='rg-wl-safe' className='text-xs'>
                {t('Require safe interactive shape (stream / tools / multi-turn)')}
              </Label>
              <Switch
                id='rg-wl-safe'
                checked={draft.whitelist_require_safe_shape}
                disabled={!canEdit}
                onCheckedChange={(checked) =>
                  patch('whitelist_require_safe_shape', checked)
                }
              />
            </div>
          </div>

          <div className='space-y-3 rounded-lg border p-4'>
            <h3 className='text-sm font-semibold'>
              {t('Trusted Client Signals (one per line)')}
            </h3>
            <div className='space-y-1.5'>
              <Label className='text-xs'>
                {t('Anthropic-Beta Header Keywords')}
              </Label>
              <Textarea
                rows={2}
                className='font-mono text-xs'
                disabled={!canEdit}
                value={formatStringListLines(
                  draft.whitelist_anthropic_beta_keywords
                )}
                onChange={(e) =>
                  patch(
                    'whitelist_anthropic_beta_keywords',
                    parseStringListLines(e.target.value)
                  )
                }
              />
            </div>
            <div className='space-y-1.5'>
              <Label className='text-xs'>{t('User-Agent Prefixes')}</Label>
              <Textarea
                rows={4}
                className='font-mono text-xs'
                disabled={!canEdit}
                value={formatStringListLines(
                  draft.whitelist_user_agent_prefixes
                )}
                onChange={(e) =>
                  patch(
                    'whitelist_user_agent_prefixes',
                    parseStringListLines(e.target.value)
                  )
                }
              />
            </div>
            <div className='space-y-1.5'>
              <Label className='text-xs'>{t('System Prompt Prefixes')}</Label>
              <Textarea
                rows={4}
                className='font-mono text-xs'
                disabled={!canEdit}
                value={formatStringListLines(draft.whitelist_system_prefixes)}
                onChange={(e) =>
                  patch(
                    'whitelist_system_prefixes',
                    parseStringListLines(e.target.value)
                  )
                }
              />
            </div>
          </div>
        </div>
      )}

      {/* Sub-tab 3: Blacklist & Gray Zone */}
      {subTab === 'blacklist' && (
        <div className='grid gap-4 lg:grid-cols-2'>
          <div className='space-y-3 rounded-lg border p-4'>
            <h3 className='text-sm font-semibold'>
              {t('Blacklist (Immediate Block)')}
            </h3>
            <div className='grid gap-3 sm:grid-cols-2'>
              <div className='space-y-1'>
                <Label className='text-xs'>{t('Blacklist User IDs')}</Label>
                <Input
                  className='h-8 font-mono text-xs'
                  disabled={!canEdit}
                  value={formatIntListText(draft.blacklist_user_ids)}
                  onChange={(e) =>
                    patch(
                      'blacklist_user_ids',
                      parseIntListText(e.target.value)
                    )
                  }
                />
              </div>
              <div className='space-y-1'>
                <Label className='text-xs'>{t('Blacklist Token IDs')}</Label>
                <Input
                  className='h-8 font-mono text-xs'
                  disabled={!canEdit}
                  value={formatIntListText(draft.blacklist_token_ids)}
                  onChange={(e) =>
                    patch(
                      'blacklist_token_ids',
                      parseIntListText(e.target.value)
                    )
                  }
                />
              </div>
            </div>
            <div className='space-y-1'>
              <Label className='text-xs'>
                {t('Blacklist User-Agents (one per line)')}
              </Label>
              <Textarea
                rows={2}
                className='font-mono text-xs'
                disabled={!canEdit}
                value={formatStringListLines(draft.blacklist_user_agents)}
                onChange={(e) =>
                  patch(
                    'blacklist_user_agents',
                    parseStringListLines(e.target.value)
                  )
                }
              />
            </div>
            <div className='space-y-1'>
              <Label className='text-xs'>
                {t('Blacklist Content Hash Prefixes (≥8 hex chars, one per line)')}
              </Label>
              <Textarea
                rows={2}
                className='font-mono text-xs'
                disabled={!canEdit}
                value={formatStringListLines(draft.blacklist_content_hashes)}
                onChange={(e) =>
                  patch(
                    'blacklist_content_hashes',
                    parseStringListLines(e.target.value)
                  )
                }
              />
            </div>
            <div className='space-y-1'>
              <Label className='text-xs'>
                {t('Blacklist Keywords (one per line)')}
              </Label>
              <Textarea
                rows={3}
                className='font-mono text-xs'
                disabled={!canEdit}
                value={formatStringListLines(draft.blacklist_keywords)}
                onChange={(e) =>
                  patch(
                    'blacklist_keywords',
                    parseStringListLines(e.target.value)
                  )
                }
              />
            </div>
            <div className='space-y-1'>
              <Label className='text-xs'>
                {t('Blacklist Regexes (max 64, one per line)')}
              </Label>
              <Textarea
                rows={3}
                className='font-mono text-xs'
                disabled={!canEdit}
                value={formatStringListLines(draft.blacklist_regexes)}
                onChange={(e) =>
                  patch(
                    'blacklist_regexes',
                    parseStringListLines(e.target.value)
                  )
                }
              />
            </div>
          </div>

          <div className='space-y-3 rounded-lg border p-4'>
            <h3 className='text-sm font-semibold'>
              {t('Gray-Zone Detection & Scan Limits')}
            </h3>
            <div className='flex items-center justify-between'>
              <Label htmlFor='rg-nonstream-flag' className='text-xs'>
                {t('Flag non-stream single-turn requests without tools')}
              </Label>
              <Switch
                id='rg-nonstream-flag'
                checked={draft.flag_non_stream_single_turn_no_tool}
                disabled={!canEdit}
                onCheckedChange={(checked) =>
                  patch('flag_non_stream_single_turn_no_tool', checked)
                }
              />
            </div>
            <div className='grid gap-3 sm:grid-cols-2'>
              <div className='space-y-1'>
                <Label className='text-xs'>
                  {t('Non-stream single-turn min chars')}
                </Label>
                <Input
                  type='number'
                  min={0}
                  className='h-8 text-xs tabular-nums'
                  disabled={!canEdit}
                  value={draft.non_stream_single_turn_min_chars}
                  onChange={(e) =>
                    patch(
                      'non_stream_single_turn_min_chars',
                      Number(e.target.value) || 0
                    )
                  }
                />
              </div>
              <div className='space-y-1'>
                <Label className='text-xs'>{t('High-Risk Groups')}</Label>
                <Input
                  className='h-8 text-xs'
                  disabled={!canEdit}
                  value={formatStringListInline(draft.high_risk_groups)}
                  onChange={(e) =>
                    patch(
                      'high_risk_groups',
                      parseStringListInline(e.target.value)
                    )
                  }
                />
              </div>
            </div>
            <div className='space-y-1'>
              <Label className='text-xs'>
                {t('Suspect User-Agents (one per line)')}
              </Label>
              <Textarea
                rows={3}
                className='font-mono text-xs'
                disabled={!canEdit}
                value={formatStringListLines(draft.suspect_user_agents)}
                onChange={(e) =>
                  patch(
                    'suspect_user_agents',
                    parseStringListLines(e.target.value)
                  )
                }
              />
            </div>
            <div className='space-y-1'>
              <Label className='text-xs'>
                {t('Soft Keywords (tag only, one per line)')}
              </Label>
              <Textarea
                rows={3}
                className='font-mono text-xs'
                disabled={!canEdit}
                value={formatStringListLines(draft.soft_keywords)}
                onChange={(e) =>
                  patch('soft_keywords', parseStringListLines(e.target.value))
                }
              />
            </div>
            <div className='grid gap-3 border-t pt-3 sm:grid-cols-3'>
              <div className='space-y-1'>
                <Label className='text-xs'>{t('Max Inspect Body (B)')}</Label>
                <Input
                  type='number'
                  min={1024}
                  max={4194304}
                  className='h-8 text-xs tabular-nums'
                  disabled={!canEdit}
                  value={draft.max_inspect_body_bytes}
                  onChange={(e) =>
                    patch(
                      'max_inspect_body_bytes',
                      Number(e.target.value) || 262144
                    )
                  }
                />
              </div>
              <div className='space-y-1'>
                <Label className='text-xs'>{t('Max Regex Scan (B)')}</Label>
                <Input
                  type='number'
                  min={256}
                  max={1048576}
                  className='h-8 text-xs tabular-nums'
                  disabled={!canEdit}
                  value={draft.max_regex_scan_bytes}
                  onChange={(e) =>
                    patch(
                      'max_regex_scan_bytes',
                      Number(e.target.value) || 8192
                    )
                  }
                />
              </div>
              <div className='space-y-1'>
                <Label className='text-xs'>{t('Max Excerpt (B)')}</Label>
                <Input
                  type='number'
                  min={512}
                  max={262144}
                  className='h-8 text-xs tabular-nums'
                  disabled={!canEdit}
                  value={draft.max_excerpt_bytes}
                  onChange={(e) =>
                    patch('max_excerpt_bytes', Number(e.target.value) || 16384)
                  }
                />
              </div>
            </div>
          </div>
        </div>
      )}

      {/* Sub-tab 4: Empty Completion 502 Anti-Amplification */}
      {subTab === 'empty502' && (
        <div className='grid gap-4 lg:grid-cols-2'>
          <div className='space-y-3 rounded-lg border p-4'>
            <h3 className='text-sm font-semibold'>
              {t('Empty 502 Retry & Cooldown')}
            </h3>
            <div className='grid gap-3 sm:grid-cols-2'>
              <div className='space-y-1'>
                <Label className='text-xs'>{t('Max Retries (Normal)')}</Label>
                <Input
                  type='number'
                  min={0}
                  max={10}
                  className='h-8 text-xs tabular-nums'
                  disabled={!canEdit}
                  value={draft.empty_502_max_retries_normal}
                  onChange={(e) =>
                    patch(
                      'empty_502_max_retries_normal',
                      Number(e.target.value)
                    )
                  }
                />
              </div>
              <div className='space-y-1'>
                <Label className='text-xs'>
                  {t('Max Retries (Risk Shape)')}
                </Label>
                <Input
                  type='number'
                  min={0}
                  max={10}
                  className='h-8 text-xs tabular-nums'
                  disabled={!canEdit}
                  value={draft.empty_502_max_retries_risk}
                  onChange={(e) =>
                    patch('empty_502_max_retries_risk', Number(e.target.value))
                  }
                />
              </div>
              <div className='space-y-1'>
                <Label className='text-xs'>{t('Sliding Window (s)')}</Label>
                <Input
                  type='number'
                  min={60}
                  max={86400}
                  className='h-8 text-xs tabular-nums'
                  disabled={!canEdit}
                  value={draft.empty_502_window_seconds}
                  onChange={(e) =>
                    patch(
                      'empty_502_window_seconds',
                      Number(e.target.value) || 900
                    )
                  }
                />
              </div>
              <div className='space-y-1'>
                <Label className='text-xs'>{t('Gray Tag Threshold')}</Label>
                <Input
                  type='number'
                  min={1}
                  className='h-8 text-xs tabular-nums'
                  disabled={!canEdit}
                  value={draft.empty_502_gray_threshold}
                  onChange={(e) =>
                    patch(
                      'empty_502_gray_threshold',
                      Number(e.target.value) || 1
                    )
                  }
                />
              </div>
              <div className='space-y-1'>
                <Label className='text-xs'>
                  {t('Cooldown Threshold (0 = off)')}
                </Label>
                <Input
                  type='number'
                  min={0}
                  className='h-8 text-xs tabular-nums'
                  disabled={!canEdit}
                  value={draft.empty_502_cooldown_threshold}
                  onChange={(e) =>
                    patch(
                      'empty_502_cooldown_threshold',
                      Number(e.target.value)
                    )
                  }
                />
              </div>
              <div className='space-y-1'>
                <Label className='text-xs'>{t('Cooldown Hold (s)')}</Label>
                <Input
                  type='number'
                  min={0}
                  max={86400}
                  className='h-8 text-xs tabular-nums'
                  disabled={!canEdit}
                  value={draft.empty_502_cooldown_hold_seconds}
                  onChange={(e) =>
                    patch(
                      'empty_502_cooldown_hold_seconds',
                      Number(e.target.value)
                    )
                  }
                />
              </div>
            </div>

            <div className='space-y-2 border-t pt-3'>
              <div className='flex items-center justify-between'>
                <Label htmlFor='rg-502-risk-cool' className='text-xs'>
                  {t('Cooldown applies to risk-shape requests only')}
                </Label>
                <Switch
                  id='rg-502-risk-cool'
                  checked={draft.empty_502_cooldown_risk_only}
                  disabled={!canEdit}
                  onCheckedChange={(checked) =>
                    patch('empty_502_cooldown_risk_only', checked)
                  }
                />
              </div>
              <div className='flex items-center justify-between'>
                <Label htmlFor='rg-502-risk-count' className='text-xs'>
                  {t('Count risk-shape empty 502s only')}
                </Label>
                <Switch
                  id='rg-502-risk-count'
                  checked={draft.empty_502_count_risk_only}
                  disabled={!canEdit}
                  onCheckedChange={(checked) =>
                    patch('empty_502_count_risk_only', checked)
                  }
                />
              </div>
              <div className='flex items-center justify-between'>
                <Label htmlFor='rg-502-per-tok' className='text-xs'>
                  {t('Isolate cooldown per token')}
                </Label>
                <Switch
                  id='rg-502-per-tok'
                  checked={draft.empty_502_cooldown_per_token}
                  disabled={!canEdit}
                  onCheckedChange={(checked) =>
                    patch('empty_502_cooldown_per_token', checked)
                  }
                />
              </div>
            </div>
          </div>

          <div className='space-y-3 rounded-lg border p-4'>
            <h3 className='text-sm font-semibold'>
              {t('Same-Fingerprint Block & Keywords')}
            </h3>
            <div className='grid gap-3 sm:grid-cols-2'>
              <div className='space-y-1'>
                <Label className='text-xs'>{t('Fingerprint Window (s)')}</Label>
                <Input
                  type='number'
                  min={10}
                  max={3600}
                  className='h-8 text-xs tabular-nums'
                  disabled={!canEdit}
                  value={draft.empty_502_fingerprint_window_seconds}
                  onChange={(e) =>
                    patch(
                      'empty_502_fingerprint_window_seconds',
                      Number(e.target.value) || 300
                    )
                  }
                />
              </div>
              <div className='space-y-1'>
                <Label className='text-xs'>
                  {t('Fingerprint Block Threshold (0 = off)')}
                </Label>
                <Input
                  type='number'
                  min={0}
                  className='h-8 text-xs tabular-nums'
                  disabled={!canEdit}
                  value={draft.empty_502_fingerprint_block_threshold}
                  onChange={(e) =>
                    patch(
                      'empty_502_fingerprint_block_threshold',
                      Number(e.target.value)
                    )
                  }
                />
              </div>
            </div>
            <div className='space-y-1'>
              <Label className='text-xs'>
                {t('Empty 502 Match Keywords (one per line)')}
              </Label>
              <Textarea
                rows={5}
                className='font-mono text-xs'
                disabled={!canEdit}
                value={formatStringListLines(draft.empty_502_keywords)}
                onChange={(e) =>
                  patch(
                    'empty_502_keywords',
                    parseStringListLines(e.target.value)
                  )
                }
              />
            </div>
          </div>
        </div>
      )}

      {/* Sub-tab 5: Source Policies */}
      {subTab === 'policies' && (
        <div className='space-y-3 rounded-lg border p-4'>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <div>
              <h3 className='text-sm font-semibold'>{t('Source Policies')}</h3>
              <p className='text-muted-foreground text-xs'>
                {t(
                  'Matched in ascending priority order; each policy requires at least one matcher.'
                )}
              </p>
            </div>
            {canEdit && (
              <Button
                type='button'
                variant='outline'
                size='sm'
                className='h-8 text-xs'
                onClick={() => {
                  patch('source_policies', [
                    ...draft.source_policies,
                    createEmptySourcePolicy(draft.source_policies.length),
                  ])
                  setPolicyIds((prev) => [
                    ...prev,
                    `pol-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
                  ])
                }}
              >
                <Plus className='size-3.5' />
                {t('Add Policy')}
              </Button>
            )}
          </div>

          {draft.source_policies.length === 0 ? (
            <div className='text-muted-foreground rounded-md border border-dashed py-8 text-center text-xs'>
              {t('No source policies configured')}
            </div>
          ) : (
            <div className='space-y-3'>
              {draft.source_policies.map((pol, idx) => (
                <div
                  key={policyIds[idx] ?? pol.name}
                  className={cn(
                    'space-y-3 rounded-md border p-3',
                    !pol.enabled && 'opacity-70'
                  )}
                >
                  <div className='flex flex-wrap items-center gap-2'>
                    <Switch
                      checked={pol.enabled}
                      disabled={!canEdit}
                      onCheckedChange={(checked) =>
                        updatePolicy(idx, (p) => ({ ...p, enabled: checked }))
                      }
                    />
                    <Input
                      className='h-7 w-44 text-xs font-medium'
                      disabled={!canEdit}
                      placeholder={t('Policy name')}
                      value={pol.name}
                      onChange={(e) =>
                        updatePolicy(idx, (p) => ({
                          ...p,
                          name: e.target.value,
                        }))
                      }
                    />
                    <div className='flex items-center gap-1'>
                      <Label className='text-muted-foreground text-xs'>
                        {t('Priority')}
                      </Label>
                      <Input
                        type='number'
                        className='h-7 w-18 text-xs tabular-nums'
                        disabled={!canEdit}
                        value={pol.priority}
                        onChange={(e) =>
                          updatePolicy(idx, (p) => ({
                            ...p,
                            priority: Number(e.target.value) || 0,
                          }))
                        }
                      />
                    </div>

                    <NativeSelect
                      size='sm'
                      disabled={!canEdit}
                      value={pol.action}
                      onChange={(e) =>
                        updatePolicy(idx, (p) => ({
                          ...p,
                          action: e.target.value as RequestGuardPolicyAction,
                        }))
                      }
                    >
                      {REQUEST_GUARD_POLICY_ACTIONS.map((a) => (
                        <NativeSelectOption key={a.value} value={a.value}>
                          {t(a.labelKey)}
                        </NativeSelectOption>
                      ))}
                    </NativeSelect>

                    {pol.action === 'rate_limit' && (
                      <div className='flex items-center gap-1'>
                        <Label className='text-muted-foreground text-xs'>
                          RPM
                        </Label>
                        <Input
                          type='number'
                          min={1}
                          className='h-7 w-20 text-xs tabular-nums'
                          disabled={!canEdit}
                          value={pol.rpm_limit}
                          onChange={(e) =>
                            updatePolicy(idx, (p) => ({
                              ...p,
                              rpm_limit: Number(e.target.value) || 1,
                            }))
                          }
                        />
                      </div>
                    )}

                    {pol.action === 'gray_block' && (
                      <div className='flex items-center gap-1'>
                        <Label className='text-muted-foreground text-xs'>
                          %
                        </Label>
                        <Input
                          type='number'
                          min={1}
                          max={100}
                          className='h-7 w-20 text-xs tabular-nums'
                          disabled={!canEdit}
                          value={pol.gray_block_percent}
                          onChange={(e) =>
                            updatePolicy(idx, (p) => ({
                              ...p,
                              gray_block_percent: Number(e.target.value) || 1,
                            }))
                          }
                        />
                      </div>
                    )}

                    <div className='ml-auto flex items-center gap-2'>
                      <Label className='text-xs'>{t('Risk shape only')}</Label>
                      <Switch
                        size='sm'
                        checked={pol.only_risk_shape}
                        disabled={!canEdit}
                        onCheckedChange={(checked) =>
                          updatePolicy(idx, (p) => ({
                            ...p,
                            only_risk_shape: checked,
                          }))
                        }
                      />
                      {canEdit && (
                        <Button
                          type='button'
                          variant='ghost'
                          size='icon'
                          className='text-destructive size-7'
                          aria-label={t('Delete policy')}
                          onClick={() => {
                            patch(
                              'source_policies',
                              draft.source_policies.filter((_, i) => i !== idx)
                            )
                            setPolicyIds((prev) =>
                              prev.filter((_, i) => i !== idx)
                            )
                          }}
                        >
                          <Trash2 className='size-3.5' />
                        </Button>
                      )}
                    </div>
                  </div>

                  <div className='grid gap-2 sm:grid-cols-2 lg:grid-cols-5'>
                    <div className='space-y-1'>
                      <Label className='text-[11px]'>{t('Groups')}</Label>
                      <Input
                        className='h-7 text-xs'
                        disabled={!canEdit}
                        value={formatStringListInline(pol.groups)}
                        onChange={(e) =>
                          updatePolicy(idx, (p) => ({
                            ...p,
                            groups: parseStringListInline(e.target.value),
                          }))
                        }
                      />
                    </div>
                    <div className='space-y-1'>
                      <Label className='text-[11px]'>{t('User IDs')}</Label>
                      <Input
                        className='h-7 font-mono text-xs'
                        disabled={!canEdit}
                        value={formatIntListText(pol.user_ids)}
                        onChange={(e) =>
                          updatePolicy(idx, (p) => ({
                            ...p,
                            user_ids: parseIntListText(e.target.value),
                          }))
                        }
                      />
                    </div>
                    <div className='space-y-1'>
                      <Label className='text-[11px]'>{t('Token IDs')}</Label>
                      <Input
                        className='h-7 font-mono text-xs'
                        disabled={!canEdit}
                        value={formatIntListText(pol.token_ids)}
                        onChange={(e) =>
                          updatePolicy(idx, (p) => ({
                            ...p,
                            token_ids: parseIntListText(e.target.value),
                          }))
                        }
                      />
                    </div>
                    <div className='space-y-1'>
                      <Label className='text-[11px]'>{t('User-Agents')}</Label>
                      <Input
                        className='h-7 font-mono text-xs'
                        disabled={!canEdit}
                        value={formatStringListInline(pol.user_agents)}
                        onChange={(e) =>
                          updatePolicy(idx, (p) => ({
                            ...p,
                            user_agents: parseStringListInline(e.target.value),
                          }))
                        }
                      />
                    </div>
                    <div className='space-y-1'>
                      <Label className='text-[11px]'>
                        {t('Model Prefixes')}
                      </Label>
                      <Input
                        className='h-7 font-mono text-xs'
                        disabled={!canEdit}
                        value={formatStringListInline(pol.model_prefixes)}
                        onChange={(e) =>
                          updatePolicy(idx, (p) => ({
                            ...p,
                            model_prefixes: parseStringListInline(
                              e.target.value
                            ),
                          }))
                        }
                      />
                    </div>
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  )
}
