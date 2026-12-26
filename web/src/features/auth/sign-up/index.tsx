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
import { Link, useLocation } from '@tanstack/react-router'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { FirstTopupBonus } from '@/components/first-topup-bonus'
import { useStatus } from '@/hooks/use-status'
import { formatLocalCurrencyAmount } from '@/lib/currency'
import { cn } from '@/lib/utils'

import { AuthLayout } from '../auth-layout'
import { EmailAccountForm } from '../components/email-account-form'
import { TermsFooter } from '../components/terms-footer'
import {
  captureReferral,
  currentInvitation,
  invitationFromSearch,
  invitationPending,
} from '../lib/referral'
import { SignUpForm } from './components/sign-up-form'

export function SignUp() {
  const { t } = useTranslation()
  const { status } = useStatus()

  const search = useLocation({ select: (location) => location.searchStr })
  const invitation = useMemo(
    () => invitationFromSearch(search) ?? currentInvitation(),
    [search]
  )
  const code = invitation?.code
  const at = invitation?.at
  const [offer, setOffer] = useState<{
    code: string
    fen: number
    message: string
  }>()
  useEffect(() => {
    setOffer(undefined)
    if (!code) return
    let active = true
    void captureReferral(code, at).then((fen) => {
      if (!active) return
      let message = t('Invalid invitation')
      if (invitationPending()) {
        message = t('Could not verify invitation. Please try again.')
      } else if (currentInvitation()?.code === code) {
        message = t('Invitation recognized')
      }
      setOffer({ code, fen, message })
    })
    return () => {
      active = false
    }
  }, [code, at, t])

  let signupOffer =
    offer && offer.code === code ? (
      <p role='status' className='text-muted-foreground text-sm'>
        {offer.message}
      </p>
    ) : null
  if (
    status &&
    status.register_enabled !== false &&
    offer &&
    offer.code === code &&
    offer.fen > 0
  ) {
    const amount = formatLocalCurrencyAmount(offer.fen / 100, {
      showSymbol: false,
      abbreviate: false,
      digitsLarge: 2,
      digitsSmall: 2,
    })
    signupOffer = <FirstTopupBonus bonus={`¥${amount}`} />
  }

  if (status?.email_auth_enabled) {
    return (
      <AuthLayout routes email>
        <EmailAccountForm
          intent='register'
          status={status}
          signupOffer={signupOffer}
        />
      </AuthLayout>
    )
  }
  return (
    <AuthLayout routes>
      <div
        className={cn(
          'w-full space-y-8 [@media(max-height:40rem)]:space-y-3',
          signupOffer && 'space-y-3'
        )}
      >
        <div className='space-y-2'>
          <h2 className='text-center text-2xl font-semibold tracking-tight sm:text-left'>
            {t('Create an account')}
          </h2>
          <p className='text-muted-foreground text-left text-sm sm:text-base'>
            {t('Already have an account?')}{' '}
            <Link
              to='/sign-in'
              className='hover:text-primary font-medium underline underline-offset-4'
            >
              {t('Sign in')}
            </Link>
            .
          </p>
          {signupOffer}
        </div>

        <SignUpForm className={signupOffer ? 'gap-y-2.5' : undefined} />

        <TermsFooter
          variant='sign-up'
          status={status}
          className='text-center'
        />
      </div>
    </AuthLayout>
  )
}
