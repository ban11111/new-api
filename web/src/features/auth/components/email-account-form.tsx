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
import { Link, useNavigate } from '@tanstack/react-router'
import { Loader2 } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import type { z } from 'zod'

import { PasswordInput } from '@/components/password-input'
import { Turnstile } from '@/components/turnstile'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { useCountdown } from '@/hooks/use-countdown'
import { getServerMessage } from '@/lib/server-error-message'

import {
  completeEmailAccount,
  requestAccountEmail,
  type EmailIntent,
  type HostedForm,
} from '../api'
import { useAuthRedirect } from '../hooks/use-auth-redirect'
import { useLegalConsent } from '../hooks/use-legal-consent'
import { useTurnstile } from '../hooks/use-turnstile'
import { emailAccountSchema, managedAccountSchema } from '../lib/email-account'
import { hostedProviderNames } from '../lib/oauth'
import { saveAffiliateCode } from '../lib/storage'
import type { SystemStatus } from '../types'
import { LegalConsent } from './legal-consent'
import { OAuthProviders } from './oauth-providers'

type Values = z.infer<typeof emailAccountSchema>
type Props = { intent: EmailIntent; status: SystemStatus; hosted?: HostedForm }

export function EmailAccountForm(props: Props) {
  const { t } = useTranslation()
  const hosted = props.hosted
  const navigate = useNavigate()
  const signup = props.intent === 'register'
  const { handleLoginResult, redirectToLogin } = useAuthRedirect()
  const legal = useLegalConsent(signup ? props.status : null)
  const agreed = legal.field.checked
  const [address, setAddress] = useState('')
  const trusted = Boolean(
    hosted?.managed && address && address.toLowerCase() === hosted.email
  )
  const [factor, setFactor] = useState(false)
  const [busy, setBusy] = useState(false)
  const pending = useRef(false)
  const [failure, setFailure] = useState('')
  const [widget, setWidget] = useState(0)
  const { isActive, secondsLeft, start } = useCountdown({ initialSeconds: 60 })
  const {
    isTurnstileEnabled,
    turnstileSiteKey,
    turnstileToken,
    setTurnstileToken,
    validateTurnstile,
  } = useTurnstile()
  const form = useForm<Values>({
    resolver: zodResolver(trusted ? managedAccountSchema : emailAccountSchema),
    defaultValues: {
      email: hosted?.email ?? '',
      password: '',
      code: '',
      second_factor: '',
    },
  })
  const { setFocus } = form
  useEffect(() => {
    if (signup) {
      const aff = new URLSearchParams(window.location.search).get('aff')?.trim()
      if (aff) saveAffiliateCode(aff)
    }
  }, [signup])
  useEffect(() => {
    if (factor) setFocus('second_factor')
    else if (address) setFocus(trusted ? 'password' : 'code')
    else setFocus('email')
  }, [address, factor, setFocus, trusted])

  const editedEmail = form.watch('email').trim().toLowerCase()
  const alreadyVerified = Boolean(
    hosted?.managed && editedEmail === hosted.email && editedEmail
  )
  const canSend =
    !busy && (alreadyVerified || !isTurnstileEnabled || !!turnstileToken)
  async function send() {
    if (
      pending.current ||
      !canSend ||
      !legal.validate() ||
      (!alreadyVerified && !validateTurnstile())
    ) {
      return
    }
    pending.current = true
    setFailure('')
    try {
      if (!(await form.trigger('email', { shouldFocus: true }))) return
      const email = form.getValues('email').trim()
      if (alreadyVerified) {
        setAddress(email)
        return
      }
      setBusy(true)
      const res = await requestAccountEmail(
        props.intent,
        email,
        agreed || Boolean(hosted && !legal.required),
        turnstileToken,
        hosted
      )
      if (!res.success) {
        setFailure(getServerMessage(res) ?? t('Please try again later.'))
        return
      }
      form.setValue('code', '')
      form.setValue('second_factor', '')
      form.clearErrors()
      setFactor(false)
      setAddress(email)
      start()
      if (address) toast.success(t('Check your inbox for a new code.'))
    } catch {
      setFailure(t('Please try again later.'))
    } finally {
      setTurnstileToken('')
      setWidget((v) => v + 1)
      setBusy(false)
      pending.current = false
    }
  }
  async function complete(values: Values, skipPassword = false) {
    if (pending.current || !address) return
    pending.current = true
    setBusy(true)
    setFailure('')
    try {
      const res = await completeEmailAccount(
        props.intent,
        {
          ...values,
          email: address,
          agreed: agreed || Boolean(hosted && !legal.required),
        },
        hosted,
        skipPassword
      )
      if (res.code === 'RECOVERY_FACTOR_REQUIRED') {
        if (factor) {
          setFailure(t('Verification code is incorrect or has expired'))
        }
        form.setValue('second_factor', '')
        setFactor(true)
        return
      }
      if (!res.success) {
        setFailure(getServerMessage(res) ?? t('Please try again later.'))
        setFactor(false)
        return
      }
      form.reset()
      if (
        hosted &&
        res.data &&
        'action' in res.data &&
        res.data.action === 'existing'
      ) {
        await navigate({
          to: '/sign-in',
          search: { redirect: '/security' },
          replace: true,
        })
        return
      }
      if (signup) await handleLoginResult(res.data)
      else {
        toast.success(t('Your password has been reset. Sign in again.'))
        redirectToLogin()
      }
    } catch {
      setFailure(t('Please try again later.'))
    } finally {
      pending.current = false
      setBusy(false)
    }
  }
  async function skip() {
    if (!hosted || !address || busy || pending.current) return
    if (!trusted && !(await form.trigger('code', { shouldFocus: true }))) return
    await complete({ ...form.getValues(), password: '' }, true)
  }
  function edit() {
    form.reset({ email: address, password: '', code: '', second_factor: '' })
    setAddress('')
    setFactor(false)
    setFailure('')
  }
  const closed = signup && props.status.register_enabled === false
  let title = signup ? t('Create an account') : t('Reset password')
  if (hosted) {
    title = t('Continue with {{name}}', {
      name: hostedProviderNames[hosted.provider],
    })
  }
  if (factor) title = t('Two-factor verification is required.')
  const action = signup ? t('Create account') : t('Reset password')
  const startAction = alreadyVerified ? t('Continue') : t('Send code')
  const verify = address !== '' && !factor
  return (
    <div className='email-access-grid grid gap-5 [@media(max-height:40rem)]:gap-3'>
      <div className='grid gap-2'>
        <h2 className='text-2xl font-semibold tracking-tight'>{title}</h2>
        {address && (
          <div className='flex min-w-0 items-center gap-2 text-sm'>
            <span
              className='text-muted-foreground min-w-0 flex-1 break-all'
              dir='auto'
            >
              {address}
            </span>
            <Button
              type='button'
              variant='link'
              size='sm'
              className='text-foreground h-9 px-1 underline'
              disabled={busy}
              onClick={edit}
            >
              {t('Edit')}
            </Button>
          </div>
        )}
      </div>
      {closed ? (
        <p role='status'>
          {t('New user registration has been disabled by administrator')}
        </p>
      ) : (
        <Form {...form}>
          <form
            noValidate
            aria-busy={busy}
            className='grid gap-4 [@media(max-height:40rem)]:gap-3'
            onSubmit={
              address
                ? form.handleSubmit((values) => complete(values))
                : (event) => {
                    event.preventDefault()
                    void send()
                  }
            }
          >
            {signup &&
              !address &&
              !hosted &&
              (props.status.oidc_enabled ||
                props.status.github_oauth ||
                props.status.microsoft_oauth ||
                props.status.telegram_login_oauth) && (
                <OAuthProviders
                  status={props.status}
                  disabled={busy}
                  beforeLogin={legal.validate}
                />
              )}
            {!address && (
              <>
                <FormField
                  control={form.control}
                  name='email'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Email address')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          type='email'
                          autoComplete='email'
                          inputMode='email'
                          autoCapitalize='none'
                          placeholder='name@example.com'
                          readOnly={busy}
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
                {signup ? (
                  <LegalConsent {...legal.field} />
                ) : (
                  <p className='text-muted-foreground text-sm'>
                    {t('If this email is registered, we’ll send a reset code.')}
                  </p>
                )}
              </>
            )}
            {verify && (
              <>
                {!trusted && (
                  <FormField
                    control={form.control}
                    name='code'
                    render={({ field }) => (
                      <FormItem>
                        <div className='flex flex-wrap items-center justify-between gap-x-2'>
                          <FormLabel>{t('Verification code')}</FormLabel>
                          <Button
                            type='button'
                            size='sm'
                            variant='link'
                            disabled={!canSend || isActive}
                            onClick={() => void send()}
                            className='text-foreground disabled:text-muted-foreground h-9 px-0 disabled:opacity-100'
                          >
                            {isActive
                              ? t('Resend ({{seconds}}s)', {
                                  seconds: secondsLeft,
                                })
                              : t('Send code')}
                          </Button>
                        </div>
                        <FormControl>
                          <Input
                            {...field}
                            type='text'
                            autoComplete='one-time-code'
                            inputMode='numeric'
                            maxLength={8}
                            placeholder={t('Enter the 8-digit code.')}
                            readOnly={busy}
                          />
                        </FormControl>
                        {form.formState.errors.code ? (
                          <FormMessage />
                        ) : (
                          <FormDescription>
                            {t('Each code is valid for 5 minutes.')}
                          </FormDescription>
                        )}
                      </FormItem>
                    )}
                  />
                )}
                <FormField
                  control={form.control}
                  name='password'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('New password')}</FormLabel>
                      <FormControl>
                        <PasswordInput
                          {...field}
                          autoComplete='new-password'
                          readOnly={busy}
                        />
                      </FormControl>
                      {form.formState.errors.password ? (
                        <FormMessage />
                      ) : (
                        <FormDescription>
                          {t('Use 15 to 128 characters.')}
                        </FormDescription>
                      )}
                    </FormItem>
                  )}
                />
              </>
            )}
            {factor && (
              <FormField
                control={form.control}
                name='second_factor'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>
                      {t('Enter your authenticator code or a backup code')}
                    </FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        autoComplete='one-time-code'
                        readOnly={busy}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}
            {isTurnstileEnabled && !factor && (!address || !isActive) && (
              <Turnstile
                key={widget}
                siteKey={turnstileSiteKey}
                onVerify={setTurnstileToken}
                onExpire={() => setTurnstileToken('')}
              />
            )}
            {failure && (
              <p role='alert' className='text-destructive text-sm'>
                {failure}
              </p>
            )}
            <Button
              type='submit'
              className='w-full'
              disabled={
                address ? busy || (legal.required && !agreed) : !canSend
              }
            >
              {busy && <Loader2 className='animate-spin' />}
              {address ? action : startAction}
            </Button>
            {hosted && verify && (
              <Button
                type='button'
                variant='outline'
                className='min-h-11'
                disabled={busy}
                onClick={() => void skip()}
              >
                {t('Skip password for now')}
              </Button>
            )}
          </form>
        </Form>
      )}
      <div className='text-muted-foreground text-center text-sm'>
        {signup && <>{t('Already have an account?')} </>}
        <Link
          className='text-foreground font-medium hover:underline'
          to='/sign-in'
        >
          {t('Sign in')}
        </Link>
      </div>
    </div>
  )
}
