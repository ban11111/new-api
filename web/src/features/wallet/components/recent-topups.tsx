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
import { useQuery } from '@tanstack/react-query'
import { ArrowRight } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { Button } from '@/components/ui/button'
import { requireServerSuccess } from '@/lib/server-error-message'
import type { DashboardUserId } from '@/stores/auth-store'

import { getUserBillingHistory } from '../api'
import { formatTimestamp, getPaymentMethodName } from '../lib/billing'
import { formatTopupAmount } from '../lib/format'
import { InvoiceActions } from './dialogs/invoice-actions'
import { TopupStatusBadge } from './topup-status-badge'

export function RecentTopups(props: {
  userId: DashboardUserId
  onViewAll: () => void
}) {
  const { t } = useTranslation()
  const { data, refetch } = useQuery({
    queryKey: ['wallet', 'recent-topups', props.userId],
    queryFn: async () =>
      requireServerSuccess(await getUserBillingHistory(1, 5)).data?.items ?? [],
    refetchOnWindowFocus: true,
    staleTime: 0,
    meta: { errorToast: false },
  })
  if (!data?.length) return null
  return (
    <section
      aria-label={t('Recent top-ups')}
      className='mt-4 rounded-xl border'
    >
      <div className='flex items-center justify-between gap-3 px-5 py-2 [@media(max-height:820px)]:py-1'>
        <h3 className='font-semibold'>{t('Recent top-ups')}</h3>
        <Button
          variant='ghost'
          size='sm'
          className='min-h-9'
          onClick={props.onViewAll}
        >
          {t('Show All')}
          <ArrowRight aria-hidden='true' />
        </Button>
      </div>
      <StaticDataTable
        className='rounded-none border-0'
        tableClassName='[&_tbody>tr]:h-[clamp(2.25rem,calc(20svh-7.5rem),3.75rem)] [&_td]:py-1 [@media(max-height:820px)]:[&_th]:h-8'
        data={data.slice(0, 5)}
        getRowKey={(row) => row.id}
        columns={[
          {
            id: 'time',
            header: t('Time'),
            className: 'pl-5',
            cellClassName: 'pl-5 text-muted-foreground tabular-nums',
            cell: (row) => formatTimestamp(row.create_time),
          },
          {
            id: 'method',
            header: t('Payment Method'),
            cell: (row) => getPaymentMethodName(row.payment_method, t),
          },
          {
            id: 'amount',
            header: t('Amount'),
            cellClassName: 'font-semibold tabular-nums',
            cell: (row) => formatTopupAmount(row),
          },
          {
            id: 'status',
            header: t('Status'),
            className: 'text-right',
            cellClassName: 'text-right',
            cell: (row) => <TopupStatusBadge status={row.status} />,
          },
          {
            id: 'invoice',
            header: t('Invoice'),
            className: 'pr-5 text-right',
            cellClassName: 'pr-5 text-right',
            cell: (row) =>
              row.status === 'success' && row.invoice ? (
                <InvoiceActions
                  order={row}
                  info={row.invoice}
                  admin={false}
                  compact
                  refresh={async () => {
                    await refetch()
                  }}
                />
              ) : null,
          },
        ]}
      />
    </section>
  )
}
