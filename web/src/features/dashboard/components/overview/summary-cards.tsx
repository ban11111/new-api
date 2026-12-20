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
import { Link } from '@tanstack/react-router'
import { ArrowUpRight, RefreshCw } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { getUserQuotaDates } from '@/features/dashboard/api'
import { getUserLogs, getUserLogStats } from '@/features/usage-logs/api'
import { LOG_TYPE_ENUM } from '@/features/usage-logs/constants'
import type { UsageLog } from '@/features/usage-logs/data/schema'
import { toIntlLocale } from '@/i18n/languages'
import { getSelf } from '@/lib/api'
import {
  formatLogQuota,
  formatNumber,
  formatTimestampToDate,
} from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { LineSparkline } from '../ui/stat-card'

export function SummaryCards(props: {
  showShortcuts: boolean
  isAdmin: boolean
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const userId = useAuthStore((s) => s.auth.user?.id)
  const [endTime, setEndTime] = useState(() => Date.now())
  useEffect(() => {
    function refreshRange() {
      if (document.visibilityState === 'visible') setEndTime(Date.now())
    }
    document.addEventListener('visibilitychange', refreshRange)
    return () => document.removeEventListener('visibilitychange', refreshRange)
  }, [])
  const startTime = endTime - 86400000
  const range = {
    start_timestamp: Math.floor(startTime / 1000),
    end_timestamp: Math.floor(endTime / 1000),
  }
  const search = { scope: 'self' as const, startTime, endTime }
  const consume = { ...range, type: LOG_TYPE_ENUM.CONSUME }
  const queryKey = ['dashboard', 'overview', userId, range]
  const balance = useQuery({
    queryKey: ['dashboard', 'balance', userId],
    queryFn: async () => {
      const response: { success: boolean; data?: { quota: number } } =
        requireServerSuccess(await getSelf())
      return response.data?.quota ?? null
    },
    enabled: !!userId,
    refetchOnWindowFocus: 'always',
  })
  const spending = useQuery({
    queryKey: [...queryKey, 'spending'],
    queryFn: async () =>
      requireServerSuccess(await getUserLogStats(consume)).data?.quota ?? null,
  })
  const requests = useQuery({
    queryKey: [...queryKey, 'requests'],
    queryFn: async () =>
      requireServerSuccess(await getUserLogs({ ...consume, page_size: 3 }))
        .data ?? null,
  })
  const errors = useQuery({
    queryKey: [...queryKey, 'errors'],
    queryFn: async () =>
      requireServerSuccess(
        await getUserLogs({ ...range, type: LOG_TYPE_ENUM.ERROR, page_size: 1 })
      ).data?.total ?? null,
  })
  const trend = useQuery({
    queryKey: [...queryKey, 'trend'],
    queryFn: async () => {
      const data = requireServerSuccess(
        await getUserQuotaDates({ ...range, default_time: 'hour' })
      ).data
      const buckets = Array<number>(24).fill(0)
      for (const item of data) {
        const index = Math.floor(
          (item.created_at - range.start_timestamp) / 3600
        )
        if (index >= 0 && index < 24) buckets[index] += item.quota ?? 0
      }
      return buckets
    },
  })
  const queries = [spending, requests, errors, trend, balance]
  const failed = queries.some(
    (q) => q.isError || (q.isSuccess && q.data == null)
  )
  const loading = queries.some((q) => q.isFetching)
  const metrics = [
    {
      title: t('Spending'),
      value: spending.data == null ? '—' : formatLogQuota(spending.data),
      type: String(LOG_TYPE_ENUM.CONSUME),
    },
    {
      title: t('Usage records'),
      value:
        requests.data?.total == null
          ? '—'
          : formatNumber(requests.data.total, locale),
      type: String(LOG_TYPE_ENUM.CONSUME),
    },
    {
      title: t('Error records'),
      value: errors.data == null ? '—' : formatNumber(errors.data, locale),
      type: String(LOG_TYPE_ENUM.ERROR),
    },
  ]
  const recent = (requests.data?.items ?? []) as UsageLog[]
  return (
    <>
      <section className='bg-card space-y-3 rounded-2xl border p-3 shadow-xs sm:p-5'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <div>
            <div className='text-muted-foreground text-sm'>
              {t('Available Balance')}
            </div>
            <div className='text-2xl font-semibold wrap-anywhere tabular-nums'>
              {balance.data == null ? '—' : formatLogQuota(balance.data)}
            </div>
          </div>
          <Button render={<Link to='/wallet' />}>{t('Recharge')}</Button>
        </div>
        <div className='flex flex-wrap items-center justify-between gap-1'>
          <h2 className='text-sm font-semibold'>
            {t('Last 24 hours')}{' '}
            <span className='text-muted-foreground font-normal'>
              · {formatTimestampToDate(endTime, 'milliseconds').slice(-8)}
            </span>
          </h2>
          <Button
            size='sm'
            variant='ghost'
            disabled={loading}
            aria-busy={loading}
            onClick={() => {
              setEndTime(Date.now())
              void balance.refetch()
            }}
          >
            <RefreshCw className={loading ? 'animate-spin' : ''} />
            {failed ? t('Retry') : t('Refresh')}
          </Button>
        </div>
        {failed && (
          <p role='alert' className='text-destructive text-sm'>
            {t('Some data could not be loaded.')}
          </p>
        )}
        <div className='grid grid-cols-3 gap-2 max-[380px]:grid-cols-2'>
          {metrics.map((m) => (
            <Link
              key={m.title}
              to='/usage-logs/$section'
              params={{ section: 'common' }}
              search={{ ...search, type: [m.type] }}
              className='bg-muted/50 hover:bg-muted flex flex-col justify-between rounded-lg p-2 wrap-anywhere max-[380px]:first:order-first max-[380px]:first:col-span-2 sm:p-3'
            >
              <span className='text-muted-foreground text-sm'>
                {m.title} <ArrowUpRight className='inline size-3' aria-hidden />
              </span>
              <span className='font-semibold tabular-nums sm:text-xl'>
                {m.value}
              </span>
            </Link>
          ))}
        </div>
        <div className='flex flex-wrap gap-2'>
          {props.showShortcuts && (
            <>
              <Button variant='outline' render={<Link to='/playground' />}>
                {t('Model test')}
              </Button>
              <Button variant='outline' render={<Link to='/keys' />}>
                {t('API Keys')}
              </Button>
            </>
          )}
          <Button
            variant='outline'
            render={
              <Link
                to='/usage-logs/$section'
                params={{ section: 'common' }}
                search={{ scope: 'self' }}
              />
            }
          >
            {t('Usage Logs')}
          </Button>
          {props.isAdmin && (
            <Button variant='outline' render={<Link to='/channels' />}>
              {t('Channels')}
            </Button>
          )}
          <Button variant='ghost' render={<Link to='/pricing' />}>
            {t('Models & pricing')}
          </Button>
        </div>
      </section>
      <section className='bg-card space-y-3 rounded-2xl border p-3 sm:p-5'>
        <Link
          to='/dashboard/$section'
          params={{ section: 'models' }}
          className='flex items-center justify-between gap-2 text-sm font-medium hover:underline'
        >
          {t('Spending trend')}
          <span className='text-primary flex items-center gap-1'>
            {t('Usage analytics')}
            <ArrowUpRight className='size-4' />
          </span>
        </Link>
        {trend.data && <LineSparkline values={trend.data} tone='accent-2' />}
        <h2 className='text-sm font-semibold'>{t('Recent usage')}</h2>
        {requests.data && !recent.length && (
          <p className='text-muted-foreground text-sm'>
            {t('No usage in the last 24 hours.')}
          </p>
        )}
        {recent.map((log) => (
          <Link
            key={log.id}
            to='/usage-logs/$section'
            params={{ section: 'common' }}
            search={{
              ...search,
              type: ['2'],
              requestId: log.request_id || undefined,
            }}
            className='flex items-center justify-between gap-2 border-t pt-2 text-sm hover:underline'
          >
            <span className='min-w-0 wrap-anywhere'>
              {log.model_name || '—'}
              <span className='text-muted-foreground block text-xs'>
                {formatTimestampToDate(log.created_at)}
              </span>
            </span>
            <span className='tabular-nums'>{formatLogQuota(log.quota)}</span>
          </Link>
        ))}
      </section>
    </>
  )
}
