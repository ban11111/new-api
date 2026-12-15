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
import {
  formatPriceShare,
  hasOfficialBasePrice,
  isDiscountRatio,
} from '@/features/pricing/lib/price-share'

import { isUnconfiguredTaskUsageModel } from '../lib/dynamic-price'
import type { PricingModel } from '../types'

export function PriceMultiplierBadge(props: {
  model: PricingModel
  group?: string
  atCardEdge?: boolean
  groupRatio?: Record<string, number>
}) {
  const { t, i18n } = useTranslation()
  const { model, group, groupRatio = model.group_ratio } = props
  if (!group || isUnconfiguredTaskUsageModel(model)) return null

  const custom = Object.hasOwn(model.line_prices ?? {}, group)
  const ratio = groupRatio?.[group]
  if (ratio == null || !Number.isFinite(ratio) || ratio < 0) return null
  if (!custom && !isDiscountRatio(ratio)) return null

  let label = t('Custom pricing')
  if (!custom) {
    label = formatPriceShare(
      t,
      i18n.resolvedLanguage || i18n.language,
      ratio,
      hasOfficialBasePrice(model)
    )
  } else if (ratio !== 1) {
    label += ` × ${ratio}`
  }

  return (
    <GroupPriceTag
      ratio={custom ? undefined : ratio}
      label={label}
      atCardEdge={props.atCardEdge}
    />
  )
}
