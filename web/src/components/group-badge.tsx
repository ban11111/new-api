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
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { colorToBgClass } from '@/lib/colors'
import { isGroupColor, type GroupColor } from '@/lib/group-colors'
import { cn } from '@/lib/utils'

import { StatusBadge, type StatusBadgeProps } from './status-badge'
import { Badge } from './ui/badge'

export function GroupMultiplierBadge(props: {
  children?: ReactNode
  className?: string
  label?: string
  ratio?: number | null
}) {
  let colorClassName =
    'border-muted-foreground/30 bg-muted text-muted-foreground'
  if (props.ratio != null && props.ratio > 1) {
    colorClassName = 'border-warning/30 bg-warning/10 text-warning'
  } else if (props.ratio != null && props.ratio < 1) {
    colorClassName = 'border-info/30 bg-info/10 text-info'
  }

  return (
    <Badge
      variant='outline'
      className={cn(
        'relative h-5 min-w-12 rounded-full px-1.5 py-0 text-sm leading-none font-medium shadow-none',
        !props.label && 'tabular-nums',
        colorClassName,
        props.className
      )}
    >
      {props.children}
      <span>{props.label ?? `${props.ratio}x`}</span>
    </Badge>
  )
}

function priceTagTier(ratio: number) {
  if (ratio <= 0.3) return 'extra-deep'
  if (ratio <= 0.5) return 'deep'
  if (ratio <= 0.7) return 'medium'
  if (ratio < 1) return 'light'
  return 'list'
}

export function GroupPriceTag(props: {
  label: string
  ratio?: number
  atCardEdge?: boolean
}) {
  const { ratio, label, atCardEdge } = props
  if (ratio == null) {
    return (
      <span className='text-muted-foreground text-xs leading-4 font-medium wrap-anywhere whitespace-normal'>
        {label}
      </span>
    )
  }

  return (
    <span
      data-price-tier={priceTagTier(ratio)}
      className={cn(
        'inline-flex max-w-full drop-shadow-sm',
        atCardEdge && '-mr-4 ml-auto'
      )}
    >
      <GroupMultiplierBadge
        ratio={ratio}
        label={label}
        className={cn(
          'h-auto max-w-full rounded-l-none rounded-r-md border-0 bg-linear-to-r from-(--tag-start) to-(--tag-end) py-1.5 pr-2.5 pl-7 text-xs! leading-4 font-bold! text-(color:--tag-ink) tabular-nums wrap-anywhere whitespace-normal',
          '[clip-path:polygon(0_50%,10px_0,100%_0,100%_100%,10px_100%)] [mask-image:radial-gradient(circle_at_11px_50%,transparent_2.5px,black_3px)]',
          'before:absolute before:inset-y-0 before:left-5 before:border-l before:border-dashed before:border-current before:opacity-40',
          atCardEdge && 'rounded-r-none py-2 pr-4 pl-8 text-sm!'
        )}
      />
    </span>
  )
}

type GroupBadgeProps = Omit<
  StatusBadgeProps,
  'autoColor' | 'dotClassName' | 'label' | 'variant'
> & {
  color?: GroupColor
  group?: string | null
  label?: string
  ratio?: number | null
  ratioLabel?: string
  containerClassName?: string
}

function getGroupLabel(params: {
  labelOverride?: string
  groupName?: string
  isAutoGroup: boolean
  isEmptyGroup: boolean
  t: (key: string) => string
}): string {
  if (params.labelOverride) return params.labelOverride
  if (params.isEmptyGroup) return params.t('User Group')
  if (params.isAutoGroup) return params.t('Auto')
  return params.groupName ?? ''
}

export function GroupBadge(props: GroupBadgeProps) {
  const { t } = useTranslation()
  const {
    group,
    color,
    label: labelOverride,
    ratio,
    ratioLabel,
    containerClassName,
    copyable = false,
    showDot,
    className,
    ...badgeProps
  } = props
  const groupName = group?.trim()
  const isAutoGroup = groupName === 'auto'
  const isEmptyGroup = !groupName
  const isSpecialGroup = isAutoGroup || isEmptyGroup
  const groupColor = !isEmptyGroup && isGroupColor(color) ? color : undefined
  const label = getGroupLabel({
    labelOverride,
    groupName,
    isAutoGroup,
    isEmptyGroup,
    t,
  })

  const badge = (
    <StatusBadge
      {...badgeProps}
      copyable={copyable}
      label={label}
      showDot={showDot ?? Boolean(groupColor)}
      dotClassName={groupColor && colorToBgClass[groupColor]}
      autoColor={isSpecialGroup || groupColor ? undefined : groupName}
      className={cn(
        'min-w-0 shrink overflow-hidden',
        groupColor && 'text-foreground',
        className
      )}
    />
  )

  if (ratio == null && !ratioLabel) {
    return badge
  }

  return (
    <span
      className={cn(
        'inline-flex max-w-full min-w-0 items-center gap-2 text-sm',
        containerClassName
      )}
    >
      <span className='max-w-full min-w-0 overflow-hidden'>{badge}</span>
      <GroupMultiplierBadge ratio={ratio} label={ratioLabel} />
    </span>
  )
}
