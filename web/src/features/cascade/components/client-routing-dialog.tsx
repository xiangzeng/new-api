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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Label } from '@/components/ui/label'
import { cn } from '@/lib/utils'

import { saveCascadeClientRoutingPolicy } from '../api'
import { CLIENT_PROFILE_LIST } from '../lib/client-profiles'
import type {
  ClientProfile,
  ClientRoutingMode,
  EffectiveChannelClientRoutingPolicy,
} from '../types'

type ClientRoutingDialogProps = {
  channelId: number
  channelName: string
  group: string
  policy?: EffectiveChannelClientRoutingPolicy
  globalMode?: ClientRoutingMode
  open: boolean
  onOpenChange: (open: boolean) => void
}

const MODE_OPTIONS: { value: ClientRoutingMode; labelKey: string }[] = [
  { value: 'off', labelKey: 'Off' },
  { value: 'shadow', labelKey: 'Shadow' },
  { value: 'enforce', labelKey: 'Enforce' },
]

export function ClientRoutingDialog({
  channelId,
  channelName,
  group,
  policy,
  globalMode = 'off',
  open,
  onOpenChange,
}: ClientRoutingDialogProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()

  const [scope, setScope] = useState<'channel' | 'group'>(
    policy?.scope === 'group' ? 'group' : 'channel'
  )
  const [mode, setMode] = useState<ClientRoutingMode>(
    policy?.channel_mode ?? 'shadow'
  )
  const [allowed, setAllowed] = useState<ClientProfile[]>(
    policy?.allowed_client_profiles ?? []
  )

  const saveMutation = useMutation({
    mutationFn: async (payload: {
      scope: 'channel' | 'group'
      mode: ClientRoutingMode
      allowed: ClientProfile[]
    }) =>
      saveCascadeClientRoutingPolicy([
        {
          scope: payload.scope,
          channel_id: channelId,
          group,
          mode: payload.mode,
          allowed_client_profiles: payload.allowed,
        },
      ]),
    onSuccess: (res) => {
      if (!res.success) {
        toast.error(res.message || t('Save failed'))
        return
      }
      toast.success(t('Client routing policy saved'))
      queryClient.invalidateQueries({ queryKey: ['cascade', 'overview'] })
      queryClient.invalidateQueries({
        queryKey: ['cascade', 'client-routing-stats'],
      })
      onOpenChange(false)
    },
    onError: (err) => {
      toast.error(err instanceof Error ? err.message : t('Save failed'))
    },
  })

  const toggleProfile = (profile: ClientProfile, checked: boolean) => {
    setAllowed((prev) => {
      if (checked) {
        return prev.includes(profile) ? prev : [...prev, profile]
      }
      return prev.filter((item) => item !== profile)
    })
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className='sm:max-w-md'>
        <DialogHeader>
          <DialogTitle>
            {t('Client Admission Routing')} — #{channelId} {channelName}
          </DialogTitle>
          <DialogDescription>
            {t(
              'Restrict which client profiles may enter this channel. Non-matching traffic detours smoothly to the next channel without errors or clearing home affinity.'
            )}
          </DialogDescription>
        </DialogHeader>

        <div className='space-y-4'>
          {globalMode !== 'enforce' && (
            <div className='rounded-md border border-dashed border-amber-500/50 bg-amber-500/5 px-3 py-2 text-xs text-amber-700 dark:text-amber-300'>
              {globalMode === 'off'
                ? t(
                    'Global client routing mode is Off. Turn it on in Cascade Settings below for this policy to take effect.'
                  )
                : t(
                    'Global client routing mode is Shadow. Enforce policies are temporarily capped to observation mode.'
                  )}
            </div>
          )}

          <div className='space-y-2'>
            <Label>{t('Policy Scope')}</Label>
            <div className='space-y-1.5'>
              <label
                className={cn(
                  'flex cursor-pointer items-start gap-2.5 rounded-md border p-2.5 text-xs',
                  scope === 'channel'
                    ? 'border-primary bg-muted/40'
                    : 'border-border'
                )}
              >
                <input
                  type='radio'
                  name={`client-routing-scope-${channelId}`}
                  checked={scope === 'channel'}
                  onChange={() => setScope('channel')}
                  className='mt-0.5'
                />
                <span>
                  <span className='block font-medium'>
                    {t('Channel-wide (Recommended)')}
                  </span>
                  <span className='text-muted-foreground block'>
                    {t(
                      'Protects this channel across every group it belongs to'
                    )}
                  </span>
                </span>
              </label>
              <label
                className={cn(
                  'flex cursor-pointer items-start gap-2.5 rounded-md border p-2.5 text-xs',
                  scope === 'group'
                    ? 'border-primary bg-muted/40'
                    : 'border-border'
                )}
              >
                <input
                  type='radio'
                  name={`client-routing-scope-${channelId}`}
                  checked={scope === 'group'}
                  onChange={() => setScope('group')}
                  className='mt-0.5'
                />
                <span>
                  <span className='block font-medium'>
                    {t('Group override ({{group}})', { group })}
                  </span>
                  <span className='text-muted-foreground block'>
                    {t('Overrides the channel-wide default for this group only')}
                  </span>
                </span>
              </label>
            </div>
          </div>

          <div className='space-y-2'>
            <Label>{t('Routing Mode')}</Label>
            <div className='grid grid-cols-3 gap-2'>
              {MODE_OPTIONS.map((opt) => {
                const active = mode === opt.value
                return (
                  <Button
                    key={opt.value}
                    type='button'
                    size='sm'
                    variant={active ? 'default' : 'outline'}
                    className={cn(
                      active &&
                        opt.value === 'shadow' &&
                        'border-dashed border-amber-500 bg-amber-500/15 text-amber-800 hover:bg-amber-500/20 dark:text-amber-300'
                    )}
                    onClick={() => setMode(opt.value)}
                  >
                    {t(opt.labelKey)}
                  </Button>
                )
              })}
            </div>
          </div>

          <div className='space-y-2'>
            <Label>{t('Allowed client profiles (empty = unrestricted)')}</Label>
            <div className='grid grid-cols-2 gap-2'>
              {CLIENT_PROFILE_LIST.map((item) => {
                const checked = allowed.includes(item.key)
                return (
                  <label
                    key={item.key}
                    className={cn(
                      'flex cursor-pointer items-center gap-2 rounded-md border px-2.5 py-2 text-xs',
                      checked ? 'border-primary bg-muted/40' : 'border-border'
                    )}
                  >
                    <Checkbox
                      checked={checked}
                      onCheckedChange={(val) =>
                        toggleProfile(item.key, val === true)
                      }
                    />
                    <span
                      className={cn(
                        'size-2.5 shrink-0 rounded-[2px]',
                        item.dotClass
                      )}
                    />
                    <span className='min-w-0'>
                      <span className='block truncate font-medium'>
                        {t(item.labelKey)}
                      </span>
                      <span className='text-muted-foreground block font-mono text-[10px]'>
                        {item.key}
                      </span>
                    </span>
                  </label>
                )
              })}
            </div>
          </div>
        </div>

        <DialogFooter className='flex-row items-center justify-between sm:justify-between'>
          <Button
            type='button'
            variant='outline'
            size='sm'
            disabled={saveMutation.isPending}
            onClick={() =>
              saveMutation.mutate({ scope, mode: 'off', allowed: [] })
            }
          >
            {t('Reset to unrestricted')}
          </Button>
          <div className='flex items-center gap-2'>
            <Button
              type='button'
              variant='ghost'
              size='sm'
              onClick={() => onOpenChange(false)}
              disabled={saveMutation.isPending}
            >
              {t('Cancel')}
            </Button>
            <Button
              type='button'
              size='sm'
              disabled={saveMutation.isPending}
              onClick={() => saveMutation.mutate({ scope, mode, allowed })}
            >
              {t('Save')}
            </Button>
          </div>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
