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
import { getRouteApi } from '@tanstack/react-router'
import type {
  ColumnFiltersState,
  OnChangeFn,
  SortingState,
  Row,
  ColumnDef,
} from '@tanstack/react-table'
import { Eye, EyeOff, RefreshCw, Layers } from 'lucide-react'
import { useState, useMemo, useEffect } from 'react'
import { createPortal } from 'react-dom'
import { useTranslation } from 'react-i18next'

import {
  DISABLED_ROW_DESKTOP,
  DISABLED_ROW_MOBILE,
  DataTablePage,
  DataTableRow,
  useDebouncedColumnFilter,
  useDataTable,
  useDataTableViewMode,
} from '@/components/data-table'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { TableRow, TableCell } from '@/components/ui/table'
import { Toggle } from '@/components/ui/toggle'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { useMediaQuery } from '@/hooks'
import { useTableUrlState } from '@/hooks/use-table-url-state'
import { ROLE } from '@/lib/roles'
import { requireServerSuccess } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import {
  getChannels,
  searchChannels,
  adminGroupOptions,
  getGroups,
} from '../api'
import {
  DEFAULT_PAGE_SIZE,
  CHANNEL_STATUS,
  CHANNEL_STATUS_OPTIONS,
} from '../constants'
import { useChannelPriorityDrag } from '../hooks/use-channel-priority-drag'
import { useChannelPriorityOrder } from '../hooks/use-channel-priority-order'
import {
  channelsQueryKeys,
  aggregateChannelsByTag,
  groupChannelsByPlatform,
  isPlatformRow,
  getChannelTableRowId,
  isTagAggregateRow,
  getChannelTypeLabel,
} from '../lib'
import type { Channel, ChannelSortBy } from '../types'
import { ChannelCard } from './channel-card'
import { ChannelPlatformHeader } from './channel-platform-header'
import { ChannelPriorityContext } from './channel-priority-context'
import {
  ChannelPriorityHandle,
  ChannelPriorityModeToggle,
  ChannelPriorityStatus,
} from './channel-priority-controls'
import { ChannelPriorityDropHint } from './channel-priority-drop-hint'
import { ChannelTypeLogo } from './channel-type-badge'
import { useChannelsColumns } from './channels-columns'
import { useChannels } from './channels-provider'
import { DataTableBulkActions } from './data-table-bulk-actions'

const route = getRouteApi('/_authenticated/channels/')
const CHANNELS_COLUMN_VISIBILITY_STORAGE_KEY = 'channels:column-visibility'
const CHANNELS_COLUMN_SIZING_STORAGE_KEY = 'channels:column-sizing'
const CHANNELS_VIEW_MODE_STORAGE_KEY = 'channels:view-mode'
const CHANNELS_STATUS_FILTER_STORAGE_KEY = 'channel-status-filter'

const CHANNEL_SORTABLE_COLUMNS = new Set<ChannelSortBy>([
  'id',
  'name',
  'priority',
  'balance',
  'response_time',
  'test_time',
])

function isDisabledChannelRow(channel: Channel) {
  return (
    !isTagAggregateRow(channel) && channel.status !== CHANNEL_STATUS.ENABLED
  )
}

