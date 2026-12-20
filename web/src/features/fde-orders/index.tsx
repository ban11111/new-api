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
import {
  ChevronLeft,
  ChevronRight,
  RefreshCw,
  SlidersHorizontal,
} from 'lucide-react'
import { useState } from 'react'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { OrderFilters, OrderDetails } from './dialogs'
import {
  initialFilters,
  useOrders,
  useOrderLabels,
  type Summary,
} from './orders'

function Receipts({ summary }: { summary: Summary }) {
  const { t, number } = useOrderLabels()
  return (
    <section className='bg-muted/40 rounded-xl border px-3 py-2 text-sm sm:grid sm:grid-cols-[1fr_2fr] sm:items-center sm:gap-3'>
      <div className='mb-2 flex flex-wrap items-center justify-between gap-1 border-b pb-2 sm:mb-0 sm:flex-col sm:items-start sm:gap-2 sm:border-r sm:border-b-0 sm:pb-0'>
        <strong>{t('All payments')} · UTC+8</strong>
        <Badge variant='secondary'>
          {t('Open orders')} · {number(summary.pending)}
        </Badge>
      </div>
      <div className='grid grid-cols-3 gap-x-2 gap-y-1 [overflow-wrap:anywhere] tabular-nums sm:gap-y-0'>
        <div />
        <strong className='text-right'>CNY</strong>
        <strong className='text-right'>SGD</strong>
        {(['today', 'month', 'total'] as const).map((key) => (
          <div className='contents' key={key}>
            <span className='text-muted-foreground'>
              {
                {
                  today: t('Today'),
                  month: t('Month to date'),
                  total: t('Total'),
                }[key]
              }
            </span>
            <span className='text-right'>{number(summary.cny[key] / 100)}</span>
            <span className='text-right'>{number(summary.sgd[key] / 100)}</span>
          </div>
        ))}
      </div>
    </section>
  )
}

export function FdeOrders() {
  const user = useAuthStore((s) => s.auth.user)
  if (!user || user.role < ROLE.ADMIN) return null
  return <OrderList key={user.id} />
}

function OrderList() {
  const { t, number, statuses, money, time } = useOrderLabels()
  const [filters, setFilters] = useState(initialFilters)
  const [page, setPage] = useState(1)
  const [editing, setEditing] = useState(false)
  const [id, setId] = useState('')
  const report = useOrders(filters, page)
  const data = report.data
  const filtered = Object.values(filters).some(Boolean)
  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>{t('FDE orders')}</SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        <Button
          aria-label={t('Refresh')}
          variant='ghost'
          size='icon'
          disabled={report.isFetching}
          onClick={() => void report.refetch()}
        >
          <RefreshCw />
        </Button>
        <Button
          aria-label={t('Filter')}
          size='icon'
          variant={filtered ? 'default' : 'outline'}
          onClick={() => setEditing(true)}
        >
          <SlidersHorizontal />
        </Button>
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        {editing && (
          <OrderFilters
            filters={filters}
            close={() => setEditing(false)}
            apply={(next) => {
              setFilters(next)
              setPage(1)
              setEditing(false)
            }}
          />
        )}
        {id && <OrderDetails id={id} close={() => setId('')} />}
        {report.isLoading && <LoadingState />}
        {report.isError && (
          <ErrorState
            title={t('Failed to load billing history')}
            onRetry={() => void report.refetch()}
          />
        )}
        {data && !report.isError && (
          <div className='mx-auto max-w-5xl space-y-2 pb-[env(safe-area-inset-bottom)]'>
            <Receipts summary={data.summary} />
            <div className='flex flex-wrap items-center gap-1 text-sm'>
              <span className='mr-auto'>
                {t('Total')} · {number(data.total)}
              </span>
              {filtered && (
                <Button
                  variant='ghost'
                  size='sm'
                  onClick={() => {
                    setFilters(initialFilters)
                    setPage(1)
                  }}
                >
                  {t('Reset')}
                </Button>
              )}
              <Button
                variant='outline'
                size='icon'
                aria-label={t('Previous page')}
                disabled={page <= 1}
                onClick={() => setPage(page - 1)}
              >
                <ChevronLeft />
              </Button>
              <span className='px-1 tabular-nums'>
                {number(page)} /{' '}
                {number(Math.max(1, Math.ceil(data.total / data.page_size)))}
              </span>
              <Button
                variant='outline'
                size='icon'
                aria-label={t('Next page')}
                disabled={page * data.page_size >= data.total}
                onClick={() => setPage(page + 1)}
              >
                <ChevronRight />
              </Button>
            </div>
            {!data.items.length ? (
              <EmptyState title={t('No results found')} />
            ) : (
              <ul className='divide-y rounded-xl border'>
                {data.items.map((order) => (
                  <li key={order.id}>
                    <Button
                      variant='ghost'
                      className='grid h-auto w-full grid-cols-[minmax(0,1fr)_auto] gap-2 px-3 py-3 text-left sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] sm:py-2'
                      onClick={() => setId(order.id)}
                    >
                      <span className='grid min-w-0 gap-1'>
                        <span className='truncate'>
                          {order.items.map((i) => i.name).join(' · ')}
                        </span>
                        <span className='text-muted-foreground truncate text-xs'>
                          #{order.id.slice(0, 10)} · {time(order.created_at)}
                        </span>
                        <span className='text-muted-foreground truncate text-xs sm:hidden'>
                          {order.contact_email}
                        </span>
                      </span>
                      <span className='text-muted-foreground hidden truncate sm:block'>
                        {order.contact_email}
                      </span>
                      <span className='grid justify-items-end gap-1 text-right tabular-nums'>
                        {money(order.amount_minor, order.currency)}
                        <Badge
                          variant={
                            order.status === 'paid' ? 'default' : 'secondary'
                          }
                        >
                          {statuses[order.status]}
                        </Badge>
                      </span>
                    </Button>
                  </li>
                ))}
              </ul>
            )}
          </div>
        )}
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
