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
import { Check, ChevronDown } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { alternateRoute, domestic, international } from '@/lib/site-route'

export function RouteSwitcher() {
  const { t } = useTranslation()
  const origin = window.location.origin
  if (origin !== domestic && origin !== international) return null
  const routes = [
    [domestic, t('China optimized')],
    [international, t('International route')],
  ]
  const current =
    origin === domestic ? t('China optimized') : t('International route')
  const compact = origin === domestic ? t('China route') : t('Global route')
  return (
    <DropdownMenu modal={false}>
      <DropdownMenuTrigger
        render={
          <Button
            variant='ghost'
            className='group h-11 shrink-0 rounded-full p-0 hover:bg-transparent dark:hover:bg-transparent'
            aria-label={`${t('Switch route')} · ${current}`}
          />
        }
      >
        <span className='inline-flex h-8 items-center gap-1 rounded-full border border-blue-200 bg-blue-50 px-2.5 text-sm font-medium text-blue-800 transition-colors group-hover:bg-blue-100 group-aria-expanded:bg-blue-100 sm:gap-1.5 sm:px-3 dark:border-blue-800 dark:bg-blue-950 dark:text-blue-200 dark:group-hover:bg-blue-900'>
          <span className='hidden lg:inline'>{current}</span>
          <span className='lg:hidden'>{compact}</span>
          <ChevronDown
            aria-hidden='true'
            className='size-4 transition-transform group-aria-expanded:rotate-180'
          />
        </span>
      </DropdownMenuTrigger>
      <DropdownMenuContent
        align='end'
        className='w-64 max-w-[calc(100vw-2rem)] rounded-xl p-1.5'
      >
        {routes.map(([site, label]) => (
          <DropdownMenuItem
            key={site}
            disabled={site === origin}
            className='min-h-11 gap-3 rounded-lg px-3 py-2 data-disabled:bg-blue-50 data-disabled:text-blue-800 data-disabled:opacity-100 dark:data-disabled:bg-blue-950 dark:data-disabled:text-blue-200'
            onClick={() => {
              const url = alternateRoute(window.location)
              if (url) window.location.assign(url)
            }}
          >
            <span className='flex flex-col gap-0.5'>
              <span className='font-medium'>{label}</span>
              <span className='text-muted-foreground text-xs'>
                {new URL(site).hostname}
              </span>
            </span>
            {site === origin && (
              <span className='ms-auto flex shrink-0 items-center gap-1 text-xs'>
                <Check aria-hidden='true' className='size-4' />
                {t('Current')}
              </span>
            )}
          </DropdownMenuItem>
        ))}
        <p className='text-muted-foreground mx-2 mt-1 border-t px-1 pt-2 pb-1 text-xs'>
          {t('Switching routes may require signing in again.')}
        </p>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
