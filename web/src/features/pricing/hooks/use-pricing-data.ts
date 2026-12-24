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
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { useStatus } from '@/hooks/use-status'

import { pricingQueryOptions } from '../api'
import { isAlibabaVendor } from '../lib/filters'
import type { PricingVendor } from '../types'

export function usePricingData(
  enabled = true,
  options?: { inlineError: boolean }
) {
  const { t } = useTranslation()
  const alibaba = t('Alibaba')
  const { status } = useStatus()

  const { data, isLoading, error, refetch } = useQuery({
    ...pricingQueryOptions,
    ...(options?.inlineError && {
      retry: false,
      meta: { errorToast: false, redirectOnServerError: false },
    }),
    enabled,
  })

  // Ensure rates never reach zero to prevent division errors
  const priceRate = useMemo(
    () => Math.max((status?.price as number) ?? 1, 0.001),
    [status?.price]
  )
  const usdExchangeRate = useMemo(
    () => Math.max((status?.usd_exchange_rate as number) ?? priceRate, 0.001),
    [status?.usd_exchange_rate, priceRate]
  )

  const groupDisplayNames = useMemo<Record<string, string>>(
    () => Object.assign(Object.create(null), data?.group_display_names),
    [data?.group_display_names]
  )

  const vendors = useMemo(() => {
    const unique = new Map<string, PricingVendor>()
    for (const vendor of data?.vendors ?? []) {
      const name = isAlibabaVendor(vendor.name) ? alibaba : vendor.name
      if (!unique.has(name)) unique.set(name, { ...vendor, name })
    }
    return [...unique.values()]
  }, [data?.vendors, alibaba])
  const models = useMemo(() => {
    if (!data?.data || !data?.vendors) return []

    const vendorMap = new Map(data.vendors.map((v) => [v.id, v]))

    return data.data.map((model) => {
      const vendor = model.vendor_id
        ? vendorMap.get(model.vendor_id)
        : undefined
      return {
        ...model,
        line_pricing_enabled: data.line_pricing_enabled,
        key: model.model_name,
        vendor_name: isAlibabaVendor(vendor?.name) ? alibaba : vendor?.name,
        vendor_icon: vendor?.icon,
        vendor_description: vendor?.description,
        group_ratio: model.line_ratios
          ? Object.fromEntries(
              Object.entries(data.group_ratio).map(([group, ratio]) => [
                group,
                ratio * (model.line_ratios?.[group] ?? 1),
              ])
            )
          : data.group_ratio,
        group_colors: data.group_colors,
        group_display_names: groupDisplayNames,
      }
    })
  }, [data, groupDisplayNames, alibaba])

  return {
    models,
    vendors,
    groupRatio: data?.group_ratio ?? {},
    groupColors: data?.group_colors,
    groupDisplayNames,
    usableGroup: data?.usable_group ?? {},
    endpointMap: data?.supported_endpoint ?? {},
    autoGroups: data?.auto_groups ?? [],
    modelOrder: data?.model_order,
    isLoading,
    error,
    refetch,
    priceRate,
    usdExchangeRate,
  }
}
