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
import { X } from 'lucide-react'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { SheetClose, SheetContent, SheetTitle } from '@/components/ui/sheet'

export function PublicMenuContent(props: {
  logo?: ReactNode
  title: string
  children: ReactNode
}) {
  const { t } = useTranslation()
  return (
    <SheetContent
      side='bottom'
      showCloseButton={false}
      className='mx-auto max-h-[calc(100dvh-env(safe-area-inset-top)-1rem)] max-w-lg gap-1 rounded-t-3xl pt-3 pr-[max(1rem,env(safe-area-inset-right))] pb-[max(1rem,env(safe-area-inset-bottom))] pl-[max(1rem,env(safe-area-inset-left))] motion-reduce:transition-none'
    >
      <div className='flex items-center justify-between gap-2 pl-2'>
        {props.logo && (
          <div className='size-7 shrink-0' aria-hidden>
            {props.logo}
          </div>
        )}
        <SheetTitle className='mr-auto min-w-0 text-lg font-semibold wrap-anywhere'>
          {props.title}
        </SheetTitle>
        <SheetClose
          render={
            <Button
              variant='ghost'
              size='icon'
              className='size-11 rounded-full'
              aria-label={t('Close')}
            />
          }
        >
          <X aria-hidden />
        </SheetClose>
      </div>
      <div className='overflow-y-auto overscroll-contain p-1'>
        {props.children}
      </div>
    </SheetContent>
  )
}
