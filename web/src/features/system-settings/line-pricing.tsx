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

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { useModelPricing } from '@/features/model-pricing/api'
import { formatPricingAmount } from '@/features/model-pricing/currency'
import { modelPricingDisplay } from '@/features/model-pricing/pricing'
import { PricingAmountInput } from '@/features/model-pricing/pricing-amount-input'
import { ModelPriceCell } from '@/features/pricing/components/model-price-cell'
import { api } from '@/lib/api'
import { getCurrencyDisplay } from '@/lib/currency'
import { formatNumber } from '@/lib/format'
import {
  requireServerSuccess,
  getServerErrorMessage,
} from '@/lib/server-error-message'

import type { GroupSettingsRow } from './api'

type Policy = {
  version: number
  enabled: boolean
  bonus_enabled: boolean
  levels: { threshold: number; bonus_bps: number }[]
  custom: Record<string, Record<string, string>>
  sources: Record<string, { url: string; date: string; fingerprint: string }>
}
type Preview = {
  preview: {
    totals: Record<string, number>
    distribution: number[]
    review: number[] | null
    overrides: Record<string, Record<string, number>>
  }
  ratios: Record<string, number>
  discounts: Record<string, number>
  topup_ratios: string
}
const levelNames = Array.from({ length: 11 }, (_, level) => `VIP${level}`)
const url = '/api/option/line_pricing'

