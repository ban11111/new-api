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
import { useMutation, useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { formatCurrency } from '@/features/wallet/lib/format'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

type Account = {
  corporate: boolean
  partner: boolean
  inviter_id: number
  partner_bps: number
  cash_fen: number
  settled_fen: number
}
type Change =
  | { action: 'partner' | 'upgrade' }
  | { action: 'bind'; inviter_id: number; retroactive: boolean }
  | { action: 'settle'; amount_fen: number; reference: string }

export function CommerceDialog({
  userId,
  onOpenChange,
  onSuccess,
}: {
  userId: number
  onOpenChange: (value: boolean) => void
  onSuccess: () => void
}) {
  const { t } = useTranslation()
  const url = `/api/user/commerce/${userId}`
  const { data, isPending, isError, refetch } = useQuery({
    queryKey: ['commerce', userId],
    queryFn: async () =>
      requireServerSuccess((await api.get(url)).data).data as Account,
    gcTime: 0,
  })
  const [pending, setPending] = useState<Change>()
  const [inviter, setInviter] = useState('')
  const [retroactive, setRetroactive] = useState(false)
  const [amount, setAmount] = useState('')
  const [reference, setReference] = useState('')
  const normalizedAmount = amount.trim().replace(',', '.')
  const fen = /^\d+(\.\d{1,2})?$/.test(normalizedAmount)
    ? Math.round(Number(normalizedAmount) * 100)
    : 0
  const change = useMutation({
    mutationFn: async (payload: Change) =>
      requireServerSuccess((await api.post(url, payload)).data),
    retry: false,
    onSuccess: async () => {
      setPending(undefined)
      setAmount('')
      setReference('')
      await refetch()
      onSuccess()
      toast.success(t('Saved'))
    },
  })
  const labels = {
    upgrade: t('Upgrade to Corporate'),
    partner: t('Set as Partner'),
    bind: t('Bind inviter'),
    settle: t('Record offline payment'),
  }
  const retroText = retroactive
    ? t('Include past top-ups')
    : t('Future top-ups only')
  let description: string | React.JSX.Element = t(
    'New top-ups will be limited to ¥1,000, ¥2,000 and ¥5,000.'
  )
  if (pending?.action === 'bind') {
    description = `${t('Inviter ID')} ${pending.inviter_id} · ${retroText}`
  }
  if (pending?.action === 'partner') {
    description = t('Existing referrals keep their original terms.')
  }
  if (pending?.action === 'settle') {
    description = (
      <span className='wrap-anywhere'>
        {formatCurrency(pending.amount_fen / 100)} · {pending.reference}
      </span>
    )
  }
  return (
    <>
      <Dialog
        open
        onOpenChange={(v) => {
          if (!change.isPending) onOpenChange(v)
        }}
        title={`${t('Top-ups and referrals')} · #${userId}`}
        contentClassName='max-h-[88dvh] max-sm:w-[calc(100vw-1.5rem)]'
      >
        {isPending && <LoadingState />}
        {isError && <ErrorState onRetry={() => void refetch()} />}
        {!isError && data && (
          <div className='grid min-w-0 grid-cols-1 gap-4 text-sm sm:grid-cols-2'>
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <strong>{data.corporate ? t('Corporate') : t('Retail')}</strong>
              {!data.corporate && (
                <Button
                  variant='outline'
                  onClick={() => setPending({ action: 'upgrade' })}
                >
                  {labels.upgrade}
                </Button>
              )}
            </div>
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <strong>
                {data.partner ? t('Partner') : t('Referral Program')}
              </strong>
              {!data.partner && (
                <Button
                  variant='outline'
                  onClick={() => setPending({ action: 'partner' })}
                >
                  {labels.partner}
                </Button>
              )}
            </div>
            {data.partner && (
              <div className='space-y-2 border-t pt-3'>
                <p>
                  {t('Awaiting settlement')} ·{' '}
                  {formatCurrency(data.cash_fen / 100)} / {t('Settled')} ·{' '}
                  {formatCurrency(data.settled_fen / 100)}
                </p>
                {data.cash_fen > 0 && (
                  <>
                    <div className='flex gap-2'>
                      <Input
                        className='min-w-0'
                        aria-label={t('Amount (CNY)')}
                        placeholder={t('Amount (CNY)')}
                        value={amount}
                        inputMode='decimal'
                        onChange={(e) => setAmount(e.target.value)}
                      />
                      <Input
                        className='min-w-0'
                        aria-label={t('Payment reference')}
                        placeholder={t('Payment reference')}
                        maxLength={100}
                        value={reference}
                        onChange={(e) => setReference(e.target.value)}
                      />
                    </div>
                    <Button
                      disabled={
                        fen <= 0 || fen > data.cash_fen || !reference.trim()
                      }
                      onClick={() =>
                        setPending({
                          action: 'settle',
                          amount_fen: fen,
                          reference: reference.trim(),
                        })
                      }
                    >
                      {labels.settle}
                    </Button>
                  </>
                )}
              </div>
            )}
            <div className='space-y-2 border-t pt-3 sm:nth-3:col-span-full'>
              {data.inviter_id > 0 ? (
                <p>
                  {t('Inviter ID')} · {data.inviter_id}
                </p>
              ) : (
                <>
                  <Input
                    aria-label={t('Inviter ID')}
                    placeholder={t('Inviter ID')}
                    value={inviter}
                    inputMode='numeric'
                    onChange={(e) => setInviter(e.target.value)}
                  />
                  <label className='flex min-h-9 items-center gap-2'>
                    <Checkbox
                      checked={retroactive}
                      onCheckedChange={(value) => setRetroactive(!!value)}
                    />
                    {t('Include past top-ups')}
                  </label>
                  <Button
                    disabled={
                      !/^[1-9]\d*$/.test(inviter) ||
                      !Number.isSafeInteger(Number(inviter)) ||
                      Number(inviter) === userId
                    }
                    onClick={() =>
                      setPending({
                        action: 'bind',
                        inviter_id: Number(inviter),
                        retroactive,
                      })
                    }
                  >
                    {labels.bind}
                  </Button>
                </>
              )}
            </div>
          </div>
        )}
      </Dialog>
      {pending && (
        <ConfirmDialog
          open
          onOpenChange={(v) => {
            if (!v && !change.isPending) setPending(undefined)
          }}
          title={`${labels[pending.action]} · #${userId}`}
          desc={description}
          isLoading={change.isPending}
          handleConfirm={() => change.mutate(pending)}
        />
      )}
    </>
  )
}
