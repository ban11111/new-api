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
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { invalidateModelPricing } from '@/features/model-pricing/api'
import { formatPricingAmount } from '@/features/model-pricing/currency'
import { BILLING_PRICING_VARS } from '@/features/pricing/lib/billing-expr'
import { readTokenTierChain } from '@/features/pricing/lib/billing-expression/display'
import { compileBillingExpression } from '@/features/pricing/lib/billing-expression/parser'
import { api } from '@/lib/api'
import { getCurrencyDisplay } from '@/lib/currency'
import { formatNumber } from '@/lib/format'
import {
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'

type Schedule = {
  reference_only?: boolean
  enabled: boolean
  hour: number
  interval: number
  next: number
}
type Diff = {
  name: string
  url?: string
  verified?: boolean
  source_only?: boolean
  reason?: 'structure' | 'limit' | 'reference' | 'free'
  before: string
  after: string
}
type Run = {
  id: number
  at: number
  action: string
  changes: Diff[] | null
  missing?: string[]
  unchanged: number
  failed?: string[]
  failure?: string
  rolled_back?: boolean
}
type State = {
  catalog?: Catalog
  schedule: Schedule
  version: number
  history: Run[] | null
  pending: Diff[] | null
}
type Preview = { digest: string; version: number } & (
  | { run: Run; catalog?: never }
  | { catalog: Catalog; run?: never }
)
type Decision =
  | { action: 'approve'; model: string }
  | { action: 'rollback'; run: number }
type Update =
  | Decision
  | { action: 'sync' | 'catalog'; digest: string }
  | { action: 'schedule'; schedule: Schedule }
type Reply<T> = { success: boolean; data: T }
const url = '/api/option/base_price_sync'
const queryKey = ['base-price-sync']

function beijingTime(at?: number) {
  return at
    ? new Date((at + 8 * 3600) * 1000)
        .toISOString()
        .slice(0, 16)
        .replace('T', ' ')
    : '—'
}

type Catalog = {
  at: number
  metadata: string[] | null
  missing: string[] | null
  unpriced: string[] | null
  failed: string[] | null
  references:
    | {
        model: string
        url: string
        currency: 'CNY' | 'USD'
        rates: Record<string, number>
        checked?: number
        tier?: string
        stale?: boolean
        changed?: boolean
      }[]
    | null
}

function CatalogDetails({ catalog }: { catalog: Catalog }) {
  const { t } = useTranslation()
  const labels: Record<string, string> = {
    off_peak: t('Off-peak hours'),
    peak: t('Peak hours'),
    short: t('Short context'),
    long: t('Long context'),
    international: t('International'),
    responses: 'Responses API',
    images: 'Images API',
  }
  const prices = catalog.references ?? []
  const count = new Set(prices.filter((r) => !r.stale).map((r) => r.model)).size
  return (
    <div className='space-y-1 [overflow-wrap:anywhere]'>
      {!!catalog.failed?.length && (
        <p className='text-destructive' role='alert'>
          {t('Source unavailable. Prices preserved.')}{' '}
          {catalog.failed.join(' · ')}
        </p>
      )}
      <details>
        <summary className='cursor-pointer py-1 font-medium'>
          {t('Model metadata')} · {formatNumber(catalog.metadata?.length ?? 0)}
        </summary>
        {catalog.metadata?.join(' · ') || t('No changes')}
      </details>
      <details>
        <summary className='cursor-pointer py-1 font-medium'>
          {t('Official price')} · {formatNumber(count)}
        </summary>
        {prices.length === 0 && t('No data')}
        {prices.length > 0 && (
          <p className='text-muted-foreground'>{t('Per 1M tokens')} · UTC+8</p>
        )}
        {prices.map((row) => {
          const currency = {
            label: row.currency,
            symbol: row.currency === 'CNY' ? '¥' : '$',
            exchangeRate: 1,
          }
          return (
            <div
              key={[row.model, row.url, row.tier].join('|')}
              className='space-y-1 border-b py-2'
            >
              <strong>{row.model}</strong>{' '}
              {row.changed && (
                <span className='text-primary'>{t('Price changed')}</span>
              )}
              {row.stale && (
                <span className='text-amber-700 dark:text-amber-300'>
                  {t('Last known price')}
                </span>
              )}
              <p className='text-muted-foreground'>
                <a
                  href={row.url}
                  className='underline'
                  target='_blank'
                  rel='noreferrer'
                >
                  {new URL(row.url).hostname}
                </a>
                {' · '}
                {row.currency} {row.tier && (labels[row.tier] ?? row.tier)}
                {row.checked && ` · ${beijingTime(row.checked)}`}
              </p>
              <p>
                {Object.entries(row.rates)
                  .map(([key, value]) => {
                    const field = BILLING_PRICING_VARS.find(
                      (v) => v.key === key
                    )
                    return `${
                      field ? t(field.shortLabel) : key
                    } ${formatPricingAmount(value, currency)}`
                  })
                  .join(' · ')}
              </p>
            </div>
          )
        })}
      </details>
      {!!catalog.missing?.length && (
        <details>
          <summary className='cursor-pointer py-1'>
            {t('Missing metadata')} · {formatNumber(catalog.missing.length)}
          </summary>
          {catalog.missing.join(' · ')}
        </details>
      )}
      {!!catalog.unpriced?.length && (
        <details>
          <summary className='cursor-pointer py-1'>
            {t('No verified rate this run')} ·{' '}
            {formatNumber(catalog.unpriced.length)}
          </summary>
          {catalog.unpriced.join(' · ')}
        </details>
      )}
    </div>
  )
}

function PriceChange({ diff }: { diff: Diff }) {
  const { t } = useTranslation()
  const currency = {
    symbol: '¥',
    label: 'CNY',
    exchangeRate: getCurrencyDisplay().config.usdExchangeRate,
  }
  const rates = (expr: string) => {
    if (!expr) return t('Current price')
    const compiled = compileBillingExpression(expr)
    const tiers =
      compiled.status === 'ready' ? readTokenTierChain(compiled.ast) : null
    if (!tiers?.length) {
      return expr.replaceAll(
        /(\*\s*|fixed\(\s*)(\d+(?:\.\d+)?)/g,
        (_, prefix: string, price: string) =>
          prefix + formatPricingAmount(price, currency)
      )
    }
    return tiers
      .map((tier) => {
        if (tier.fixedPrice !== undefined) {
          return `${t('Fixed fee per request')} ${formatPricingAmount(tier.fixedPrice, currency)}`
        }
        const parts = Object.entries(tier.prices).map(([key, value]) => {
          const variable = BILLING_PRICING_VARS.find((v) => v.key === key)
          return `${
            variable ? t(variable.shortLabel) : key
          } ${formatPricingAmount(value, currency)}`
        })
        const conditions = tier.conditions
          .map((c) => `${c.var} ${c.op} ${formatNumber(c.value)}`)
          .join(' · ')
        return [conditions || tier.label, ...parts].join(' · ')
      })
      .join(' / ')
  }
  return (
    <div className='space-y-1 rounded-md border p-2 [overflow-wrap:anywhere]'>
      <strong>{diff.name}</strong>{' '}
      {!diff.after.includes('fixed(') && (
        <span className='text-muted-foreground'>{t('Per 1M tokens')}</span>
      )}
      {diff.url?.startsWith('https://') && (
        <p>
          <a
            href={diff.url}
            target='_blank'
            rel='noreferrer'
            className='underline'
          >
            {new URL(diff.url).hostname}
          </a>
          {diff.verified && (
            <>
              {' '}
              · <span>{t('Official price')}</span>
            </>
          )}
        </p>
      )}
      {diff.reason && (
        <p className='text-amber-700 dark:text-amber-300'>
          {
            {
              limit: t('Change exceeds 30%'),
              structure: t('Billing structure changed'),
              reference: t('Unconfirmed by models.dev'),
              free: t('Includes a zero rate'),
            }[diff.reason]
          }
        </p>
      )}
      <p className='text-muted-foreground'>{rates(diff.before)}</p>
      {!diff.source_only && <p>→ {rates(diff.after)}</p>}
    </div>
  )
}
function RunDetails({ run }: { run: Run }) {
  const { t } = useTranslation()
  if (run.failure) {
    return (
      <p role='alert' className='text-destructive'>
        {run.failure} · {t('Source unavailable. Prices preserved.')}
      </p>
    )
  }
  return (
    <div className='space-y-2'>
      <p>
        {t('Unchanged')} {formatNumber(run.unchanged)} · {t('Changes')}{' '}
        {formatNumber(run.changes?.length ?? 0)}
      </p>
      {!!run.failed?.length && (
        <details>
          <summary className='cursor-pointer'>
            {t('Unavailable sources')} · {formatNumber(run.failed.length)}
          </summary>
          <p className='text-muted-foreground [overflow-wrap:anywhere]'>
            {run.failed.join(' · ')}
          </p>
        </details>
      )}
      {run.missing?.length ? (
        <details>
          <summary className='cursor-pointer'>
            {t('Missing or invalid prices')} ·{' '}
            {formatNumber(run.missing.length)}
          </summary>
          <p className='text-muted-foreground [overflow-wrap:anywhere]'>
            {run.missing.join(' · ')}
          </p>
        </details>
      ) : null}
      {run.changes?.map((diff) => (
        <PriceChange key={diff.name} diff={diff} />
      ))}
    </div>
  )
}

export function BasePriceSync() {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const title = t('Automatic base price sync')
  return (
    <>
      <Button
        className='h-auto w-fit max-w-full shrink-0 whitespace-normal'
        variant='outline'
        type='button'
        onClick={() => setOpen(true)}
      >
        {title}
      </Button>
      {open && <PriceSyncDialog title={title} close={() => setOpen(false)} />}
    </>
  )
}

function PriceSyncDialog({
  title,
  close,
}: {
  title: string
  close: () => void
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [draft, setDraft] = useState<Schedule>()
  const [preview, setPreview] = useState<Preview>()
  const [decision, setDecision] = useState<Decision>()
  const query = useQuery({
    queryKey,
    refetchOnWindowFocus: false,
    queryFn: async () =>
      requireServerSuccess((await api.get<Reply<State>>(url)).data).data,
  })
  const state = query.data
  const schedule = draft ?? state?.schedule
  const last = state?.history?.find((run) =>
    ['sync', 'scheduled'].includes(run.action)
  )
  const check = useMutation({
    mutationFn: async () =>
      requireServerSuccess(
        (
          await api.post<Reply<Preview>>(
            `${url}/preview`,
            {},
            { timeout: 40000 }
          )
        ).data
      ).data,
    onSuccess: (result) => setPreview(result),
    onError: (e) =>
      toast.error(getServerErrorMessage(e, t('Failed to sync prices'))),
  })
  const save = useMutation({
    mutationFn: async (update: Update) =>
      requireServerSuccess(
        (
          await api.patch<Reply<State>>(
            url,
            {
              ...update,
              ...(update.action === 'schedule' && {
                reference_only: update.schedule.reference_only ?? false,
              }),
              version: preview?.version ?? state?.version,
            },
            { timeout: 40000 }
          )
        ).data
      ).data,
    onSuccess: (data, update) => {
      client.setQueryData(queryKey, data)
      setDraft(undefined)
      setPreview(undefined)
      setDecision(undefined)
      if (update.action !== 'schedule') void invalidateModelPricing(client)
      if (update.action === 'sync' && data.history?.[0].failure) {
        toast.error(t('Source unavailable. Prices preserved.'))
      } else toast.success(t('Saved'))
    },
    onError: (e) => {
      toast.error(getServerErrorMessage(e, t('Please refresh and try again')))
      setPreview(undefined)
      setDecision(undefined)
      setDraft(undefined)
      void query.refetch()
    },
  })
  const busy = save.isPending || check.isPending || query.isFetching
  const pending = state?.pending ?? []
  return (
    <>
      <Dialog
        open
        title={title}
        onOpenChange={(open) => {
          if (!open && !save.isPending) close()
        }}
        initialFocus={false}
        contentClassName='gap-3 sm:max-w-xl [@media(max-height:450px)]:gap-2'
        bodyClassName='space-y-3 text-sm [@media(max-height:450px)]:space-y-1'
        footerClassName='flex-row flex-wrap justify-end [@media(max-height:450px)]:py-3'
        footer={
          state && (
            <>
              {preview ? (
                <Button
                  variant='outline'
                  disabled={busy}
                  onClick={() => setPreview(undefined)}
                >
                  {t('Back')}
                </Button>
              ) : (
                <Button
                  variant='outline'
                  disabled={busy || !!draft}
                  onClick={() => check.mutate()}
                >
                  {check.isPending ? t('Loading...') : t('Preview')}
                </Button>
              )}
              {preview ? (
                !preview.run?.failure && (
                  <Button
                    disabled={busy}
                    onClick={() =>
                      save.mutate({
                        action: preview.catalog ? 'catalog' : 'sync',
                        digest: preview.digest,
                      })
                    }
                  >
                    {t('Sync now')}
                  </Button>
                )
              ) : (
                <Button
                  disabled={busy || !draft}
                  onClick={() =>
                    draft &&
                    save.mutate({ action: 'schedule', schedule: draft })
                  }
                >
                  {t('Save')}
                </Button>
              )}
            </>
          )
        }
      >
        {query.isError && (
          <Button onClick={() => void query.refetch()}>{t('Retry')}</Button>
        )}
        {query.isPending && t('Loading...')}
        {preview?.catalog && (
          <>
            <p>
              {t(
                'Fill missing metadata from BaseLLM and model cards. Get prices only from official provider pages. Selling prices and multipliers stay unchanged.'
              )}
            </p>
            <CatalogDetails catalog={preview.catalog} />
          </>
        )}
        {preview?.run && (
          <>
            <p>
              {t(
                'Changes over 30%, structural changes and source conflicts need approval.'
              )}
            </p>
            <RunDetails run={preview.run} />
          </>
        )}
        {!preview && state && schedule && (
          <>
            <div className='flex items-center justify-between gap-2'>
              <span>{t('Automatic')}</span>
              <Switch
                aria-label={title}
                disabled={busy}
                checked={schedule.enabled}
                onCheckedChange={(enabled) =>
                  setDraft({ ...schedule, enabled })
                }
              />
            </div>
            <NativeSelect
              className='w-full'
              aria-label={t('Sync mode')}
              value={schedule.reference_only ? 'catalog' : 'billing'}
              disabled={busy}
              onChange={(e) =>
                setDraft({
                  ...schedule,
                  reference_only: e.target.value === 'catalog',
                })
              }
            >
              <NativeSelectOption value='catalog'>
                {t('Metadata and reference prices')}
              </NativeSelectOption>
              <NativeSelectOption value='billing'>
                {t('Update billing prices')}
              </NativeSelectOption>
            </NativeSelect>
            <p className='text-muted-foreground'>
              {schedule.reference_only
                ? t(
                    'Fill missing metadata from BaseLLM and model cards. Get prices only from official provider pages. Selling prices and multipliers stay unchanged.'
                  )
                : t(
                    'Provider prices take priority, starting with domestic CNY rates. BaseLLM requires confirmation from models.dev. Custom lines and multipliers stay unchanged.'
                  )}
            </p>
            <div className='flex flex-wrap gap-2'>
              <NativeSelect
                aria-label={t('Interval')}
                value={schedule.interval}
                disabled={busy}
                onChange={(e) =>
                  setDraft({ ...schedule, interval: Number(e.target.value) })
                }
              >
                {[24, 12, 6, 1].map((n) => (
                  <NativeSelectOption key={n} value={n}>
                    {formatNumber(n)} h
                  </NativeSelectOption>
                ))}
              </NativeSelect>
              <NativeSelect
                aria-label={t('Time')}
                value={schedule.hour}
                disabled={busy}
                onChange={(e) =>
                  setDraft({ ...schedule, hour: Number(e.target.value) })
                }
              >
                {Array.from({ length: 24 }, (_, n) => (
                  <NativeSelectOption key={n} value={n}>
                    {String(n).padStart(2, '0')}:00 UTC+8
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </div>
            <div className='tabular-nums'>
              <p>
                {t('Last sync')} ·{' '}
                {beijingTime(
                  schedule.reference_only ? state.catalog?.at : last?.at
                )}
              </p>
              <p>
                {t('Next sync')} · {beijingTime(state.schedule.next)}
              </p>
              {!schedule.reference_only && last?.failure && (
                <p className='text-destructive'>
                  {last.failure} · {t('Source unavailable. Prices preserved.')}
                </p>
              )}
            </div>
            {schedule.reference_only && state.catalog && (
              <CatalogDetails catalog={state.catalog} />
            )}
            {!schedule.reference_only && (
              <>
                <details>
                  <summary className='cursor-pointer py-1 font-medium'>
                    {t('Pending approval')} · {formatNumber(pending.length)}
                  </summary>
                  {pending.map((diff) => (
                    <div className='space-y-1 py-1' key={diff.name}>
                      <PriceChange diff={diff} />
                      <Button
                        variant='outline'
                        disabled={busy || !!draft}
                        onClick={() =>
                          setDecision({ action: 'approve', model: diff.name })
                        }
                      >
                        {t('Approve')}
                      </Button>
                    </div>
                  ))}
                </details>
                <details>
                  <summary className='cursor-pointer py-1 font-medium'>
                    {t('Sync history')} ·{' '}
                    {formatNumber(state.history?.length ?? 0)}
                  </summary>
                  {state.history?.map((run) => (
                    <details key={run.id} className='space-y-2 border-t py-2'>
                      <summary className='cursor-pointer'>
                        {beijingTime(run.at)} ·{' '}
                        {run.rolled_back
                          ? t('Rolled back')
                          : {
                              rollback: t('Rollback'),
                              approve: t('Approve'),
                              scheduled: t('Automatic'),
                              sync: t('Manual'),
                            }[run.action]}
                      </summary>
                      <RunDetails run={run} />
                      {!run.rolled_back &&
                        run.action !== 'rollback' &&
                        run.changes?.some((d) => !d.reason) && (
                          <Button
                            variant='outline'
                            disabled={busy || !!draft}
                            onClick={() =>
                              setDecision({ action: 'rollback', run: run.id })
                            }
                          >
                            {t('Rollback')}
                          </Button>
                        )}
                    </details>
                  ))}
                </details>
              </>
            )}
          </>
        )}
      </Dialog>
      <ConfirmDialog
        open={!!decision}
        onOpenChange={(v) => {
          if (!v) setDecision(undefined)
        }}
        title={decision?.action === 'approve' ? t('Approve') : t('Rollback')}
        desc={
          decision?.action === 'approve'
            ? decision.model
            : t('Restore the base prices from before this sync?')
        }
        isLoading={save.isPending}
        handleConfirm={() => decision && save.mutate(decision)}
      />
    </>
  )
}
