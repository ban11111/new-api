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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { sideDrawerContentClassName } from '@/components/drawer-layout'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  Sheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
  SheetDescription,
} from '@/components/ui/sheet'
import { ModelDetailsContent } from '@/features/pricing/components/model-details'
import { usePricingData } from '@/features/pricing/hooks/use-pricing-data'
import { compareModelVersions } from '@/lib/model-version'

export default function KeyPriceDrawer({
  group,
  models,
  onOpenChange,
}: {
  group: string
  models?: string[]
  onOpenChange: (open: boolean) => void
}) {
  const { t } = useTranslation()
  const pricing = usePricingData()
  const [name, setName] = useState('')
  const allowed = new Set(models?.map((m) => m.trim()))
  const groups = group === 'auto' ? pricing.autoGroups : [group]
  const options = pricing.models.filter(
    (m) =>
      (!allowed.size || allowed.has(m.model_name)) &&
      m.enable_groups.some((g) => groups.includes(g))
  )
  options.sort((a, b) => compareModelVersions(a.model_name, b.model_name))
  const model = options.find((m) => m.model_name === name) ?? options[0]
  return (
    <Sheet open onOpenChange={onOpenChange}>
      <SheetContent
        side='right'
        className={sideDrawerContentClassName('sm:max-w-2xl lg:max-w-3xl', {
          safeArea: true,
        })}
      >
        <SheetHeader className='shrink-0 gap-2 pr-12'>
          <SheetTitle>{t('View prices')}</SheetTitle>
          <SheetDescription className='sr-only'>
            {t('Model details')}
          </SheetDescription>
          {model && (
            <NativeSelect
              aria-label={t('Model')}
              className='w-full min-w-0'
              value={model.model_name}
              onChange={(e) => setName(e.target.value)}
            >
              {options.map((m) => (
                <NativeSelectOption key={m.model_name} value={m.model_name}>
                  {m.model_name}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          )}
        </SheetHeader>
        <div
          className='min-h-0 flex-1 overflow-y-auto px-4 pb-6'
          key={model?.model_name}
        >
          {pricing.isLoading && <LoadingState />}
          {!!pricing.error && (
            <ErrorState onRetry={() => void pricing.refetch()} />
          )}
          {!pricing.isLoading && !pricing.error && !model && <EmptyState />}
          {!pricing.error && model && (
            <ModelDetailsContent
              {...pricing}
              model={model}
              selectedLine={group === 'auto' ? undefined : group}
              tokenUnit='M'
            />
          )}
        </div>
      </SheetContent>
    </Sheet>
  )
}
