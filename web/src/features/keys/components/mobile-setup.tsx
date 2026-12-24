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
import { Link } from '@tanstack/react-router'
import { ChevronRight, KeyRound, Plus, Search } from 'lucide-react'
import { useState, useRef } from 'react'
import { useTranslation } from 'react-i18next'

import { DateTimePicker } from '@/components/datetime-picker'
import { ErrorState } from '@/components/error-state'
import { Main } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { useApiInfo } from '@/features/dashboard/hooks/use-status-data'
import { useMediaQuery } from '@/hooks'
import { useStatus } from '@/hooks/use-status'
import { getUserGroups } from '@/lib/api'
import { formatQuotaWithCurrency, getCurrencyLabel } from '@/lib/currency'
import { formatNumber } from '@/lib/format'
import {
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { type DashboardUserId, useAuthStore } from '@/stores/auth-store'

import {
  createApiKey,
  getApiKeys,
  getTokenAutoGroups,
  searchApiKeys,
} from '../api'
import { getApiKeyFormDefaultValues, transformFormDataToPayload } from '../lib'
import { validKeyNameLength } from '../lib/api-key-form'
import { keyGroupChoices, mobileKeyIssue } from '../lib/mobile-setup'
import { useApiKeyName } from '../lib/use-api-key-name'
import type { ApiKey, ConnectionKey } from '../types'
import { MobileImport } from './dialogs/mobile-import'
import { KeyGroupPicker } from './key-group-picker'

type Draft = {
  customName?: string
  groups: string[]
  expires?: Date
  quota: string
}
type Choice = ReturnType<typeof keyGroupChoices>[number]
type Selected = ConnectionKey & { groups: string[]; tail?: string }

function CreateMobileKey({
  draft,
  existingKeys,
  options,
  maxGroups,
  onCreated,
  onCancel,
  onUncertain,
}: {
  draft?: Draft
  existingKeys?: ApiKey[]
  options: Choice[]
  maxGroups: number
  onCreated: (key: Selected) => void
  onCancel?: () => void
  onUncertain: (draft: Draft) => void
}) {
  const { t } = useTranslation()
  const suggestion = useApiKeyName(true, existingKeys)
  const [customName, setName] = useState<string | undefined>(draft?.customName)
  const name = customName ?? suggestion.name
  const [groups, setGroups] = useState(draft?.groups ?? [options[0].value])
  const [expires, setExpires] = useState<Date | undefined>(draft?.expires)
  const [quota, setQuota] = useState(draft?.quota ?? '')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const busy = useRef(false)
  const validName = name.trim() && validKeyNameLength(name)
  const data = transformFormDataToPayload({
    ...getApiKeyFormDefaultValues(),
    name: name.trim(),
    group: groups.length === 1 ? groups[0] : 'auto',
    auto_groups_mode: 'custom',
    auto_groups: groups,
    allow_user_quota_query: false,
    unlimited_quota: !quota,
    remain_quota_dollars: Number(quota),
    expired_time: expires ?? null,
  })
  const valid =
    validName &&
    (!expires || expires.getTime() > Date.now()) &&
    (!quota ||
      (Number.isSafeInteger(data.remain_quota) && data.remain_quota > 0))
  async function create() {
    if (!valid || busy.current) return
    busy.current = true
    setSaving(true)
    setError('')
    try {
      const result = await createApiKey({
        ...data,
        return_summary: true,
        default_name: customName === undefined ? suggestion.base : undefined,
      })
      if (!result.success) {
        setError(getServerErrorMessage(result, t('Failed to create API key')))
        return
      }
      if (!result.data?.id) {
        onUncertain({ customName, groups, expires, quota })
        return
      }
      onCreated({
        id: result.data.id,
        name: result.data.name ?? data.name,
        tail: result.data.key_tail,
        groups,
      })
    } catch {
      onUncertain({ customName, groups, expires, quota })
    } finally {
      busy.current = false
      setSaving(false)
    }
  }
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault()
        void create()
      }}
    >
      <fieldset
        disabled={saving}
        className='grid min-w-0 gap-3 [@media(max-height:600px)]:gap-1.5'
      >
        <label className='grid gap-1 text-sm font-medium'>
          {t('Key name')}
          <Input
            className='min-h-10'
            placeholder={suggestion.loading ? t('Loading...') : t('Key name')}
            value={name}
            onChange={(e) => setName(e.target.value)}
            required
          />
        </label>
        {suggestion.failed && !name && (
          <p role='status' className='text-sm'>
            {t('Could not suggest a name. Enter one or retry.')}{' '}
            <Button
              type='button'
              variant='link'
              onClick={() => void suggestion.retry()}
            >
              {t('Retry')}
            </Button>
          </p>
        )}
        {!validName && name.trim() && (
          <p role='alert'>
            {t(
              'Use up to 50 bytes for the key name (about 16 Chinese characters).'
            )}
          </p>
        )}
        <KeyGroupPicker
          options={options}
          value={groups}
          onChange={setGroups}
          maxGroups={maxGroups}
        />
        <details className='rounded-xl border px-3 text-sm'>
          <summary className='cursor-pointer py-3 font-medium'>
            {t('Advanced Settings')}
            <span className='text-muted-foreground ml-2 font-normal'>
              {expires ? t('Expiration Time') : t('Never expires')} ·{' '}
              {quota
                ? formatQuotaWithCurrency(data.remain_quota)
                : t('No per-key limit')}
            </span>
          </summary>
          <div className='grid gap-3 pb-3'>
            <label className='grid gap-1'>
              {t('Quota ({{currency}})', { currency: getCurrencyLabel() })}
              <Input
                type='number'
                step='any'
                min='0'
                placeholder={t('Unlimited')}
                value={quota}
                onChange={(e) => setQuota(e.target.value)}
              />
            </label>
            <div>
              {t('Expiration Time')}
              <DateTimePicker
                value={expires}
                onChange={setExpires}
                placeholder={t('Never expires')}
              />
            </div>
          </div>
        </details>
        {!valid && validName && (
          <p role='alert'>
            {t(
              'Use a positive limit and a future expiry, or leave them blank.'
            )}
          </p>
        )}
        <p className='text-muted-foreground text-sm'>
          {t('This key spends your account balance. Keep it private.')}
        </p>
        {error && <p role='alert'>{error}</p>}
        <div className='flex gap-2'>
          {onCancel && (
            <Button
              type='button'
              className='min-h-11'
              variant='outline'
              onClick={onCancel}
            >
              {t('Back')}
            </Button>
          )}
          <Button
            className='min-h-11 flex-1'
            type='submit'
            disabled={!valid || saving}
          >
            {saving ? t('Saving...') : t('Create and continue')}
            <ChevronRight />
          </Button>
        </div>
      </fieldset>
    </form>
  )
}

