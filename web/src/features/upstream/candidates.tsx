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
import { useMutation, useQuery } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { formatNumber } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

import { candidatePath, catalogItems, type Catalog } from './candidate-catalog'
import { CandidateDetail } from './candidate-detail'
import type { Row } from './index'

export function Candidates({
  rows,
  syncing,
}: {
  rows: Row[]
  syncing: boolean
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [query, setQuery] = useState('')
  const [filter, setFilter] = useState('all')
  const [limit, setLimit] = useState(30)
  const [selected, select] = useState(0)
  const [adding, add] = useState(false)
  const catalog = useQuery({
    queryKey: ['candidate-catalog'],
    queryFn: async () =>
      requireServerSuccess(
        (await api.get<{ success: boolean; data: Catalog }>(candidatePath)).data
      ).data,
    refetchOnMount: 'always',
  })
  const { refetch } = catalog
  useEffect(() => {
    if (!syncing) void refetch()
  }, [syncing, refetch])
  const save = useMutation({
    mutationFn: async (data: FormData) =>
      requireServerSuccess(
        (
          await api.post(candidatePath, {
            Action: 'add',
            ...Object.fromEntries(data),
          })
        ).data
      ),
    onSuccess: () => {
      add(false)
      void refetch()
      toast.success(t('Saved'))
    },
    onError: () => toast.error(t('Invalid parameters')),
  })
  if (catalog.isPending) return <LoadingState />
  if (catalog.isError) return <ErrorState onRetry={() => void refetch()} />
  const items = catalogItems(catalog.data)
  const current = items.find((x) => x.ID === selected)
  const visible = items.filter((x) => {
    const g = x.group
    if (
      ![g.Name, g.Aliases, g.Origin, x.Model, g.Identity]
        .join(' ')
        .toLowerCase()
        .includes(query.trim().toLowerCase())
    ) {
      return false
    }
    if (filter === 'archived') return g.Archived
    if (filter === 'due') return x.due
    if (filter === 'none') return !x.tests.length
    if (filter === 'match') return !!x.matches.length
    if (filter === 'all') return true
    return x.latest.some((a) => a.Verdict === filter)
  })
  return (
    <div className='space-y-3'>
      <div className='flex flex-wrap gap-2'>
        <Input
          className='min-w-40 flex-1'
          aria-label={t('Model or channel')}
          placeholder={t('Model or channel')}
          value={query}
          onChange={(e) => {
            setQuery(e.target.value)
            setLimit(30)
          }}
        />
        <NativeSelect
          aria-label={t('Filter')}
          value={filter}
          onChange={(e) => {
            setFilter(e.target.value)
            setLimit(30)
          }}
        >
          {Object.entries({
            all: t('All'),
            none: t('Untested'),
            unverified: t('Unverified'),
            due: t('Retest due'),
            fail: t('Failed'),
            pass: t('Passed'),
            match: t('Possible duplicates'),
            archived: t('Archived'),
          }).map(([value, label]) => (
            <NativeSelectOption key={value} value={value}>
              {label}
            </NativeSelectOption>
          ))}
        </NativeSelect>
        <Button onClick={() => add(true)}>{t('Add candidate')}</Button>
      </div>
      <p className='text-muted-foreground text-sm'>
        {t('Candidate channels')} · {formatNumber(visible.length, locale)} ·{' '}
        {t('Retest after {{days}} days', {
          days: formatNumber(catalog.data.days, locale),
        })}
      </p>
      {!visible.length && <EmptyState title={t('No results')} />}
      <div className='divide-y rounded-xl border'>
        {visible.slice(0, limit).map((x) => {
          const last = x.latest.find((a) => a.Verdict === filter) ?? x.tests[0]
          const status =
            {
              pass: t('Passed'),
              fail: t('Failed'),
              unverified: t('Unverified'),
            }[last?.Verdict] ?? t('Untested')
          return (
            <Button
              key={x.ID}
              variant='ghost'
              className='grid h-auto w-full grid-cols-[minmax(0,1fr)_auto] justify-start gap-2 rounded-none p-3 text-start whitespace-normal'
              onClick={() => select(x.ID)}
            >
              <span className='min-w-0'>
                <span className='block truncate font-medium'>{x.Model}</span>
                <span className='text-muted-foreground block truncate text-xs'>
                  {x.group.Origin.replace('https://', '')} · {x.group.Name}
                </span>
              </span>
              <span className='max-w-36 text-end text-xs'>
                {x.group.Archived ? t('Archived') : status}
                {x.due && (
                  <span className='text-destructive block'>
                    {t('Retest due')}
                  </span>
                )}
                {last && (
                  <span className='text-muted-foreground block'>
                    {last.Protocol} · {last.Stream ? 'SSE' : 'JSON'}
                  </span>
                )}
              </span>
            </Button>
          )
        })}
      </div>
      {visible.length > limit && (
        <Button variant='outline' onClick={() => setLimit(limit + 30)}>
          {t('Load more')}
        </Button>
      )}
      {adding && (
        <Dialog
          open
          onOpenChange={(open) => add(open)}
          title={t('Add candidate')}
          footer={
            <Button
              form='add-candidate'
              type='submit'
              disabled={save.isPending}
            >
              {t('Save')}
            </Button>
          }
        >
          <form
            id='add-candidate'
            className='grid gap-3'
            onSubmit={(e) => {
              e.preventDefault()
              save.mutate(new FormData(e.currentTarget))
            }}
          >
            <label>
              {t('Base URL')}
              <Input required type='url' name='Origin' placeholder='https://' />
            </label>
            <label>
              {t('Upstream group')}
              <Input required name='Name' />
            </label>
            <label>
              {t('Group ID')} ({t('Optional')})<Input name='External' />
            </label>
            <label>
              {t('Model')}
              <Input required name='Model' />
            </label>
          </form>
        </Dialog>
      )}
      {current && (
        <CandidateDetail
          key={current.ID}
          item={current}
          initial={current.latest.find((a) => a.Verdict === filter)}
          rows={rows}
          close={() => select(0)}
          reload={() => void refetch()}
        />
      )}
    </div>
  )
}
