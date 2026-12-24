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

import { BadgeCell, TruncatedCell } from '@/components/data-table'
import { GroupBadge } from '@/components/group-badge'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { useMediaQuery } from '@/hooks'
import { isGroupColor, type GroupColor } from '@/lib/group-colors'
import { cn } from '@/lib/utils'

import { API_KEY_CARD_MAX_WIDTH } from '../constants'
import { GroupRatioBadge, type GroupRatio } from './auto-group-visuals'

const groupTagColors = {
  blue: 'border-blue-500/30 bg-blue-500/10 text-blue-800 dark:text-blue-200',
  teal: 'border-teal-500/30 bg-teal-500/10 text-teal-800 dark:text-teal-200',
  green:
    'border-green-500/30 bg-green-500/10 text-green-800 dark:text-green-200',
  amber:
    'border-amber-500/30 bg-amber-500/10 text-amber-800 dark:text-amber-200',
  red: 'border-red-500/30 bg-red-500/10 text-red-800 dark:text-red-200',
  purple:
    'border-purple-500/30 bg-purple-500/10 text-purple-800 dark:text-purple-200',
  pink: 'border-pink-500/30 bg-pink-500/10 text-pink-800 dark:text-pink-200',
  grey: 'border-gray-400/30 bg-gray-400/10 text-gray-700 dark:text-gray-200',
} satisfies Record<GroupColor, string>

type ApiKeyGroupCellProps = {
  crossGroupRetry: boolean
  group: string
  customGroups?: string[]
  displayName?: string
  inherited?: boolean
  color?: GroupColor
  ratio?: GroupRatio
  shouldReduceMotion: boolean
}

export function ApiKeyGroupCell(props: ApiKeyGroupCellProps) {
  const { t } = useTranslation()
  const isMobile = useMediaQuery(`(max-width: ${API_KEY_CARD_MAX_WIDTH}px)`)

  const group = props.group?.trim() || ''
  const displayName = props.displayName?.trim() || undefined
  const inherited = props.inherited || !group
  const groupTagClass = cn(
    'h-auto min-h-6 rounded-md border px-2 py-0.5 font-semibold',
    isMobile &&
      'whitespace-normal [&>span:last-child]:wrap-anywhere [&>span:last-child]:whitespace-normal',
    group && isGroupColor(props.color)
      ? groupTagColors[props.color]
      : 'border-current/20 bg-current/5'
  )
  if (group !== 'auto') {
    const ratio =
      group && typeof props.ratio === 'number' ? props.ratio : undefined
    return (
      <TruncatedCell
        className={isMobile ? 'max-w-full' : 'max-w-50'}
        tabIndex={0}
        tooltipContent={inherited ? t('Default line') : displayName || group}
        tooltipClassName='break-all'
      >
        <GroupBadge
          group={group}
          color={props.color}
          label={displayName}
          ratio={ratio}
          ratioLabel={
            inherited && ratio === undefined ? t('Inherited') : undefined
          }
          type='badge'
          className={groupTagClass}
          containerClassName={cn(
            'gap-1.5 align-middle',
            isMobile && 'flex-wrap'
          )}
        />
      </TruncatedCell>
    )
  }

  if (props.customGroups?.length) {
    const title = props.customGroups.join(' · ')
    return (
      <TruncatedCell
        className={
          isMobile ? 'max-w-full wrap-anywhere whitespace-normal' : 'max-w-48'
        }
        tabIndex={0}
        tooltipContent={title}
        tooltipClassName='break-all'
      >
        {title}
      </TruncatedCell>
    )
  }
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <BadgeCell
            data-api-key-group-cell='auto'
            tabIndex={0}
            className={cn(
              'ml-0 gap-1.5 overflow-visible text-xs',
              isMobile ? 'flex-wrap' : 'max-w-50'
            )}
          />
        }
      >
        <GroupBadge
          group={group}
          color={props.color}
          label={displayName || t('Cross-line')}
          type='badge'
          className={cn(groupTagClass, !props.color && 'text-info')}
        />
        <GroupRatioBadge
          ratio={props.ratio}
          isAuto
          shouldReduceMotion={props.shouldReduceMotion}
        />
      </TooltipTrigger>
      <TooltipContent>
        <span className='text-xs'>
          {t(
            'Automatically selects the best available group with circuit breaker mechanism'
          )}
        </span>
      </TooltipContent>
    </Tooltip>
  )
}
