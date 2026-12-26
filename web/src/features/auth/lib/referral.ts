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
import { t } from 'i18next'

import { api } from '@/lib/api'

import {
  getAffiliateCode,
  saveAffiliateCode,
  savedInvitation,
  validInvitation,
} from './storage'

let latest: Promise<number> | undefined
let pendingCode = ''
type Invitation = { code: string; at: number }
let inMemory: Invitation | undefined

// Keep an unverified click in this tab across navigation and reloads. Never
// replace the last verified invitation with a failed network response.
function pendingInvitation(): Invitation | undefined {
  let value = inMemory
  try {
    value ??= JSON.parse(sessionStorage.getItem('aff_pending') ?? 'null')
  } catch {
    /* Storage can be disabled. */
  }
  if (
    value &&
    typeof value.code === 'string' &&
    validInvitation(value.code, value.at)
  ) {
    return value
  }
}
function setPending(value?: Invitation) {
  inMemory = value
  try {
    if (value) sessionStorage.setItem('aff_pending', JSON.stringify(value))
    else sessionStorage.removeItem('aff_pending')
  } catch {
    /* Keep the in-memory copy. */
  }
}

export function currentInvitation() {
  return pendingInvitation() ?? savedInvitation()
}

export function invitationFromSearch(search: string) {
  const params = new URLSearchParams(search)
  const code = params.get('aff')?.trim() ?? ''
  const at = Number(params.get('aff_at') ?? Date.now())
  if (validInvitation(code, at)) return { code, at }
}

export function invitationPending() {
  return !!pendingInvitation()
}

export function captureReferral(
  code: string,
  at = Date.now()
): Promise<number> {
  if (!validInvitation(code, at)) return Promise.resolve(0)
  if (latest && code === pendingCode) return latest
  pendingCode = code
  setPending({ code, at })
  const previous = latest
  const check = api
    .get<{
      success: boolean
      data?: { valid: boolean; first_bonus_fen?: number }
    }>('/api/invitation/check', {
      params: { code },
      timeout: 3000,
      skipAuthRefresh: true,
      skipErrorHandler: true,
    })
    .then(({ data }) => (data?.success ? data.data : undefined))
    .catch(() => undefined)
  // Check concurrently but commit in click order. A broken link never replaces a valid one.
  const commit = Promise.all([previous, check]).then(([, invitation]) => {
    if (invitation?.valid === true) saveAffiliateCode(code, at)
    if (latest !== commit) return 0
    pendingCode = ''
    if (typeof invitation?.valid === 'boolean') setPending()
    const bonus = invitation?.valid ? (invitation.first_bonus_fen ?? 0) : 0
    return Number.isSafeInteger(bonus) &&
      bonus > 0 &&
      getAffiliateCode() === code
      ? bonus
      : 0
  })
  latest = commit
  return commit
}
export async function resolvedAffiliateCode() {
  await latest
  const pending = pendingInvitation()
  if (pending) {
    await captureReferral(pending.code, pending.at)
    if (pendingInvitation()) {
      throw new Error(t('Could not verify invitation. Please try again.'))
    }
  }
  return getAffiliateCode()
}
