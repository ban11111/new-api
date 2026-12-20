import { useMutation, useQuery } from '@tanstack/react-query'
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
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { formatNumber } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

interface Row {
  ChannelID: number
  Channel: string
  Model: string
  Balance: number | null
  BalanceState: string
  BalanceUnit: string
  Stale: boolean
  Listed: boolean
  Configured: boolean
  Added: boolean
  Change: string
  CatalogAt: number
  QuotesAt: number
  Quotes:
    | {
        group: string
        multiplier?: number
        input?: number
        output?: number
        read?: number
        write?: number
      }[]
    | null
  Samples: {
    Total: number
    Success: number
    Correct: number
    Matched: number
    P95: number
  }
  Review: {
    grade: string
    performance: boolean
    capability: boolean
    evidence: string
    reviewed_at: number
  }
  Purchase: Record<string, number> | null
  Sale: Record<string, number> | null
  Worst: number
  Weighted: number
  InputShare: number
  Limit: string
  Ready: boolean
}
type Report = { rows: Row[]; syncing: boolean }
const path = '/api/upstream'

export function UpstreamEvaluation() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [search, setSearch] = useState('')
  const [filter, setFilter] = useState('configured')
  const [limit, setLimit] = useState(30)
  const [selected, setSelected] = useState<Row | null>(null)
  const report = useQuery({
    queryKey: ['upstream-evaluation'],
    queryFn: async () =>
      requireServerSuccess(
        (await api.get<{ success: boolean; data: Report }>(path)).data
      ).data,
    refetchInterval: (q) => (q.state.data?.syncing ? 5000 : false),
  })
  const sync = useMutation({
    mutationFn: async () =>
      requireServerSuccess((await api.post(`${path}/sync`)).data),
    onSuccess: (response) => {
      if (!response.data) toast.info(t('Refresh available once a minute'))
      void report.refetch()
    },
    onError: () => toast.error(t('Operation failed')),
  })
  const busy = sync.isPending || report.data?.syncing
  const filtered = (report.data?.rows ?? []).filter(
    (r) =>
      (filter !== 'configured' || r.Configured) &&
      (filter !== 'risk' ||
        (r.Configured &&
          (!r.Listed ||
            r.Change ||
            r.Limit !== 'pass' ||
            r.Stale ||
            r.BalanceState !== 'ok'))) &&
      (filter !== 'eligible' || r.Ready) &&
      [r.Model, r.Channel, `#${r.ChannelID}`]
        .join(' ')
        .toLowerCase()
        .includes(search.trim().toLowerCase())
  )
  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>
        {t('Upstream evaluation')}
      </SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        <Button disabled={busy} onClick={() => sync.mutate()}>
          {busy ? t('Syncing...') : t('Sync catalog and prices')}
        </Button>
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        <div className='space-y-3'>
          <div className='flex flex-wrap items-center gap-2'>
            <Input
              aria-label={t('Model or channel')}
              placeholder={t('Model or channel')}
              className='min-w-40 flex-1'
              value={search}
              onChange={(e) => {
                setSearch(e.target.value)
                setLimit(30)
              }}
            />
            <NativeSelect
              aria-label={t('Filter')}
              value={filter}
              onChange={(e) => {
                setFilter(e.target.value)
                setLimit(30)
              }}
            >
              <NativeSelectOption value='configured'>
                {t('Configured')}
              </NativeSelectOption>
              <NativeSelectOption value='risk'>
                {t('Needs review')}
              </NativeSelectOption>
              <NativeSelectOption value='eligible'>
                {t('Qualified')}
              </NativeSelectOption>
              <NativeSelectOption value='all'>{t('All')}</NativeSelectOption>
            </NativeSelect>
          </div>
          {report.isPending && <LoadingState />}
          {report.isError && (
            <ErrorState onRetry={() => void report.refetch()} />
          )}
          {report.isSuccess && !filtered.length && (
            <EmptyState title={t('No results')} />
          )}
          {report.isSuccess && filtered.length > 0 && (
            <>
              <p className='text-muted-foreground text-sm'>
                {t('First tier · CNY per million tokens · fees included')} ·{' '}
                {formatNumber(filtered.length, locale)}
              </p>
              {filtered.slice(0, limit).map((r, i) => (
                <div key={`${r.ChannelID}/${r.Model}`}>
                  {filtered[i - 1]?.Model !== r.Model && (
                    <h2 className='mt-5 mb-1 font-semibold wrap-anywhere'>
                      {r.Model}
                    </h2>
                  )}
                  <button
                    type='button'
                    onClick={() => setSelected(r)}
                    className='hover:bg-muted focus-visible:ring-ring flex w-full flex-wrap items-center gap-2 rounded-md border p-3 text-start text-sm focus-visible:ring-2'
                  >
                    <span className='min-w-32 flex-1 wrap-anywhere'>
                      #{formatNumber(r.ChannelID, locale)} {r.Channel}
                    </span>
                    <span className='tabular-nums'>
                      {t('Input')} {formatNumber(r.Purchase?.p, locale)} ·{' '}
                      {t('Output')} {formatNumber(r.Purchase?.c, locale)}
                    </span>
                    <Badge
                      variant={r.Limit === 'over' ? 'destructive' : 'secondary'}
                    >
                      {r.Limit === 'unknown'
                        ? t('Incomplete prices')
                        : `${formatNumber(r.Worst * 100, locale)}% / 60%`}
                    </Badge>
                    <span>
                      {(r.BalanceState === 'empty' && t('Balance depleted')) ||
                        (r.BalanceState === 'low' && t('Low balance')) ||
                        (r.Stale && t('Stale data')) ||
                        (!r.Listed && t('Not listed')) ||
                        (r.Change && t('Prices changed')) ||
                        (r.Ready && t('Qualified')) ||
                        (r.Added && t('New')) ||
                        t('Needs review')}
                    </span>
                    <span>{r.Review.grade || '?'}</span>
                  </button>
                </div>
              ))}
              {filtered.length > limit && (
                <Button variant='outline' onClick={() => setLimit(limit + 30)}>
                  {t('Load more')}
                </Button>
              )}
            </>
          )}
          {selected && (
            <ReviewDialog
              row={selected}
              close={() => setSelected(null)}
              reload={() => void report.refetch()}
            />
          )}
        </div>
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}

