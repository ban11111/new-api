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
import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { PasswordInput } from '@/components/password-input'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Field, FieldLabel, FieldGroup } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  getBalanceWallet,
  getPlatformBalance,
  submitBalanceWallet,
} from '../../api'
import {
  walletSchema,
  type WalletConfig,
  type WalletSettings,
  type WalletResult,
} from '../../lib/balance-wallet'
import { formatChannelBalanceAmount } from '../../lib/channel-balance'
import { isChannelEnabled } from '../../lib/channel-utils'
import type { Channel } from '../../types'

type Props = {
  platform?: boolean
  channel: Channel
  onSaved: (r: WalletResult | null) => void
}

function WalletForm({
  channel,
  onSaved,
  data,
}: Props & { data: WalletSettings }) {
  const { t, i18n } = useTranslation()
  const [confirm, setConfirm] = useState(false)
  const form = useForm<WalletConfig>({
    resolver: zodResolver(walletSchema),
    defaultValues: data.config,
  })
  const { register, watch, setValue } = form
  const mode = watch('mode')
  const dedicated = watch('dedicated')
  const disable = watch('auto_disable')
  const convert = watch('currency') === 'credits_to_cny'
  const custom = mode === 'custom'
  const editable = custom || mode === 'usage'
  const base = URL.parse(channel.base_url ?? '')
  const source = base?.protocol === 'https:' ? base.origin : ''
  const isPanshi = source === 'https://api.panshiapi.com'
  const options = data.wallets.filter((w) => w.owner_id !== channel.id)
  const linked = options.find((w) => w.id === watch('wallet_id'))
  const platform = !!data.origin
  const ownsShared =
    !platform && data.members.length > 1 && data.config.mode !== 'shared'
  const multi = channel.channel_info.is_multi_key
  const [feedback, setFeedback] = useState('')
  const [passed, setPassed] = useState(false)
  const change = () => {
    setPassed(false)
    setFeedback('')
    mutation.reset()
  }
  // Never retain the token in a query key, mutation variables or browser storage.
  const mutation = useMutation({
    mutationFn: (save: boolean) =>
      submitBalanceWallet(channel.id, form.getValues(), save, data.origin),
    gcTime: 0,
    retry: false,
    meta: { errorToast: false },
    onSuccess: (res, save) => {
      if (save) {
        form.resetField('token')
        onSaved(res)
        return
      }
      if (res) {
        setFeedback(
          !isChannelEnabled(channel)
            ? t('Test successful')
            : formatChannelBalanceAmount(res.amount, res.currency, {
                locale: toIntlLocale(i18n.resolvedLanguage || i18n.language),
                digitsSmall: 4,
                digitsLarge: 2,
              })
        )
        setPassed(true)
      }
    },
    onError: () => {
      setPassed(false)
      setFeedback('')
    },
  })
  const save = form.handleSubmit(
    () => {
      if (editable && !passed) return
      if (
        ownsShared ||
        disable ||
        (data.config.dedicated && (!dedicated || !editable))
      ) {
        setConfirm(true)
        return
      }
      mutation.mutate(true)
    },
    () => setFeedback(t('Invalid balance settings'))
  )
  const test = form.handleSubmit(
    () => mutation.mutate(false),
    () => setFeedback(t('Invalid balance settings'))
  )
  const busy = mutation.isPending
  const blocked =
    busy ||
    (editable && !passed) ||
    (mode === 'shared' && !linked) ||
    (mode === 'default' && data.config.mode === 'default')
  const members = data.members.map((id) => `#${id}`).join(' · ')
  const currencyField = (
    <Field>
      <FieldLabel htmlFor='wallet-unit'>
        {platform ? t('Balance currency') : t('Display unit')}
      </FieldLabel>
      <NativeSelect id='wallet-unit' {...register('currency')}>
        <NativeSelectOption value='CNY'>CNY · ¥ 1∶1</NativeSelectOption>
        <NativeSelectOption value='USD'>
          USD · {t('Site rate')}
        </NativeSelectOption>
        <NativeSelectOption value='credits'>{t('Credits')}</NativeSelectOption>
        <NativeSelectOption value='credits_to_cny'>
          {t('Credits → CNY')}
        </NativeSelectOption>
      </NativeSelect>
    </Field>
  )
  return (
    <>
      <form
        onSubmit={save}
        onChange={change}
        autoComplete='off'
        className='space-y-2'
      >
        {platform && (
          <div className='space-y-1 text-xs'>
            <div className='flex min-w-0 items-center justify-between gap-2'>
              <strong className='truncate text-sm' title={data.origin}>
                {data.origin}
              </strong>
              <span className='shrink-0'>
                {t('Channels')} ·{' '}
                {formatNumber(
                  data.members.length,
                  toIntlLocale(i18n.resolvedLanguage || i18n.language)
                )}
              </span>
            </div>
            <p className='text-muted-foreground'>
              {t(
                'Each channel uses its own key. Wallet overrides take priority.'
              )}
            </p>
            {members && (
              <p className='text-muted-foreground max-h-12 overflow-auto break-words'>
                {members}
              </p>
            )}
          </div>
        )}
        <fieldset disabled={busy} className='min-w-0'>
          <FieldGroup className='grid grid-cols-2 gap-x-3 gap-y-2 sm:landscape:grid-cols-4 [&_[data-slot=field]]:min-w-0 [&_[data-slot=field]]:gap-1 [&_[data-slot=native-select-wrapper]]:w-full pointer-coarse:[&_input]:min-h-11 [&_select]:min-h-9 pointer-coarse:[&_select]:min-h-11'>
            <Field className={editable ? '' : 'col-span-2'}>
              <FieldLabel htmlFor='wallet-mode'>{t('Query method')}</FieldLabel>
              <NativeSelect
                id='wallet-mode'
                {...register('mode', {
                  onChange: (event) => {
                    if (event.target.value === 'usage') {
                      setValue('field', 'remaining')
                      setValue('auth', 'bearer')
                      if (!platform && !convert) {
                        setValue(
                          'currency',
                          isPanshi ||
                            source === 'https://kumoapi.com' ||
                            source === 'https://tntapi.com'
                            ? 'CNY'
                            : 'USD'
                        )
                      }
                    }
                    if (multi) setValue('dedicated', true)
                    setValue('token', '')
                  },
                })}
              >
                <NativeSelectOption
                  value='default'
                  disabled={
                    ownsShared ||
                    (platform &&
                      !data.config.revision &&
                      data.config.mode !== 'default')
                  }
                >
                  {platform ? t('Automatic') : t('Channel default')}
                </NativeSelectOption>
                <NativeSelectOption value='usage' title={t('Panshi / Sub2API')}>
                  {isPanshi ? t('Panshi') : 'Sub2API'}
                </NativeSelectOption>
                <NativeSelectOption value='custom'>
                  {t('Custom')}
                </NativeSelectOption>
                {options.length > 0 && (
                  <NativeSelectOption value='shared' disabled={ownsShared}>
                    {t('Shared wallet')}
                  </NativeSelectOption>
                )}
              </NativeSelect>
            </Field>
            {editable && (
              <>
                {platform ? (
                  currencyField
                ) : (
                  <Field>
                    <FieldLabel htmlFor='wallet-name'>
                      {t('Wallet name')}
                    </FieldLabel>
                    <Input
                      id='wallet-name'
                      placeholder={t('Blank for private')}
                      maxLength={80}
                      required={ownsShared}
                      {...register('name')}
                    />
                  </Field>
                )}
                {custom ? (
                  <Field className='col-span-2'>
                    <FieldLabel htmlFor='wallet-url'>
                      {t('Balance URL')}
                    </FieldLabel>
                    <Input
                      id='wallet-url'
                      type='url'
                      autoComplete='off'
                      maxLength={2048}
                      required
                      placeholder={platform ? `${data.origin}/…` : 'https://…'}
                      {...register('url')}
                    />
                  </Field>
                ) : (
                  <div className='bg-muted col-span-2 flex min-w-0 items-center gap-2 rounded-lg px-3 py-2 text-xs sm:landscape:col-span-1 sm:landscape:flex-col sm:landscape:justify-center sm:landscape:gap-0 sm:landscape:px-0 sm:landscape:py-1'>
                    <span className='font-medium'>GET</span>
                    <code className='min-w-0 break-all'>
                      {platform
                        ? '/v1/usage → remaining'
                        : `${source}/v1/usage`}
                    </code>
                  </div>
                )}
                {!platform && (
                  <Field>
                    <FieldLabel htmlFor='wallet-key'>
                      {t('Credential')}
                    </FieldLabel>
                    <NativeSelect
                      id='wallet-key'
                      value={dedicated ? 'separate' : 'reuse'}
                      onChange={(e) => {
                        setValue('dedicated', e.target.value === 'separate')
                        setValue('token', '')
                      }}
                    >
                      <NativeSelectOption value='reuse' disabled={multi}>
                        {t('Channel key')}
                      </NativeSelectOption>
                      <NativeSelectOption value='separate'>
                        {t('Separate token')}
                      </NativeSelectOption>
                    </NativeSelect>
                  </Field>
                )}
                {custom && (
                  <Field>
                    <FieldLabel htmlFor='wallet-auth'>
                      {t('Authentication')}
                    </FieldLabel>
                    <NativeSelect id='wallet-auth' {...register('auth')}>
                      <NativeSelectOption value='bearer'>
                        Bearer
                      </NativeSelectOption>
                      <NativeSelectOption value='x-api-key'>
                        x-api-key
                      </NativeSelectOption>
                      <NativeSelectOption value='api-key'>
                        api-key
                      </NativeSelectOption>
                    </NativeSelect>
                  </Field>
                )}
                {dedicated && (
                  <Field className='col-span-2'>
                    <FieldLabel className='sr-only' htmlFor='wallet-token'>
                      {t('Balance token')}
                    </FieldLabel>
                    <PasswordInput
                      id='wallet-token'
                      autoComplete='new-password'
                      maxLength={8192}
                      spellCheck={false}
                      placeholder={
                        data.config.dedicated
                          ? t('Leave blank to keep the current token')
                          : t('Balance token')
                      }
                      {...register('token')}
                    />
                  </Field>
                )}
                {custom && (
                  <Field>
                    <FieldLabel htmlFor='wallet-field'>
                      {t('Balance field')}
                    </FieldLabel>
                    <Input
                      id='wallet-field'
                      placeholder='data.balance'
                      required
                      maxLength={160}
                      {...register('field')}
                    />
                  </Field>
                )}
                {!platform && currencyField}
                {convert && (
                  <Field
                    className={
                      platform ? 'col-span-2 sm:landscape:col-span-1' : ''
                    }
                    data-invalid={!!form.formState.errors.credits_per_cny}
                  >
                    <FieldLabel htmlFor='wallet-rate'>
                      {t('Credits per ¥1')}
                    </FieldLabel>
                    <Input
                      id='wallet-rate'
                      type='number'
                      inputMode='decimal'
                      step='any'
                      placeholder='10'
                      required
                      aria-invalid={!!form.formState.errors.credits_per_cny}
                      {...register('credits_per_cny', {
                        valueAsNumber: true,
                        shouldUnregister: true,
                      })}
                    />
                    {form.formState.errors.credits_per_cny && (
                      <p role='alert' className='text-destructive text-xs'>
                        {t('Enter a positive number')}
                      </p>
                    )}
                  </Field>
                )}
                {!platform && (
                  <>
                    <Field>
                      <FieldLabel htmlFor='wallet-interval'>
                        {t('Refresh interval')}
                      </FieldLabel>
                      <NativeSelect
                        id='wallet-interval'
                        {...register('interval', { valueAsNumber: true })}
                      >
                        <NativeSelectOption value={0}>
                          {t('Manual only')}
                        </NativeSelectOption>
                        {[10, 30, 60].map((n) => (
                          <NativeSelectOption key={n} value={n}>
                            {t('Every {{n}} min', { n })}
                          </NativeSelectOption>
                        ))}
                      </NativeSelect>
                    </Field>
                    <Field
                      orientation='horizontal'
                      className='min-h-11 self-end'
                    >
                      <Checkbox
                        id='wallet-auto'
                        checked={disable}
                        onCheckedChange={(v) => {
                          change()
                          setValue('auto_disable', v)
                        }}
                      />
                      <FieldLabel
                        htmlFor='wallet-auto'
                        className='min-h-10 text-xs'
                      >
                        {t('Disable when empty')}
                      </FieldLabel>
                    </Field>
                  </>
                )}
              </>
            )}
            {mode === 'shared' && (
              <Field className='col-span-2'>
                <FieldLabel htmlFor='wallet-link'>
                  {t('Shared wallet')}
                </FieldLabel>
                <NativeSelect
                  id='wallet-link'
                  {...register('wallet_id', { valueAsNumber: true })}
                >
                  <NativeSelectOption value={0} disabled>
                    {t('Select a wallet')}
                  </NativeSelectOption>
                  {options.map((w) => (
                    <NativeSelectOption key={w.id} value={w.id}>
                      {w.name} · #{w.owner_id}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
                {linked && (
                  <div className='text-muted-foreground text-xs'>
                    {t('Settings managed by channel #{{id}}', {
                      id: linked.owner_id,
                    })}{' '}
                    ·{' '}
                    {linked.interval
                      ? t('Every {{n}} min', { n: linked.interval })
                      : t('Manual only')}
                  </div>
                )}
              </Field>
            )}
          </FieldGroup>
        </fieldset>
        <div className='flex flex-col gap-2 sm:landscape:flex-row sm:landscape:items-center'>
          {!platform && data.members.length > 1 && (
            <p className='text-muted-foreground max-h-12 overflow-auto text-xs break-words sm:landscape:flex-1'>
              {t('Linked channels')} · {members}
            </p>
          )}
          {mutation.isError && (
            <p role='alert' className='text-destructive text-sm break-words'>
              {getServerErrorMessage(
                mutation.error,
                t('Failed to query balance')
              )}
            </p>
          )}
          {feedback && (
            <p role='status' className='text-sm'>
              {passed ? `${t('Test successful')} · ` : ''}
              {feedback}
            </p>
          )}
          <div className='flex gap-2 sm:landscape:ml-auto sm:landscape:min-w-[45%]'>
            {editable && (
              <Button
                type='button'
                variant='outline'
                className='h-auto min-h-9 flex-1 px-2 whitespace-normal pointer-coarse:min-h-11'
                disabled={busy}
                onClick={test}
              >
                {busy && !mutation.variables
                  ? t('Querying...')
                  : t('Test query')}
              </Button>
            )}
            <Button
              type='submit'
              className='h-auto min-h-9 flex-1 px-2 whitespace-normal pointer-coarse:min-h-11'
              disabled={blocked}
            >
              {busy && mutation.variables ? t('Saving...') : t('Save settings')}
            </Button>
          </div>
        </div>
      </form>
      <ConfirmDialog
        open={confirm}
        onOpenChange={setConfirm}
        title={t('Save settings')}
        desc={
          <>
            {t('This replaces the current balance settings.')} {members}
            {disable && editable && (
              <p>
                {t(
                  'Channels with automatic disabling enabled may stop when the wallet is empty.'
                )}
              </p>
            )}
          </>
        }
        handleConfirm={() => {
          setConfirm(false)
          mutation.mutate(true)
        }}
      />
    </>
  )
}

export function BalanceWalletSettings(props: Props) {
  const { t } = useTranslation()
  const q = useQuery({
    queryKey: [
      props.platform ? 'platform-balance' : 'balance-wallet',
      props.channel.id,
    ],
    queryFn: () =>
      props.platform
        ? getPlatformBalance(props.channel.id)
        : getBalanceWallet(props.channel.id),
    gcTime: 0,
    refetchOnWindowFocus: false,
    retry: false,
    meta: { errorToast: false },
  })
  if (q.isLoading) return <LoadingState message={t('Loading...')} />
  if (!q.data) {
    return (
      <ErrorState
        title={t('Balance settings')}
        description={getServerErrorMessage(q.error)}
        onRetry={() => void q.refetch()}
      />
    )
  }
  return <WalletForm {...props} data={q.data} />
}
