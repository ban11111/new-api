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
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { UpstreamEvaluation } from '..'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})
function show(row: Record<string, unknown>) {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        rows: [
          {
            ChannelID: 6,
            Channel: 'Supplier',
            Model: 'test-model',
            Configured: true,
            Review: { grade: 'A', evidence: '' },
            Samples: { Total: 0 },
            InputShare: 0.8,
            Limit: 'unknown',
            ...row,
          },
        ],
      },
    },
  })
  render(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <UpstreamEvaluation />
    </QueryClientProvider>
  )
}
test('distinguishes missing cost, zero price and unused cache tiers', async () => {
  show({
    Purchase: { p: 1, c: 2, cr: 0 },
    Sale: { p: 2, c: 3, cr: 0, cc1h: 5 },
    Bill: {
      State: 'difference',
      Date: '2026-12-16',
      Actual: 0.003,
      Expected: 0.002,
      Requests: 4,
    },
  })
  const user = userEvent.setup()
  const row = await screen.findByRole('button', { name: /Supplier/ })
  expect(row).toHaveTextContent('Missing cost')
  expect(row).toHaveTextContent('Cache write 1h')
  expect(row).toHaveTextContent('No comparable sale price')
  expect(row).toHaveTextContent('Charge mismatch')
  await user.click(row)
  expect(await screen.findByRole('dialog')).toHaveTextContent('Not applicable')
  expect(screen.getByRole('dialog')).toHaveTextContent('0.003')
  await user.keyboard('{Escape}')
  expect(screen.queryByRole('dialog')).toBeNull()
})
test('per-image billing shows sizes instead of missing token prices', async () => {
  show({ ImagePurchase: { '1K': 0.028, '4K': 0.04 } })
  const row = await screen.findByRole('button', { name: /Supplier/ })
  expect(row).toHaveTextContent('Per image')
  expect(row).not.toHaveTextContent('Input')
  await userEvent.click(row)
  expect(await screen.findByRole('dialog')).toHaveTextContent('0.028')
})

test('bill filter keeps unreadable bills visible and opens details without focusing grading', async () => {
  show({ Bill: { State: 'unavailable' }, Channel: 'Supplier'.repeat(14) })
  const user = userEvent.setup()
  await user.selectOptions(
    await screen.findByRole('combobox', { name: 'Filter' }),
    'bills'
  )
  const row = screen.getByRole('button', { name: /Supplier/ })
  expect(row).toHaveTextContent('Bill unavailable')
  await user.click(row)
  expect(await screen.findByRole('dialog')).toHaveTextContent(
    'Bill unavailable'
  )
  expect(
    screen.getByRole('combobox', { name: /Authenticity/ })
  ).not.toHaveFocus()
})
