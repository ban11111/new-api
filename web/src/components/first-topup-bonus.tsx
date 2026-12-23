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
import { GiftIcon } from '@hugeicons/core-free-icons'
import { HugeiconsIcon } from '@hugeicons/react'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { cn } from '@/lib/utils'

type FirstTopupBonusProps = {
  bonus: string
  children?: ReactNode
  className?: string
}

export function FirstTopupBonus(props: FirstTopupBonusProps) {
  const { t } = useTranslation()
  return (
    <Alert
      role='status'
      className={cn(
        'flex items-center gap-3 rounded-xl border-orange-200 bg-linear-to-r from-orange-100 to-amber-50 px-3 py-2.5 text-orange-950 dark:border-orange-800 dark:from-orange-950 dark:to-amber-950 dark:text-orange-100',
        props.className
      )}
    >
      <span className='flex size-9 shrink-0 items-center justify-center rounded-full bg-orange-600 text-white'>
        <HugeiconsIcon icon={GiftIcon} size={21} aria-hidden='true' />
      </span>
      <div className='@container min-w-0 flex-1'>
        <AlertTitle className='text-lg leading-6 font-bold text-balance text-orange-800 dark:text-orange-300'>
          {t('First top-up of ¥100+ earns {{bonus}}', {
            bonus: props.bonus,
          })}
        </AlertTitle>
        <AlertDescription className='text-orange-950 @max-[16rem]:min-h-[2lh] @max-[10rem]:min-h-[3lh] dark:text-orange-100'>
          {props.children ?? t('Bonus credits are awarded once per account.')}
        </AlertDescription>
      </div>
    </Alert>
  )
}
