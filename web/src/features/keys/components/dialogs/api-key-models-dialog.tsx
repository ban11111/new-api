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
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Input } from '@/components/ui/input'
import { formatNumber } from '@/lib/format'

import { apiKeyModelsQuery } from '../../api'

export function ApiKeyModelsDialog(props: {
  tokenId: number
  name: string
  onOpenChange: (open: boolean) => void
}) {
  const { t } = useTranslation()
  const [search, setSearch] = useState('')
  const { data, isPending, isError, refetch } = useQuery({
    ...apiKeyModelsQuery(props.tokenId),
    retry: false,
  })
  const models = useMemo(() => [...new Set(data?.data)].sort(), [data])
  const query = search.trim().toLowerCase()
  const results = models.filter((id) => id.toLowerCase().includes(query))

  let content
  if (isPending) {
    content = <LoadingState className='min-h-24' />
  } else if (isError) {
    content = (
      <ErrorState
        className='min-h-0 gap-2 p-2'
        title={t('Failed to load models')}
        onRetry={() => void refetch()}
      />
    )
  } else if (!models.length) {
    content = (
      <p role='status' className='text-muted-foreground py-6 text-center'>
        {t('No models available')}
      </p>
    )
  } else {
    content = (
      <>
        <div className='flex shrink-0 items-center gap-2'>
          <Input
            type='search'
            className='h-10 min-w-0 flex-1'
            placeholder={t('Search models...')}
            aria-label={t('Search models')}
            value={search}
            onChange={(event) => setSearch(event.target.value)}
          />
          <span className='text-muted-foreground tabular-nums' role='status'>
            {formatNumber(results.length)}
          </span>
          <CopyButton
            className='size-10'
            variant='outline'
            value={models.join('\n')}
            tooltip={t('Copy all models')}
          />
        </div>
        {results.length ? (
          <ul className='min-h-0 divide-y overflow-y-auto overscroll-contain'>
            {results.map((id) => (
              <li key={id} className='flex items-center gap-2 py-1'>
                <code className='min-w-0 flex-1 break-all select-all'>
                  {id}
                </code>
                <CopyButton
                  className='size-10'
                  value={id}
                  aria-label={`${t('Copy model name')} ${id}`}
                />
              </li>
            ))}
          </ul>
        ) : (
          <p className='text-muted-foreground py-6 text-center'>
            {t('No models match your search')}
          </p>
        )}
      </>
    )
  }

  return (
    <Dialog
      open
      onOpenChange={props.onOpenChange}
      title={t('View model IDs')}
      description={props.name}
      descriptionClassName='truncate'
      headerClassName='gap-1 pr-7'
      contentClassName='gap-2 sm:max-w-lg sm:p-4'
      contentHeight='22rem'
      bodyClassName='flex h-full flex-col gap-2'
      initialFocus={false}
    >
      {content}
    </Dialog>
  )
}
