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
import { cn } from '@/lib/utils'

export interface MiniBar {
  key: string
  value: number
  title: string
  tone?: 'normal' | 'current' | 'alert'
}

const BAR_TONE_CLASSES: Record<NonNullable<MiniBar['tone']>, string> = {
  normal: 'bg-muted-foreground/35',
  current: 'bg-foreground/75',
  alert: 'bg-destructive',
}

interface MiniBarsProps {
  bars: MiniBar[]
  className?: string
  barClassName?: string
}

/** Tiny proportional bar chart; each bar carries its own tooltip text. */
export function MiniBars(props: MiniBarsProps) {
  const max = Math.max(0, ...props.bars.map((bar) => bar.value))
  return (
    <div className={cn('flex h-6 items-end gap-0.5', props.className)}>
      {props.bars.map((bar) => {
        const height =
          max > 0 && bar.value > 0 ? Math.max(6, (bar.value / max) * 100) : 0
        return (
          <div
            key={bar.key}
            title={bar.title}
            className={cn('flex h-full w-1.5 items-end', props.barClassName)}
          >
            <div
              className={cn(
                'w-full rounded-[1px]',
                BAR_TONE_CLASSES[bar.tone ?? 'normal'],
                height === 0 && 'bg-muted h-px'
              )}
              style={height > 0 ? { height: `${height}%` } : undefined}
            />
          </div>
        )
      })}
    </div>
  )
}
