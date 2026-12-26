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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { formatNumber } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

import { candidatePath, type Attempt, type Item } from './candidate-catalog'
import type { Row } from './index'

export function CandidateDetail({
  item,
  initial,
  rows,
  close,
  reload,
}: {
  item: Item
  initial?: Attempt
  rows: Row[]
  close: () => void
  reload: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [page, setPage] = useState(0)
  const [panel, setPanel] = useState('summary')
  const [protocol, setProtocol] = useState(
    initial?.Protocol ?? item.tests[0]?.Protocol ?? 'chat'
  )
  const [stream, setStream] = useState(
    initial?.Stream ?? item.tests[0]?.Stream ?? false
  )
  const [confirm, setConfirm] = useState(false)
  const [selectedParent, setParent] = useState(0)
  const parent =
    item.matches.find((g) => g.ID === selectedParent)?.ID ??
    item.matches[0]?.ID ??
    0
  const group = item.group
  const history = useQuery({
    queryKey: ['candidate-history', item.ID, page],
    queryFn: async () =>
      requireServerSuccess(
        (
          await api.get<{ success: boolean; data: Attempt[] }>(
            `${candidatePath}/history`,
            { params: { target: item.ID, offset: page * 25 } }
          )
        ).data
      ).data,
  })
  const save = useMutation({
    mutationFn: async (body: Record<string, unknown>) => {
      if (body.Action === 'test') {
        return requireServerSuccess(
          (
            await api.post(
              `${candidatePath}/test`,
              { TargetID: item.ID, Protocol: protocol, Stream: stream },
              { timeout: 55000 }
            )
          ).data
        )
      }
      return requireServerSuccess((await api.post(candidatePath, body)).data)
    },
    onSuccess: (_, body) => {
      setConfirm(false)
      reload()
      void history.refetch()
      toast.success(t('Saved'))
      if (body.Action === 'test') {
        setPage(0)
        setPanel('history')
      }
    },
    onError: () => {
      setConfirm(false)
      toast.error(t('Operation failed'))
    },
  })
  const tests = item.tests.filter(
    (a) => a.Protocol === protocol && a.Stream === stream
  )
  const last = tests[0]
  const passed = tests.find((a) => a.Verdict === 'pass')
  const row = rows.find(
    (r) =>
      r.ChannelID === item.Binding.ChannelID &&
      r.Model === item.Binding.LocalModel
  )
  const date = (n?: number) => (n ? new Date(n).toLocaleString(locale) : '—')
  const status = (v: string) =>
    ({ pass: t('Passed'), fail: t('Failed'), unverified: t('Unverified') })[
      v
    ] ?? t('Untested')
  const panels = {
    summary: t('Overview'),
    history: t('Test history'),
    settings: t('Settings'),
  }
  const note = (id: number, remark: string, action: string) => (
    <form
      className='flex items-end gap-2'
      onSubmit={(e) => {
        e.preventDefault()
        save.mutate({
          Action: action,
          ID: id,
          Remark: new FormData(e.currentTarget).get('remark'),
        })
      }}
    >
      <Textarea
        className='min-h-12'
        name='remark'
        aria-label={t('Remark')}
        placeholder={t('Remark')}
        defaultValue={remark}
      />
      <Button type='submit' variant='outline' disabled={save.isPending}>
        {t('Save')}
      </Button>
    </form>
  )
  return (
    <Dialog
      open
      initialFocus={false}
      onOpenChange={(open) => {
        if (!open) close()
      }}
      title={item.Model}
      description={`${group.Origin} · ${group.Name}`}
      titleClassName='line-clamp-2 wrap-anywhere pe-7'
      descriptionClassName='line-clamp-2 wrap-anywhere'
      contentClassName='max-h-[calc(100dvh-2rem-env(safe-area-inset-top)-env(safe-area-inset-bottom))] gap-3'
      footer={
        <div className='flex w-full flex-wrap gap-2'>
          {Object.entries(panels).map(([v, label]) => (
            <Button
              className='flex-1'
              variant={panel === v ? 'default' : 'outline'}
              key={v}
              onClick={() => setPanel(v)}
            >
              {label}
            </Button>
          ))}
        </div>
      }
    >
      <div className='space-y-3 text-sm wrap-anywhere'>
        {panel === 'summary' && (
          <>
            <div className='flex flex-wrap gap-2'>
              <NativeSelect
                aria-label={t('Protocol')}
                value={protocol}
                onChange={(e) => setProtocol(e.target.value)}
              >
                {[
                  ...new Set([
                    'chat',
                    'messages',
                    'responses',
                    ...item.tests.map((a) => a.Protocol),
                  ]),
                ].map((p) => (
                  <NativeSelectOption key={p} value={p}>
                    {p}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
              <NativeSelect
                aria-label={t('Streaming')}
                value={String(stream)}
                onChange={(e) => setStream(e.target.value === 'true')}
              >
                <NativeSelectOption value='false'>JSON</NativeSelectOption>
                <NativeSelectOption value='true'>SSE</NativeSelectOption>
              </NativeSelect>
              {item.Binding.ChannelID > 0 && (
                <Button
                  disabled={
                    save.isPending ||
                    group.Archived ||
                    item.StaleMapping ||
                    !['chat', 'messages', 'responses'].includes(protocol)
                  }
                  onClick={() => setConfirm(true)}
                >
                  {t('Test')}
                </Button>
              )}
            </div>
            <dl className='grid grid-cols-[auto_1fr] gap-x-3 gap-y-2 rounded-lg border p-3'>
              <dt>{t('Latest test')}</dt>
              <dd>
                {status(last?.Verdict)} · {date(last?.TestedAt)}
              </dd>
              <dt>{t('Last success')}</dt>
              <dd>{date(passed?.TestedAt)}</dd>
              <dt>{t('Production')}</dt>
              <dd>
                {row?.Samples.Total && !item.StaleMapping
                  ? `${formatNumber(
                      row.Samples.Success,
                      locale
                    )} / ${formatNumber(row.Samples.Total, locale)}`
                  : '—'}
              </dd>
              <dt>{t('Grade')}</dt>
              <dd>{item.StaleMapping ? '—' : row?.Review.grade || '—'}</dd>
            </dl>
            {item.StaleMapping && (
              <p className='text-destructive'>{t('Check model mapping')}</p>
            )}
            {!item.Binding.ChannelID && (
              <p>
                {t('Direct test via Codex')} · #{item.ID}
              </p>
            )}
            {group.Remark && (
              <p className='whitespace-pre-wrap'>{group.Remark}</p>
            )}
            <ConfirmDialog
              open={confirm}
              onOpenChange={setConfirm}
              title={t('Send one test request?')}
              desc={`${group.Name} · ${item.Model} · ${protocol} · ${
                stream ? 'SSE' : 'JSON'
              }`}
              confirmText={t('Test')}
              isLoading={save.isPending}
              handleConfirm={() => save.mutate({ Action: 'test' })}
            />
          </>
        )}
        {panel === 'history' && (
          <>
            {history.isPending && <LoadingState />}
            {history.isError && (
              <ErrorState onRetry={() => void history.refetch()} />
            )}
            {history.data?.length === 0 && <p>{t('No results')}</p>}
            {history.data?.map((a) => (
              <div key={a.ID} className='space-y-2 border-b pb-3'>
                <p className='font-medium'>
                  {status(a.Verdict)} · {a.Protocol} ·{' '}
                  {a.Stream ? 'SSE' : 'JSON'} ·{' '}
                  {formatNumber(a.LatencyMS, locale)} ms
                </p>
                <p className='text-muted-foreground'>
                  {date(a.TestedAt)} · {a.Source} · {a.Proof || '—'} {a.Reason}
                </p>
                <details>
                  <summary className='cursor-pointer'>{t('Details')}</summary>
                  <p>
                    {a.RequestID} · {a.Summary} {a.Verification}
                  </p>
                  {a.Verdict === 'unverified' && (
                    <form
                      className='grid gap-2 py-2'
                      onSubmit={(e) => {
                        e.preventDefault()
                        save.mutate({
                          Action: 'verify',
                          ID: a.ID,
                          ...Object.fromEntries(new FormData(e.currentTarget)),
                        })
                      }}
                    >
                      <NativeSelect
                        name='Proof'
                        aria-label={t('Group evidence')}
                      >
                        <NativeSelectOption value='request'>
                          {t('Request record')}
                        </NativeSelectOption>
                        <NativeSelectOption value='exclusive'>
                          {t('Single group without fallback')}
                        </NativeSelectOption>
                        <NativeSelectOption value='mismatch'>
                          {t('Wrong group')}
                        </NativeSelectOption>
                      </NativeSelect>
                      <Input
                        required
                        name='Remark'
                        placeholder={t('Group evidence')}
                      />
                      <Button disabled={save.isPending} type='submit'>
                        {t('Verify')}
                      </Button>
                    </form>
                  )}
                </details>
                {note(a.ID, a.Remark, 'attemptRemark')}
              </div>
            ))}
            <div className='flex gap-2'>
              <Button
                disabled={!page}
                variant='outline'
                onClick={() => setPage(page - 1)}
              >
                {t('Previous')}
              </Button>
              <Button
                disabled={history.data?.length !== 25}
                variant='outline'
                onClick={() => setPage(page + 1)}
              >
                {t('Next')}
              </Button>
            </div>
          </>
        )}
        {panel === 'settings' && (
          <>
            <p>
              {item.Model} · {group.Name} · #{group.ID} {group.Aliases}
            </p>
            {note(group.ID, group.Remark, 'remark')}
            <form
              className='grid gap-2'
              onSubmit={(e) => {
                e.preventDefault()
                const data = new FormData(e.currentTarget)
                save.mutate({
                  Action: 'bind',
                  ID: item.ID,
                  ChannelID: Number(data.get('channel')),
                  LocalModel: data.get('model'),
                })
              }}
            >
              <label>
                {t('Channel ID')} · {t('0 to unlink')}
                <Input
                  name='channel'
                  type='number'
                  min='0'
                  required
                  defaultValue={item.Binding.ChannelID}
                />
              </label>
              <label>
                {t('Model')}
                <Input
                  name='model'
                  required
                  defaultValue={item.Binding.LocalModel || item.Model}
                />
              </label>
              <Button disabled={save.isPending} type='submit'>
                {t('Save mapping')}
              </Button>
            </form>
            {item.matches.length > 0 && (
              <div className='space-y-2'>
                <p>{t('Possible duplicates')}</p>
                <NativeSelect
                  className='w-full'
                  aria-label={t('Possible duplicates')}
                  value={parent}
                  onChange={(e) => setParent(Number(e.target.value))}
                >
                  {item.matches.map((g) => (
                    <NativeSelectOption key={g.ID} value={g.ID}>
                      #{g.ID} {g.Name}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
                <div className='flex flex-wrap gap-2'>
                  <Button
                    disabled={save.isPending || !parent}
                    onClick={() =>
                      save.mutate({
                        Action: 'link',
                        ID: group.ID,
                        ParentID: parent,
                      })
                    }
                  >
                    {t('Link history')}
                  </Button>
                  <Button
                    variant='outline'
                    disabled={save.isPending}
                    onClick={() =>
                      save.mutate({
                        Action: 'distinct',
                        ID: group.ID,
                        ParentID: parent,
                      })
                    }
                  >
                    {t('Keep separate')}
                  </Button>
                </div>
              </div>
            )}
            <Button
              variant='outline'
              disabled={save.isPending}
              onClick={() =>
                save.mutate({
                  Action: 'archive',
                  ID: group.ID,
                  Archived: !group.Archived,
                })
              }
            >
              {group.Archived ? t('Restore') : t('Archive')}
            </Button>
          </>
        )}
      </div>
    </Dialog>
  )
}
