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
import { useMutation } from '@tanstack/react-query'
import { Loader2, Search } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { PublicLayout } from '@/components/layout'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'

import { getKeyUsage, getKeyUsageLogs } from './api'
import { KeyUsageLogs } from './components/key-usage-logs'
import { KeyUsageSummary } from './components/key-usage-summary'

/**
 * Public page where whoever holds an API key (for example someone who bought it
 * from a reseller) checks its balance and recent calls without an account.
 * The key stays in memory only: never stored, never put into the URL.
 */
export function KeyQuery() {
  const { t } = useTranslation()
  const [keyInput, setKeyInput] = useState('')

  const lookup = useMutation({
    mutationFn: async (key: string) => {
      const [usage, logs] = await Promise.all([
        getKeyUsage(key),
        getKeyUsageLogs(key),
      ])
      return { usage, logs }
    },
  })

  const handleSubmit = (e: React.FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    const key = keyInput.trim()
    if (!key) return
    lookup.mutate(key)
  }

  return (
    <PublicLayout>
      <div className='mx-auto max-w-4xl space-y-6 py-6'>
        <div className='space-y-2'>
          <h1 className='text-2xl font-semibold'>
            {t('Check API key balance')}
          </h1>
          <p className='text-muted-foreground text-sm'>
            {t(
              'Enter your API key to see its remaining quota and recent calls. No sign-in needed.'
            )}
          </p>
        </div>

        <form onSubmit={handleSubmit} className='space-y-2'>
          <Label htmlFor='key-query-input'>API Key</Label>
          <div className='flex gap-2'>
            <Input
              id='key-query-input'
              value={keyInput}
              onChange={(e) => setKeyInput(e.target.value)}
              placeholder='sk-...'
              autoComplete='off'
              spellCheck={false}
              className='font-mono'
            />
            <Button
              type='submit'
              disabled={lookup.isPending || !keyInput.trim()}
            >
              {lookup.isPending ? (
                <Loader2 className='size-4 animate-spin' aria-hidden='true' />
              ) : (
                <Search className='size-4' aria-hidden='true' />
              )}
              {t('Look up')}
            </Button>
          </div>
        </form>

        {lookup.isError && (
          <Alert variant='destructive'>
            <AlertDescription>
              {lookup.error.message || t('Query failed')}
            </AlertDescription>
          </Alert>
        )}

        {lookup.data && (
          <>
            <KeyUsageSummary usage={lookup.data.usage} />
            <KeyUsageLogs logs={lookup.data.logs} />
          </>
        )}
      </div>
    </PublicLayout>
  )
}