export function ChannelsTable() {
  const { t } = useTranslation()
  const {
    grouping,
    setGrouping,
    sorting,
    setSorting,
    batchMode,
    sensitiveVisible,
    setSensitiveVisible,
    refreshInventory,
    priorityActionContainer,
  } = useChannels()
  const isMobile = useMediaQuery('(max-width: 640px)')

  const enableTagMode = grouping === 'tag'
  const platformMode = grouping === 'platform'
  const idSort = sorting[0]?.id === 'id'

  // URL state management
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
    pagination: {
      defaultPage: 1,
      defaultPageSize: isMobile ? 10 : DEFAULT_PAGE_SIZE,
    },
    globalFilter: { enabled: true, key: 'filter' },
    columnFilters: [
      {
        columnId: 'status',
        searchKey: 'status',
        type: 'array',
        deserialize: (value) => {
          if (value !== undefined) return value
          const stored = localStorage.getItem(
            CHANNELS_STATUS_FILTER_STORAGE_KEY
          )
          return stored === 'enabled' || stored === 'disabled' ? [stored] : []
        },
      },
      { columnId: 'type', searchKey: 'type', type: 'array' },
      { columnId: 'group', searchKey: 'group', type: 'array' },
      { columnId: 'model', searchKey: 'model', type: 'string' },
    ],
  })

  const handleColumnFiltersChange: OnChangeFn<ColumnFiltersState> = (
    updater
  ) => {
    onColumnFiltersChange((previous) => {
      const next = typeof updater === 'function' ? updater(previous) : updater
      const status = next.find((f) => f.id === 'status')?.value as
        | string[]
        | undefined
      localStorage.setItem(
        CHANNELS_STATUS_FILTER_STORAGE_KEY,
        status?.[0] ?? 'all'
      )
      return next
    })
  }

  // Extract filters from column filters
  const statusFilter =
    (columnFilters.find((f) => f.id === 'status')?.value as string[]) || []
  const typeFilter = useMemo(
    () => (columnFilters.find((f) => f.id === 'type')?.value as string[]) || [],
    [columnFilters]
  )
  const groupFilter =
    (columnFilters.find((f) => f.id === 'group')?.value as string[]) || []
  const {
    value: modelFilter,
    inputValue: modelFilterInput,
    onChange: onModelFilterInputChange,
    onCompositionStart: onModelFilterCompositionStart,
    onCompositionEnd: onModelFilterCompositionEnd,
    resetInput: resetModelFilterInput,
  } = useDebouncedColumnFilter({
    columnFilters,
    columnId: 'model',
    onColumnFiltersChange,
  })

  // Determine whether to use search or regular list API
  const shouldSearch = Boolean(globalFilter?.trim() || modelFilter.trim())

  const sortParams = useMemo(() => {
    const activeSort = sorting[0]
    if (
      !activeSort ||
      !CHANNEL_SORTABLE_COLUMNS.has(activeSort.id as ChannelSortBy)
    ) {
      return {}
    }

    return {
      sort_by: activeSort.id as ChannelSortBy,
      sort_order: activeSort.desc ? 'desc' : 'asc',
    } as const
  }, [sorting])

  const handleSortingChange: OnChangeFn<SortingState> = (updater) => {
    setSorting(updater)
    if (pagination.pageIndex > 0) {
      onPaginationChange({ ...pagination, pageIndex: 0 })
    }
  }

  // Fetch groups for filter
  const { data: groupsData } = useQuery({
    queryKey: ['groups'],
    queryFn: async () => requireServerSuccess(await getGroups()),
  })

  const groupOptions = useMemo(
    () => adminGroupOptions(groupsData),
    [groupsData]
  )

  const filters = {
    group:
      groupFilter.length > 0 && !groupFilter.includes('all')
        ? groupFilter[0]
        : undefined,
    status:
      statusFilter.length > 0 && !statusFilter.includes('all')
        ? statusFilter[0]
        : undefined,
    type:
      typeFilter.length > 0 && !typeFilter.includes('all')
        ? Number(typeFilter[0])
        : undefined,
    tag_mode: enableTagMode,
    platform_mode: platformMode,
    id_sort: idSort,
    ...sortParams,
    p: pagination.pageIndex + 1,
    page_size: pagination.pageSize,
  }
  const params = { ...filters, keyword: globalFilter, model: modelFilter }
  const { data, isLoading, isFetching, refetch } = useQuery({
    queryKey: channelsQueryKeys.list(params),
    queryFn: async () =>
      shouldSearch
        ? requireServerSuccess(await searchChannels(params))
        : requireServerSuccess(await getChannels(filters)),
    placeholderData: (previousData, previousQuery) => {
      const previous = previousQuery?.queryKey.at(-1) as
        | { tag_mode?: boolean; platform_mode?: boolean }
        | undefined
      return previous?.platform_mode === platformMode &&
        previous?.tag_mode === enableTagMode
        ? previousData
        : undefined
    },
  })

  // Group only complete server pages.
  const channels = useMemo(() => {
    const rawChannels = data?.data?.items || []

    if (platformMode) return groupChannelsByPlatform(rawChannels)
    if (enableTagMode && rawChannels.length > 0) {
      return aggregateChannelsByTag(rawChannels)
    }

    return rawChannels
  }, [data, enableTagMode, platformMode])

  const totalCount = data?.data?.total || 0
  const typeCounts = data?.data?.type_counts

  const [viewMode, setViewMode] = useDataTableViewMode({
    storageKey: CHANNELS_VIEW_MODE_STORAGE_KEY,
    defaultMode: 'card',
  })
  const isRoot = useAuthStore(
    (state) => state.auth.user?.role === ROLE.SUPER_ADMIN
  )
  const sortField = (sorting[0]?.id ??
    (idSort ? 'id' : 'priority')) as ChannelSortBy
  const sortDesc = sorting[0]?.desc ?? true
  const [reorderEnabled, setReorderEnabled] = useState(false)
  const canReorder = sortField === 'priority' && grouping === 'none' && isRoot
  const reorderActive = reorderEnabled && canReorder
  useEffect(() => {
    if (!canReorder) setReorderEnabled(false)
  }, [canReorder])
  const reorderScope = JSON.stringify([
    viewMode,
    reorderActive,
    sorting,
    idSort,
    grouping,
    columnFilters,
    globalFilter,
    pagination,
    channels.map((channel) => [channel.id, channel.priority]),
  ])
  const priorityOrder = useChannelPriorityOrder({
    channels,
    desc: sortDesc,
    scope: reorderScope,
    enabled: reorderActive,
  })
  const drag = useChannelPriorityDrag({
    items: channels,
    desc: sortDesc,
    enabled: reorderActive && !priorityOrder.saving && !isFetching,
    scope: reorderScope,
    begin: priorityOrder.begin,
    select: priorityOrder.select,
    commit: priorityOrder.commit,
    cancel: priorityOrder.cancel,
    previewStore: priorityOrder.previewStore,
  })
  let dragReason: 'sort' | 'tag' | 'platform' | 'permission' | 'busy' | null =
    null
  if (sortField !== 'priority') dragReason = 'sort'
  else if (enableTagMode) dragReason = 'tag'
  else if (platformMode) dragReason = 'platform'
  else if (!isRoot) dragReason = 'permission'
  else if (priorityOrder.saving || isFetching) dragReason = 'busy'

  const dragControls = useMemo(
    () => ({ reason: dragReason, start: drag.start, keyDown: drag.keyDown }),
    [dragReason, drag.start, drag.keyDown]
  )

  // Reuse the same handle cell in the table and channel cards.
  const baseColumns = useChannelsColumns({
    readOnly: !isRoot,
    enableSelection: batchMode && isRoot,
    groupDisplayNames: groupsData?.labels,
  })
  const columns = useMemo<ColumnDef<Channel>[]>(
    () =>
      reorderActive
        ? [
            {
              id: 'reorder',
              header: '',
              size: 40,
              minSize: 40,
              maxSize: 40,
              enableSorting: false,
              enableHiding: false,
              enableResizing: false,
              meta: { mobileHidden: true },
              cell: ({ row }) => <ChannelPriorityHandle id={row.original.id} />,
            },
            ...baseColumns,
          ]
        : baseColumns,
    [baseColumns, reorderActive]
  )

  // React Table instance
  const { table } = useDataTable({
    data: priorityOrder.items,
    columns,
    totalCount,
    sorting,
    initialColumnVisibility: {
      models: false,
      tag: false,
    },
    columnVisibilityStorageKey: CHANNELS_COLUMN_VISIBILITY_STORAGE_KEY,
    columnSizingStorageKey: isMobile
      ? false
      : CHANNELS_COLUMN_SIZING_STORAGE_KEY,
    columnFilters,
    pagination,
    globalFilter,
    enableRowSelection: batchMode
      ? (row: Row<Channel>) =>
          !isTagAggregateRow(row.original) && !isPlatformRow(row.original)
      : false,
    onSortingChange: handleSortingChange,
    onColumnFiltersChange: handleColumnFiltersChange,
    onPaginationChange,
    onGlobalFilterChange,
    getRowId: getChannelTableRowId,
    getSubRows: (row: Channel & { children?: Channel[] }) =>
      isPlatformRow(row) ? row.platformMembers : row.children,
    manualPagination: true,
    manualSorting: true,
    manualFiltering: true,
    withExpandedRowModel: true,
    enableColumnResizing: !isMobile,
    ensurePageInRange,
  })

  useEffect(() => {
    if (!batchMode) {
      table.resetRowSelection()
    }
  }, [batchMode, table])

  // Prepare filter options from existing channel types only.
  const typeFilterOptions = useMemo(() => {
    const counts = typeCounts || {}
    const typeIds = Object.entries(counts)
      .map(([type, count]) => ({
        type: Number(type),
        count: Number(count) || 0,
      }))
      .filter((item) => item.type > 0 && item.count > 0)
      .sort((a, b) => {
        const labelA = t(getChannelTypeLabel(a.type))
        const labelB = t(getChannelTypeLabel(b.type))
        return labelA.localeCompare(labelB)
      })

    const selectedType = typeFilter.find((value) => value !== 'all')
    if (selectedType) {
      const selectedTypeId = Number(selectedType)
      const alreadyIncluded = typeIds.some(
        (item) => item.type === selectedTypeId
      )
      if (selectedTypeId > 0 && !alreadyIncluded) {
        typeIds.push({
          type: selectedTypeId,
          count: Number(counts[selectedType]) || 0,
        })
      }
    }

    const totalTypes = Object.values(counts).reduce(
      (sum, count) => sum + (Number(count) || 0),
      0
    )

    return [
      {
        label: 'All Types',
        value: 'all',
        count: totalTypes,
      },
      ...typeIds.map((item) => {
        return {
          label: getChannelTypeLabel(item.type),
          value: String(item.type),
          count: item.count,
          iconNode: <ChannelTypeLogo type={item.type} size={16} />,
        }
      }),
    ]
  }, [t, typeCounts, typeFilter])

  const groupFilterOptions = [
    { label: t('All Groups'), value: 'all' },
    ...groupOptions.map((option) => ({
      ...option,
      label: sensitiveVisible ? option.label : '••••',
    })),
  ]

  return (
    <ChannelPriorityContext.Provider value={dragControls}>
      {priorityActionContainer &&
        createPortal(
          <ChannelPriorityModeToggle
            active={reorderActive}
            viewMode={viewMode}
            reason={dragReason}
            onChange={() => setReorderEnabled((value) => !value)}
          />,
          priorityActionContainer
        )}
      <ChannelPriorityDropHint
        container={drag.feedbackContainer}
        order={priorityOrder}
        channels={channels}
      />
      <div
        ref={drag.root}
        role='region'
        aria-label={t('Channels')}
        {...drag.rootEvents}
        className='relative h-full min-h-0 data-[priority-dragging=true]:select-none data-[priority-dragging=true]:[&_[data-sortable-id]]:pointer-events-none'
      >
        <DataTablePage
          table={table}
          columns={columns}
          isLoading={isLoading}
          isFetching={isFetching}
          emptyTitle={t('No Channels Found')}
          emptyDescription={
            isRoot
              ? t(
                  'No channels available. Create your first channel to get started.'
                )
              : t('Try adjusting your search')
          }
          skeletonKeyPrefix='channel-skeleton'
          enableCardView
          viewMode={viewMode}
          onViewModeChange={setViewMode}
          renderRow={
            platformMode
              ? (row, { getCellClassName }) =>
                  isPlatformRow(row.original) ? (
                    <TableRow key={row.id} className='bg-muted/50'>
                      <TableCell
                        colSpan={row.getVisibleCells().length}
                        className='py-1.5'
                      >
                        <div className='sticky left-2 w-fit max-w-[calc(100vw-4rem)]'>
                          <ChannelPlatformHeader row={row} />
                        </div>
                      </TableCell>
                    </TableRow>
                  ) : (
                    <DataTableRow
                      key={row.id}
                      row={row}
                      cellRenderColumns={columns}
                      getColumnClassName={(id) => getCellClassName(id)}
                      className={
                        isDisabledChannelRow(row.original)
                          ? DISABLED_ROW_DESKTOP
                          : undefined
                      }
                    />
                  )
              : undefined
          }
          renderCard={(row, { isSelected }) =>
            isPlatformRow(row.original) ? (
              <ChannelPlatformHeader row={row} />
            ) : (
              <ChannelCard
                row={row}
                isSelected={isSelected}
                reorderEnabled={reorderActive}
                groupDisplayNames={groupsData?.labels}
              />
            )
          }
          cardGridClassName='grid grid-cols-1 gap-3 sm:gap-4 lg:grid-cols-3'
          applyHeaderSize
          afterTable={<ChannelPriorityStatus order={priorityOrder} />}
          toolbarProps={{
            collapsibleOnMobile: true,
            searchPlaceholder: t('Filter by name, ID, or key...'),
            searchDebounceMs: 500,
            onReset: () => {
              resetModelFilterInput()
            },
            additionalSearch: (
              <Input
                placeholder={t('Filter by model...')}
                value={modelFilterInput}
                onChange={onModelFilterInputChange}
                onCompositionStart={onModelFilterCompositionStart}
                onCompositionEnd={onModelFilterCompositionEnd}
                className='w-full sm:w-[150px] lg:w-[180px]'
              />
            ),
            filters: [
              {
                columnId: 'status',
                title: t('Status'),
                options: [...CHANNEL_STATUS_OPTIONS],
                singleSelect: true,
              },
              {
                columnId: 'type',
                title: t('Type'),
                options: typeFilterOptions,
                singleSelect: true,
              },
              {
                columnId: 'group',
                title: t('Group'),
                options: groupFilterOptions,
                singleSelect: true,
              },
            ],
            preActions: (
              <>
                <Toggle
                  variant='outline'
                  className='aria-pressed:bg-primary/10 aria-pressed:text-primary aria-pressed:border-primary/30 pointer-coarse:min-h-11'
                  pressed={platformMode}
                  onPressedChange={(pressed) => {
                    setGrouping(pressed ? 'platform' : 'none')
                    if (pagination.pageIndex > 0) {
                      onPaginationChange({ ...pagination, pageIndex: 0 })
                    }
                  }}
                >
                  <Layers aria-hidden data-icon='inline-start' />
                  {t('Group by platform')}
                </Toggle>
                <Tooltip>
                  <TooltipTrigger
                    render={
                      <Button
                        variant='ghost'
                        size='icon'
                        onClick={() => setSensitiveVisible(!sensitiveVisible)}
                        aria-label={sensitiveVisible ? t('Hide') : t('Show')}
                        className='text-muted-foreground hover:text-foreground size-8'
                      />
                    }
                  >
                    {sensitiveVisible ? (
                      <Eye aria-hidden />
                    ) : (
                      <EyeOff aria-hidden />
                    )}
                  </TooltipTrigger>
                  <TooltipContent>
                    {sensitiveVisible ? t('Hide') : t('Show')}
                  </TooltipContent>
                </Tooltip>
                <Tooltip>
                  <TooltipTrigger
                    render={
                      <Button
                        variant='ghost'
                        size='icon'
                        onClick={() => {
                          void refetch()
                          refreshInventory()
                        }}
                        aria-label={t('Refresh')}
                        aria-busy={isFetching}
                        className='text-muted-foreground hover:text-foreground size-8'
                      />
                    }
                  >
                    <RefreshCw
                      aria-hidden
                      className={cn(isFetching && 'animate-spin')}
                    />
                  </TooltipTrigger>
                  <TooltipContent>{t('Refresh')}</TooltipContent>
                </Tooltip>
              </>
            ),
          }}
          getRowClassName={(row, { isMobile }) => {
            if (isPlatformRow(row.original)) {
              return 'col-span-full bg-muted/50 py-1.5'
            }
            if (!isDisabledChannelRow(row.original)) {
              return undefined
            }
            if (isMobile) {
              return DISABLED_ROW_MOBILE
            }
            return DISABLED_ROW_DESKTOP
          }}
          bulkActions={
            batchMode && isRoot ? <DataTableBulkActions table={table} /> : null
          }
        />
      </div>
    </ChannelPriorityContext.Provider>
  )
}
