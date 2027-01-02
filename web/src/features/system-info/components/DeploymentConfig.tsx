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
import { useState, useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { JsonCodeEditor } from '@/components/json-code-editor'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { handleServerError } from '@/lib/handle-server-error'
import { AuthOperationError } from '@/lib/secure-verification'
import { requireServerSuccess } from '@/lib/server-error-message'

type EventRow = {
  Base: string
  Target: string
  Action: string
  Field: string
  Actor: number
  CreatedAt: string
  Status: string
}
type Overview = {
  pin: string
  fields: Record<string, string>
  protected: string[]
  events: EventRow[]
}
const endpoint = '/api/system-info/deployment'
async function overview(revision?: string) {
  const res = await api.get<{ success: boolean; data: Overview }>(endpoint, {
    params: { revision },
  })
  return requireServerSuccess(res.data).data
}
function pretty(raw: string) {
  return JSON.stringify(JSON.parse(raw), null, 2)
}
function changes(oldValue: string, next: string) {
  try {
    const a = JSON.parse(oldValue),
      b = JSON.parse(next)
    if (!b || typeof b !== 'object' || Array.isArray(a) !== Array.isArray(b)) {
      return null
    }
    return [...new Set([...Object.keys(a), ...Object.keys(b)])].filter(
      (k) => JSON.stringify(a[k]) !== JSON.stringify(b[k])
    )
  } catch {
    return null
  }
}

export function DeploymentConfig() {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button variant='outline' onClick={() => setOpen(true)}>
        {t('Deployment configuration')}
      </Button>
      {open && <Panel close={() => setOpen(false)} />}
    </>
  )
}
function Panel({ close }: { close: () => void }) {
  const { t } = useTranslation()
  const query = useQuery({
    queryKey: ['system-info', 'deployment'],
    queryFn: () => overview(),
    gcTime: 0,
    retry: false,
    refetchInterval: 5000,
  })
  if (query.data) {
    return (
      <Editor
        key={query.data.pin}
        data={query.data}
        close={close}
        refresh={() => void query.refetch()}
      />
    )
  }
  return (
    <Dialog
      open
      onOpenChange={(v) => {
        if (!v) close()
      }}
      title={t('Deployment configuration')}
    >
      {query.isError ? (
        <ErrorState
          title={t('Runtime configuration unavailable')}
          onRetry={() => void query.refetch()}
        />
      ) : (
        <LoadingState />
      )}
    </Dialog>
  )
}

