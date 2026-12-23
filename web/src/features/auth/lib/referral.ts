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
import { api } from '@/lib/api'

import { getAffiliateCode, saveAffiliateCode } from './storage'

let latest: Promise<number> | undefined
let pendingCode = ''

export function captureReferral(code: string): Promise<number> {
  if (!/^[a-zA-Z0-9_-]{1,32}$/.test(code)) return Promise.resolve(0)
  if (latest && code === pendingCode) return latest
  pendingCode = code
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
    .then(({ data }) =>
      data?.success && data?.data?.valid === true ? data.data : null
    )
    .catch(() => null)
  // Check concurrently but commit in click order. A broken link never replaces a valid one.
  const commit = Promise.all([previous, check]).then(([, invitation]) => {
    if (invitation) saveAffiliateCode(code)
    if (latest !== commit) return 0
    pendingCode = ''
    const bonus = invitation?.first_bonus_fen ?? 0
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
  return getAffiliateCode()
}
