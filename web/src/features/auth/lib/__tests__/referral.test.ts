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

import { api } from '@/lib/api'

import { createOAuthAuthorization } from '../../api'
import { captureReferral, resolvedAffiliateCode } from '../referral'
import { getAffiliateCode, saveAffiliateCode } from '../storage'

afterEach(() => {
  localStorage.removeItem('aff')
  localStorage.removeItem('aff_saved_at')
  vi.useRealTimers()
  vi.restoreAllMocks()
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

it('waits for validation and keeps the last valid click when requests finish out of order', async () => {
  const valid = { data: { success: true, data: { valid: true } } }
  let release!: () => void
  const get = vi
    .spyOn(api, 'get')
    .mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          release = () => resolve(valid)
        })
    )
    .mockResolvedValueOnce(valid)
    .mockResolvedValueOnce({ data: { success: true, data: { valid: false } } })
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValueOnce({ data: { success: true, data: { valid: false } } })
  captureReferral('first')
  captureReferral('second')
  captureReferral('second')
  captureReferral('invalid')
  captureReferral('networkError')
  release()
  expect(await resolvedAffiliateCode()).toBe('second')
  expect(get).toHaveBeenCalledTimes(5)
})

it('shares a pending partner check and never reuses its bonus for another link', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce({
      data: { success: true, data: { valid: true, first_bonus_fen: 1000 } },
    })
    .mockResolvedValueOnce({
      data: { success: true, data: { valid: false, first_bonus_fen: 1000 } },
    })
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValueOnce({ data: { success: true, data: { valid: false } } })
    .mockResolvedValueOnce({ data: { success: true, data: { valid: true } } })
  const first = captureReferral('partner')
  expect(await captureReferral('partner')).toBe(1000)
  expect(await first).toBe(1000)
  expect(get).toHaveBeenCalledTimes(1)
  expect(await captureReferral('invalid')).toBe(0)
  expect(await captureReferral('offline')).toBe(0)
  expect(await resolvedAffiliateCode()).toBe('partner')
  expect(await captureReferral('ordinary')).toBe(0)
  expect(await resolvedAffiliateCode()).toBe('ordinary')
})

it('retries a transferred invitation instead of submitting the previous inviter and keeps the original expiry', async () => {
  vi.useFakeTimers()
  const now = Date.UTC(2026, 11, 24)
  vi.setSystemTime(now)
  saveAffiliateCode('old')
  const valid = { data: { success: true, data: { valid: true } } }
  vi.spyOn(api, 'get')
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValueOnce(valid)
  await captureReferral('incoming', now - 29 * 86400000)
  expect(await resolvedAffiliateCode()).toBe('incoming')
  vi.setSystemTime(now + 86400000)
  expect(getAffiliateCode()).toBe('')
})

it('stops OAuth signup on repeated timeouts and retries with the incoming invitation', async () => {
  saveAffiliateCode('old')
  vi.spyOn(api, 'get')
    .mockRejectedValueOnce(new Error('offline'))
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValueOnce({ data: { success: true, data: { valid: true } } })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: 'state' } })
  await captureReferral('new')
  await expect(createOAuthAuthorization('github', 'login')).rejects.toThrow()
  expect(post).not.toHaveBeenCalled()
  await createOAuthAuthorization('github', 'login')
  expect(post).toHaveBeenCalledWith(
    '/api/oauth/state',
    expect.objectContaining({ aff: 'new' }),
    expect.anything()
  )
})
