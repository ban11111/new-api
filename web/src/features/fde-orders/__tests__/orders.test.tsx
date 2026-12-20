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
import { act, cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { FdeOrders } from '..'

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})
const order = {
  id: 'a'.repeat(32),
  status: 'paid',
  currency: 'cny',
  amount_minor: 12000,
  created_at: 1700000000,
  paid_at: 1700000100,
  contact_email: 'a***@example.org',
  items: [{ id: 'a', name: 'Workshop', unit_minor: 6000, quantity: 2 }],
}
const page = {
  items: [order],
  total: 21,
  p: 1,
  page_size: 20,
  summary: {
    pending: 2,
    cny: { today: 12000, month: 25000, total: 39000 },
    sgd: { today: 5500, month: 9900, total: 40200 },
  },
}
function openPage(role: number) {
  useAuthStore.getState().auth.setUser({ id: 77, role, username: 'staff' })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <FdeOrders />
      </QueryClientProvider>
    </I18nextProvider>
  )
}
afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.setUser(null)
  vi.restoreAllMocks()
})
it('does not request orders for non-admin accounts', () => {
  const get = vi.spyOn(api, 'get')
  openPage(ROLE.USER)
  expect(screen.queryByRole('heading', { name: 'FDE orders' })).toBeNull()
  expect(get).not.toHaveBeenCalled()
})
it('shows the settlement currency only in detail and clears the order on logout', async () => {
  const user = userEvent.setup()
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce({ data: { success: true, data: page } })
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          ...order,
          contact_email: 'alice@example.org',
          fee_minor: 0,
          net_minor: 1234,
          settlement_currency: 'sgd',
          session_id: 'cs_live_mock',
          payment_intent: 'pi_sample',
          events: [],
        },
      },
    })
  openPage(ROLE.ADMIN)
  await user.click(await screen.findByRole('button', { name: /Workshop/ }))
  const detail = within(await screen.findByRole('dialog'))
  expect(await detail.findByText('alice@example.org')).toBeVisible()
  expect(detail.getByText('SGD 12.34')).toBeVisible()
  expect(detail.getByText('SGD 0')).toBeVisible()
  expect(get).toHaveBeenLastCalledWith(
    `/api/user/fde-orders/${order.id}`,
    expect.anything()
  )
  act(() => useAuthStore.getState().auth.setUser(null))
  expect(screen.queryByText('alice@example.org')).toBeNull()
  expect(screen.queryByText('Workshop')).toBeNull()
})
it('resets pagination on filter and keeps global totals on an empty page', async () => {
  const user = userEvent.setup()
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce({ data: { success: true, data: page } })
    .mockResolvedValueOnce({ data: { success: true, data: { ...page, p: 2 } } })
    .mockResolvedValueOnce({
      data: { success: true, data: { ...page, total: 0, items: [] } },
    })
  openPage(ROLE.SUPER_ADMIN)
  await user.click(await screen.findByRole('button', { name: 'Next page' }))
  await screen.findByText('2 / 2')
  await user.click(screen.getByRole('button', { name: 'Filter' }))
  await user.selectOptions(screen.getByLabelText('Currency'), 'sgd')
  await user.click(screen.getByRole('button', { name: 'Apply' }))
  expect(await screen.findByText('No results found')).toBeVisible()
  expect(screen.getByText('402')).toBeVisible()
  expect(get).toHaveBeenLastCalledWith(
    '/api/user/fde-orders',
    expect.objectContaining({
      params: { currency: 'sgd', p: 1, page_size: 20 },
    })
  )
})
