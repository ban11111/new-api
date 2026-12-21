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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { api } from '@/lib/api'
import { handleServerError } from '@/lib/handle-server-error'
import { authRequestOptions, authResult } from '@/lib/secure-verification'

import { requestPasskeyAssertion } from '../../passkey/assertion'
import type { PasskeyOptionsPayload } from '../../passkey/types'

export function RestoreHelp() {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [token, setToken] = useState('')
  const [code, setCode] = useState('')
  const [busy, setBusy] = useState(false)
  function close() {
    setToken('')
    setCode('')
    setOpen(false)
  }
  async function verify() {
    setBusy(true)
    const submit = (extra: Record<string, unknown>) =>
      authResult<
        PasskeyOptionsPayload & { verified?: boolean; passkey?: boolean }
      >(
        api.post(
          '/api/user/restore/verify',
          { token: token.trim(), ...extra },
          { ...authRequestOptions, skipAuthRefresh: true }
        )
      )
    try {
      let response = await submit({ code })
      if (response.passkey) {
        const credential = await requestPasskeyAssertion((rp_id) =>
          submit({ passkey: true, rp_id })
        )
        response = await submit({
          passkey: true,
          flow_token: credential.flowToken,
          credential: credential.assertion,
        })
      }
      if (response.verified) {
        close()
        toast.success(
          t('Verified. Contact support to finish restoring your account.')
        )
      }
    } catch (e) {
      handleServerError(e, t('Verification failed'))
    } finally {
      setBusy(false)
    }
  }
  return (
    <>
      <button
        type='button'
        className='text-muted-foreground text-sm font-medium hover:underline'
        onClick={() => setOpen(true)}
      >
        {t('Restore closed account')}
      </button>
      <ConfirmDialog
        open={open}
        onOpenChange={(v) => {
          if (!v && !busy) close()
        }}
        title={t('Restore closed account')}
        desc={
          <>
            {t(
              'Request restoration from support, then enter the code sent to your original email. Never share codes.'
            )}{' '}
            <a
              className='break-all underline'
              href='mailto:support@starlace-ai.com'
            >
              support@starlace-ai.com
            </a>
          </>
        }
        confirmText={t('Verify')}
        isLoading={busy}
        disabled={busy || !token.trim()}
        handleConfirm={verify}
      >
        <div className='grid gap-2'>
          <Label htmlFor='restore-mail'>{t('Email verification code')}</Label>
          <Input
            id='restore-mail'
            autoComplete='off'
            type='password'
            value={token}
            onChange={(e) => setToken(e.target.value)}
          />
          <Label htmlFor='restore-code'>
            {t('Authenticator code (if enabled)')}
          </Label>
          <Input
            id='restore-code'
            autoComplete='one-time-code'
            value={code}
            onChange={(e) => setCode(e.target.value)}
          />
        </div>
      </ConfirmDialog>
    </>
  )
}
