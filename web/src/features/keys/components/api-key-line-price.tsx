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
import { lazy, Suspense, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { GroupPriceTag } from '@/components/group-badge'
import { FormDescription } from '@/components/ui/form'
import { formatPriceShare } from '@/features/pricing/lib/price-share'

import type { ApiKeyLinePricing } from '../api'

const KeyPriceDrawer = lazy(() => import('./key-price-drawer'))

export function ApiKeyLinePrice(props: {
  group: string
  info?: { ratio: number | string; custom_line?: boolean }
  pricing?: ApiKeyLinePricing
  canViewPricing?: boolean
  models?: string[]
  inForm?: boolean
}) {
  const { t, i18n } = useTranslation()
  const [open, setOpen] = useState(false)
  const { group, info, pricing, models } = props
  if (!group || !info) return null

  let label: string | null
  let multiplier: number | undefined
  if (group === 'auto') {
    label = t('Billed by the line used')
  } else if (info.custom_line || pricing?.custom) {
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
    const { ratio } = info
    if (typeof ratio !== 'number') return null
    const allowed = models?.length
      ? models
          .map((name) => name.trim())
          .filter((name) => pricing?.models.has(name))
      : (pricing?.models ?? [])
    let low = Infinity
    let high = 0
    let verified = false
    for (const name of allowed) {
      const factor = pricing?.multipliers.get(name) ?? 1
      const official = pricing?.officialModels.has(name) ?? false
      if (factor < low) verified = official
      else if (factor === low) verified ||= official
      low = Math.min(low, factor)
      high = Math.max(high, factor)
    }
    multiplier = Number(
      (ratio * (Number.isFinite(low) ? low : 1)).toPrecision(15)
    )
    label = formatPriceShare(
      t,
      i18n.resolvedLanguage || i18n.language,
      multiplier,
      verified
    )
    if (label == null) return null
    if (low < high && ratio > 0) {
      label = t('From {{price}}', { price: label })
    }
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
    <>
      <Link
        aria-haspopup='dialog'
        onClick={(e) => {
          if (!e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey) {
            e.preventDefault()
            e.stopPropagation()
            setOpen(true)
          }
        }}
        to='/pricing'
        search={group === 'auto' ? {} : { group }}
        className='text-muted-foreground hover:text-foreground inline-flex min-h-8 max-w-full items-center gap-0.5 rounded-md focus-visible:ring-2'
      >
        {tag}
        <ChevronRight className='size-3.5 shrink-0' aria-hidden />
      </Link>
      {open && (
        <Suspense fallback={null}>
          <KeyPriceDrawer
            group={group}
            models={models}
            onOpenChange={setOpen}
          />
        </Suspense>
      )}
    </>
  )
}
