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
import type { Row } from '@tanstack/react-table'
import { ChevronRight, Settings2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { useAuthStore } from '@/stores/auth-store'

import { CHANNEL_STATUS } from '../constants'
import { formatChannelBalanceSummary } from '../lib/channel-balance'
import {
  isPlatformRow,
  latestPlatformBalanceSource,
} from '../lib/channel-utils'
import type { Channel } from '../types'
import { useChannels } from './channels-provider'

export function ChannelPlatformHeader({ row }: { row: Row<Channel> }) {
  const { t, i18n } = useTranslation()
  const { setOpen, setCurrentRow, sensitiveVisible } = useChannels()
  const user = useAuthStore((s) => s.auth.user)
  const origin = row.original.platform_origin
  const host = origin?.replace(/^https:\/\//, '')
  const label = sensitiveVisible ? host || t('Other channels') : '••••'
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const enabled = row.subRows.find(
    (child) => child.original.status === CHANNEL_STATUS.ENABLED
  )
  const representative = enabled ?? row.subRows[0]
  const source =
    origin && sensitiveVisible && isPlatformRow(row.original)
      ? latestPlatformBalanceSource(row.original.platformMembers)
      : undefined
  return (
    <div className='flex min-w-0 items-center gap-2'>
      <Button
        type='button'
        variant='ghost'
        className='h-auto min-h-9 min-w-0 shrink justify-start gap-1.5 px-1 py-1 pointer-coarse:min-h-11'
        onClick={row.getToggleExpandedHandler()}
        aria-expanded={row.getIsExpanded()}
      >
        <ChevronRight
          aria-hidden
          className={row.getIsExpanded() ? 'rotate-90' : ''}
        />
        <span className='flex min-w-0 flex-col items-start gap-x-3 sm:flex-row sm:items-center'>
          <span className='flex max-w-full min-w-0 items-center gap-1.5'>
            <span title={label} className='truncate font-semibold'>
              {label}
            </span>
            <span className='text-muted-foreground shrink-0 tabular-nums'>
              {formatNumber(row.subRows.length, locale)}
            </span>
          </span>
          {source && (
            <span
              title={`${source.name} · ${t('Last updated:')} ${formatTimestampToDate(source.balance_updated_time)}`}
              className='flex max-w-full min-w-0 flex-wrap items-baseline gap-x-1 text-start text-sm tabular-nums'
            >
              <span className='text-muted-foreground whitespace-normal'>
                {t('Current Balance')}
              </span>
              <span className='font-semibold [overflow-wrap:anywhere] whitespace-normal'>
                {formatChannelBalanceSummary(
                  source.balance_detail,
                  source.balance,
                  {
                    digitsLarge: 2,
                    digitsSmall: 4,
                    abbreviate: false,
                    locale,
                  }
                )}
              </span>
            </span>
          )}
        </span>
      </Button>
      {origin &&
        representative &&
        sensitiveVisible &&
        hasPermission(
          user,
          ADMIN_PERMISSION_RESOURCES.CHANNEL,
          ADMIN_PERMISSION_ACTIONS.SENSITIVE_WRITE
        ) && (
          <Button
            type='button'
            variant='outline'
            size='sm'
            aria-label={t('Platform settings')}
            className='h-auto min-h-8 shrink-0 whitespace-normal max-sm:max-w-[48%] pointer-coarse:min-h-11'
            onClick={() => {
              setCurrentRow(representative.original)
              setOpen('platform-settings')
            }}
          >
            <Settings2 aria-hidden data-icon='inline-start' />
            <span className='max-sm:hidden'>{t('Platform settings')}</span>
            <span className='sm:hidden'>{t('Settings')}</span>
          </Button>
        )}
    </div>
  )
}
