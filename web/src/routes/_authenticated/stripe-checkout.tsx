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
import { createFileRoute } from '@tanstack/react-router'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Button } from '@/components/ui/button'
import { getTopupInfo } from '@/features/wallet/api'
import {
  startStripeTopup,
  validStripeAmount,
} from '@/features/wallet/stripe-topup'
import { formatNumber } from '@/lib/format'

export const Route = createFileRoute('/_authenticated/stripe-checkout')({
  validateSearch: z.object({ amount: z.number().refine(validStripeAmount) }),
  component: StripeCheckout,
})

function StripeCheckout() {
  const { amount } = Route.useSearch()
  const { t } = useTranslation()
  const started = useRef(false)
  const [state, setState] = useState<'loading' | 'failed' | 'confirm'>(
    'loading'
  )
  useEffect(() => {
    if (started.current) return
    started.current = true
    void getTopupInfo()
      .then((result) => {
        if (!result.data?.fde_stripe_mode) throw new Error('Unavailable')
        if (document.referrer !== 'https://arcbridgefde.win/') {
          setState('confirm')
          return
        }
        return startStripeTopup(amount)
      })
      .catch(() => setState('failed'))
  }, [amount])
  return (
    <main className='mx-auto flex max-w-md flex-col gap-4 p-6'>
      <h1 className='text-xl font-semibold'>
        Stripe · ¥{formatNumber(amount)}
      </h1>
      {state === 'loading' && <p role='status'>{t('Processing...')}</p>}
      {state === 'failed' && <p role='alert'>{t('Failed to start payment')}</p>}
      {state === 'confirm' && (
        <Button
          onClick={() => {
            setState('loading')
            void startStripeTopup(amount).catch(() => setState('failed'))
          }}
        >
          {t('Continue')}
        </Button>
      )}
    </main>
  )
}