function Editor({
  data,
  close,
  refresh,
}: {
  data: Overview
  close: () => void
  refresh: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [tab, setTab] = useState('files')
  const [field, setField] = useState('routes.json')
  const [draft, setDraft] = useState(() => pretty(data.fields['routes.json']))
  const [shown, show] = useState('')
  const [busy, setBusy] = useState(false)
  const [previous, setPrevious] = useState('')
  const [compare, setCompare] = useState(false)
  const verification = useSecureVerification()
  const pending = useRef<AbortController | null>(null)
  const cancel = verification.cancel
  useEffect(
    () => () => {
      pending.current?.abort()
      cancel()
    },
    [cancel]
  )
  useEffect(() => {
    if (!shown) return
    const hide = () => show('')
    const timer = setTimeout(hide, 30000)
    document.addEventListener('visibilitychange', hide)
    return () => {
      clearTimeout(timer)
      document.removeEventListener('visibilitychange', hide)
    }
  }, [shown])
  const secret = tab === 'secret'
  const history = tab === 'audit'
  const current = data.fields[field]
  const diff = secret || history ? [] : changes(current, draft)
  const latest = data.events.find((e) => e.Action === 'replace')
  const active =
    latest && ['pending', 'preparing', 'syncing'].includes(latest.Status)
  const labels: Record<string, string> = {
    'routes.json': t('Model routes'),
    'purchase.json': t('Purchase prices'),
    'procurement.json': t('Procurement rules'),
    'extra-input.json': t('Additional input rules'),
    'upstream-history.json': t('Upstream history'),
    settings: t('Service settings'),
    open: t('Registration and login'),
    ses_hosts: t('SES nodes'),
  }
  const status: Record<string, string> = {
    pending: t('Queued'),
    preparing: t('Preparing'),
    syncing: t('Syncing'),
    applied: t('Applied'),
    revealed: t('Secret viewed'),
    failed: t('Failed'),
  }
  function select(name: string, section: string) {
    setTab(section)
    setField(name)
    setDraft(data.fields[name] ? pretty(data.fields[name]) : '')
    show('')
    setPrevious('')
    setCompare(false)
  }
  async function load(e: EventRow) {
    setBusy(true)
    try {
      const old = await overview(e.Base)
      if (old.pin !== data.pin) {
        refresh()
        return
      }
      select(e.Field, 'files')
      setPrevious(e.Base)
      setDraft(pretty(old.fields[e.Field]))
    } catch (error) {
      handleServerError(error)
    } finally {
      setBusy(false)
    }
  }
  // Keep both proof and secret out of query/mutation caches.
  async function submit(action: 'replace' | 'reveal') {
    if (pending.current) return
    const controller = new AbortController()
    pending.current = controller
    setBusy(true)
    show('')
    try {
      const body = JSON.stringify({
        Base: data.pin,
        Field: field,
        Action: action,
        Value: action === 'replace' ? draft : '',
      })
      const headers: Record<string, string> = {
        'Content-Type': 'application/json',
      }
      if (secret || action === 'reveal') {
        const hash = await crypto.subtle.digest(
          'SHA-256',
          new TextEncoder().encode(body)
        )
        const digest = Array.from(new Uint8Array(hash), (v) =>
          v.toString(16).padStart(2, '0')
        ).join('')
        if (controller.signal.aborted) return
        const proof = await verification.requestVerification({
          scope: 'deployment.change',
          context: { digest },
          title:
            action === 'reveal' ? t('View secret') : t('Apply to all nodes'),
          description: `${field} · ${
            action === 'reveal'
              ? t('Hidden after 30 seconds')
              : t('Nodes will switch one at a time.')
          }`,
        })
        if (!proof || controller.signal.aborted) return
        headers['X-Security-Proof'] = proof.proof_token
      }
      const result = await api.post(endpoint, body, {
        signal: controller.signal,
        timeout: 15000,
        headers,
      })
      if (controller.signal.aborted) return
      const response = requireServerSuccess(result.data)
      if (action === 'reveal') {
        if (!document.hidden) show(response.data.value)
        return
      }
      select('', 'audit')
      refresh()
      toast.success(t('Configuration queued'))
    } catch (error) {
      if (!controller.signal.aborted) {
        handleServerError(AuthOperationError.from(error))
      }
    } finally {
      pending.current = null
      setBusy(false)
    }
  }
  const disabled = busy || !!active || (secret ? !draft.trim() : !diff?.length)
  return (
    <>
      <Dialog
        open
        initialFocus={false}
        onOpenChange={(v) => {
          if (!v) close()
        }}
        title={`${t('Deployment configuration')} · ${data.pin.slice(0, 8)}`}
        contentClassName='max-h-[calc(100dvh-env(safe-area-inset-top)-env(safe-area-inset-bottom)-1.5rem)] gap-3 [@media(max-height:480px)]:gap-1 [@media(max-height:480px)]:p-3'
        footerClassName='flex-row flex-wrap [@media(max-height:480px)]:m-0 [@media(max-height:480px)]:p-0'
        footer={
          !history && (
            <>
              {secret && (
                <Button
                  variant='outline'
                  disabled={busy}
                  onClick={() => (shown ? show('') : void submit('reveal'))}
                >
                  {shown ? t('Hide') : t('View secret')}
                </Button>
              )}
              {!secret && !!diff?.length && (
                <Button variant='outline' onClick={() => setCompare(!compare)}>
                  {compare ? t('Edit') : t('Compare')}
                </Button>
              )}
              <Button
                disabled={disabled}
                onClick={() => void submit('replace')}
              >
                {secret ? t('Replace secret') : t('Apply to all nodes')}
              </Button>
            </>
          )
        }
      >
        <div className='space-y-3 [@media(max-height:480px)]:space-y-1'>
          <Tabs
            value={tab}
            onValueChange={(v) =>
              select(
                (
                  { files: 'routes.json', secret: data.protected[0] } as Record<
                    string,
                    string
                  >
                )[v] || '',
                v
              )
            }
          >
            <TabsList className='w-full'>
              {[
                ['files', t('Rules')],
                ['secret', t('Secrets')],
                ['audit', t('History')],
              ].map(([k, label]) => (
                <TabsTrigger key={k} value={k} disabled={busy}>
                  {label}
                </TabsTrigger>
              ))}
            </TabsList>
          </Tabs>
          {latest && !history && (
            <div className='text-muted-foreground truncate text-xs'>
              {status[latest.Status]} · {latest.Field}
            </div>
          )}
          {history && (
            <div className='max-h-[55dvh] overflow-auto'>
              {!data.events.length && <p>{t('No changes yet')}</p>}
              {data.events.map((e) => (
                <div
                  className='flex items-center justify-between gap-2 border-b py-2 text-sm'
                  key={e.CreatedAt + e.Field}
                >
                  <div className='min-w-0 break-all'>
                    {e.Field} · {status[e.Status]}
                    <div className='text-muted-foreground text-xs'>
                      #{e.Actor} ·{' '}
                      {new Date(e.CreatedAt).toLocaleString(locale)} ·{' '}
                      {e.Base.slice(0, 8)} → {e.Target.slice(0, 8) || '—'}
                    </div>
                  </div>
                  {e.Status === 'applied' && data.fields[e.Field] && (
                    <Button
                      size='sm'
                      variant='outline'
                      disabled={busy}
                      onClick={() => void load(e)}
                    >
                      {t('Load previous')}
                    </Button>
                  )}
                </div>
              ))}
            </div>
          )}
          {!history && (
            <NativeSelect
              aria-label={t('Configuration item')}
              className='w-full min-w-0'
              value={field}
              disabled={busy}
              onChange={(e) => select(e.target.value, tab)}
            >
              {(secret ? data.protected : Object.keys(data.fields)).map((k) => (
                <NativeSelectOption key={k} value={k}>
                  {labels[k] || k}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          )}
          {secret && (
            <>
              <Input
                aria-label={t('New secret')}
                placeholder={t('New secret')}
                type='password'
                autoComplete='new-password'
                value={draft}
                disabled={busy}
                onChange={(e) => setDraft(e.target.value)}
              />
              <p className='text-muted-foreground text-xs'>
                {t('Nodes will switch one at a time.')}{' '}
                {field === 'SESSION_SECRET' &&
                  t('Users will need to sign in again.')}
                {field.endsWith('.client') &&
                  t('Enter client ID and secret separated by a space.')}
                {field.endsWith('.json') &&
                  !field.includes('alert') &&
                  t('Enter the complete JSON object.')}
              </p>
              {shown && (
                <div className='max-h-32 overflow-auto rounded border p-2 font-mono text-sm break-all whitespace-pre-wrap'>
                  {shown}
                </div>
              )}
            </>
          )}
          {!secret && !history && (
            <>
              {previous && (
                <p className='text-xs'>
                  {t('Load previous')} · {previous.slice(0, 8)}
                </p>
              )}
              {compare ? (
                <pre className='max-h-[36dvh] overflow-auto text-xs break-all whitespace-pre-wrap'>
                  {diff
                    ?.map((k) =>
                      [
                        k,
                        `− ${JSON.stringify(JSON.parse(current)[k])}`,
                        `+ ${JSON.stringify(JSON.parse(draft)[k])}`,
                      ].join('\n')
                    )
                    .join('\n\n')}
                </pre>
              ) : (
                <JsonCodeEditor
                  key={field + previous}
                  value={draft}
                  onChange={setDraft}
                  disabled={busy}
                  ariaLabel={t('Configuration item')}
                  heightClassName='h-[clamp(5rem,calc(100dvh-23rem),22rem)] [@media(max-height:480px)]:h-[22dvh]'
                />
              )}
            </>
          )}
        </div>
      </Dialog>
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
