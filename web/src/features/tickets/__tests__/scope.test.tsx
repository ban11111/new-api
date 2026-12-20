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
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { Tickets } from '..'

afterEach(() => {
  useAuthStore.getState().auth.setUser(null)
})

function renderTickets(role: number) {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'test', role })
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: { eligible: true, items: [], total: 0, page_size: 20 },
    },
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <Tickets />
    </QueryClientProvider>
  )
  return get
}

it.each([ROLE.ADMIN, ROLE.SUPER_ADMIN])(
  'opens all tickets for role %i and allows switching to personal tickets',
  async (role) => {
    const user = userEvent.setup()
    const get = renderTickets(role)
    await screen.findByText('No tickets yet')
    expect(get.mock.calls[0][0]).toBe('/api/admin/tickets')
    expect(screen.queryByRole('button', { name: 'New ticket' })).toBeNull()
    await user.click(screen.getByRole('button', { name: 'My tickets' }))
    await screen.findByRole('button', { name: 'New ticket' })
    expect(get.mock.calls.at(-1)?.[0]).toBe('/api/tickets')
  }
)

it('opens only personal tickets for a regular user', async () => {
  const get = renderTickets(ROLE.USER)
  await screen.findByRole('button', { name: 'New ticket' })
  expect(get.mock.calls[0][0]).toBe('/api/tickets')
  expect(screen.queryByRole('button', { name: 'All tickets' })).toBeNull()
})
