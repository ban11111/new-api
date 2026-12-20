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

import { CopyButton } from '@/components/copy-button'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { formatTimestamp, formatNumber } from '@/lib/format'

import { useAffiliate } from '../hooks/use-affiliate'
import { formatCurrency, formatWalletQuota } from '../lib/format'
import type { UserWalletData } from '../types'

export function AffiliateRewardsCard(props: {
  user: UserWalletData | null
  loading: boolean
  onRetry: () => void
}) {
  const { t } = useTranslation()
  const { summary, affiliateLink, page, setPage, loading, refetch } =
    useAffiliate(props.user?.id)
  if (!affiliateLink) {
    if (loading || props.loading) return <Skeleton className='h-36 w-full' />
    return (
      <Button
        variant='outline'
        onClick={() => (props.user ? void refetch() : props.onRetry())}
      >
        {t('Retry')}
      </Button>
    )
  }
  const user = props.user
  return (
    <div className='space-y-4 text-sm'>
      {summary?.partner ? (
        <>
          <p>
            {t(
              'Earn {{rate}}% cash on every top-up except ¥30, with no time limit. Settled offline.',
              { rate: (summary.partner_bps ?? 500) / 100 }
            )}
          </p>
          <p>
            {t(
              'Each new referral gets ¥10 in credits on their first successful top-up of ¥100 or more. A ¥30 trial keeps them eligible.'
            )}
          </p>
          <div className='flex flex-wrap justify-between gap-2'>
            <span>
              {t('Awaiting settlement')} ·{' '}
              {formatCurrency((summary.cash_fen ?? 0) / 100)}
            </span>
            <span>
              {t('Settled')} ·{' '}
              {formatCurrency((summary.settled_fen ?? 0) / 100)}
            </span>
          </div>
        </>
      ) : (
        summary?.enabled && (
          <p>
            {summary.partner_bps
              ? t(
                  'For 90 days after signup, earn ¥10 in credits per ¥100–500 top-up or ¥100 per ¥1,000+ top-up. Credited after 24 hours.'
                )
              : t(
                  'Earn 5% once a friend pays ¥50 in total within 30 days of signup. Up to ¥20 per friend, credited automatically after 24 hours.'
                )}
          </p>
        )
      )}
      <div className='flex gap-2'>
        <Input
          aria-label={t('Referral link:')}
          value={affiliateLink}
          readOnly
          className='min-w-0 flex-1'
        />
        <CopyButton
          value={affiliateLink}
          variant='outline'
          tooltip={t('Copy referral link')}
          aria-label={t('Copy referral link')}
        />
      </div>
      <div className='bg-muted/40 grid grid-cols-2 gap-3 rounded-lg p-3'>
        {[
          [t('Invites'), formatNumber(summary?.total || user?.aff_count || 0)],
          [t('Qualified referrals'), formatNumber(summary?.qualified ?? 0)],
          [t('Pending'), formatWalletQuota(summary?.pending ?? 0)],
          [
            t('Total Earned'),
            formatWalletQuota(
              summary?.total ? summary.credited : (user?.aff_history_quota ?? 0)
            ),
          ],
        ].map(([label, value]) => (
          <div key={label} className='min-w-0 wrap-anywhere'>
            <p className='text-muted-foreground'>{label}</p>
            <strong>{value}</strong>
          </div>
        ))}
      </div>
      {!!summary?.next_due && (
        <p>
          {t('Next credit')}
          {' · '}
          {formatTimestamp(summary.next_due)}
        </p>
      )}
      {!!summary?.items?.length && (
        <details open={page > 1 || undefined}>
          <summary className='cursor-pointer font-medium'>
            {t('Details')}
          </summary>
          {summary.items.map((row) =>
            row.campaign === 'partner' ? (
              <div key={row.id} className='border-b py-2 wrap-anywhere'>
                <strong>#{formatNumber(row.id)}</strong> · {t('Total Earned')}{' '}
                {formatCurrency((row.cash_fen ?? 0) / 100)}
              </div>
            ) : (
              <div key={row.id} className='border-b py-2 wrap-anywhere'>
                <strong>#{formatNumber(row.id)}</strong> · {t('Pending')}{' '}
                {formatWalletQuota(row.pending)} · {t('Total Earned')}{' '}
                {formatWalletQuota(row.credited)}
                <p className='text-muted-foreground'>
                  {row.next_due
                    ? t('Next credit')
                    : t('Referral period ends')}{' '}
                  · {formatTimestamp(row.next_due || row.ends)}
                </p>
              </div>
            )
          )}
          {summary.total > 10 && (
            <div className='mt-2 flex items-center justify-between'>
              <Button
                variant='outline'
                disabled={page <= 1 || loading}
                onClick={() => setPage(page - 1)}
              >
                {t('Previous')}
              </Button>
              {formatNumber(page)}
              <Button
                variant='outline'
                disabled={page * 10 >= summary.total || loading}
                onClick={() => setPage(page + 1)}
              >
                {t('Next')}
              </Button>
            </div>
          )}
        </details>
      )}
    </div>
  )
}
