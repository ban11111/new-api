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
import {
  currentInvitation,
  invitationFromSearch,
} from '@/features/auth/lib/referral'

export const domestic = 'https://www.starlace-ai.com'
export const international = 'https://starlace-ai.com'

export function alternateRoute(
  location: Pick<Location, 'origin' | 'pathname' | 'search'>
) {
  if (location.origin !== domestic && location.origin !== international) return
  const target = new URL(
    location.origin === domestic ? international : domestic
  )
  if (
    /^\/(?:sign-up|sign-in|about|docs|pricing|rankings|wallet|keys|dashboard|models|privacy-policy|user-agreement)?\/?$/.test(
      location.pathname
    )
  ) {
    target.pathname = location.pathname
  }
  const invitation =
    currentInvitation() ?? invitationFromSearch(location.search)
  if (invitation) {
    target.searchParams.set('aff', invitation.code)
    target.searchParams.set('aff_at', String(invitation.at))
  }
  return target.href
}
