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

import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { formatNumber } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

export type Order = {
  id: string
  status: 'paid' | 'processing' | 'pending' | 'failed' | 'expired'
  created_at: number
  paid_at: number
  currency: string
  amount_minor: number
  contact_email: string
  items: { id: string; name: string; quantity: number; unit_minor: number }[]
}
type Totals = { today: number; month: number; total: number }
export type Summary = { cny: Totals; sgd: Totals; pending: number }
type Page = {
  items: Order[]
  total: number
  p: number
  page_size: number
  summary: Summary
}
type Detail = Order & {
  session_id: string
  payment_intent: string
  fee_minor: number | null
  net_minor: number | null
  settlement_currency: string
  events: {
    event_id: string
    type: string
    created: number
    payment_status: string
  }[]
}
export const initialFilters = {
  order_id: '',
  currency: '',
  status: '',
  from: '',
  to: '',
}
export type Filters = typeof initialFilters
const path = '/api/user/fde-orders'
const options = { gcTime: 0, retry: false, meta: { errorToast: false } }
export function useOrders(filters: Filters, p: number) {
  const params = {
    ...Object.fromEntries(Object.entries(filters).filter(([, v]) => !!v)),
    p,
    page_size: 20,
  }
  return useQuery({
    ...options,
    queryKey: ['fde-orders', params],
    queryFn: async ({ signal }) => {
      const result = await api.get<{ success: boolean; data: Page }>(path, {
        params,
        signal,
      })
      return requireServerSuccess(result.data).data
    },
  })
}
export function useOrder(id: string) {
  return useQuery({
    ...options,
    queryKey: ['fde-order', id],
    queryFn: async ({ signal }) => {
      const result = await api.get<{ success: boolean; data: Detail }>(
        `${path}/${encodeURIComponent(id)}`,
        { signal }
      )
      return requireServerSuccess(result.data).data
    },
  })
}
export function useOrderLabels() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const clock = new Intl.DateTimeFormat(locale, {
    dateStyle: 'short',
    timeStyle: 'short',
    timeZone: 'Asia/Singapore',
  })
  return {
    t,
    statuses: {
      paid: t('Paid'),
      pending: t('Awaiting payment'),
      processing: t('Processing'),
      failed: t('Failed'),
      expired: t('Expired'),
    },
    time: (seconds: number) => (seconds ? clock.format(seconds * 1000) : '—'),
    number: (n: number) => formatNumber(n, locale),
    // These are the original payment and settlement currencies, independent of wallet conversion settings.
    money: (minor: number, code: string) =>
      `${code.toUpperCase()} ${formatNumber(minor / 100, locale)}`,
  }
}
