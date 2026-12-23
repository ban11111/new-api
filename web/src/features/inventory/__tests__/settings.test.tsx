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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { schema, type Policy } from '../data'
import { InventorySettings } from '../settings'

const defaults: Policy = {
  Revision: 7,
  Overrides: null,
  Rules: {
    Cap: 100,
    Seconds: 60,
    Days: 7,
    Burn: true,
    Hours: 6,
    UrgentHours: 2,
    LongDays: 3,
    UrgentDays: 1,
    WarnRepeat: 360,
    UrgentRepeat: 60,
    Tiers: [
      { Percent: 50, Repeat: 360 },
      { Percent: 0, Repeat: 0 },
    ],
  },
}
afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})
test('rejects duplicate thresholds and inverted warning windows', () => {
  const rules = defaults.Rules
  expect(schema.safeParse(rules).success).toBe(true)
  expect(
    schema.safeParse({
      ...rules,
      Tiers: [...rules.Tiers, { Percent: 0, Repeat: 60 }],
    }).success
  ).toBe(false)
  expect(schema.safeParse({ ...rules, UrgentHours: 7 }).success).toBe(false)
})
test('saves a platform interval without overriding other default groups', async () => {
  const user = userEvent.setup()
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const close = vi.fn()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <InventorySettings
        defaults={defaults}
        row={{
          Platform: {
            ID: 4,
            Name: 'Example',
            Origin: 'https://example.invalid',
            Mode: 'shadow',
          },
          Policy: defaults,
          State: {
            Raw: null,
            Balance: null,
            Hour: null,
            Daily: null,
            Miss: 0,
            Speed: 0,
            Success: 0,
            Level: '',
            Unit: '',
          },
        }}
        close={close}
      />
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('switch', { name: /Balance checks/ })
  )
  const input = screen.getByLabelText('Interval (seconds)')
  await user.clear(input)
  await user.type(input, '120')
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() => expect(close).toHaveBeenCalledOnce())
  expect(put).toHaveBeenCalledWith('/api/upstream/inventory/policies/4', {
    Revision: 7,
    Overrides: ['Seconds'],
    Rules: { ...defaults.Rules, Seconds: 120 },
  })
})
