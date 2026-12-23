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
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { formatCNY } from '@/lib/currency'
import { formatNumber } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

const repeat = z.number().int().positive().max(525600)
export const schema = z
  .object({
    Cap: z.number().positive().max(1e12),
    Seconds: z.number().int().min(1).max(86400),
    Days: z.number().int().min(1).max(3650),
    Burn: z.boolean(),
    Hours: z.number().positive().max(87600),
    UrgentHours: z.number().positive().max(87600),
    LongDays: z.number().positive().max(3650),
    UrgentDays: z.number().positive().max(3650),
    WarnRepeat: repeat,
    UrgentRepeat: repeat,
    Tiers: z
      .array(
        z.object({
          Percent: z.number().min(0).max(100),
          Repeat: z.number().int().min(0).max(525600),
        })
      )
      .min(1),
  })
  .refine(
    (r) => new Set(r.Tiers.map((t) => t.Percent)).size === r.Tiers.length,
    { path: ['Tiers'] }
  )
  .refine((r) => r.UrgentHours <= r.Hours && r.UrgentDays <= r.LongDays, {
    path: ['UrgentHours'],
  })
export type Rules = z.infer<typeof schema>
export type Policy = {
  Revision: number
  Overrides: string[] | null
  Rules: Rules
}
export type Row = {
  Platform: {
    Source?: number
    ID: number
    Name: string
    Origin: string
    Mode: string
  }
  Policy: Policy
  State: {
    RetryAt?: number
    Success: number
    Balance: number | null
    Unit: string
    Raw: number | null
    Level: string
    Speed: number
    Hour: number | null
    Daily: number | null
    Miss: number
  }
}
export type Overview = { defaults: Policy; rows: Row[] }
export const base = '/api/upstream/inventory'
export async function read<T>(path: string): Promise<T> {
  return requireServerSuccess(
    (await api.get<{ success: boolean; data: T }>(base + path)).data
  ).data
}
export function useInventoryOverview(enabled = true) {
  return useQuery({
    queryKey: ['inventory'],
    queryFn: () => read<Overview>('/platforms'),
    refetchInterval: 15000,
    enabled,
  })
}

export function useDisplay() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const number = (n: number | null) => formatNumber(n, locale)
  const money = (n: number | null) => formatCNY(n, locale)
  const date = (s: number) =>
    s
      ? new Intl.DateTimeFormat(locale, {
          dateStyle: 'short',
          timeStyle: 'short',
          timeZone: 'Asia/Shanghai',
        }).format(s * 1000)
      : '—'
  function eta(row: Row) {
    const s = row.State
    if (s.Balance == null || s.Miss) return '—'
    if (s.Balance <= 0) return t('Depleted')
    if (s.Hour && s.Hour > 0) {
      return t('{{n}} h', { n: number(s.Balance / s.Hour) })
    }
    if (s.Daily && s.Daily > 0) {
      return t('{{n}} d', { n: number(s.Balance / s.Daily) })
    }
    return '—'
  }
  function balance(s: Row['State']) {
    if (s.Balance != null) return money(s.Balance)
    return s.Raw == null ? '—' : `${number(s.Raw)} ${s.Unit}`
  }
  return { number, money, date, eta, t, balance }
}
export function priority(row: Row) {
  const s = row.State
  if (s.Raw != null && s.Raw <= 0) return 0
  if (s.Miss >= 3 || s.Speed === 2) return 1
  if (s.Level || s.Speed) return 2
  if (s.Balance == null || s.Miss) return 3
  return 4
}