function ReviewDialog({
  row: r,
  close,
  reload,
}: {
  row: Row
  close: () => void
  reload: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [review, setReview] = useState(r.Review)
  const save = useMutation({
    mutationFn: async () =>
      requireServerSuccess(
        (
          await api.post(`${path}/review`, {
            ...review,
            grade: review.grade || '?',
            channel_id: r.ChannelID,
            model: r.Model,
          })
        ).data
      ),
    onSuccess: () => {
      reload()
      close()
      toast.success(t('Saved'))
    },
    onError: () => toast.error(t('Operation failed')),
  })
  // Prices are compared in fixed CNY and native quote units, independent of wallet currency.
  const rate = (n?: number) =>
    n == null
      ? '—'
      : new Intl.NumberFormat(locale, { maximumFractionDigits: 8 }).format(n)
  const date = (n: number) =>
    n ? new Date(n * 1000).toLocaleString(locale) : '—'
  const samples = r.Samples
  const columns = {
    p: t('Input'),
    c: t('Output'),
    cr: t('Cache read'),
    cc: t('Cache write'),
    cc1h: `${t('Cache write')} 1h`,
    cc12h: `${t('Cache write')} 12h`,
  }
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) close()
      }}
      title={r.Model}
      description={`#${r.ChannelID} ${r.Channel}`}
      footer={
        <Button
          disabled={!review.evidence.trim() || save.isPending}
          onClick={() => save.mutate()}
        >
          {t('Save review')}
        </Button>
      }
    >
      <div className='space-y-3 text-sm'>
        <p>{t('First tier · CNY per million tokens · fees included')}</p>
        <table className='w-full text-end tabular-nums'>
          <thead>
            <tr>
              <th className='text-start'>{t('Item')}</th>
              <th className='text-end'>{t('Cost')}</th>
              <th className='text-end'>{t('Sale price')}</th>
              <th className='text-end'>≤60%</th>
            </tr>
          </thead>
          <tbody>
            {Object.entries(columns).map(([key, title]) => {
              const cost = r.Purchase?.[key],
                sale = r.Sale?.[key]
              const pct = cost != null && sale ? (100 * cost) / sale : null
              return (
                <tr key={key} className='border-t'>
                  <td className='text-start'>{title}</td>
                  <td>{rate(cost)}</td>
                  <td>{rate(sale)}</td>
                  <td
                    className={
                      pct != null && pct > 60 ? 'text-destructive' : ''
                    }
                  >
                    {pct == null ? '—' : `${formatNumber(pct, locale)}%`}
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
        <p>
          {t('Weighted cost')} {r.Purchase ? rate(r.Weighted) : '—'} ·{' '}
          {t('Input')} {formatNumber(100 * r.InputShare, locale)}%
        </p>
        <p>
          {t('Balance')} {r.Balance == null ? t('Unknown') : rate(r.Balance)}{' '}
          {r.BalanceUnit === 'units' ? '' : r.BalanceUnit}
          <br />
          {t('Catalog')} {date(r.CatalogAt)}
          <br />
          {t('Public quotes')} {date(r.QuotesAt)}
        </p>
        {!!r.Quotes?.length && (
          <details>
            <summary className='cursor-pointer'>
              {t('Public quotes')} · {t('Input')} / {t('Output')} /{' '}
              {t('Cache read')} / {t('Cache write')} (×10⁶)
            </summary>
            {r.Quotes.map((q) => (
              <p key={q.group} className='border-b py-2 wrap-anywhere'>
                {q.group} {q.multiplier != null ? `×${rate(q.multiplier)}` : ''}{' '}
                ·{' '}
                {[q.input, q.output, q.read, q.write]
                  .map((v) => rate(v == null ? undefined : v * 1e6))
                  .join(' / ')}
              </p>
            ))}
          </details>
        )}
        {samples.Total > 0 && (
          <p>
            {t('Historical tests')} {formatNumber(samples.Total, locale)} ·{' '}
            {t('Success')} {formatNumber(samples.Success, locale)} ·{' '}
            {t('Correct')} {formatNumber(samples.Correct, locale)} ·{' '}
            {t('Model ID matched')} {formatNumber(samples.Matched, locale)} ·
            P95 {formatNumber(samples.P95, locale)} s
          </p>
        )}
        <label className='flex flex-wrap items-center gap-2'>
          {t('Authenticity')}
          <NativeSelect
            value={review.grade || '?'}
            onChange={(e) => setReview({ ...review, grade: e.target.value })}
          >
            {['?', 'A', 'B', 'C'].map((v) => (
              <NativeSelectOption key={v} value={v}>
                {v}
              </NativeSelectOption>
            ))}
          </NativeSelect>
          {date(review.reviewed_at)}
        </label>
        <div className='flex flex-wrap gap-4'>
          <label className='flex min-h-10 items-center gap-2'>
            <input
              type='checkbox'
              checked={review.performance}
              onChange={(e) =>
                setReview({ ...review, performance: e.target.checked })
              }
            />
            {t('Performance passed')}
          </label>
          <label className='flex min-h-10 items-center gap-2'>
            <input
              type='checkbox'
              checked={review.capability}
              onChange={(e) =>
                setReview({ ...review, capability: e.target.checked })
              }
            />
            {t('Capability passed')}
          </label>
        </div>
        <Textarea
          aria-label={t('Review evidence')}
          placeholder={t('Review evidence')}
          value={review.evidence}
          maxLength={500}
          onChange={(e) => setReview({ ...review, evidence: e.target.value })}
        />
      </div>
    </Dialog>
  )
}
