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
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { formatNumber } from '@/lib/format'

import { formatWalletQuota } from '../lib/format'
import type { TopupInfo, VIPQuote } from '../types'

export function Membership(props: {
  quote?: VIPQuote
  membership: TopupInfo['membership']
  amount?: number
  quota?: number
  summary?: boolean
}) {
  const { t } = useTranslation()
  const membership = props.membership
  if (!membership?.levels.length) return null
  const { levels, principal, quota_per_unit: unit } = membership
  const thresholds = membership.minimum_quota ?? levels.map((l) => l.threshold)
  const current =
    thresholds.filter((minimum) => minimum <= principal).length - 1
  const next = levels[current + 1]
  const amount = props.amount ?? 0
  const base =
    props.quote?.principal ??
    props.quota ??
    (membership.token_mode
      ? Math.floor(amount / unit) * unit
      : Math.round(Math.floor(amount) * unit))
  if (!Number.isSafeInteger(base) || base < 0 || current < 0) return null
  const level =
    props.quote?.level ??
    thresholds.filter((minimum) => minimum <= principal + base).length - 1
  const bonus =
    props.quote?.bonus ??
    Number((BigInt(base) * BigInt(levels[level].bonus_bps) + 5000n) / 10000n)
  return (
    <section className='bg-muted/25 space-y-2 rounded-lg border p-3 text-sm tabular-nums'>
      {!props.summary && (
        <>
          <div className='flex flex-wrap items-center justify-between gap-1'>
            <strong>
              {current ? `VIP${current}` : t('Regular')} · +
              {formatNumber(levels[current].bonus_bps / 100)}%
            </strong>
            <Dialog
              title={t('Membership levels')}
              trigger={
                <Button type='button' variant='link' size='sm'>
                  {t('Membership levels')}
                </Button>
              }
              contentClassName='max-h-[85dvh] max-sm:w-[calc(100vw-1.5rem)]'
            >
              <div className='grid grid-cols-[auto_1fr_1fr] gap-3 text-sm'>
                <span>VIP</span>
                <span>{t('Lifetime top-ups')}</span>
                <span>{t('Top-up bonus')}</span>
                {levels.map((l, i) => (
                  <div key={l.threshold} className='contents'>
                    <strong>{i ? `VIP${i}` : t('Regular')}</strong>
                    <span>{formatWalletQuota(l.threshold)}</span>
                    <span>{formatNumber(l.bonus_bps / 100)}%</span>
                  </div>
                ))}
              </div>
            </Dialog>
          </div>
          <p className='text-muted-foreground'>
            {t('Lifetime top-ups')} {formatWalletQuota(principal)}
            {next && (
              <>
                {' '}
                · {formatWalletQuota(next.threshold - principal)} → VIP
                {current + 1}
              </>
            )}
          </p>
        </>
      )}
      {base > 0 && (
        <div
          aria-live='polite'
          className='flex flex-wrap items-center gap-x-2 gap-y-1'
        >
          <span>{formatWalletQuota(base)}</span>
          <span className='text-emerald-700 dark:text-emerald-400'>
            + {formatWalletQuota(bonus)} {t('Top-up bonus')}
          </span>
          <strong>
            = {formatWalletQuota(props.quote?.total ?? base + bonus)}
          </strong>
          {level > current && <strong>→ VIP{level}</strong>}
        </div>
      )}
    </section>
  )
}
