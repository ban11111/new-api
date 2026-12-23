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
import { useState } from 'react'

import { StaticDataTable } from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Tabs, TabsList, TabsTrigger, TabsContent } from '@/components/ui/tabs'

import { priority, read, useDisplay, type Overview, type Row } from './data'
import { History, Deliveries } from './history'
import { InventorySettings } from './settings'

function Status({ row }: { row: Row }) {
  const { t } = useDisplay()
  const s = row.State
  const labels: string[] = []
  if (row.Platform.Mode === 'unbound') {
    return <span>{t('Source not verified')}</span>
  }
  if (row.Platform.Mode === 'shadow') labels.push(t('Preview only'))
  if ((s.RetryAt ?? 0) > Date.now() / 1000) labels.push(t('Too many requests'))
  if (s.Miss) labels.push(t('Balance check failed'))
  else if (!s.Success) labels.push(t('Awaiting data'))
  else if (Date.now() / 1000 - s.Success > row.Policy.Rules.Seconds * 2) {
    labels.push(t('Stale data'))
  }
  if (
    s.Raw != null &&
    s.Balance == null &&
    row.Platform.Origin !== 'https://api.aiand.com'
  ) {
    labels.push(t('Missing purchase cost'))
  }
  if (s.Raw != null && s.Raw <= 0) labels.push(t('Depleted'))
  else if (s.Level) labels.push(`${t('Balance')} ≤ ${s.Level}`)
  if (s.Speed === 1) labels.push(t('High consumption'))
  if (s.Speed === 2) labels.push(t('Critical consumption'))
  if (!labels.length) labels.push(t('Normal'))
  const ranked = row.Policy.Rules.Tiers.map((v) => v.Percent).sort(
    (a, b) => b - a
  )
  const severity = ranked.indexOf(Number.parseFloat(s.Level))
  const colors = [
    'bg-red-100 text-red-950',
    'bg-orange-100 text-orange-950',
    'bg-amber-100 text-amber-950',
    'bg-muted text-foreground',
    'bg-emerald-100 text-emerald-950',
  ]
  let tone = priority(row)
  const intensity = severity / Math.max(1, ranked.length - 1)
  const tint =
    severity >= 0 && tone === 2
      ? {
          backgroundColor: `hsl(${46 - intensity * 42} 95% ${91 - intensity * 19}%)`,
          color: 'hsl(10 85% 12%)',
        }
      : undefined
  if (tone === 4 && labels[0] !== t('Normal')) tone = 3
  return (
    <span
      style={tint}
      className={`inline-block rounded-md px-2 py-1 text-xs font-medium whitespace-normal ${
        colors[tone]
      }`}
    >
      {labels.join(' · ')}
    </span>
  )
}
export function Inventory() {
  const { t, money, number, eta, date } = useDisplay()
  const [selected, setSelected] = useState<Row | 'global' | null>(null)
  const [search, setSearch] = useState('')
  const [platform, setPlatform] = useState(0)
  const [tab, setTab] = useState('overview')
  const query = useQuery({
    queryKey: ['inventory'],
    queryFn: () => read<Overview>('/platforms'),
    refetchInterval: 15000,
  })
  const rows = query.data?.rows ?? []
  const visible = rows
    .filter((r) =>
      `${r.Platform.Name} ${r.Platform.Origin}`
        .toLowerCase()
        .includes(search.trim().toLowerCase())
    )
    .sort(
      (a, b) =>
        priority(a) - priority(b) ||
        (a.State.Balance ?? 0) / a.Policy.Rules.Cap -
          (b.State.Balance ?? 0) / b.Policy.Rules.Cap
    )
  function balance(row: Row) {
    const s = row.State
    if (s.Balance == null) {
      return s.Raw == null ? '—' : `${number(s.Raw)} ${s.Unit}`
    }
    return (
      <span className='tabular-nums'>
        {money(s.Balance)} / {money(row.Policy.Rules.Cap)} ·{' '}
        {number((100 * s.Balance) / row.Policy.Rules.Cap)}%
      </span>
    )
  }
  function actions(row: Row) {
    return (
      <div className='flex flex-wrap items-center gap-2'>
        <Button
          variant='outline'
          onClick={() => {
            setPlatform(row.Platform.ID)
            setTab('history')
          }}
        >
          {t('Details')}
        </Button>
        <Button variant='outline' onClick={() => setSelected(row)}>
          {t('Settings')}
        </Button>
      </div>
    )
  }
  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>
        {t('Inventory management')}
      </SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        <Button
          variant='outline'
          disabled={!query.data}
          onClick={() => setSelected('global')}
        >
          {t('Defaults')}
        </Button>
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        {query.isPending && <LoadingState />}
        {query.isError && <ErrorState onRetry={() => void query.refetch()} />}
        {query.data && (
          <Tabs
            value={tab}
            onValueChange={(v) => setTab(String(v))}
            className='gap-4'
          >
            <TabsList className='h-auto max-w-full flex-wrap'>
              <TabsTrigger value='overview'>{t('Overview')}</TabsTrigger>
              <TabsTrigger value='history'>{t('History')}</TabsTrigger>
              <TabsTrigger value='events'>{t('Alerts')}</TabsTrigger>
            </TabsList>
            <TabsContent value='overview' className='space-y-3'>
              <Input
                className='max-w-sm'
                placeholder={t('Find a platform')}
                aria-label={t('Find a platform')}
                value={search}
                onChange={(e) => setSearch(e.target.value)}
              />
              {!visible.length && <EmptyState title={t('No results')} />}
              {visible.length > 0 && (
                <StaticDataTable
                  className='hidden xl:block'
                  data={visible}
                  getRowKey={(r) => r.Platform.ID}
                  columns={[
                    {
                      id: 'name',
                      header: t('Platform'),
                      cell: (r) => <strong>{r.Platform.Name}</strong>,
                    },
                    {
                      id: 'status',
                      header: t('Status'),
                      cell: (r) => <Status row={r} />,
                    },
                    {
                      id: 'balance',
                      header: t('Balance / cap'),
                      cell: balance,
                    },
                    {
                      id: 'hour',
                      header: t('Last hour'),
                      cell: (r) => money(r.State.Hour),
                    },
                    { id: 'time', header: t('Time left'), cell: eta },
                    {
                      id: 'date',
                      header: t('Last success'),
                      cell: (r) => date(r.State.Success),
                    },
                    { id: 'actions', header: t('Actions'), cell: actions },
                  ]}
                />
              )}
              <div className='grid gap-3 md:grid-cols-2 xl:hidden'>
                {visible.map((row) => (
                  <article
                    key={row.Platform.ID}
                    className='grid content-start gap-2 rounded-xl border p-3'
                  >
                    <div className='flex flex-wrap items-center justify-between gap-2'>
                      <strong className='break-all'>{row.Platform.Name}</strong>
                      <Status row={row} />
                    </div>
                    <div className='font-medium break-words'>
                      {balance(row)}
                    </div>
                    <div>
                      {t('Last hour')} {money(row.State.Hour)} ·{' '}
                      {t('Time left')} {eta(row)}
                    </div>
                    <div className='text-muted-foreground text-xs'>
                      {t('Last success')} {date(row.State.Success)}
                    </div>
                    {actions(row)}
                  </article>
                ))}
              </div>
            </TabsContent>
            <TabsContent value='history'>
              {rows.length ? (
                <History rows={rows} id={platform} setId={setPlatform} />
              ) : (
                <EmptyState title={t('No results')} />
              )}
            </TabsContent>
            <TabsContent value='events'>
              <Deliveries rows={rows} />
            </TabsContent>
          </Tabs>
        )}
        {selected && query.data && (
          <InventorySettings
            row={selected === 'global' ? undefined : selected}
            defaults={query.data.defaults}
            close={() => setSelected(null)}
          />
        )}
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