export function MobileSetup() {
  const user = useAuthStore((s) => s.auth.user)
  return (
    <MobileFlow
      key={user?.id}
      userId={user?.id}
      inherited={user?.group ?? ''}
    />
  )
}

function MobileFlow({
  userId,
  inherited,
}: {
  userId?: DashboardUserId
  inherited: string
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const status = useStatus()
  const { defaultBaseUrl } = useApiInfo()
  const landscape = useMediaQuery('(max-height: 500px)')
  const short = useMediaQuery('(max-height: 740px)')
  const portraitSize = short ? 3 : 5
  const pageSize = landscape ? 2 : portraitSize
  const [offset, setOffset] = useState(0)
  const page = Math.floor(offset / pageSize) + 1
  const [term, setTerm] = useState('')
  const [keyword, setKeyword] = useState('')
  const [creating, setCreating] = useState(false)
  const [selected, setSelected] = useState<Selected>()
  const [draft, setDraft] = useState<Draft>()
  const uncertain = !!draft
  const query = useQuery({
    queryKey: ['mobile-keys', userId, page, pageSize, keyword],
    // A keyboard or orientation change can resize the list while the form is open.
    // Keep the current form mounted, without carrying results across searches.
    placeholderData: (previous, previousQuery) =>
      previousQuery &&
      previousQuery.queryKey[1] === userId &&
      previousQuery.queryKey[4] === keyword &&
      previousQuery.queryKey[3] !== pageSize
        ? previous
        : undefined,
    queryFn: async () => {
      const res = requireServerSuccess(
        keyword
          ? await searchApiKeys({
              keyword,
              containsName: true,
              p: page,
              size: pageSize,
            })
          : await getApiKeys({ p: page, size: pageSize })
      )
      if (
        !Array.isArray(res.data?.items) ||
        !Number.isSafeInteger(res.data.total)
      ) {
        throw new Error()
      }
      return res.data
    },
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const lines = useQuery({
    queryKey: ['mobile-lines', userId],
    queryFn: async () => {
      const groups = requireServerSuccess(await getUserGroups()).data ?? {}
      const options = keyGroupChoices(
        Object.entries(groups).map(([value, g]) => ({
          value,
          label: g.display_name || value,
        }))
      )
      const auto = Object.hasOwn(groups, 'auto')
        ? requireServerSuccess(await getTokenAutoGroups()).data
        : null
      return { options, max: auto?.max_count || 1 }
    },
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const options = lines.data?.options ?? []
  function labels(groups: string[]) {
    return groups
      .map((g) =>
        g === 'auto'
          ? t('Automatic routing')
          : options.find((o) => o.value === g)?.label || g || t('Default line')
      )
      .join(' · ')
  }
  function keyGroups(k: ApiKey) {
    return k.group === 'auto' && k.auto_groups?.length
      ? k.auto_groups
      : [k.group || inherited]
  }
  const total = query.data?.total ?? 0
  const first = !keyword && total === 0 && !uncertain
  const create = creating || first
  const loading =
    (!selected && query.isPending) ||
    (create && !selected && lines.isPending) ||
    status.loading ||
    status.isPlaceholderData
  const failed = (!selected && query.isError) || status.error || !status.status
  const refresh = () => {
    void client.invalidateQueries({ queryKey: ['mobile-keys', userId] })
    void client.invalidateQueries({ queryKey: ['keys'] })
  }
  function changeKey() {
    setSelected(undefined)
    setCreating(false)
    refresh()
  }
  function resetList() {
    setSelected(undefined)
    setCreating(false)
    setTerm('')
    setKeyword('')
    setOffset(0)
    refresh()
  }
  let content
  if (loading) {
    content = <LoadingState inline message={t('Loading...')} />
  } else if (failed) {
    content = (
      <ErrorState
        title={t('Failed to load API keys')}
        onRetry={() => {
          void query.refetch()
          void lines.refetch()
          void client.invalidateQueries({ queryKey: STATUS_QUERY_KEY })
        }}
      />
    )
  } else if (selected) {
    content = (
      <>
        <div className='bg-muted/50 flex min-w-0 items-center gap-3 rounded-xl border p-3 [@media(max-height:500px)]:py-1'>
          <KeyRound className='text-primary size-5 shrink-0' />
          <div className='min-w-0 flex-1 text-sm wrap-anywhere'>
            <strong>{selected.name}</strong>
            {selected.tail && (
              <span className='text-muted-foreground ml-1 text-xs'>
                ••••{selected.tail}
              </span>
            )}
            <p className='text-muted-foreground'>{labels(selected.groups)}</p>
          </div>
          <Button variant='outline' className='min-h-10' onClick={changeKey}>
            {t('Change')}
          </Button>
        </div>
        <MobileImport
          key={selected.id}
          tokenId={selected.id}
          baseUrl={defaultBaseUrl}
          setup
          onChangeKey={changeKey}
        />
      </>
    )
  } else if (create) {
    content = (
      <>
        {first && (
          <h2 className='text-muted-foreground text-sm'>
            {t('Create your first API key')}
          </h2>
        )}
        {options.length ? (
          <CreateMobileKey
            draft={draft}
            key={JSON.stringify(lines.data)}
            existingKeys={
              !keyword && query.data?.items.length === total
                ? query.data.items
                : undefined
            }
            options={options}
            maxGroups={lines.data?.max ?? 1}
            onCreated={(key) => {
              setSelected(key)
              setCreating(false)
              setDraft(undefined)
              refresh()
            }}
            onCancel={first ? undefined : changeKey}
            onUncertain={(values) => {
              setDraft(values)
              resetList()
            }}
          />
        ) : (
          <>
            <ErrorState
              title={
                lines.isError
                  ? t('Could not load model groups.')
                  : t('No available models')
              }
              onRetry={() => void lines.refetch()}
            />
            {!first && (
              <Button variant='outline' onClick={changeKey}>
                {t('Back')}
              </Button>
            )}
          </>
        )}
      </>
    )
  } else {
    content = (
      <>
        {uncertain && (
          <div className='grid gap-2'>
            <p role='alert'>
              {t(
                'Creation was not confirmed. Check the list before trying again.'
              )}
            </p>
            <Button
              variant='outline'
              disabled={query.isFetching}
              onClick={resetList}
            >
              {query.isFetching ? t('Loading...') : t('Check again')}
            </Button>
          </div>
        )}
        <div className='flex items-center justify-between gap-2'>
          <h2 className='text-sm font-medium'>{t('Choose an API key')}</h2>
          <Button
            variant='outline'
            className='min-h-10'
            onClick={() => setCreating(true)}
          >
            <Plus />
            {uncertain ? t('Resume draft') : t('Create API Key')}
          </Button>
        </div>
        {(keyword || total > pageSize) && (
          <form
            className='flex gap-2'
            onSubmit={(e) => {
              e.preventDefault()
              setKeyword(term.trim())
              setOffset(0)
            }}
          >
            <Input
              aria-label={t('Key name')}
              value={term}
              onChange={(e) => setTerm(e.target.value)}
              placeholder={t('Key name')}
            />
            <Button type='submit' aria-label={t('Search')}>
              <Search />
            </Button>
            {keyword && (
              <Button type='button' variant='outline' onClick={resetList}>
                {t('Reset')}
              </Button>
            )}
          </form>
        )}
        <div className='grid gap-2 p-0.5 [@media(max-height:500px)]:gap-1'>
          {query.data?.items.map((k) => {
            const issue = mobileKeyIssue(k, Math.floor(Date.now() / 1000))
            const quota = k.unlimited_quota
              ? t('Unlimited')
              : formatQuotaWithCurrency(k.remain_quota)
            return (
              <Button
                key={k.id}
                variant='outline'
                disabled={!!issue}
                className='h-auto min-h-16 w-full min-w-0 justify-start gap-2 rounded-xl px-3 py-2 text-left whitespace-normal disabled:opacity-65 [@media(max-height:500px)]:min-h-12 [@media(max-height:500px)]:py-1'
                onClick={() =>
                  setSelected({
                    id: k.id,
                    name: k.name,
                    tail: k.key?.slice(-4),
                    groups: keyGroups(k),
                  })
                }
              >
                <KeyRound className='text-muted-foreground shrink-0' />
                <span className='min-w-0 flex-1 wrap-anywhere'>
                  {k.name}{' '}
                  <span className='text-muted-foreground text-xs'>
                    ••••{k.key?.slice(-4)}
                  </span>
                  <span className='text-muted-foreground mt-1 block text-xs'>
                    {labels(keyGroups(k))}
                  </span>
                </span>
                <span className='max-w-[34%] text-xs wrap-anywhere'>
                  {issue ? t(issue) : quota}
                </span>
                {!issue && <ChevronRight />}
              </Button>
            )
          })}
          {!uncertain && !query.data?.items.length && <p>{t('No results')}</p>}
        </div>
        {(page > 1 || total > pageSize) && (
          <div className='flex items-center justify-between'>
            <Button
              variant='outline'
              disabled={page <= 1}
              onClick={() => setOffset((page - 2) * pageSize)}
            >
              {t('Previous page')}
            </Button>
            {formatNumber(page)} /{' '}
            {formatNumber(Math.max(1, Math.ceil(total / pageSize)))}
            <Button
              variant='outline'
              disabled={page * pageSize >= total}
              onClick={() => setOffset(page * pageSize)}
            >
              {t('Next page')}
            </Button>
          </div>
        )}
      </>
    )
  }
  return (
    <Main className='overflow-y-auto px-4 py-3 pb-[max(.75rem,env(safe-area-inset-bottom))] sm:px-6 [@media(max-height:600px)]:pt-1'>
      <div className='mx-auto my-auto grid w-full max-w-xl grid-cols-1 gap-4 py-3 [@media(max-height:600px)]:gap-1 [@media(max-height:600px)]:py-0'>
        <div className='flex flex-wrap items-center justify-between gap-x-2'>
          <h1 className='text-xl font-semibold tracking-tight sm:text-2xl'>
            {t('Use AI on your phone')}
          </h1>
          <Button
            variant='link'
            className='min-h-10 px-0'
            render={<Link to='/keys' />}
          >
            {t('Manage API keys')}
          </Button>
        </div>
        {content}
      </div>
    </Main>
  )
}
