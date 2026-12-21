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
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { api } from '@/lib/api'
import { handleServerError } from '@/lib/handle-server-error'

import { restoreUser } from '../api'
import type { User } from '../types'
import { useUsers } from './users-provider'

export function UsersRestoreDialog({ user }: { user: User }) {
  const { t } = useTranslation()
  const { setOpen, triggerRefresh, requestVerification, verificationActive } =
    useUsers()
  const [busy, setBusy] = useState(false)
  const status = useQuery({
    queryKey: ['restore', user.id],
    gcTime: 0,
    retry: false,
    queryFn: async () => {
      const res = await api.get(`/api/user/${user.id}/restore`)
      if (!res.data.success) throw new Error(res.data.message)
      return res.data.data.request_id as string
    },
  })
  const requestId = status.data
  async function confirm() {
    if (status.isError) {
      void status.refetch()
      return
    }
    setBusy(true)
    try {
      const proof = requestId
        ? await requestVerification({
            scope: 'admin.user.restore',
            context: { user_id: user.id, request_id: requestId },
            title: t('Restore closed account'),
            description: user.username,
          })
        : null
      if (requestId && !proof) return
      const result = await restoreUser(user.id, requestId, proof?.proof_token)
      if (!result.success) {
        handleServerError(result)
        return
      }
      toast.success(
        requestId ? t('Account restored') : t('Verification email sent')
      )
      setOpen(null)
      if (requestId) triggerRefresh()
    } catch (e) {
      handleServerError(e)
    } finally {
      setBusy(false)
    }
  }
  let description = requestId
    ? t(
        'Restore as a regular user with the original balance. Old API keys will no longer work.'
      )
    : t(
        'Send a code to the original email. Reopen this dialog after the user verifies.'
      )
  let action = requestId ? t('Restore') : t('Send code')
  if (status.isPending) description = t('Loading...')
  if (status.isError) {
    description = t('Please try again later.')
    action = t('Retry')
  }
  return (
    <ConfirmDialog
      open={!verificationActive}
      onOpenChange={(v) => {
        if (!v && !busy) setOpen(null)
      }}
      title={t('Restore closed account')}
      desc={
        <>
          <strong className='break-all'>{user.username}</strong>
          <br />
          {description}
        </>
      }
      confirmText={action}
      disabled={busy || status.isFetching}
      isLoading={busy || status.isFetching}
      handleConfirm={confirm}
    />
  )
}
