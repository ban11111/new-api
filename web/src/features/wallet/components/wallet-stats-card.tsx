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
import { Activity, BarChart3, WalletCards } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { IconBadge, type IconBadgeTone } from '@/components/ui/icon-badge'
import { Skeleton } from '@/components/ui/skeleton'
import { formatQuota } from '@/lib/format'
import { cn } from '@/lib/utils'

import type { UserWalletData } from '../types'

interface WalletStatsCardProps {
  user: UserWalletData | null
  loading?: boolean
  sidebar?: boolean
}

export function WalletStatsCard(props: WalletStatsCardProps) {
  const { t } = useTranslation()
  const stats: {
    label: string
    value: string
    icon: typeof WalletCards
    tone: IconBadgeTone
  }[] = [
    {
      label: t('Current Balance'),
      value: formatQuota(props.user?.quota ?? 0),
      icon: WalletCards,
      tone: 'success',
    },
    {
      label: t('Total Usage'),
      value: formatQuota(props.user?.used_quota ?? 0),
      icon: BarChart3,
      tone: 'info',
    },
    {
      label: t('API Requests'),
      value: (props.user?.request_count ?? 0).toLocaleString(),
      icon: Activity,
      tone: 'chart-4',
    },
  ]

  return (
    <div
      className={cn(
        'grid grid-cols-3 divide-x rounded-2xl border',
        props.sidebar && '@4xl:h-full @4xl:grid-cols-2 @4xl:divide-x-0'
      )}
    >
      {stats.map((item, index) => (
        <div
          key={item.label}
          className={cn(
            'flex min-w-0 flex-col justify-center gap-1.5 p-2.5 sm:gap-2 sm:p-5',
            props.sidebar &&
              index === 0 &&
              '@4xl:col-span-full @4xl:border-b @4xl:bg-emerald-50/40 @4xl:rounded-t-2xl dark:@4xl:bg-emerald-950/20',
            props.sidebar && index === 2 && '@4xl:border-l'
          )}
        >
          <div className='text-muted-foreground flex items-center gap-2 text-xs font-medium wrap-anywhere sm:text-sm'>
            <IconBadge tone={item.tone} size='stat' className='max-sm:hidden'>
              <item.icon />
            </IconBadge>
            {item.label}
          </div>
          {props.loading ? (
            <Skeleton className='h-6 w-2/3' />
          ) : (
            <div
              className={cn(
                'text-base font-semibold tracking-tight wrap-anywhere tabular-nums sm:text-xl',
                props.sidebar && index === 0 && '@4xl:text-4xl'
              )}
            >
              {item.value}
            </div>
          )}
        </div>
      ))}
    </div>
  )
}
