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
import { ArrowLeft, ChevronRight } from 'lucide-react'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { sideDrawerContentClassName } from '@/components/drawer-layout'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { GroupMultiplierBadge } from '@/components/group-badge'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import {
  Sheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
  SheetDescription,
} from '@/components/ui/sheet'
import { ModelDetailsContent } from '@/features/pricing/components/model-details'
import { usePricingData } from '@/features/pricing/hooks/use-pricing-data'
import { formatPercent } from '@/lib/format'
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
  const [selection, setSelection] = useState<{ name: string; line: string }>()
  const previous = useRef<HTMLButtonElement | null>(null)
  const allowed = new Set(models?.map((m) => m.trim()))
  const groups = group === 'auto' ? pricing.autoGroups : [group]
  const options = pricing.models.filter(
    (m) =>
      (!allowed.size || allowed.has(m.model_name)) &&
      m.enable_groups.some((g) => groups.includes(g))
  )
  options.sort((a, b) => compareModelVersions(a.model_name, b.model_name))
  const model = options.find(
    (m) =>
      m.model_name === selection?.name &&
      m.enable_groups.includes(selection.line)
  )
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
            <Button
              className='self-start'
              variant='ghost'
              onClick={() => {
                setSelection(undefined)
                requestAnimationFrame(() => previous.current?.focus())
              }}
            >
              <ArrowLeft />
              {t('Back')}
            </Button>
          )}
        </SheetHeader>
        <div
          className='min-h-0 flex-1 overflow-y-auto px-4 pb-6'
          hidden={!!model && !pricing.error}
        >
          {pricing.isLoading && <LoadingState />}
          {!!pricing.error && (
            <ErrorState onRetry={() => void pricing.refetch()} />
          )}
          {!pricing.isLoading && !pricing.error && !options.length && (
            <EmptyState />
          )}
          {!pricing.error && options.length > 0 && (
            <>
              <div className='bg-background text-muted-foreground sticky top-0 z-10 flex justify-between border-b py-2 pr-6 text-xs font-medium'>
                <span>{t('Model')}</span>
                <span>{t('Multiplier')}</span>
              </div>
              {options.flatMap((m) =>
                groups
                  .filter((line) => m.enable_groups.includes(line))
                  .map((line) => {
                    const ratio = m.group_ratio?.[line]
                    const custom = m.line_prices?.[line] != null
                    return (
                      <Button
                        key={JSON.stringify([m.model_name, line])}
                        variant='ghost'
                        className='h-auto min-h-11 w-full justify-start gap-2 rounded-none border-b px-0 py-2 text-left whitespace-normal'
                        onClick={(event) => {
                          previous.current = event.currentTarget
                          setSelection({ name: m.model_name, line })
                        }}
                      >
                        <span className='min-w-0 flex-1 wrap-anywhere'>
                          {m.model_name}
                          {group === 'auto' && (
                            <span className='text-muted-foreground block text-xs'>
                              {pricing.groupDisplayNames[line] || line}
                            </span>
                          )}
                        </span>
                        {custom && (
                          <span className='text-muted-foreground max-w-1/3 text-xs wrap-anywhere'>
                            {t('Custom pricing')}
                          </span>
                        )}
                        {ratio != null && (!custom || ratio !== 1) && (
                          <GroupMultiplierBadge
                            ratio={ratio}
                            label={formatPercent(ratio * 100)}
                            className='shrink-0 tabular-nums'
                          />
                        )}
                        <ChevronRight
                          className='text-muted-foreground size-4 shrink-0'
                          aria-hidden
                        />
                      </Button>
                    )
                  })
              )}
            </>
          )}
        </div>
        {!pricing.error && model && (
          <div className='min-h-0 flex-1 overflow-y-auto px-4 pb-6'>
            <ModelDetailsContent
              {...pricing}
              model={
                selection
                  ? {
                      ...model,
                      enable_groups: [selection.line],
                      line_prices:
                        model.line_prices?.[selection.line] != null
                          ? {
                              [selection.line]:
                                model.line_prices[selection.line],
                            }
                          : undefined,
                    }
                  : model
              }
              selectedLine={selection?.line}
              tokenUnit='M'
            />
          </div>
        )}
      </SheetContent>
    </Sheet>
  )
}
