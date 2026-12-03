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
import { useQuery } from '@tanstack/react-query'
import { TriangleAlert } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { formatQuota } from '@/lib/format'

import { getTokenQuotaSummary } from '../api'
import { TOKEN_QUOTA_SUMMARY_QUERY_KEY } from '../constants'

type OversellHintProps = {
  /** Net quota this change hands out to keys, in quota units */
  addedQuota: number
  enabled: boolean
}

/**
 * Non-blocking warning when the quota handed out to keys would exceed the wallet.
 * Key quota is only a spending cap: every key draws from the same wallet.
 */
export function OversellHint(props: OversellHintProps) {
  const { t } = useTranslation()
  const { data } = useQuery({
    queryKey: TOKEN_QUOTA_SUMMARY_QUERY_KEY,
    queryFn: getTokenQuotaSummary,
    enabled: props.enabled,
    staleTime: 0,
  })
  const summary = data?.success ? data.data : undefined
  if (!props.enabled || !summary || props.addedQuota <= 0) return null

  const total = summary.allocated_quota + props.addedQuota
  const excess = total - summary.wallet_quota
  if (excess <= 0) return null

  return (
    <Alert className='border-amber-500/40 bg-amber-500/5 text-amber-700 dark:text-amber-400'>
      <TriangleAlert aria-hidden='true' />
      <AlertTitle>{t('Oversell warning')}</AlertTitle>
      <AlertDescription className='text-amber-700/90 dark:text-amber-400/90'>
        {t(
          'Wallet balance {{wallet}}, unused quota already on keys {{allocated}}, this change adds {{added}}: {{excess}} over the balance. Key quota does not reserve balance; once the wallet runs out every key stops.',
          {
            wallet: formatQuota(summary.wallet_quota),
            allocated: formatQuota(summary.allocated_quota),
            added: formatQuota(props.addedQuota),
            excess: formatQuota(excess),
          }
        )}
      </AlertDescription>
    </Alert>
  )
}
