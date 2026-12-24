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
import { Check } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

type Choice = { value: string; label: string; group: string }

export function KeyGroupPicker({
  options,
  value,
  maxGroups,
  onChange,
}: {
  options: Choice[]
  value: string[]
  maxGroups: number
  onChange: (next: string[]) => void
}) {
  const { t } = useTranslation()
  const selected = new Set(
    options.filter((o) => value.includes(o.value)).map((o) => o.group)
  )
  const count = new Set(options.map((o) => o.group)).size
  const single = maxGroups === 1 && count === options.length
  const all = value.length === options.length
  return (
    <div className='space-y-1'>
      {!single && options.length > 1 && (
        <div className='flex items-center justify-between gap-1 text-sm'>
          <span className='text-muted-foreground'>
            {count > maxGroups
              ? t('Choose up to {{max}} groups', {
                  max: formatNumber(maxGroups),
                })
              : t('Choose one or more groups')}
          </span>
          {count <= maxGroups && (
            <Button
              type='button'
              variant='link'
              className='h-10 px-1'
              onClick={() =>
                onChange(
                  (all ? options.slice(0, 1) : options).map((o) => o.value)
                )
              }
            >
              {all ? t('Reset') : t('Select all')}
            </Button>
          )}
        </div>
      )}
      <div
        role='group'
        aria-label={t('Select groups')}
        className={cn(
          'grid grid-cols-2 gap-1.5 min-[370px]:grid-cols-4',
          options.length === 4 &&
            options[0].label === 'GPT' &&
            'min-[370px]:grid-cols-[0.85fr_1fr_1fr_1.15fr]'
        )}
      >
        {options.map((o) => {
          const checked = value.includes(o.value)
          return (
            <Button
              type='button'
              key={o.value}
              aria-pressed={checked}
              variant='outline'
              disabled={
                maxGroups > 1 &&
                !checked &&
                !selected.has(o.group) &&
                selected.size >= maxGroups
              }
              className={cn(
                'h-auto min-h-11 min-w-0 gap-0.5 px-0.5 text-sm whitespace-normal wrap-anywhere',
                checked &&
                  'border-primary bg-primary/5 text-primary hover:bg-primary/10 hover:text-primary'
              )}
              onClick={() => {
                if (checked && value.length === 1) return
                if (maxGroups === 1 && !selected.has(o.group)) {
                  onChange([o.value])
                  return
                }
                onChange(
                  checked
                    ? value.filter((v) => v !== o.value)
                    : [...value, o.value]
                )
              }}
            >
              {checked && <Check aria-hidden className='size-3.5 shrink-0' />}
              {o.label}
            </Button>
          )
        })}
      </div>
    </div>
  )
}