export function LinePricingSettings(props: {
  lines?: Map<string, GroupSettingsRow>
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const query = useQuery({
    queryKey: ['line-pricing'],
    enabled: open,
    refetchOnWindowFocus: false,
    queryFn: async () => {
      const response = await api.get<{ success: boolean; data: Policy }>(url)
      return requireServerSuccess(response.data).data
    },
  })
  const title = props.lines ? t('Line pricing') : t('Membership levels')
  return (
    <>
      <Button type='button' variant='outline' onClick={() => setOpen(true)}>
        {title}
      </Button>
      {open && query.data && !query.isFetching ? (
        <PolicyEditor
          title={title}
          initial={query.data}
          lines={props.lines}
          close={() => setOpen(false)}
        />
      ) : null}
      {open && (!query.data || query.isFetching) && (
        <Dialog open onOpenChange={setOpen} title={title}>
          {query.isError ? (
            <Button onClick={() => void query.refetch()}>{t('Retry')}</Button>
          ) : (
            t('Loading...')
          )}
        </Dialog>
      )}
    </>
  )
}

function PolicyEditor(props: {
  title: string
  initial: Policy
  lines?: Map<string, GroupSettingsRow>
  close: () => void
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [draft, setDraft] = useState<Policy>(() => ({
    ...props.initial,
    custom: props.initial.custom ?? {},
    sources: props.initial.sources ?? {},
    levels: props.initial.levels ?? [],
  }))
  const [preview, setPreview] = useState<Preview>()
  const mutation = useMutation({
    mutationFn: async (apply: boolean) => {
      const response = apply
        ? await api.patch(url, draft)
        : await api.post(`${url}/preview`, draft)
      return requireServerSuccess(response.data).data as Preview
    },
    onSuccess: (result, apply) => {
      if (!apply) {
        setPreview(result)
        return
      }
      props.close()
      for (const key of [
        'status',
        'line-pricing',
        'pricing',
        'user-groups',
        'users',
        'model-pricing-config',
        'playground-groups',
      ]) {
        void client.invalidateQueries({ queryKey: [key] })
      }
      toast.success(t('Saved'))
    },
  })
  const busy = mutation.isPending
  return (
    <Dialog
      open
      onOpenChange={(next) => {
        if (!next && !busy) props.close()
      }}
      title={props.title}
      bodyClassName='space-y-4 text-sm'
      contentClassName='max-h-[calc(100dvh-2rem-env(safe-area-inset-top)-env(safe-area-inset-bottom))] max-sm:w-[calc(100vw-1.5rem)]'
      footer={
        <>
          <Button
            type='button'
            variant='outline'
            disabled={busy}
            onClick={() => {
              if (preview) {
                setPreview(undefined)
                mutation.reset()
              } else props.close()
            }}
          >
            {preview ? t('Back') : t('Cancel')}
          </Button>
          <Button
            type='button'
            disabled={busy}
            onClick={() => mutation.mutate(!!preview)}
          >
            {preview ? t('Confirm and save') : t('Preview changes')}
          </Button>
        </>
      }
    >
      {mutation.error && (
        <p role='alert' className='text-destructive'>
          {getServerErrorMessage(mutation.error, t('Failed to update setting'))}
        </p>
      )}
      {preview ? (
        <MigrationPreview
          result={preview}
          draft={draft}
          previous={props.initial}
        />
      ) : (
        <>
          <Label className='flex justify-between'>
            {t('Use unified line pricing')}
            <Switch
              checked={draft.enabled}
              onCheckedChange={(enabled) => setDraft({ ...draft, enabled })}
            />
          </Label>
          <p className='text-muted-foreground'>
            {t(
              'Unified pricing disables user price overrides, top-up multipliers and amount discounts.'
            )}
          </p>
          {props.lines ? (
            <LineEditor lines={props.lines} draft={draft} setDraft={setDraft} />
          ) : (
            <LevelEditor draft={draft} setDraft={setDraft} />
          )}
        </>
      )}
    </Dialog>
  )
}
type EditorProps = { draft: Policy; setDraft: (draft: Policy) => void }

function LevelEditor({ draft, setDraft }: EditorProps) {
  const { t } = useTranslation()
  const { quotaPerUnit, usdExchangeRate } = getCurrencyDisplay().config
  const unit = quotaPerUnit / usdExchangeRate
  const levels = draft.levels.length
    ? draft.levels
    : Array.from({ length: 11 }, () => ({ threshold: 0, bonus_bps: 0 }))
  function change(
    index: number,
    field: 'threshold' | 'bonus_bps',
    value: number
  ) {
    const next = [...levels]
    next[index] = {
      ...next[index],
      [field]: Math.round(value * (field === 'threshold' ? unit : 100)),
    }
    setDraft({ ...draft, levels: next })
  }
  return (
    <>
      <Label className='flex justify-between'>
        {t('Top-up bonus')}
        <Switch
          disabled={!draft.enabled}
          checked={draft.bonus_enabled}
          onCheckedChange={(bonus_enabled) =>
            setDraft({ ...draft, bonus_enabled })
          }
        />
      </Label>
      <div className='grid grid-cols-[auto_minmax(0,1fr)_minmax(0,1fr)] items-center gap-2'>
        <span>VIP</span>
        <span>{t('Lifetime top-ups')} (¥)</span>
        <span>{t('Top-up bonus')} (%)</span>
        <span>{t('Regular')}</span>
        <span>0</span>
        <span>0%</span>
        {levels.slice(1).map((l, i) => (
          <div key={levelNames[i + 1]} className='contents'>
            <span>VIP{i + 1}</span>
            <Input
              type='number'
              min={0}
              step='0.01'
              aria-label={`VIP${i + 1} ${t('Lifetime top-ups')}`}
              defaultValue={
                l.threshold ? Math.round((l.threshold / unit) * 100) / 100 : ''
              }
              onChange={(e) =>
                change(i + 1, 'threshold', Number(e.target.value))
              }
            />
            <Input
              type='number'
              min={0}
              step='0.01'
              aria-label={`VIP${i + 1} ${t('Top-up bonus')}`}
              defaultValue={l.bonus_bps / 100}
              onChange={(e) =>
                change(i + 1, 'bonus_bps', Number(e.target.value))
              }
            />
          </div>
        ))}
      </div>
    </>
  )
}

function LineEditor({
  draft,
  setDraft,
  lines,
}: EditorProps & { lines: Map<string, GroupSettingsRow> }) {
  const { t } = useTranslation()
  const available = [...lines.values()].filter((l) => l.ratio != null)
  const [line, setLine] = useState(available[0]?.name ?? '')
  const [name, setName] = useState('')
  const [date, setDate] = useState(new Date().toISOString().slice(0, 10))
  const [source, setSource] = useState('')
  const prices = Object.hasOwn(draft.custom, line)
    ? draft.custom[line]
    : undefined
  const models = useModelPricing()
  const entry = models.data?.entries.find((e) => e.model_name === name)
  const syncedSource = entry?.source?.preset ? undefined : entry?.source
  const officialSource =
    draft.sources[name]?.fingerprint === entry?.fingerprint
      ? draft.sources[name]
      : syncedSource
  const verified =
    !!entry?.fingerprint && officialSource?.fingerprint === entry.fingerprint
  const baseLabel = entry?.source?.preset
    ? `${t('Preset sync')} · ${entry.source.date}`
    : t('Unverified base price')
  const options = new Set([
    ...(models.data?.entries.map((e) => e.model_name) ?? []),
    ...Object.keys(prices ?? {}),
  ])
  return (
    <>
      <Label>{t('Line')}</Label>
      <NativeSelect
        aria-label={t('Line')}
        className='w-full'
        value={line}
        onChange={(e) => setLine(e.target.value)}
      >
        {available.map((l) => (
          <NativeSelectOption key={l.name} value={l.name}>
            {l.display_name || l.name} ·{' '}
            {Object.hasOwn(draft.custom, l.name)
              ? t('Custom pricing')
              : `${l.ratio}×`}
          </NativeSelectOption>
        ))}
      </NativeSelect>
      <Label className='flex justify-between'>
        {t('Custom pricing')}
        <Switch
          checked={!!prices}
          disabled={!line}
          onCheckedChange={(checked) => {
            const custom = { ...draft.custom }
            if (checked) {
              setDraft({ ...draft, custom: { ...custom, [line]: {} } })
            } else {
              delete custom[line]
              setDraft({ ...draft, custom })
            }
          }}
        />
      </Label>
      <Input
        list='line-models'
        placeholder={t('Model name')}
        aria-label={t('Model name')}
        value={name}
        onChange={(e) => {
          setName(e.target.value)
          setSource('')
        }}
      />
      <datalist id='line-models'>
        {[...options].map((n) => (
          <option key={n} value={n} />
        ))}
      </datalist>
      {prices ? (
        <>
          <p>{t('Only models with a saved price can use this line.')}</p>
          <SalePriceEditor
            key={JSON.stringify([line, name])}
            disabled={!name.trim()}
            value={Object.hasOwn(prices, name) ? prices[name] : ''}
            onChange={(value) => {
              const next = { ...prices, [name]: value }
              if (!value.trim()) delete next[name]
              setDraft({ ...draft, custom: { ...draft.custom, [line]: next } })
            }}
          />
          {Object.keys(prices).map((key) => (
            <Button
              key={key}
              type='button'
              variant='outline'
              className='mr-1 max-w-full'
              onClick={() => setName(key)}
            >
              <span className='truncate'>{key}</span>
            </Button>
          ))}
        </>
      ) : null}
      {!prices && entry && (
        <>
          <p>{verified ? t('Official price') : baseLabel}</p>
          <ModelPriceCell
            model={modelPricingDisplay(entry)}
            options={{ tokenUnit: 'M' }}
          />
          {verified && (
            <p className='break-all'>
              {officialSource.url} · {officialSource.date}
            </p>
          )}
          <Input
            type='url'
            value={source}
            aria-label={t('Official source')}
            placeholder={t('Official source')}
            onChange={(e) => setSource(e.target.value)}
          />
          <Input
            type='date'
            aria-label={t('Verified on')}
            value={date}
            onChange={(e) => setDate(e.target.value)}
          />
          <Button
            type='button'
            variant='outline'
            disabled={
              !source.startsWith('https://') || !date || !entry.fingerprint
            }
            onClick={() =>
              setDraft({
                ...draft,
                sources: {
                  ...draft.sources,
                  [name]: {
                    url: source,
                    date,
                    fingerprint: entry.fingerprint ?? '',
                  },
                },
              })
            }
          >
            {t('Confirm official price')}
          </Button>
        </>
      )}
    </>
  )
}

function cnyPricingCurrency() {
  return {
    label: 'CNY',
    symbol: '¥',
    exchangeRate: getCurrencyDisplay().config.usdExchangeRate,
  }
}

function salePriceParts(value: string) {
  const token = /^tier\("base", p \* ([0-9.]+) \+ c \* ([0-9.]+)\)$/.exec(value)
  const fixed = /^tier\("request", fixed\(([0-9.]+)\)\)$/.exec(value)
  return { token, fixed }
}

function SalePriceEditor({
  value,
  disabled,
  onChange,
}: {
  value: string
  disabled: boolean
  onChange: (expr: string) => void
}) {
  const { t } = useTranslation()
  const currency = cnyPricingCurrency()
  const { token, fixed } = salePriceParts(value)
  const [mode, setMode] = useState(() => {
    if (fixed) return 'request'
    return value && !token ? 'expression' : 'tokens'
  })
  const [input, setInput] = useState(token?.[1] ?? '')
  const [output, setOutput] = useState(token?.[2] ?? '')
  const [price, setPrice] = useState(fixed?.[1] ?? '')
  const valid = (v: string) =>
    /^(?:0|[1-9]\d*)(?:\.\d+)?$/.test(v) && Number.isFinite(Number(v))
  return (
    <div className='space-y-3'>
      <NativeSelect
        aria-label={t('Custom pricing')}
        value={mode}
        disabled={disabled}
        onChange={(e) => setMode(e.target.value)}
      >
        <NativeSelectOption value='tokens'>¥ / 1M tokens</NativeSelectOption>
        <NativeSelectOption value='request'>
          {t('Per request')} · ¥
        </NativeSelectOption>
        <NativeSelectOption value='expression'>
          {t('Billing expression')}
        </NativeSelectOption>
      </NativeSelect>
      {mode === 'expression' ? (
        <>
          <p className='text-muted-foreground text-xs'>
            {t(
              'Prices are in {{currency}}, with units shown below. Use USD when editing expressions directly.',
              { currency: '¥' }
            )}
          </p>
          <Textarea
            aria-label={t('Billing expression')}
            disabled={disabled}
            placeholder='tier("base", p * 1 + c * 3)'
            value={value}
            onChange={(e) => onChange(e.target.value)}
          />
        </>
      ) : (
        <>
          <div className='grid grid-cols-2 gap-2'>
            {mode === 'tokens' ? (
              <>
                <Label className='grid'>
                  {t('Input price')}
                  <PricingAmountInput
                    currency={currency}
                    disabled={disabled}
                    value={input}
                    onChange={setInput}
                  />
                </Label>
                <Label className='grid'>
                  {t('Output price')}
                  <PricingAmountInput
                    currency={currency}
                    disabled={disabled}
                    value={output}
                    onChange={setOutput}
                  />
                </Label>
              </>
            ) : (
              <Label className='grid'>
                {t('Fixed price')}
                <PricingAmountInput
                  currency={currency}
                  disabled={disabled}
                  value={price}
                  onChange={setPrice}
                />
              </Label>
            )}
          </div>
          <div className='flex gap-2'>
            <Button
              type='button'
              variant='outline'
              disabled={
                disabled ||
                (mode === 'tokens'
                  ? !valid(input) || !valid(output)
                  : !valid(price))
              }
              onClick={() =>
                onChange(
                  mode === 'tokens'
                    ? `tier("base", p * ${input} + c * ${output})`
                    : `tier("request", fixed(${price}))`
                )
              }
            >
              {t('Apply')}
            </Button>
            {value && (
              <Button
                type='button'
                variant='ghost'
                onClick={() => onChange('')}
              >
                {t('Remove')}
              </Button>
            )}
          </div>
        </>
      )}
    </div>
  )
}

function MigrationPreview({
  result,
  previous,
  draft,
}: {
  result: Preview
  previous: Policy
  draft: Policy
}) {
  const { t } = useTranslation()
  const currency = cnyPricingCurrency()
  const { quotaPerUnit, usdExchangeRate } = getCurrencyDisplay().config
  function priceSummary(expr?: string) {
    if (!expr) return '—'
    const { token, fixed } = salePriceParts(expr)
    if (token) {
      return `${formatPricingAmount(token[1], currency)} / ${formatPricingAmount(token[2], currency)}`
    }
    if (fixed) return formatPricingAmount(fixed[1], currency)
    return t('Billing expression')
  }
  const { totals, distribution, review, overrides } = result.preview
  return (
    <>
      <p>
        {t('Use unified line pricing')} ·{' '}
        {draft.enabled ? t('Enabled') : t('Disabled')}
      </p>
      <p>
        {t('Top-up bonus')} ·{' '}
        {draft.enabled && draft.bonus_enabled ? t('Enabled') : t('Disabled')}
      </p>
      <p>
        {t('Lifetime top-ups')} · {formatNumber(Object.keys(totals).length)}
      </p>
      <div className='grid grid-cols-3 gap-2'>
        {distribution.map((n, i) => (
          <span className='bg-muted rounded p-2' key={levelNames[i]}>
            {i ? `VIP${i}` : t('Regular')} · {formatNumber(n)}
          </span>
        ))}
      </div>
      {!!review?.length && (
        <p role='alert' className='text-destructive break-all'>
          {t('Orders requiring review')} · {review.join(', ')}
        </p>
      )}
      <details>
        <summary>{t('Users')}</summary>
        {Object.entries(totals).map(([id, v]) => (
          <p key={id}>
            #{id} · ¥
            {formatNumber(
              Math.round((v / quotaPerUnit) * usdExchangeRate * 100) / 100
            )}
          </p>
        ))}
      </details>
      <details open>
        <summary>{t('Line pricing')}</summary>
        {Object.entries(overrides).flatMap(([group, rows]) =>
          Object.entries(rows).map(([line, ratio]) => (
            <p key={JSON.stringify([group, line])}>
              {group} / {line} · {ratio}× →{' '}
              {Object.hasOwn(draft.custom, line)
                ? t('Custom pricing')
                : `${result.ratios[line] ?? 1}×`}
            </p>
          ))
        )}
        <p>
          {t('Top-up ratio')} · {result.topup_ratios}
        </p>
        <p>
          {t('Amount discount')} · {JSON.stringify(result.discounts)}
        </p>
        {[
          ...new Set([
            ...Object.keys(previous.custom ?? {}),
            ...Object.keys(draft.custom),
          ]),
        ].map((line) => {
          const oldPrices = previous.custom?.[line],
            newPrices = draft.custom[line]
          const base = `${result.ratios[line] ?? 1}×`
          return (
            <div key={line} className='mt-2 space-y-1 break-all'>
              <strong>
                {line} ·{' '}
                {previous.enabled && oldPrices ? t('Custom pricing') : base} →{' '}
                {draft.enabled && newPrices ? t('Custom pricing') : base}
              </strong>
              {Object.keys({ ...oldPrices, ...newPrices }).map((name) => (
                <p key={name}>
                  {name} ·{' '}
                  {previous.enabled && oldPrices
                    ? priceSummary(oldPrices[name])
                    : base}{' '}
                  →{' '}
                  {draft.enabled && newPrices
                    ? priceSummary(newPrices[name])
                    : base}
                </p>
              ))}
            </div>
          )
        })}
      </details>
    </>
  )
}
