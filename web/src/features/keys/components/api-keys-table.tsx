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
import { getRouteApi, Link } from '@tanstack/react-router'
import { flexRender, type Table as TanstackTable } from '@tanstack/react-table'
import { ChevronDown, KeyRound, Plus, Smartphone } from 'lucide-react'
import { lazy, Suspense, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  DISABLED_ROW_DESKTOP,
  DISABLED_ROW_MOBILE,
  DataTablePage,
  useDebouncedColumnFilter,
  useDataTable,
} from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { useMediaQuery } from '@/hooks'
import { useTableUrlState } from '@/hooks/use-table-url-state'
import { formatQuotaWithCurrency } from '@/lib/currency'
import { createServerError } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import { getApiKeys, searchApiKeys } from '../api'
import {
  API_KEY_CARD_MAX_WIDTH,
  API_KEY_STATUS,
  API_KEY_STATUS_OPTIONS,
  API_KEY_STATUSES,
  ERROR_MESSAGES,
} from '../constants'
import type { ApiKey } from '../types'
import { ApiKeyAddresses } from './api-key-addresses'
import type { KeyPriceScope } from './api-key-line-price'
import { ApiKeyQuotaCell } from './api-key-quota-cell'
import { ApiKeyActivityCell } from './api-key-timestamp-cell'
import {
  ApiKeyCell,
  ApiKeyClientButtons,
  ModelLimitsCell,
  IpRestrictionsCell,
} from './api-keys-cells'
import { useApiKeysColumns } from './api-keys-columns'
import { useApiKeys } from './api-keys-provider'
import { DataTableBulkActions } from './data-table-bulk-actions'
import { DataTableRowActions } from './data-table-row-actions'

const KeyPriceDrawer = lazy(() => import('./key-price-drawer'))

const route = getRouteApi('/_authenticated/keys/')
const API_KEYS_COLUMN_VISIBILITY_STORAGE_KEY = 'api-keys:column-visibility'
const API_KEYS_MOBILE_SKELETON_IDS = Array.from(
  { length: 5 },
  (_, index) => `api-key-mobile-skeleton-${index + 1}`
)

function isDisabledApiKeyRow(apiKey: ApiKey) {
  return apiKey.status !== API_KEY_STATUS.ENABLED
}

function ApiKeysMobileSkeleton() {
  return (
    <div className='min-w-0 space-y-3'>
      {API_KEYS_MOBILE_SKELETON_IDS.map((id) => (
        <div
          key={id}
          className='border-border/60 bg-card space-y-2 rounded-xl border p-3.5'
        >
          <div className='flex items-center justify-between'>
            <Skeleton className='h-4 w-32' />
            <Skeleton className='h-5 w-16 rounded-md' />
          </div>
          <div className='flex items-center justify-between gap-3'>
            <Skeleton className='h-7 w-44' />
            <Skeleton className='h-8 w-16' />
          </div>
          <Skeleton className='h-3 w-28' />
        </div>
      ))}
    </div>
  )
}

