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
import type { TFunction } from 'i18next'

import { toIntlLocale } from '@/i18n/languages'

import type { PricingModel } from '../types'

// A source fingerprint covers the model base, not plugin-specific rates.
export function hasOfficialBasePrice(model: PricingModel): boolean {
  return Boolean(
    model.source?.url &&
    model.source.date &&
    (!model.source.preset ||
      model.source.url === 'https://models.dev/api.json' ||
      model.source.url ===
        'https://basellm.github.io/llm-metadata/api/newapi/ratio_config-v1-base.json') &&
    !model.billing_plugin_variants?.length &&
    !model.billing_usage_schema
  )
}

export function formatPriceShare(
  t: TFunction,
  language: string,
  ratio: number,
  official: boolean
): string | null {
  if (!Number.isFinite(ratio) || ratio < 0 || ratio > 1) return null
  if (ratio === 1) return official ? t('Official list price') : null

  // Small but nonzero ratios must not round to 0% in a price comparison.
  const percent = new Intl.NumberFormat(toIntlLocale(language), {
    style: 'percent',
    maximumSignificantDigits: 17,
  }).format(ratio)
  return official
    ? t('{{percent}} of official price', { percent })
    : t('{{percent}} of base price', { percent })
}
