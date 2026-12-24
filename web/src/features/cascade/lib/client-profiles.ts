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
import type { ClientProfile, RiskDetourTag } from '../types'

export const RISK_TAG_LABELS: Record<RiskDetourTag, string> = {
  distillation: 'Bulk Distillation',
  risk_shape: 'Single turn without streaming or tools',
  suspect_ua: 'Suspicious client / Tavern',
  jailbreak: 'Jailbreak',
  explicit_nsfw: 'Explicit content',
  high_risk_abuse: 'High-risk misuse',
}

export type ClientProfileMeta = {
  key: ClientProfile
  labelKey: string
  shortKey: string
  barClass: string
  dotClass: string
}

export const CLIENT_PROFILE_LIST: ClientProfileMeta[] = [
  {
    key: 'codex_cli',
    labelKey: 'Codex CLI',
    shortKey: 'Codex',
    barClass: 'bg-emerald-600 dark:bg-emerald-500',
    dotClass: 'bg-emerald-600 dark:bg-emerald-500',
  },
  {
    key: 'claude_code',
    labelKey: 'Claude Code',
    shortKey: 'Claude',
    barClass: 'bg-sky-600 dark:bg-sky-500',
    dotClass: 'bg-sky-600 dark:bg-sky-500',
  },
  {
    key: 'opencode',
    labelKey: 'OpenCode',
    shortKey: 'OpenCode',
    barClass: 'bg-amber-500 dark:bg-amber-400',
    dotClass: 'bg-amber-500 dark:bg-amber-400',
  },
  {
    key: 'cursor_cline',
    labelKey: 'Cursor / Cline',
    shortKey: 'Cursor/Cline',
    barClass: 'bg-violet-500 dark:bg-violet-400',
    dotClass: 'bg-violet-500 dark:bg-violet-400',
  },
  {
    key: 'chat_client',
    labelKey: 'Chat Client',
    shortKey: 'Chat',
    barClass: 'bg-orange-500 dark:bg-orange-400',
    dotClass: 'bg-orange-500 dark:bg-orange-400',
  },
  {
    key: 'script_unknown',
    labelKey: 'Script / Unknown',
    shortKey: 'Unknown',
    barClass: 'bg-zinc-400 dark:bg-zinc-500',
    dotClass: 'bg-zinc-400 dark:bg-zinc-500',
  },
]

export const CLIENT_PROFILE_MAP: Record<ClientProfile, ClientProfileMeta> =
  Object.fromEntries(
    CLIENT_PROFILE_LIST.map((item) => [item.key, item])
  ) as Record<ClientProfile, ClientProfileMeta>

export function getClientProfileMeta(profile: string): ClientProfileMeta {
  return (
    CLIENT_PROFILE_MAP[profile as ClientProfile] ?? {
      key: 'script_unknown',
      labelKey: profile || 'Script / Unknown',
      shortKey: profile || 'Unknown',
      barClass: 'bg-zinc-400 dark:bg-zinc-500',
      dotClass: 'bg-zinc-400 dark:bg-zinc-500',
    }
  )
}