function ApiKeysMobileList({
  table,
  isLoading,
  now,
  showSelection,
}: {
  table: TanstackTable<ApiKey>
  isLoading: boolean
  now: number
  showSelection: boolean
}) {
  const { t } = useTranslation()
  const rows = table.getRowModel().rows
  const isShortLandscape = useMediaQuery(
    '(orientation: landscape) and (max-height: 500px)'
  )

  if (isLoading) return <ApiKeysMobileSkeleton />

  if (!rows.length) {
    return (
      <EmptyState
        bordered
        title={t('No matching API keys')}
        description={t('No records found. Try adjusting your filters.')}
        className='min-h-44'
      />
    )
  }

  return (
    <div className='min-w-0 space-y-3'>
      {rows.map((row) => {
        const apiKey = row.original
        const statusConfig = API_KEY_STATUSES[apiKey.status]
        const selectionCell =
          showSelection &&
          row.getAllCells().find((cell) => cell.column.id === 'select')
        const groupCell = row
          .getAllCells()
          .find((cell) => cell.column.id === 'group')
        const expiryCell = row
          .getAllCells()
          .find((cell) => cell.column.id === 'expired_time')
        const setup = (
          <div className='flex flex-wrap items-center justify-between gap-x-1'>
            <ApiKeyClientButtons apiKey={apiKey} />
            <CollapsibleTrigger
              render={
                <Button
                  variant='ghost'
                  size='sm'
                  className='group min-h-10 px-2'
                />
              }
            >
              {t('Details')}{' '}
              <ChevronDown className='group-aria-expanded:rotate-180' />
            </CollapsibleTrigger>
          </div>
        )
        const line =
          groupCell &&
          flexRender(groupCell.column.columnDef.cell, groupCell.getContext())
        return (
          <Collapsible
            key={apiKey.id}
            className={cn(
              'border-border/60 bg-card min-w-0 space-y-1 rounded-xl border px-3 py-2.5 text-xs leading-4',
              isDisabledApiKeyRow(apiKey) && DISABLED_ROW_MOBILE
            )}
          >
            <div className='flex items-start justify-between gap-3'>
              <div className='flex min-w-0 items-start gap-2'>
                {selectionCell &&
                  flexRender(
                    selectionCell.column.columnDef.cell,
                    selectionCell.getContext()
                  )}
                <div className='text-sm leading-5 font-semibold wrap-anywhere'>
                  {apiKey.name}
                </div>
              </div>
              {statusConfig && (
                <StatusBadge
                  label={t(statusConfig.label)}
                  variant={statusConfig.variant}
                  copyable={false}
                  className='shrink-0 px-0 text-xs font-normal'
                />
              )}
            </div>

            {isShortLandscape && (
              <div className='flex flex-wrap items-center gap-x-4'>
                {setup}
                {line}
              </div>
            )}
            <div className='flex min-w-0 items-center justify-between gap-2'>
              <div className='min-w-0 flex-1'>
                <ApiKeyCell apiKey={apiKey} />
              </div>
              <DataTableRowActions row={row} />
            </div>

            {!isShortLandscape && setup}
            <div className='flex flex-wrap items-center justify-between gap-x-3'>
              {!isShortLandscape && line}
              <div className='flex min-w-0 flex-wrap items-center gap-1'>
                <span className='text-muted-foreground'>{t('Expires')}</span>
                {expiryCell &&
                  flexRender(
                    expiryCell.column.columnDef.cell,
                    expiryCell.getContext()
                  )}
              </div>
            </div>
            <ApiKeyQuotaCell apiKey={apiKey} now={now} variant='card' />
            <CollapsibleContent className='space-y-2 border-t pt-2'>
              <div className='flex flex-wrap justify-between gap-1 text-sm'>
                <span className='text-muted-foreground'>
                  {t('Used amount')}
                </span>
                <span className='tabular-nums'>
                  {formatQuotaWithCurrency(apiKey.used_quota)}
                </span>
              </div>
              <div className='flex flex-wrap items-center gap-x-5 gap-y-1'>
                <ModelLimitsCell apiKey={apiKey} detailsTrigger='click' />
                <IpRestrictionsCell apiKey={apiKey} detailsTrigger='click' />
              </div>
              <ApiKeyActivityCell apiKey={apiKey} now={now} layout='columns' />
            </CollapsibleContent>
          </Collapsible>
        )
      })}
    </div>
  )
}

