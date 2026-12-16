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

import { channelSchema } from '../../types'
import { BalanceWalletSettings } from '../dialogs/balance-wallet-settings'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})
const channel = channelSchema.parse({
  id: 7,
  name: 'A',
  type: 1,
  key: '',
  status: 1,
  created_time: 1,
  test_time: 0,
  response_time: 0,
  balance_updated_time: 0,
  base_url: 'https://api.panshiapi.com',
})
function setup() {
  const user = userEvent.setup()
  const onSaved = vi.fn()
  const config = {
    mode: 'default',
    url: '',
    name: '',
    interval: 0,
    currency: 'CNY',
    auth: 'bearer',
    field: 'remaining',
    dedicated: false,
    auto_disable: false,
    revision: '',
    token: '',
    wallet_id: 0,
  }
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        config,
        members: [],
        wallets: [{ id: 4, name: 'Pan', owner_id: 6, interval: 10 }],
      },
    },
  })
  render(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <BalanceWalletSettings channel={channel} onSaved={onSaved} />
    </QueryClientProvider>
  )
  return { user, onSaved }
}
test('a new preset must pass its test before saving and edits invalidate the result', async () => {
  const { user } = setup()
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { amount: 2.97, currency: 'CNY' } },
  })
  await user.selectOptions(
    await screen.findByLabelText('Query method'),
    'usage'
  )
  const save = screen.getByRole('button', { name: 'Save settings' })
  expect(save).toBeDisabled()
  expect(screen.getByText('https://api.panshiapi.com/v1/usage')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Test query' }))
  await waitFor(() => expect(save).toBeEnabled())
  await user.selectOptions(screen.getByLabelText('Refresh interval'), '10')
  expect(save).toBeDisabled()
})
test('linking a wallet submits its ID without copying credentials', async () => {
  const { user, onSaved } = setup()
  const put = vi.spyOn(api, 'put').mockResolvedValue({
    data: {
      success: true,
      data: { wallet_name: 'Pan', amount: 2.97, currency: 'CNY' },
    },
  })
  await user.selectOptions(
    await screen.findByLabelText('Query method'),
    'shared'
  )
  await user.selectOptions(screen.getByLabelText('Shared wallet'), '4')
  await user.click(screen.getByRole('button', { name: 'Save settings' }))
  await waitFor(() => expect(onSaved).toHaveBeenCalled())
  expect(put.mock.calls[0][1]).toEqual({
    mode: 'shared',
    wallet_id: 4,
    revision: '',
  })
})
test('failed custom query cannot replace the saved settings', async () => {
  const { user } = setup()
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: false, message: 'HTTP 404' },
  })
  await user.selectOptions(
    await screen.findByLabelText('Query method'),
    'custom'
  )
  await user.type(
    screen.getByLabelText('Balance URL'),
    'https://api.panshiapi.com/check'
  )
  await user.click(screen.getByRole('button', { name: 'Test query' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('HTTP 404')
  expect(screen.getByRole('button', { name: 'Save settings' })).toBeDisabled()
})

test('platform settings apply to inheriting channels and never submit wallet secrets', async () => {
  const user = userEvent.setup()
  const origin = 'https://tntapi.com'
  const onSaved = vi.fn()
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        origin,
        members: [7, 11],
        config: {
          mode: 'usage',
          currency: 'USD',
          auth: 'bearer',
          field: 'remaining',
          revision: '',
        },
      },
    },
  })
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { amount: 12, currency: 'CNY' } },
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true, data: null } })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <BalanceWalletSettings
        platform
        channel={{ ...channel, base_url: origin }}
        onSaved={onSaved}
      />
    </QueryClientProvider>
  )
  expect(await screen.findByLabelText('Query method')).toHaveValue('usage')
  expect(screen.getByText(/#7 · #11/)).toBeVisible()
  expect(screen.queryByLabelText('Credential')).toBeNull()
  await user.selectOptions(
    screen.getByLabelText('Balance currency'),
    'credits_to_cny'
  )
  await user.type(screen.getByLabelText('Credits per ¥1'), '2.5')
  await user.click(screen.getByRole('button', { name: 'Test query' }))
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/channel/7/platform_balance/test',
      {
        origin,
        mode: 'usage',
        currency: 'credits_to_cny',
        credits_per_cny: 2.5,
        revision: '',
      },
      expect.anything()
    )
  )
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Save settings' })).toBeEnabled()
  )
  await user.selectOptions(screen.getByLabelText('Balance currency'), 'CNY')
  const save = screen.getByRole('button', { name: 'Save settings' })
  expect(save).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Test query' }))
  await waitFor(() => expect(save).toBeEnabled())
  await user.click(save)
  await waitFor(() => expect(onSaved).toHaveBeenCalled())
  expect(put.mock.calls[0][0]).toEqual('/api/channel/7/platform_balance')
  expect(put.mock.calls[0][1]).toEqual({
    origin,
    mode: 'usage',
    currency: 'CNY',
    revision: '',
  })
})

test('credit conversion requires a positive rate and retesting after a unit change', async () => {
  const { user } = setup()
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { amount: 19.865071836, currency: 'CNY' } },
  })
  await user.selectOptions(
    await screen.findByLabelText('Query method'),
    'usage'
  )
  const unit = screen.getByLabelText('Display unit')
  await user.selectOptions(unit, 'credits_to_cny')
  const rate = screen.getByLabelText('Credits per ¥1')
  const query = screen.getByRole('button', { name: 'Test query' })
  const save = screen.getByRole('button', { name: 'Save settings' })
  for (const value of ['', '0', '-1']) {
    await user.clear(rate)
    if (value) await user.type(rate, value)
    await user.click(query)
    expect(rate).toHaveAttribute('aria-invalid', 'true')
    expect(save).toBeDisabled()
    expect(post).not.toHaveBeenCalled()
  }
  await user.clear(rate)
  await user.type(rate, '10')
  await user.click(query)
  await waitFor(() => expect(save).toBeEnabled())
  expect(post.mock.calls[0][1]).toMatchObject({
    currency: 'credits_to_cny',
    credits_per_cny: 10,
  })
  expect(screen.getByRole('status')).toHaveTextContent(/19[.,]87/)
  await user.type(rate, '0')
  expect(save).toBeDisabled()
  await user.selectOptions(unit, 'CNY')
  expect(screen.queryByLabelText('Credits per ¥1')).toBeNull()
  await user.click(query)
  await waitFor(() => expect(save).toBeEnabled())
  expect(post.mock.calls[1][1]).not.toHaveProperty('credits_per_cny')
})
