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
import { Link } from '@tanstack/react-router'
import dayjs from 'dayjs'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { IconBadge } from '@/components/ui/icon-badge'
import { Skeleton } from '@/components/ui/skeleton'
import { getUserQuotaDates } from '@/features/dashboard/api'
import { useModelStatCardsConfig } from '@/features/dashboard/hooks/use-dashboard-config'
import {
  buildQueryParams,
  calculateDashboardStats,
  getDefaultDays,
} from '@/features/dashboard/lib'
import type {
  QuotaDataItem,
  DashboardFilters,
} from '@/features/dashboard/types'
import { toIntlLocale } from '@/i18n/languages'
import { formatCompactNumber, formatNumber, formatLogQuota } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'
import { computeTimeRange } from '@/lib/time'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

interface LogStatCardsProps {
  filters?: DashboardFilters
  onDataUpdate?: (
    data: QuotaDataItem[],
    loading: boolean,
    error?: boolean
  ) => void
}

const MAX_INLINE_STAT_CHARS = 7

function formatStatNumber(value: number, locale: Intl.LocalesArgument) {
  const fullValue = formatNumber(value, locale)
  const displayValue =
    fullValue.length > MAX_INLINE_STAT_CHARS
      ? formatCompactNumber(value, locale)
      : fullValue

  return {
    displayValue,
    fullValue,
  }
}

export function LogStatCards(props: LogStatCardsProps) {
  const { t, i18n } = useTranslation()
  const statCardsConfig = useModelStatCardsConfig()
  const user = useAuthStore((state) => state.auth.user)
  const isAdmin = !!(user?.role && user.role >= 10)
  const [stats, setStats] = useState<ReturnType<
    typeof calculateDashboardStats
  > | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState(false)

  const [expanded, setExpanded] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const [range, setRange] = useState<{
    start_timestamp: number
    end_timestamp: number
  }>()
  const timeRangeMinutes = range
    ? (range.end_timestamp - range.start_timestamp) / 60
    : 0

  const { filters, onDataUpdate } = props

  useEffect(() => {
    const abortController = new AbortController()
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setLoading(true)

    setError(false)
    onDataUpdate?.([], true)

    const timeRange = computeTimeRange(
      getDefaultDays(filters?.time_granularity),
      filters?.start_timestamp,
      filters?.end_timestamp ?? new Date()
    )
    setRange(timeRange)
    void getUserQuotaDates(buildQueryParams(timeRange, filters), isAdmin)
      .then((res) => {
        if (abortController.signal.aborted) return
        const data = requireServerSuccess(res).data || []
        setStats(calculateDashboardStats(data))
        onDataUpdate?.(data, false)
      })
      .catch(() => {
        if (abortController.signal.aborted) return
        setStats(null)
        setError(true)
        onDataUpdate?.([], false, true)
      })
      .finally(() => {
        if (!abortController.signal.aborted) {
          setLoading(false)
        }
      })

    return () => {
      abortController.abort()
    }
  }, [filters, isAdmin, onDataUpdate, attempt])

  const adaptedStats = {
    rpm: stats?.totalCount ?? 0,
    quota: stats?.totalQuota ?? 0,
    tpm: stats?.totalTokens ?? 0,
    cacheRead: stats?.totalCacheReadTokens ?? 0,
    cacheCreation: stats?.totalCacheCreationTokens ?? 0,
  }

  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const items = statCardsConfig.map((config) => {
    const rawValue = config.getValue(adaptedStats, timeRangeMinutes)
    const formatted =
      config.key === 'quota'
        ? {
            displayValue: formatLogQuota(rawValue),
            fullValue: formatLogQuota(rawValue),
          }
        : formatStatNumber(rawValue, locale)

    return {
      key: config.key,
      title: config.title,
      value: formatted.displayValue,
      fullValue: formatted.fullValue,

      icon: config.icon,
      iconTone: config.iconTone,
    }
  })

  if (error) return <ErrorState onRetry={() => setAttempt((a) => a + 1)} />
  return (
    <section className='rounded-lg border'>
      {range && (
        <div className='text-muted-foreground flex flex-wrap items-center justify-between gap-1 px-3 py-2 text-sm'>
          <span>
            {dayjs.unix(range.start_timestamp).format('YYYY-MM-DD HH:mm')} –{' '}
            {dayjs.unix(range.end_timestamp).format('YYYY-MM-DD HH:mm')}
          </span>
          <Link
            className='text-primary hover:underline'
            to='/usage-logs/$section'
            params={{ section: 'common' }}
            search={{
              scope: isAdmin ? 'all' : 'self',
              username: filters?.username || undefined,
              startTime: range.start_timestamp * 1000,
              endTime: range.end_timestamp * 1000,
              type: ['2'],
            }}
          >
            {t('Usage Logs')}
          </Link>
        </div>
      )}
      <div className='bg-border grid grid-cols-2 gap-px border-y sm:grid-cols-3'>
        {items.slice(0, expanded ? items.length : 3).map((it) => {
          const Icon = it.icon
          return (
            <div
              key={it.key}
              role='group'
              aria-label={it.title}
              aria-busy={loading}
              className={cn(
                'min-w-0 bg-card p-2 sm:p-3',
                it.key === 'avgTpm' && 'sm:col-span-3',
                it.key === 'quota' && 'max-sm:col-span-2 max-sm:order-first'
              )}
            >
              <div className='text-muted-foreground flex items-center gap-2 text-sm wrap-anywhere'>
                <IconBadge
                  tone={it.iconTone}
                  size='stat'
                  className='size-5 shrink-0 rounded-md [&>svg]:size-3'
                >
                  <Icon />
                </IconBadge>
                {it.title}
              </div>
              {loading ? (
                <Skeleton className='mt-1 h-6 w-16' />
              ) : (
                <div
                  className='mt-1 font-semibold wrap-anywhere tabular-nums sm:text-xl'
                  title={it.fullValue}
                >
                  {it.value}
                </div>
              )}
            </div>
          )
        })}
      </div>
      <Button
        variant='ghost'
        className='w-full'
        aria-expanded={expanded}
        onClick={() => setExpanded((value) => !value)}
      >
        {expanded ? t('Collapse') : t('Advanced metrics')}
      </Button>
    </section>
  )
}