export function ApiKeysTable() {
  const { t } = useTranslation()
  const { refreshTrigger, setOpen } = useApiKeys()
  const [now, setNow] = useState(() => Date.now())
  // Table cells remount when the catalog loads or the activity clock ticks.
  const [priceScope, setPriceScope] = useState<KeyPriceScope>()
  const columns = useApiKeysColumns(now, setPriceScope)
  const isCardView = useMediaQuery(`(max-width: ${API_KEY_CARD_MAX_WIDTH}px)`)
  const isTablet = useMediaQuery(
    `(min-width: 641px) and (max-width: ${API_KEY_CARD_MAX_WIDTH}px)`
  )

  useEffect(() => {
    const intervalId = window.setInterval(() => {
      setNow(Date.now())
    }, 30_000)

    return () => window.clearInterval(intervalId)
  }, [])

  const {
    globalFilter,
    onGlobalFilterChange,
    columnFilters,
    onColumnFiltersChange,
    pagination,
    onPaginationChange,
    ensurePageInRange,
  } = useTableUrlState({
    search: route.useSearch(),
    navigate: route.useNavigate(),
    pagination: { defaultPage: 1, defaultPageSize: 20 },
    globalFilter: { enabled: true, key: 'filter' },
    columnFilters: [
      { columnId: 'status', searchKey: 'status', type: 'array' },
      { columnId: '_tokenSearch', searchKey: 'token', type: 'string' },
    ],
  })

  const {
    value: tokenFilter,
    inputValue: tokenFilterInput,
    setInputValue: setTokenFilterInput,
  } = useDebouncedColumnFilter({
    columnFilters,
    columnId: '_tokenSearch',
    onColumnFiltersChange,
  })
  const shouldSearch = Boolean(globalFilter?.trim() || tokenFilter.trim())

  // Fetch data with React Query
  // eslint-disable-next-line @tanstack/query/exhaustive-deps
  const { data, isLoading, isFetching, isPlaceholderData, error, refetch } =
    useQuery({
      queryKey: [
        'keys',
        pagination.pageIndex + 1,
        pagination.pageSize,
        globalFilter,
        tokenFilter,
        refreshTrigger,
      ],
      queryFn: async () => {
        const result = shouldSearch
          ? await searchApiKeys({
              keyword: globalFilter,
              containsName: true,
              token: tokenFilter,
              p: pagination.pageIndex + 1,
              size: pagination.pageSize,
            })
          : await getApiKeys({
              p: pagination.pageIndex + 1,
              size: pagination.pageSize,
            })

        if (!result.success) {
          throw createServerError(
            result,
            t(
              shouldSearch
                ? ERROR_MESSAGES.SEARCH_FAILED
                : ERROR_MESSAGES.LOAD_FAILED
            )
          )
        }

        return {
          items: result.data?.items || [],
          total: result.data?.total || 0,
        }
      },
      placeholderData: (previousData) => previousData,
    })

  const apiKeys = data?.items || []

  const { table } = useDataTable({
    data: apiKeys,
    columns,
    enableRowSelection: true,
    columnFilters,
    columnVisibilityStorageKey: API_KEYS_COLUMN_VISIBILITY_STORAGE_KEY,
    globalFilter,
    pagination,
    globalFilterFn: () => true,
    onPaginationChange,
    onGlobalFilterChange,
    onColumnFiltersChange,
    manualPagination: true,
    totalCount: data?.total || 0,
    ensurePageInRange,
  })

  const columnVisibility = table.getState().columnVisibility
  const selectionHeader =
    isTablet &&
    table.getLeafHeaders().find((header) => header.column.id === 'select')
  useEffect(() => {
    // Restore the dates hidden by the previous default when adopting the combined time column.
    if (
      columnVisibility.activity_time === undefined &&
      columnVisibility.created_time === false &&
      columnVisibility.accessed_time === false &&
      columnVisibility.expired_time === false
    ) {
      table.setColumnVisibility((previous) => ({
        ...previous,
        activity_time: true,
        expired_time: true,
      }))
    }
  }, [columnVisibility, table])

  const isFirstKey =
    data?.total === 0 &&
    !isPlaceholderData &&
    !error &&
    !shouldSearch &&
    !columnFilters.length
  let content = (
    <DataTablePage
      table={table}
      columns={columns}
      isLoading={isLoading}
      isFetching={isFetching}
      emptyTitle={t('No matching API keys')}
      emptyDescription={t('No records found. Try adjusting your filters.')}
      skeletonKeyPrefix='api-keys-skeleton'
      applyHeaderSize
      toolbarProps={{
        hideViewOptions: isTablet,
        preActions: selectionHeader && apiKeys.length > 0 && (
          <label className='flex items-center gap-2 text-sm'>
            {flexRender(
              selectionHeader.column.columnDef.header,
              selectionHeader.getContext()
            )}
            <span aria-hidden='true'>{t('Select all')}</span>
          </label>
        ),
        searchPlaceholder: t('Filter by name...'),
        searchDebounceMs: 500,
        additionalSearch: (
          <Input
            placeholder={t('Filter by API key...')}
            aria-label={t('Filter by API key...')}
            value={tokenFilterInput}
            onChange={(e) => setTokenFilterInput(e.target.value)}
            className='w-full sm:w-50 lg:w-60'
          />
        ),
        filters: [
          {
            columnId: 'status',
            title: t('Status'),
            options: API_KEY_STATUS_OPTIONS,
            singleSelect: true,
          },
        ],
      }}
      mobile={
        <div className='space-y-2'>
          <ApiKeyAddresses />
          <ApiKeysMobileList
            table={table}
            isLoading={isLoading}
            now={now}
            showSelection={isTablet}
          />
        </div>
      }
      mobileMaxWidth={API_KEY_CARD_MAX_WIDTH}
      showMobileBulkActions={isTablet}
      getRowClassName={(row) =>
        isDisabledApiKeyRow(row.original) ? DISABLED_ROW_DESKTOP : undefined
      }
      bulkActions={<DataTableBulkActions table={table} />}
    />
  )

  const keyActions = (
    <div className='flex max-w-full flex-wrap items-center justify-center gap-2'>
      <Button
        variant='outline'
        className='border-primary/35 bg-primary/5 text-primary hover:bg-primary/10 hover:text-primary min-h-10'
        render={<Link to='/keys' search={{ mobile: true }} />}
      >
        <Smartphone aria-hidden />
        {t('Use AI on your phone')}
      </Button>
      <Button className='min-h-10' onClick={() => setOpen('create')}>
        <Plus aria-hidden />
        {t('Create API Key')}
      </Button>
    </div>
  )

  if (isFirstKey) {
    content = (
      <EmptyState
        bordered
        icon={KeyRound}
        title={t('Create your first API key')}
        description={t(
          'Use your key to connect a client or make your first API request.'
        )}
        className='bg-card min-h-48 [@media(max-height:32rem)]:min-h-0 [@media(max-height:32rem)]:flex-row [@media(max-height:32rem)]:p-2 [@media(max-height:32rem)]:**:data-[slot=empty-icon]:hidden'
      />
    )
  } else if (error && !data) {
    content = (
      <ErrorState description={error.message} onRetry={() => void refetch()} />
    )
  }

  return (
    <SectionPageLayout
      stackActionsOnMobile
      fixedContent={!isFirstKey && !error}
    >
      <SectionPageLayout.Title>{t('API Keys')}</SectionPageLayout.Title>
      <SectionPageLayout.Actions>{keyActions}</SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        <div className='flex h-full min-h-0 flex-col gap-2'>
          {(!isCardView || isFirstKey || (error && !data)) && (
            <div className='max-h-[45dvh] shrink-0 overflow-y-auto md:max-h-[30dvh]'>
              <ApiKeyAddresses />
            </div>
          )}
          <div className='min-h-0 flex-1'>{content}</div>
        </div>
        {priceScope && (
          <Suspense fallback={null}>
            <KeyPriceDrawer
              {...priceScope}
              onOpenChange={(open) => {
                if (!open) setPriceScope(undefined)
              }}
            />
          </Suspense>
        )}
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
