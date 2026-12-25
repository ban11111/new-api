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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Search, ChevronLeft, ChevronRight } from 'lucide-react'
import { useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { CompactDateTimeRangePicker } from '@/features/usage-logs/components/compact-date-time-range-picker'
import { useMediaQuery } from '@/hooks/use-media-query'
import { formatNumber } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getUserBillingHistory } from '../../api'
import { useBillingHistory } from '../../hooks/use-billing-history'
import {
  getPaymentMethodName,
  formatTimestamp,
  STATUS_CONFIG,
} from '../../lib/billing'
import {
  formatWalletQuota,
  formatCurrency,
  formatTopupAmount,
  formatTopupPayment,
} from '../../lib/format'
import type { TopupStatus } from '../../types'
import { TopupStatusBadge } from '../topup-status-badge'
import { InvoiceActions } from './invoice-actions'

interface BillingHistoryDialogProps {
  returnedOrder?: string
  onViewAll?: () => void
  open: boolean
  onOpenChange: (open: boolean) => void
}

export function BillingHistoryDialog({
  open,
  returnedOrder,
  onViewAll,
  onOpenChange,
}: BillingHistoryDialogProps) {
  const { t } = useTranslation()
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title={t('Top-up history & invoices')}
      contentClassName='flex max-h-(--dialog-available-height) flex-col max-sm:w-screen max-sm:max-w-none max-sm:rounded-none max-sm:p-4 sm:max-w-4xl'
      contentHeight='auto'
      bodyClassName='space-y-3'
    >
      {open && returnedOrder && onViewAll ? (
        <CheckoutResult tradeNo={returnedOrder} onViewAll={onViewAll} />
      ) : (
        <BillingHistory scope='personal' />
      )}
    </Dialog>
  )
}

