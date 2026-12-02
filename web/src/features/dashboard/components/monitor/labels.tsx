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
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { ANOMALY_SEVERITY_LABEL_KEYS } from '@/features/dashboard/lib/usage-monitor'
import type { AnomalySeverity } from '@/features/dashboard/types'

const SEVERITY_BADGE_VARIANT = {
  critical: 'destructive',
  warn: 'warning',
  info: 'secondary',
} as const

export function SeverityBadge(props: { severity: AnomalySeverity }) {
  const { t } = useTranslation()
  return (
    <Badge variant={SEVERITY_BADGE_VARIANT[props.severity] ?? 'secondary'}>
      {t(ANOMALY_SEVERITY_LABEL_KEYS[props.severity] ?? props.severity)}
    </Badge>
  )
}

/** Compact share chip, highlighted when the family is new for the user. */
export function FamilyChip(props: {
  name: string
  share: number
  highlight?: boolean
}) {
  return (
    <span
      className={
        props.highlight
          ? 'border-destructive/50 text-destructive inline-flex items-center rounded border px-1.5 text-[11px] leading-5 whitespace-nowrap'
          : 'text-muted-foreground inline-flex items-center rounded border px-1.5 text-[11px] leading-5 whitespace-nowrap'
      }
    >
      {props.name} {Math.round(props.share * 100)}%
    </span>
  )
}
