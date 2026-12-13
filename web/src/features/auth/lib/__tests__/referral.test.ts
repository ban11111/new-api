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
import { afterEach, expect, it, vi } from 'vitest'

import { getAffiliateCode, saveAffiliateCode } from '../storage'

afterEach(() => {
  localStorage.removeItem('aff')
  localStorage.removeItem('aff_saved_at')
  vi.useRealTimers()
})

it('keeps the latest referral link for less than 30 days and ignores malformed input', () => {
  vi.useFakeTimers()
  const now = Date.UTC(2026, 11, 14)
  vi.setSystemTime(now)
  saveAffiliateCode('abc1')
  saveAffiliateCode('abc2')
  saveAffiliateCode('bad?code')
  vi.setSystemTime(now + 30 * 86400000 - 1)
  expect(getAffiliateCode()).toBe('abc2')
  vi.setSystemTime(now + 30 * 86400000)
  expect(getAffiliateCode()).toBe('')
})
