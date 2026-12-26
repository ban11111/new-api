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
import { ChevronRight } from 'lucide-react'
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

import { GroupPriceTag } from '@/components/group-badge'
import { FormDescription } from '@/components/ui/form'
import { formatPriceShare } from '@/features/pricing/lib/price-share'

import type { ApiKeyLinePricing } from '../api'

export type KeyPriceScope = {
  group: string
  autoGroups?: string[] | null
  models?: string[]
}

export function ApiKeyLinePrice(
  props: KeyPriceScope & {
    onViewPrices?: (scope: KeyPriceScope) => void
    info?: { ratio: number | string; custom_line?: boolean }
    catalog?: { lines: Map<string, ApiKeyLinePricing>; autoGroups: string[] }
    canViewPricing?: boolean
    inForm?: boolean
  }
) {
  const { t, i18n } = useTranslation()
  const { group, info, catalog, models } = props
  const pricing = catalog?.lines.get(group)
  const groups = props.autoGroups?.length
    ? props.autoGroups
    : catalog?.autoGroups
  if (!group || !info) return null

  let label: string | null = null
  let multiplier: number | undefined
  if (group !== 'auto' && (info.custom_line || pricing?.custom)) {
    label =
      props.canViewPricing && !props.inForm
        ? t('View prices')
        : t('Custom pricing')
    // Only the pricing endpoint applies the personal override to custom rates.
    const ratio = pricing?.ratio
    if (ratio != null && Number.isFinite(ratio) && ratio >= 0 && ratio !== 1) {
      label += ` × ${ratio}`
    }
  } else {
    let low = Infinity
    let high = 0
    let verified = false
    const auto = group === 'auto'
    for (const id of auto ? (groups ?? []) : [group]) {
      const line = catalog?.lines.get(id)
      const ratio = auto ? line?.ratio : info.ratio
      if (
        line?.custom ||
        typeof ratio !== 'number' ||
        !Number.isFinite(ratio) ||
        ratio < 0
      ) {
        continue
      }
      const names = models?.length
        ? models.map((name) => name.trim())
        : (line?.models ?? [])
      for (const name of names) {
        if (!line?.models.has(name)) continue
        const rate = Number(
          (ratio * (line.multipliers.get(name) ?? 1)).toPrecision(15)
        )
        if (rate < low) verified = line.officialModels.has(name)
        else if (rate === low) verified ||= line.officialModels.has(name)
        low = Math.min(low, rate)
        high = Math.max(high, rate)
      }
      if (!auto && !Number.isFinite(low)) low = ratio
    }
    const price = formatPriceShare(
      t,
      i18n.resolvedLanguage || i18n.language,
      low,
      verified
    )
    if (price) {
      multiplier = low
      label =
        low < high || (auto && low < 1) ? t('From {{price}}', { price }) : price
    } else if (auto) label = t('Billed by the line used')
    else return null
  }

  const tag = <GroupPriceTag label={label} ratio={multiplier} />
  if (props.inForm) {
    return (
      <FormDescription className='min-w-0 leading-none' aria-live='polite'>
        {tag}
      </FormDescription>
    )
  }
  if (!props.canViewPricing) return tag
  return (
    <Link
      aria-haspopup='dialog'
      onClick={(e) => {
        if (!e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey) {
          e.preventDefault()
          e.stopPropagation()
          props.onViewPrices?.({ group, autoGroups: props.autoGroups, models })
        }
      }}
      to='/pricing'
      search={group === 'auto' ? {} : { group }}
      className='text-muted-foreground hover:text-foreground inline-flex min-h-8 max-w-full items-center gap-0.5 rounded-md focus-visible:ring-2'
    >
      {tag}
      <ChevronRight className='size-3.5 shrink-0' aria-hidden />
    </Link>
  )
}
