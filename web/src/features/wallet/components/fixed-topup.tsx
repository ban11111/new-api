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
import { useMutation } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { cn } from '@/lib/utils'

import { formatCurrency } from '../lib/format'
import { startStripeTopup } from '../stripe-topup'
import type { TopupInfo } from '../types'

export function FixedTopup({ info }: { info: TopupInfo }) {
  const { t } = useTranslation()
  const [amount, setAmount] = useState<number>()
  const { amount_options: options } = info
  const selected = amount && options.includes(amount) ? amount : undefined
  const [bonusExpired, setBonusExpired] = useState(false)
  const bonusFen = bonusExpired ? 0 : (info.first_bonus_fen ?? 0)
  const payment = useMutation({
    gcTime: 0,
    mutationFn: (value: number) =>
      startStripeTopup(value, options, value === 30 ? 0 : bonusFen),
    retry: false,
  })
  if (info.trial_pending) {
    return (
      <p role='status'>
        {t('Complete your pending ¥30 order or wait for it to expire.')}
      </p>
    )
  }
  if (!options.length || !info.fde_stripe_mode) {
    return <p>{t('Checkout unavailable')}</p>
  }
  const label = selected
    ? t('Pay {{amount}} via Stripe', { amount: formatCurrency(selected) })
    : t('Select an amount')
  const busy = payment.isPending || payment.isSuccess
  return (
    <div
      className={cn(
        'grid grid-cols-1 gap-3 [@media(max-height:500px)]:gap-2',
        bonusFen > 0 &&
          '[@media(min-width:700px)_and_(max-height:500px)]:grid-cols-[minmax(0,1fr)_minmax(12rem,32%)] [@media(min-width:700px)_and_(max-height:500px)]:items-center'
      )}
    >
      <div className='col-span-full grid grid-cols-2 gap-2 sm:flex'>
        {options.map((value) => (
          <Button
            className='h-auto min-h-12 flex-1 flex-col gap-0.5 whitespace-normal'
            key={value}
            variant={value === selected ? 'secondary' : 'outline'}
            aria-pressed={value === selected}
            disabled={busy}
            onClick={() => setAmount(value)}
          >
            <span className='font-semibold'>{formatCurrency(value)}</span>
            {value === 30 && (
              <span className='text-xs'>{t('First top-up only')}</span>
            )}
          </Button>
        ))}
      </div>
      {bonusFen > 0 && (
        <div aria-live='polite' className='text-sm'>
          {selected === 30 && (
            <p>{t('The ¥30 trial keeps your bonus for your next top-up.')}</p>
          )}
          {selected && selected !== 30 && (
            <p className='font-medium'>
              {t(
                'If this payment succeeds first, expect {{total}} in credits including a {{bonus}} bonus.',
                {
                  total: formatCurrency(selected + bonusFen / 100),
                  bonus: formatCurrency(bonusFen / 100),
                }
              )}
            </p>
          )}
          {!selected && (
            <p className='text-muted-foreground'>
              {t(
                'Only the first successful top-up of ¥100 or more earns {{bonus}} in extra credits.',
                { bonus: formatCurrency(bonusFen / 100) }
              )}
            </p>
          )}
        </div>
      )}
      <Button
        className='h-auto min-h-11 w-full whitespace-normal'
        disabled={!selected || busy}
        onClick={() => selected && payment.mutate(selected)}
      >
        {busy ? t('Processing...') : label}
      </Button>
      {payment.data && (
        <ConfirmDialog
          open
          title={t('Top-up bonus no longer available')}
          desc={t(
            'This payment will add {{amount}} in credits without a bonus.',
            { amount: formatCurrency(payment.data.amount) }
          )}
          confirmText={t('Pay {{amount}} via Stripe', {
            amount: formatCurrency(payment.data.amount),
          })}
          onOpenChange={(open) => {
            if (!open) {
              setBonusExpired(true)
              payment.reset()
            }
          }}
          handleConfirm={payment.data.checkout}
        />
      )}
      {payment.isError && (
        <p role='alert' className='text-destructive col-span-full text-sm'>
          {t('Checkout unavailable')}
        </p>
      )}
    </div>
  )
}
