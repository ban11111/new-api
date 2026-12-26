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
import { SlidersHorizontal } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import { Switch } from '@/components/ui/switch'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'

import type { ImageSettings } from '../../types'

export type ImageControlsProps = {
  settings: ImageSettings
  onSettingsChange: (next: ImageSettings) => void
  disabled?: boolean
  compact?: boolean
  toolbar?: boolean
}

export function ImageControls(props: ImageControlsProps) {
  const { t } = useTranslation()
  const { settings, onSettingsChange, disabled } = props
  const shapes = [
    { size: '1024x1024', label: t('Square'), ratio: '1:1' },
    { size: '1536x1024', label: t('Landscape'), ratio: '3:2' },
    { size: '1024x1536', label: t('Portrait'), ratio: '2:3' },
  ] as const
  const quality = { low: t('Low'), medium: t('Medium'), high: t('High') }
  const active = shapes.find((item) => item.size === settings.size)
  const controls = (
    <div className='space-y-2'>
      <div className='flex items-center justify-between text-sm'>
        {t('Image shape')}
        <span className='text-muted-foreground text-xs'>
          {settings.size.replace('x', ' × ')}
        </span>
      </div>
      <ToggleGroup
        variant='outline'
        aria-label={t('Image shape')}
        value={[settings.size]}
        onValueChange={(values) => {
          const shape = shapes.find((item) => item.size === values[0])
          if (shape) onSettingsChange({ ...settings, size: shape.size })
        }}
        className='w-full'
      >
        {shapes.map((item) => (
          <ToggleGroupItem
            key={item.size}
            value={item.size}
            disabled={disabled}
            className='aria-pressed:bg-primary/10 aria-pressed:text-foreground h-12 min-w-0 flex-1 flex-col gap-0 px-1 aria-pressed:font-semibold'
          >
            {item.label}
            <span className='text-xs'>{item.ratio}</span>
          </ToggleGroupItem>
        ))}
      </ToggleGroup>
      <div className='text-sm'>{t('Image quality')}</div>
      <ToggleGroup
        variant='outline'
        aria-label={t('Image quality')}
        value={[settings.quality]}
        onValueChange={(values) => {
          const value = values[0]
          if (value === 'high' || value === 'medium' || value === 'low') {
            onSettingsChange({ ...settings, quality: value })
          }
        }}
        className='w-full'
      >
        {(['low', 'medium', 'high'] as const).map((value) => (
          <ToggleGroupItem
            key={value}
            value={value}
            disabled={disabled}
            className='aria-pressed:bg-primary/10 aria-pressed:text-foreground h-10 min-w-0 flex-1 px-1 aria-pressed:font-semibold'
          >
            {quality[value]}
          </ToggleGroupItem>
        ))}
      </ToggleGroup>
      <label className='flex min-h-10 items-center justify-between gap-2 pr-3 text-sm'>
        {t('Enhance new image prompts')}
        <Switch
          checked={settings.enhance}
          disabled={disabled}
          onCheckedChange={(enhance) =>
            onSettingsChange({ ...settings, enhance })
          }
        />
      </label>
    </div>
  )
  if (!props.compact && !props.toolbar) return controls
  return (
    <Popover>
      <PopoverTrigger
        render={
          <Button variant='ghost' className='h-10 px-2' disabled={disabled} />
        }
      >
        <SlidersHorizontal />
        <span className={props.toolbar ? 'max-sm:sr-only' : undefined}>
          {t('Image settings')}
        </span>
        {active?.ratio} · {quality[settings.quality]}
      </PopoverTrigger>
      <PopoverContent
        side='top'
        align='end'
        collisionPadding={{ top: 40, bottom: 36, left: 12, right: 12 }}
        className='max-h-[var(--available-height)] max-w-[calc(100vw-2rem)] overflow-y-auto p-3'
      >
        {controls}
        <p className='text-muted-foreground text-xs'>
          {t('Higher quality and larger images may cost more.')}
        </p>
      </PopoverContent>
    </Popover>
  )
}
