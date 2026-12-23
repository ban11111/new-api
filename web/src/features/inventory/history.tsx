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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Line, LineChart, XAxis, YAxis, Tooltip, CartesianGrid } from 'recharts'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { ChartContainer } from '@/components/ui/chart'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import { base, read, type Row, useDisplay } from './data'

type Picker = { rows: Row[]; id: number; setId: (v: number) => void }
type Bucket = {
  Start: number
  Spent: number
  Added: number
  Close: number | null
  Low: number | null
  High: number | null
  Partial: boolean
  Count: number
}
type EventItem = {
  ID: number
  At: number
  Message: string
  Kind: string
  Status: string
  Attempts: number
  Platform: number
}
type Refill = {
  ID: number
  At: number
  Net: number
  Unit: string
  Amount: number | null
  Balance: number | null
}
function Platforms(props: Picker & { all?: boolean }) {
  const { t } = useDisplay()
  return (
    <NativeSelect
      aria-label={t('Platform')}
      value={props.id}
      onChange={(e) => props.setId(Number(e.target.value))}
    >
      {props.all && (
        <NativeSelectOption value={0}>{t('All platforms')}</NativeSelectOption>
      )}
      {props.rows.map((row) => (
        <NativeSelectOption key={row.Platform.ID} value={row.Platform.ID}>
          {row.Platform.Name}
        </NativeSelectOption>
      ))}
    </NativeSelect>
  )
}
function Refills({
  id,
  start,
  end,
}: {
  id: number
  start: number
  end: number
}) {
  const { t, money, date, number } = useDisplay()
  const [before, setBefore] = useState(0)
  const q = useQuery({
    queryKey: ['inventory', 'refills', id, start, end, before],
    queryFn: () =>
      read<Refill[]>(
        `/refills?platform=${id}&start=${start}&end=${end}&before=${before}`
      ),
  })
  if (q.isPending) return <LoadingState />
  if (q.isError) return <ErrorState onRetry={() => void q.refetch()} />
  return (
    <div>
      {q.data.map((v) => (
        <p className='border-b py-2' key={v.ID}>
          {date(v.At)} · +{number(v.Net)} {v.Unit} · {money(v.Amount)} ·{' '}
          {t('Balance')} {money(v.Balance)}
        </p>
      ))}
      {!q.data.length && <EmptyState title={t('No results')} />}
      {!!before && (
        <Button variant='ghost' onClick={() => setBefore(0)}>
          {t('Latest')}
        </Button>
      )}
      {q.data.length === 50 && (
        <Button
          variant='outline'
          onClick={() => setBefore(q.data?.[49]?.ID ?? 0)}
        >
          {t('Older')}
        </Button>
      )}
    </div>
  )
}
export function History(props: Picker) {
  const { t, money, number, date, eta } = useDisplay()
  const [days, setDays] = useState(30)
  const [offset, setOffset] = useState(0)
  const row =
    props.rows.find((r) => r.Platform.ID === props.id) ?? props.rows[0]
  const id = row.Platform.ID
  const s = row.State
  const hour = days === 1 && offset < 365
  const width = hour ? 3600 : 86400
  const now = Math.floor(Date.now() / 1000)
  const end =
    Math.floor((now + 28800) / width) * width -
    28800 +
    width -
    offset * days * 86400
  const start = end - days * 86400
  const q = useQuery({
    queryKey: ['inventory', 'history', id, start, end],
    queryFn: () =>
      read<{ rows: Bucket[]; span: string }>(
        `/history?platform=${id}&start=${start}&end=${end}&span=${
          hour ? 'hour' : 'day'
        }`
      ),
    refetchInterval: 60000,
  })
  const history = q.data?.rows ?? []
  const byTime = new Map(history.map((v) => [v.Start, v]))
  const series = Array.from({ length: (days * 86400) / width }, (_, i) => {
    const time = start + i * width
    const v = byTime.get(time)
    return {
      label: date(time),
      balance: v?.Close ?? null,
      spent: v?.Count ? v.Spent : null,
    }
  })
  const total = (key: 'Spent' | 'Added') =>
    history.some((v) => v.Count > 0)
      ? history.reduce((n, v) => n + v[key], 0)
      : null
  const target = s.Daily ? row.Policy.Rules.Days * s.Daily : null
  const metrics = [
    [t('Balance'), money(s.Balance)],
    [t('Time left'), eta(row)],
    [t('Daily estimate'), money(s.Daily)],
    [
      t('Fill to cap'),
      money(
        s.Balance == null ? null : Math.max(0, row.Policy.Rules.Cap - s.Balance)
      ),
    ],
    [
      t('Top up for {{n}} days', { n: number(row.Policy.Rules.Days) }),
      money(
        target == null || s.Balance == null
          ? null
          : Math.max(0, target - s.Balance)
      ),
    ],
    [t('Suggested cap'), money(target)],
  ]
  return (
    <div className='space-y-4'>
      <div className='flex flex-wrap gap-2'>
        <Platforms {...props} id={id} />
        <NativeSelect
          aria-label={t('Period')}
          value={days}
          onChange={(e) => {
            setDays(Number(e.target.value))
            setOffset(0)
          }}
        >
          {[1, 7, 30, 90, 365].map((n) => (
            <NativeSelectOption value={n} key={n}>
              {t('{{n}} d', { n: number(n) })}
            </NativeSelectOption>
          ))}
        </NativeSelect>
        <Button
          variant='outline'
          disabled={(hour && offset >= 363) || start <= 0}
          onClick={() => setOffset(offset + 1)}
        >
          {t('Older')}
        </Button>
        {!!offset && (
          <Button variant='outline' onClick={() => setOffset(offset - 1)}>
            {t('Newer')}
          </Button>
        )}
      </div>
      <div className='grid grid-cols-2 gap-3 rounded-xl border p-3 sm:grid-cols-3 xl:grid-cols-6'>
        {metrics.map(([title, value]) => (
          <div key={title}>
            <p className='text-muted-foreground text-xs'>{title}</p>
            <strong className='text-base break-all tabular-nums'>
              {value}
            </strong>
          </div>
        ))}
      </div>
      <p className='text-muted-foreground text-xs'>
        {date(start)} – {date(end - 1)} · UTC+8 ·{' '}
        {t('Estimates use net balance changes.')}
      </p>
      {q.isPending && <LoadingState />}
      {q.isError && <ErrorState onRetry={() => void q.refetch()} />}
      {q.data && !history.length && <EmptyState title={t('No results')} />}
      {!!history.length && (
        <>
          <p className='font-medium'>
            {t('Consumption')} {money(total('Spent'))} ·{' '}
            {t('Estimated refills')} {money(total('Added'))}
          </p>
          {(history.some((v) => v.Partial) ||
            history.length < series.length) && <p>{t('Incomplete data')}</p>}
          <ChartContainer
            className='h-48 w-full'
            config={{
              balance: { label: t('Closing balance'), color: 'var(--chart-1)' },
              spent: { label: t('Consumption'), color: 'var(--chart-2)' },
            }}
          >
            <LineChart data={series}>
              <CartesianGrid vertical={false} />
              <XAxis dataKey='label' minTickGap={40} />
              <YAxis width={55} tickFormatter={number} />
              <Tooltip formatter={(v) => money(Number(v))} />
              <Line
                dataKey='balance'
                name={t('Closing balance')}
                stroke='var(--color-balance)'
                strokeWidth={2}
                isAnimationActive={false}
                dot={history.length === 1}
              />
              <Line
                dataKey='spent'
                name={t('Consumption')}
                stroke='var(--color-spent)'
                isAnimationActive={false}
                dot={history.length === 1}
              />
            </LineChart>
          </ChartContainer>
          <div className='flex flex-wrap gap-4'>
            <span className='border-chart-1 border-l-4 pl-2'>
              {t('Closing balance')}
            </span>
            <span className='border-chart-2 border-l-4 pl-2'>
              {t('Consumption')}
            </span>
          </div>
          <details>
            <summary className='cursor-pointer py-2'>
              {t('Balance details')}
            </summary>
            {history.map((v) => (
              <div key={v.Start} className='border-b py-2'>
                {date(v.Start)} · {t('Low / high / close')} {money(v.Low)} /{' '}
                {money(v.High)} / {money(v.Close)} · {t('Consumption')}{' '}
                {money(v.Count ? v.Spent : null)} · {t('Estimated refills')}{' '}
                {money(v.Count ? v.Added : null)}
              </div>
            ))}
          </details>
        </>
      )}
      <details>
        <summary className='cursor-pointer py-2'>
          {t('Estimated refills')}
        </summary>
        <Refills key={`${id}-${start}`} id={id} start={start} end={end} />
      </details>
    </div>
  )
}
export function Deliveries({ rows }: { rows: Row[] }) {
  const { t, date } = useDisplay()
  const [id, setId] = useState(0)
  const [status, setStatus] = useState('')
  const [reason, setReason] = useState('')
  const [before, setBefore] = useState(0)
  const [resolve, setResolve] = useState<{
    item: EventItem
    sent: boolean
  } | null>(null)
  const statuses: Record<string, string> = {
    sent: t('Delivered'),
    pending: t('Pending'),
    unknown: t('Unconfirmed'),
    sending: t('Sending'),
    failed: t('Failed'),
    shadow: t('Preview only'),
  }
  const q = useQuery({
    queryKey: ['inventory', 'events', id, status, reason, before],
    queryFn: () =>
      read<EventItem[]>(
        `/events?platform=${id}&start=0&status=${status}&reason=${reason}&before=${before}`
      ),
    refetchInterval: 15000,
  })
  const client = useQueryClient()
  const action = useMutation({
    mutationFn: async () => {
      if (!resolve) return
      requireServerSuccess(
        (
          await api.post(`${base}/deliveries/${resolve.item.ID}/resolve`, {
            Delivered: resolve.sent,
            Attempts: resolve.item.Attempts,
          })
        ).data
      )
    },
    onSuccess: () => {
      setResolve(null)
      void client.invalidateQueries({ queryKey: ['inventory', 'events'] })
    },
  })
  return (
    <div className='space-y-3'>
      <div className='flex flex-wrap gap-2'>
        <Platforms
          rows={rows}
          id={id}
          all
          setId={(v) => {
            setId(v)
            setBefore(0)
          }}
        />
        <NativeSelect
          aria-label={t('Reason')}
          value={reason}
          onChange={(e) => {
            setReason(e.target.value)
            setBefore(0)
          }}
        >
          <NativeSelectOption value=''>{t('All reasons')}</NativeSelectOption>
          <NativeSelectOption value='risk'>
            {t('Balance and consumption')}
          </NativeSelectOption>
          <NativeSelectOption value='refill'>
            {t('Estimated refills')}
          </NativeSelectOption>
          <NativeSelectOption value='failure'>
            {t('Balance check failed')}
          </NativeSelectOption>
        </NativeSelect>
        <NativeSelect
          aria-label={t('Status')}
          value={status}
          onChange={(e) => {
            setStatus(e.target.value)
            setBefore(0)
          }}
        >
          <NativeSelectOption value=''>{t('All statuses')}</NativeSelectOption>
          {Object.entries(statuses).map(([value, label]) => (
            <NativeSelectOption key={value} value={value}>
              {label}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      </div>
      {q.isPending && <LoadingState />}
      {q.isError && <ErrorState onRetry={() => void q.refetch()} />}
      {q.data?.map((item) => (
        <article className='space-y-2 rounded-xl border p-3' key={item.ID}>
          <strong>
            {statuses[item.Status]} · {date(item.At)}
          </strong>
          <p className='break-words whitespace-pre-line'>{item.Message}</p>
          {['unknown', 'failed'].includes(item.Status) && (
            <div className='flex flex-wrap gap-2'>
              <Button
                variant='outline'
                onClick={() => setResolve({ item, sent: true })}
              >
                {t('Mark delivered')}
              </Button>
              <Button onClick={() => setResolve({ item, sent: false })}>
                {t('Resend')}
              </Button>
            </div>
          )}
        </article>
      ))}
      {q.data?.length === 0 && <EmptyState title={t('No results')} />}
      {!!before && (
        <Button variant='ghost' onClick={() => setBefore(0)}>
          {t('Latest')}
        </Button>
      )}
      {q.data?.length === 50 && (
        <Button
          variant='outline'
          onClick={() => setBefore(q.data?.[49]?.ID ?? 0)}
        >
          {t('Older')}
        </Button>
      )}
      {resolve && (
        <ConfirmDialog
          open
          onOpenChange={(open) => {
            if (!open) setResolve(null)
          }}
          title={resolve.sent ? t('Mark delivered') : t('Resend')}
          desc={
            resolve.sent
              ? t('Confirm you found this notification in Telegram.')
              : t(
                  'Only resend after verifying that Telegram did not receive it.'
                )
          }
          isLoading={action.isPending}
          handleConfirm={() => action.mutate()}
        />
      )}
    </div>
  )
}
