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

import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import {
  initialFilters,
  useOrder,
  useOrderLabels,
  type Filters,
} from './orders'

export function OrderFilters({
  filters,
  apply,
  close,
}: {
  filters: Filters
  apply: (next: Filters) => void
  close: () => void
}) {
  const { t, statuses } = useOrderLabels()
  const [draft, setDraft] = useState(filters)
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) close()
      }}
      title={t('Filter')}
      contentClassName='sm:max-w-md'
      footer={
        <>
          <Button variant='outline' onClick={() => setDraft(initialFilters)}>
            {t('Reset')}
          </Button>
          <Button type='submit' form='fde-filter'>
            {t('Apply')}
          </Button>
        </>
      }
    >
      <form
        id='fde-filter'
        className='grid gap-3 text-sm'
        onSubmit={(e) => {
          e.preventDefault()
          apply(draft)
        }}
      >
        <label>
          {t('Order ID')}
          <Input
            value={draft.order_id}
            maxLength={32}
            pattern='[a-f0-9]*'
            onChange={(e) =>
              setDraft({
                ...draft,
                order_id: e.target.value.trim().toLowerCase(),
              })
            }
          />
        </label>
        {(['status', 'currency'] as const).map((key) => (
          <label key={key}>
            {key === 'status' ? t('Status') : t('Currency')}
            <NativeSelect
              className='w-full'
              value={draft[key]}
              onChange={(e) => setDraft({ ...draft, [key]: e.target.value })}
            >
              <NativeSelectOption value=''>{t('All')}</NativeSelectOption>
              {Object.entries(
                key === 'status' ? statuses : { sgd: 'SGD', cny: 'CNY' }
              ).map(([k, v]) => (
                <NativeSelectOption key={k} value={k}>
                  {v}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </label>
        ))}
        <div className='grid grid-cols-1 gap-2 min-[410px]:grid-cols-2'>
          <label>
            {t('Created from')} · UTC+8
            <Input
              type='date'
              max={draft.to || undefined}
              value={draft.from}
              onChange={(e) => setDraft({ ...draft, from: e.target.value })}
            />
          </label>
          <label>
            {t('Created through')} · UTC+8
            <Input
              type='date'
              min={draft.from || undefined}
              value={draft.to}
              onChange={(e) => setDraft({ ...draft, to: e.target.value })}
            />
          </label>
        </div>
      </form>
    </Dialog>
  )
}

export function OrderDetails({ id, close }: { id: string; close: () => void }) {
  const { t, time, money, number, statuses } = useOrderLabels()
  const { data, isError, isLoading, refetch } = useOrder(id)
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) close()
      }}
      title={t('Order details')}
      bodyClassName='space-y-3 text-sm [overflow-wrap:anywhere]'
    >
      {isLoading && <LoadingState />}
      {isError && (
        <ErrorState
          title={t('Failed to load billing history')}
          onRetry={() => void refetch()}
        />
      )}
      {data && !isError && (
        <>
          <div className='flex flex-wrap items-center justify-between gap-1'>
            <strong className='text-lg'>
              {money(data.amount_minor, data.currency)}
            </strong>
            {statuses[data.status]}
          </div>
          <dl className='grid grid-cols-[minmax(0,2fr)_minmax(0,3fr)] items-center gap-2'>
            {[
              [t('Order ID'), id],
              [t('Email'), data.contact_email],
              [t('Created at'), `${time(data.created_at)} UTC+8`],
              [
                t('Payment time'),
                data.paid_at ? `${time(data.paid_at)} UTC+8` : '—',
              ],
              [
                t('Stripe fee'),
                data.fee_minor == null
                  ? t('Pending verification')
                  : money(data.fee_minor, data.settlement_currency),
              ],
              [
                t('Net amount'),
                data.net_minor == null
                  ? t('Pending verification')
                  : money(data.net_minor, data.settlement_currency),
              ],
              ['Stripe Checkout', data.session_id],
              ['PaymentIntent', data.payment_intent],
            ].map(([label, value]) => (
              <div className='contents' key={label}>
                <dt className='text-muted-foreground'>{label}</dt>
                <dd className='flex items-center justify-end gap-1 text-right'>
                  {value || '—'}
                  {value &&
                    (value === id ||
                      value === data.session_id ||
                      value === data.payment_intent) && (
                      <CopyButton value={value} />
                    )}
                </dd>
              </div>
            ))}
          </dl>
          <h3 className='border-t pt-2 font-semibold'>{t('Products')}</h3>
          {data.items.map((item) => (
            <div key={item.id} className='flex flex-wrap justify-between gap-1'>
              <span>{item.name}</span>
              <span>
                {money(item.unit_minor, data.currency)} ×{' '}
                {number(item.quantity)}
              </span>
            </div>
          ))}
          <h3 className='border-t pt-2 font-semibold'>
            {t('Webhook events')} · UTC+8
          </h3>
          {!data.events?.length && <p>{t('No data')}</p>}
          {data.events?.map((event) => (
            <div key={event.event_id}>
              <p>
                {time(event.created)} · {event.type} · {event.payment_status}
              </p>
              <p className='text-muted-foreground'>{event.event_id}</p>
            </div>
          ))}
        </>
      )}
    </Dialog>
  )
}
