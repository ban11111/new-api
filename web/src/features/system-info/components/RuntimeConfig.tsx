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
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { JsonCodeEditor } from '@/components/json-code-editor'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import { NODE_SYNC_QUERY_KEY } from '../lib/node-sync'

type Revision = {
  Revision: number
  Actor: number
  CreatedAt: number
  Body: string
}
type Topic = { chat_id: number; message_thread_id: number }
type Config = {
  Commerce: boolean
  Inventory: boolean
  Sources: Record<string, unknown>
  InventoryTopic: Topic
  TextTopic: Topic
}
const endpoint = '/api/system-info/runtime'
const key = ['system-info', 'runtime']

export function RuntimeConfig() {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button variant='outline' onClick={() => setOpen(true)}>
        {t('System configuration')}
      </Button>
      {open && <RuntimeHistory close={() => setOpen(false)} />}
    </>
  )
}
function RuntimeHistory(props: { close: () => void }) {
  const { t } = useTranslation()
  const history = useQuery({
    queryKey: key,

    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    queryFn: async () =>
      requireServerSuccess(
        (await api.get<{ success: boolean; data: Revision[] }>(endpoint)).data
      ).data,
  })
  let content = <LoadingState />
  if (history.isError || history.data?.length === 0) {
    content = (
      <ErrorState
        title={t('Runtime configuration unavailable')}
        onRetry={() => void history.refetch()}
      />
    )
  }
  if (history.data?.length) {
    return <Editor rows={history.data} close={props.close} />
  }
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) props.close()
      }}
      title={t('System configuration')}
    >
      {content}
    </Dialog>
  )
}

function draft(row: Revision) {
  const config = JSON.parse(row.Body) as Config
  return {
    config,
    sources: JSON.stringify(config.Sources, null, 2),
    revision: row.Revision,
  }
}

function Editor(props: { rows: Revision[]; close: () => void }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const cache = useQueryClient()
  const [base] = useState(props.rows[0])
  const [value, setValue] = useState(() => draft(base))
  const [confirm, setConfirm] = useState(false)
  const [tab, setTab] = useState('settings')
  const { config, sources } = value
  const save = useMutation({
    mutationFn: async () =>
      requireServerSuccess(
        (
          await api.put(endpoint, {
            Revision: base.Revision,
            Config: { ...config, Sources: JSON.parse(sources) },
          })
        ).data
      ),
    onSuccess: () => {
      toast.success(t('Configuration saved. Nodes are syncing.'))
      void cache.invalidateQueries({ queryKey: key })
      void cache.invalidateQueries({ queryKey: NODE_SYNC_QUERY_KEY })
      props.close()
    },
    onSettled: () => setConfirm(false),
  })
  const topics = [
    ['InventoryTopic', t('Inventory alerts')],
    ['TextTopic', t('Operations alerts')],
  ] as const
  let parsed = false
  try {
    const data: unknown = JSON.parse(sources)
    parsed =
      !!data &&
      typeof data === 'object' &&
      !Array.isArray(data) &&
      Object.keys(data).length > 0
  } catch {
    parsed = false
  }
  const valid =
    topics.every(
      ([k]) =>
        Number.isSafeInteger(config[k].chat_id) &&
        Number.isSafeInteger(config[k].message_thread_id) &&
        config[k].chat_id < 0 &&
        config[k].message_thread_id > 0
    ) && parsed
  const dirty = JSON.stringify(value) !== JSON.stringify(draft(base))
  return (
    <>
      <Dialog
        open
        onOpenChange={(open) => {
          if (!open && !save.isPending) props.close()
        }}
        title={`${t('System configuration')} · #${value.revision}`}
        contentClassName='max-h-[calc(100dvh-env(safe-area-inset-top)-env(safe-area-inset-bottom)-2rem)] gap-3 [@media(max-height:480px)]:gap-1 [@media(max-height:480px)]:p-3'
        footerClassName='[@media(max-height:480px)]:m-0 [@media(max-height:480px)]:p-0'
        footer={
          <Button
            disabled={!dirty || !valid || save.isPending}
            onClick={() => setConfirm(true)}
          >
            {t('Save changes')}
          </Button>
        }
      >
        <Tabs value={tab} onValueChange={(v) => setTab(String(v))}>
          <TabsList className='w-full'>
            <TabsTrigger value='settings'>{t('Settings')}</TabsTrigger>
            <TabsTrigger value='sources'>{t('Sources')}</TabsTrigger>
            <TabsTrigger value='history'>{t('History')}</TabsTrigger>
          </TabsList>
          <TabsContent
            value='settings'
            className='grid gap-3 sm:grid-cols-2 sm:gap-x-6 sm:gap-y-1'
          >
            {(
              [
                ['Commerce', t('Commerce')],
                ['Inventory', t('Inventory monitoring')],
              ] as const
            ).map(([k, label]) => (
              <label
                key={k}
                className='flex min-h-9 items-center justify-between gap-2 text-sm'
              >
                {label}
                <Switch
                  checked={config[k]}
                  onCheckedChange={(checked) =>
                    setValue({ ...value, config: { ...config, [k]: checked } })
                  }
                />
              </label>
            ))}
            {topics.map(([k, label]) => (
              <fieldset
                key={k}
                className='grid min-w-0 grid-cols-[minmax(0,2fr)_minmax(0,1fr)] gap-2 border-t pt-2'
              >
                <legend className='text-sm font-medium'>{label}</legend>
                {(
                  [
                    ['chat_id', t('Group ID')],
                    ['message_thread_id', t('Topic ID')],
                  ] as const
                ).map(([field, title]) => (
                  <label
                    key={field}
                    className='text-muted-foreground min-w-0 text-sm'
                  >
                    {title}
                    <Input
                      type='number'
                      step='1'
                      value={config[k][field] || ''}
                      onChange={(e) =>
                        setValue({
                          ...value,
                          config: {
                            ...config,
                            [k]: {
                              ...config[k],
                              [field]: Number(e.target.value),
                            },
                          },
                        })
                      }
                    />
                  </label>
                ))}
              </fieldset>
            ))}
          </TabsContent>
          <TabsContent value='sources'>
            <JsonCodeEditor
              ariaLabel={t('Inventory sources')}
              heightClassName='h-[40dvh] min-h-36'
              value={sources}
              onChange={(text) => setValue({ ...value, sources: text })}
            />
          </TabsContent>
          <TabsContent value='history'>
            {props.rows.map((row) => (
              <div
                key={row.Revision}
                className='flex flex-wrap items-center justify-between gap-2 border-b py-2 text-sm'
              >
                <span>
                  #{row.Revision} ·{' '}
                  {new Date(row.CreatedAt * 1000).toLocaleString(locale)} ·{' '}
                  {row.Actor ? `ID ${row.Actor}` : t('Import')}
                </span>
                <Button
                  variant='outline'
                  onClick={() => {
                    setValue(draft(row))
                    setTab('settings')
                  }}
                >
                  {t('Load revision')}
                </Button>
              </div>
            ))}
          </TabsContent>
        </Tabs>
      </Dialog>
      <ConfirmDialog
        open={confirm}
        onOpenChange={setConfirm}
        title={t('Save changes')}
        desc={t('Publish this configuration to all nodes?')}
        handleConfirm={() => save.mutate()}
        isLoading={save.isPending}
      />
    </>
  )
}
