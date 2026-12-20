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
import { getRouteApi } from '@tanstack/react-router'
import dayjs from 'dayjs'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { formatLogQuota } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import { getLogStats, getUserLogStats } from '../api'
import { LOG_TYPE_ENUM } from '../constants'
import { buildApiParams } from '../lib/utils'
import { useLogsViewScope, useUsageLogsContext } from './usage-logs-provider'

const route = getRouteApi('/_authenticated/usage-logs/$section')

function StatBadge(props: {
  label: string
  value: string | number
  accent: string
}) {
  return (
    <span className='border-border/60 bg-muted/25 inline-flex min-h-7 items-center gap-2 rounded-md border px-2.5 text-xs wrap-anywhere shadow-xs'>
      <span className={cn('h-3.5 w-0.5 rounded-full', props.accent)} />
      <span className='text-muted-foreground'>{props.label}</span>
      <span className='text-foreground/85 font-mono font-semibold tabular-nums'>
        {props.value}
      </span>
    </span>
  )
}

export function CommonLogsStats() {
  const { t } = useTranslation()
  const { isAdminView: isAdmin } = useLogsViewScope()
  const searchParams = route.useSearch()
  const { sensitiveVisible } = useUsageLogsContext()

  const userId = useAuthStore((s) => s.auth.user?.id)
  const params = buildApiParams({ page: 1, pageSize: 1, searchParams, isAdmin })
  // The statistics endpoint only sums consumption and cannot filter by request ID.
  const supported =
    !params.request_id &&
    !params.upstream_request_id &&
    (!params.type || params.type === LOG_TYPE_ENUM.CONSUME)
  const {
    data: stats,
    dataUpdatedAt,
    isLoading,
    isError,
    refetch,
  } = useQuery({
    queryKey: ['usage-logs-stats', userId, isAdmin, searchParams],
    enabled: supported,
    retry: false,
    queryFn: async () =>
      requireServerSuccess(
        await (isAdmin ? getLogStats(params) : getUserLogStats(params))
      ).data ?? null,
  })
  if (!supported) return null
  if (isLoading) return <Skeleton className='h-7 w-full max-w-64' />
  if (isError || stats?.quota == null) {
    return (
      <Button variant='outline' size='sm' onClick={() => void refetch()}>
        {t('Spending')} · {t('Retry')}
      </Button>
    )
  }
  return (
    <div className='flex min-w-0 flex-wrap items-center gap-2'>
      <StatBadge
        label={t('Spending')}
        value={sensitiveVisible ? formatLogQuota(stats.quota) : '••••'}
        accent='bg-sky-500/70'
      />
      <div className='text-muted-foreground flex flex-wrap items-center gap-2 text-xs'>
        <span>
          {t('Last 60 seconds')} · {dayjs(dataUpdatedAt).format('HH:mm:ss')}
        </span>
        <span>RPM {stats.rpm ?? '—'}</span>
        <span>TPM {stats.tpm ?? '—'}</span>
      </div>
    </div>
  )
}
