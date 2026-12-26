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
/**
 * Utilities for managing authentication-related browser storage
 */

// ============================================================================
// LocalStorage Keys
// ============================================================================

const STORAGE_KEYS = {
  AFFILIATE: 'aff',
  STATUS: 'status',
} as const

// ============================================================================
// Affiliate Code Storage
// ============================================================================

/**
 * Get affiliate code from localStorage
 */
export function getAffiliateCode(): string {
  return savedInvitation()?.code ?? ''
}

export function validInvitation(code: string, at: number) {
  const age = Date.now() - at
  return (
    /^[a-zA-Z0-9_-]{1,32}$/.test(code) &&
    Number.isSafeInteger(at) &&
    age >= 0 &&
    age < 30 * 86400000
  )
}

let unsaved: { code: string; at: number } | undefined
export function savedInvitation() {
  if (unsaved && validInvitation(unsaved.code, unsaved.at)) return unsaved
  if (typeof window === 'undefined') return
  try {
    const saved = Number(window.localStorage.getItem('aff_saved_at'))
    const code = window.localStorage.getItem(STORAGE_KEYS.AFFILIATE) ?? ''
    if (validInvitation(code, saved)) return { code, at: saved }
  } catch (error) {
    // eslint-disable-next-line no-console
    console.error('Failed to get affiliate code:', error)
  }
}

/**
 * Save affiliate code to localStorage
 */
export function saveAffiliateCode(code: string, at = Date.now()): void {
  if (typeof window === 'undefined') return
  try {
    if (!validInvitation(code, at)) return
    window.localStorage.setItem(STORAGE_KEYS.AFFILIATE, code)
    window.localStorage.setItem('aff_saved_at', String(at))
    unsaved = undefined
  } catch {
    unsaved = { code, at }
  }
}