function CheckoutResult({
  tradeNo,
  onViewAll,
}: {
  tradeNo: string
  onViewAll: () => void
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const {
    data: order,
    isPending,
    isError,
    refetch,
    isFetching,
  } = useQuery({
    queryKey: ['wallet', 'checkout-result', tradeNo],
    queryFn: async () => {
      const page = requireServerSuccess(
        await getUserBillingHistory(1, 1, tradeNo, true)
      ).data
      const item = page?.items[0]
      return item?.trade_no === tradeNo ? item : null
    },
    gcTime: 0,
    retry: false,
    refetchInterval: (query) =>
      query.state.data?.status === 'pending' && query.state.dataUpdateCount < 8
        ? 3000
        : false,
  })
  useEffect(() => {
    if (order?.status === 'success') {
      void client.invalidateQueries({ queryKey: ['wallet', 'recent-topups'] })
    }
  }, [client, order?.status])
  return (
    <>
      {isPending && <Skeleton className='h-24' />}
      {isError && (
        <ErrorState
          title={t('Failed to load billing history')}
          onRetry={() => void refetch()}
        />
      )}
      {!isPending && !isError && !order && (
        <EmptyState title={t('No billing records found')} />
      )}
      {order && (
        <div className='space-y-2 rounded-lg border p-3'>
          <div
            className='flex flex-wrap items-center justify-between gap-2'
            role='status'
          >
            {order.status === 'success' ? (
              <span className='font-semibold text-emerald-700 dark:text-emerald-400'>
                {t('Payment received')}
              </span>
            ) : (
              <TopupStatusBadge status={order.status} />
            )}
            <span className='font-semibold'>{formatTopupPayment(order)}</span>
          </div>
          <div className='text-muted-foreground text-xs wrap-anywhere'>
            {order.trade_no}
          </div>
          {order.status === 'pending' && (
            <Button
              size='sm'
              variant='outline'
              disabled={isFetching}
              onClick={() => void refetch()}
            >
              {t('Refresh')}
            </Button>
          )}
          {order.status === 'success' && order.invoice && (
            <InvoiceActions
              order={order}
              info={order.invoice}
              admin={false}
              refresh={async () => {
                await refetch()
              }}
            />
          )}
        </div>
      )}
      <Button size='sm' variant='ghost' onClick={onViewAll}>
        {t('Show All')}
      </Button>
    </>
  )
}

export function BillingHistory(props: { scope: 'personal' | 'all' }) {
  const { t } = useTranslation()
  const {
    records,
    pendingReviews,
    filters,
    handleFiltersChange,
    successfulAmount,
    total,
    page,
    pageSize,
    keyword,
    loading,
    failed,
    refresh,
    completing,
    isAdminView,
    handlePageChange,
    handlePageSizeChange,
    handleSearch,
    handleCompleteOrder,
  } = useBillingHistory({ scope: props.scope })

  const [confirmTradeNo, setConfirmTradeNo] = useState<string | null>(null)

  const searchId = useId()
  const narrow = useMediaQuery('(max-width: 39.99rem)')
  const searchLabel = isAdminView
    ? t('Order number, username or user ID')
    : t('Search by order number...')
  const totalPages = Math.ceil(total / pageSize)

  const handleConfirmComplete = async () => {
    if (confirmTradeNo) {
      const success = await handleCompleteOrder(confirmTradeNo)
      if (success) {
        setConfirmTradeNo(null)
      }
    }
  }

  return (
    <>
      <div
        className={
          isAdminView
            ? 'flex h-full min-h-0 flex-col gap-3 pb-[env(safe-area-inset-bottom)] [@media(max-height:500px)]:gap-1'
            : 'min-h-0 space-y-3'
        }
      >
        {/* Search and Filter Bar */}
        {isAdminView && narrow && (
          <Label className='-mb-1 leading-snug' htmlFor={searchId}>
            {searchLabel}
          </Label>
        )}
        <div className='flex items-center gap-2'>
          <div className='relative min-w-0 flex-1'>
            <Search className='text-muted-foreground absolute top-1/2 left-3 h-4 w-4 -translate-y-1/2' />
            <Input
              id={searchId}
              aria-label={searchLabel}
              placeholder={isAdminView && narrow ? t('Search') : searchLabel}
              value={keyword}
              onChange={(e) => handleSearch(e.target.value)}
              className='h-9 pl-10'
            />
          </div>
          <Select
            items={[
              { value: '10', label: t('10 / page') },
              { value: '20', label: t('20 / page') },
              { value: '50', label: t('50 / page') },
              { value: '100', label: t('100 / page') },
            ]}
            value={pageSize.toString()}
            onValueChange={(value) =>
              value !== null && handlePageSizeChange(Number.parseInt(value))
            }
          >
            <SelectTrigger className='h-9 w-auto max-w-[46%] sm:w-32'>
              <SelectValue />
            </SelectTrigger>
            <SelectContent alignItemWithTrigger={false}>
              <SelectGroup>
                <SelectItem value='10'>{t('10 / page')}</SelectItem>
                <SelectItem value='20'>{t('20 / page')}</SelectItem>
                <SelectItem value='50'>{t('50 / page')}</SelectItem>
                <SelectItem value='100'>{t('100 / page')}</SelectItem>
              </SelectGroup>
            </SelectContent>
          </Select>
        </div>

        {!isAdminView && (
          <NativeSelect
            aria-label={t('Time range')}
            value={filters.allTime ? 'all' : 'recent'}
            onChange={(e) =>
              handleFiltersChange({ allTime: e.target.value === 'all' })
            }
          >
            <NativeSelectOption value='recent'>
              {t('Last 30 days')}
            </NativeSelectOption>
            <NativeSelectOption value='all'>{t('All time')}</NativeSelectOption>
          </NativeSelect>
        )}
        {isAdminView && (
          <div className='flex flex-wrap items-center gap-2'>
            <Button
              size='sm'
              className='min-h-9'
              variant={filters.review ? 'default' : 'outline'}
              aria-pressed={!!filters.review}
              onClick={() =>
                handleFiltersChange({ ...filters, review: !filters.review })
              }
            >
              {t('Invoice reviews')} · {formatNumber(pendingReviews)}
            </Button>
            <CompactDateTimeRangePicker
              className='h-9 min-w-36 flex-1 sm:max-w-sm'
              compactDates
              placeholder={t('Created At')}
              start={filters.start}
              end={filters.end}
              clearable
              onChange={(range) =>
                handleFiltersChange({
                  status: filters.status,
                  review: filters.review,
                  ...range,
                })
              }
            />
            <NativeSelect
              className='w-[46%] sm:w-44 [&>select]:h-9'
              aria-label={t('Status')}
              value={filters.status ?? ''}
              onChange={(event) =>
                handleFiltersChange({
                  ...filters,
                  status: (event.target.value || undefined) as
                    | TopupStatus
                    | undefined,
                })
              }
            >
              <NativeSelectOption value=''>
                {t('All Status')}
              </NativeSelectOption>
              {Object.entries(STATUS_CONFIG).map(([status, config]) => (
                <NativeSelectOption key={status} value={status}>
                  {status.startsWith('sandbox_') ? `${t('Sandbox')} · ` : ''}
                  {t(config.label)}
                </NativeSelectOption>
              ))}
            </NativeSelect>
            <div
              className='flex w-full flex-wrap items-baseline justify-between gap-x-2 text-sm sm:ml-auto sm:w-auto'
              role='status'
            >
              <span className='text-muted-foreground'>
                {t('Successful top-ups total')}
              </span>
              <strong className='text-base tabular-nums'>
                {successfulAmount == null
                  ? '—'
                  : formatCurrency(successfulAmount)}
              </strong>
            </div>
          </div>
        )}

        {/* Records List */}
        <div
          className={
            isAdminView
              ? 'min-h-0 overflow-y-auto pr-1'
              : 'max-h-[min(54vh,520px)] overflow-y-auto pr-1'
          }
        >
          {loading && (
            <div className='space-y-3'>
              {['first', 'second', 'third', 'fourth', 'fifth'].map(
                (placeholder) => (
                  <div
                    key={placeholder}
                    className='min-w-0 rounded-lg border p-3 wrap-anywhere sm:p-4'
                  >
                    <div className='flex items-start justify-between'>
                      <div className='flex-1 space-y-2'>
                        <Skeleton className='h-4 w-full max-w-48' />
                        <Skeleton className='h-3 w-32' />
                      </div>
                      <Skeleton className='h-5 w-16' />
                    </div>
                    <div className='mt-3 grid grid-cols-2 gap-3 sm:grid-cols-3 sm:gap-4'>
                      <Skeleton className='h-3 w-full' />
                      <Skeleton className='h-3 w-full' />
                      <Skeleton className='h-3 w-full' />
                    </div>
                  </div>
                )
              )}
            </div>
          )}
          {failed && (
            <ErrorState
              title={t('Failed to load billing history')}
              onRetry={refresh}
              className='min-h-40'
            />
          )}
          {!failed && !loading && records.length === 0 && (
            <EmptyState
              className='min-h-40'
              title={t('No billing records found')}
              description={keyword ? t('Try adjusting your search') : undefined}
            />
          )}
          {!loading && records.length > 0 && (
            <div className='@container space-y-2'>
              {records.map((record) => {
                const netBonus = (record.partner_bonus_fen ?? 0) / 100
                return (
                  <div
                    key={record.id}
                    className={
                      isAdminView
                        ? 'min-w-0 rounded-lg border p-3 wrap-anywhere @lg:grid @lg:grid-cols-[minmax(0,1fr)_auto] @lg:items-center @lg:gap-x-3 @3xl:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)_7rem] @3xl:gap-4 [@media(max-height:500px)]:p-2'
                        : 'min-w-0 rounded-lg border p-3 wrap-anywhere sm:p-4'
                    }
                  >
                    {/* Header Row */}
                    <div className='flex items-start justify-between gap-2'>
                      <div className='min-w-0 flex-1 space-y-1'>
                        <div className='flex min-w-0 items-center gap-2'>
                          <code
                            title={record.trade_no}
                            className='text-foreground truncate font-mono text-sm'
                          >
                            {record.trade_no}
                          </code>
                          <CopyButton
                            value={record.trade_no}
                            className='size-8'
                          />
                        </div>
                        <div className='text-muted-foreground flex flex-wrap items-center gap-2 text-xs'>
                          {formatTimestamp(record.create_time)}
                          {isAdminView && record.username && (
                            <bdi className='text-foreground max-w-full font-medium wrap-anywhere'>
                              {record.username}
                            </bdi>
                          )}
                          {isAdminView && record.user_id != null && (
                            <StatusBadge
                              label={`${t('User ID')} ${record.user_id}`}
                              variant='neutral'
                              size='sm'
                              copyText={String(record.user_id)}
                            />
                          )}
                        </div>
                      </div>
                      <TopupStatusBadge status={record.status} />
                    </div>

                    {/* Details Grid */}
                    <div
                      className={
                        isAdminView
                          ? 'mt-2 grid grid-cols-3 gap-2 @lg:col-start-1 @3xl:col-start-2 @3xl:mt-0'
                          : 'mt-3 grid grid-cols-2 gap-3 sm:mt-4 sm:grid-cols-3 sm:gap-4'
                      }
                    >
                      <div className='space-y-1'>
                        <Label className='text-muted-foreground text-xs'>
                          {t('Payment Method')}
                        </Label>
                        <div className='text-sm font-medium'>
                          {getPaymentMethodName(record.payment_method, t)}
                        </div>
                      </div>
                      <div className='space-y-1'>
                        <Label className='text-muted-foreground text-xs'>
                          {t('Amount')}
                        </Label>
                        <div className='text-sm font-semibold'>
                          {!record.fixed_amounts &&
                          record.status === 'success' &&
                          record.principal_quota ? (
                            <>
                              <span>
                                {formatWalletQuota(record.principal_quota)} +{' '}
                                {formatWalletQuota(record.bonus_quota ?? 0)} ={' '}
                                {formatWalletQuota(
                                  record.principal_quota +
                                    (record.bonus_quota ?? 0)
                                )}
                              </span>{' '}
                              ·{' '}
                              {record.vip_level
                                ? `VIP${record.vip_level}`
                                : t('Regular')}
                            </>
                          ) : (
                            formatTopupAmount(record)
                          )}
                          {record.fixed_amounts && netBonus > 0 && (
                            <span className='block text-sm'>
                              {t('Bonus credits {{amount}}', {
                                amount: formatCurrency(netBonus),
                              })}
                            </span>
                          )}
                        </div>
                      </div>
                      <div className='space-y-1'>
                        <Label className='text-muted-foreground text-xs'>
                          {t('Payment')}
                        </Label>
                        <div className='text-sm font-semibold'>
                          {formatTopupPayment(record)}
                        </div>
                      </div>
                    </div>

                    {record.invoice &&
                      (!isAdminView ||
                        record.invoice.state === 'pending' ||
                        record.invoice.payment) && (
                        <InvoiceActions
                          admin={isAdminView}
                          info={record.invoice}
                          order={record}
                          refresh={refresh}
                        />
                      )}
                    {/* Admin Actions */}
                    {isAdminView &&
                      record.status === 'pending' &&
                      !record.trade_no.startsWith('fde_') && (
                        <div className='mt-2 flex max-w-full justify-end @lg:col-start-2 @lg:row-span-2 @lg:row-start-1 @lg:mt-0 @3xl:col-start-3 @3xl:row-span-1'>
                          <Button
                            size='sm'
                            className='h-auto min-h-9 whitespace-normal'
                            variant='outline'
                            onClick={() => setConfirmTradeNo(record.trade_no)}
                            disabled={completing}
                          >
                            {t('Complete Order')}
                          </Button>
                        </div>
                      )}
                  </div>
                )
              })}
            </div>
          )}
        </div>

        {/* Pagination */}
        {!loading && records.length > 0 && (
          <div className='flex shrink-0 flex-wrap items-center justify-between gap-2 border-t pt-2 [@media(max-height:500px)]:pt-1'>
            <div className='text-muted-foreground text-xs max-sm:sr-only sm:text-sm'>
              {t('Showing')} {(page - 1) * pageSize + 1}-
              {Math.min(page * pageSize, total)} {t('of')} {total}
            </div>
            <div className='flex items-center gap-2'>
              <Button
                variant='outline'
                size='sm'
                aria-label={t('Previous page')}
                onClick={() => handlePageChange(page - 1)}
                disabled={page <= 1}
                className='size-9 p-0'
              >
                <ChevronLeft className='h-4 w-4' />
              </Button>
              <div className='text-muted-foreground flex items-center gap-1 text-sm'>
                <span className='font-medium'>{page}</span>
                <span>/</span>
                <span>{totalPages}</span>
              </div>
              <Button
                variant='outline'
                size='sm'
                aria-label={t('Next page')}
                onClick={() => handlePageChange(page + 1)}
                disabled={page >= totalPages}
                className='size-9 p-0'
              >
                <ChevronRight className='h-4 w-4' />
              </Button>
            </div>
          </div>
        )}
      </div>
      <ConfirmDialog
        open={!!confirmTradeNo}
        onOpenChange={(open) => !open && !completing && setConfirmTradeNo(null)}
        title={t('Complete Order')}
        desc={
          <>
            <code className='block wrap-anywhere'>{confirmTradeNo}</code>
            {t(
              'Are you sure you want to manually complete this order? The user will be credited with the corresponding quota.'
            )}
          </>
        }
        isLoading={completing}
        confirmText={completing ? t('Processing...') : t('Confirm')}
        handleConfirm={handleConfirmComplete}
      />
    </>
  )
}
