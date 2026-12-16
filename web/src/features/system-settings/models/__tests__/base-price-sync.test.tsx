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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { BasePriceSync } from '../base-price-sync'

const schedule = {
  enabled: true,
  hour: 4,
  interval: 24,
  next: 1700000000,
  reference_only: true,
}
const state = {
  version: 5,
  schedule,
  history: null,
  pending: [{ name: 'old-billing-proposal' }],
}
const catalog = {
  metadata: ['new-model'],
  references: [
    {
      model: 'new-model',
      url: 'https://platform.kimi.com/',
      currency: 'CNY',
      rates: { p: 20 },
    },
    {
      model: 'previous',
      url: 'https://platform.kimi.ai/',
      currency: 'USD',
      rates: { p: 3 },
      stale: true,
    },
  ],
  missing: null,
  unpriced: ['previous'],
  failed: ['test-source'],
}

function setup() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <BasePriceSync />
    </QueryClientProvider>
  )
  return userEvent.setup()
}

test('catalog preview shows publisher currencies and stale prices and saves only the previewed catalog', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: state },
  })
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { catalog, digest: 'sample', version: 6 } },
  })
  const save = vi.spyOn(api, 'patch').mockResolvedValue({
    data: { success: true, data: { ...state, catalog, version: 7 } },
  })
  const user = setup()
  await user.click(
    screen.getByRole('button', { name: 'Automatic base price sync' })
  )
  expect(await screen.findByLabelText('Sync mode')).toHaveValue('catalog')
  expect(screen.queryByText('old-billing-proposal')).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Preview' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('test-source')
  await user.click(screen.getByText(/Official price · 1/))
  expect(screen.getByText('platform.kimi.com')).toHaveAttribute(
    'href',
    'https://platform.kimi.com/'
  )
  expect(screen.getByText(/¥20/)).toBeVisible()
  expect(screen.getByText(/\$3/)).toBeVisible()
  expect(screen.getByText('Last known price')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Sync now' }))
  await waitFor(() =>
    expect(save).toHaveBeenCalledWith(
      '/api/option/base_price_sync',
      { action: 'catalog', version: 6, digest: 'sample' },
      expect.anything()
    )
  )
  expect(await screen.findByLabelText('Sync mode')).toHaveValue('catalog')
})
test('switching modes requires saving settings before preview and survives an empty catalog', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        ...state,
        schedule: { ...schedule, reference_only: false },
        pending: [],
      },
    },
  })
  const save = vi.spyOn(api, 'patch').mockResolvedValue({
    data: {
      success: true,
      data: { ...state, catalog: { metadata: null, references: null } },
    },
  })
  const user = setup()
  await user.click(
    screen.getByRole('button', { name: 'Automatic base price sync' })
  )
  await user.selectOptions(await screen.findByLabelText('Sync mode'), 'catalog')
  expect(screen.getByRole('button', { name: 'Preview' })).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(save).toHaveBeenCalledWith(
      '/api/option/base_price_sync',
      { action: 'schedule', reference_only: true, version: 5, schedule },
      expect.anything()
    )
  )
  await user.click(await screen.findByText(/Official price · 0/))
  expect(screen.getByText('No data')).toBeVisible()
})

test('billing preview identifies verified rates separately from unconfirmed or free presets', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        ...state,
        schedule: { ...schedule, reference_only: false },
        pending: [],
      },
    },
  })
  const candidate = {
    name: 'sample',
    url: 'https://vendor.test/price',
    before: 'p * 1',
    after: 'p * 1.1',
    verified: true,
  }
  const preset = {
    ...candidate,
    verified: false,
    url: 'https://basellm.github.io/prices',
  }
  const run = {
    unchanged: 0,
    changes: [
      candidate,
      { ...preset, name: 'no-match', reason: 'reference' },
      { ...preset, name: 'free', reason: 'free', after: 'p * 0' },
    ],
  }
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { version: 5, digest: 'approved', run } },
  })
  const user = setup()
  await user.click(
    screen.getByRole('button', { name: 'Automatic base price sync' })
  )
  expect(await screen.findByText(/Provider prices take priority/)).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Preview' }))
  expect(
    await screen.findByRole('link', { name: 'vendor.test' })
  ).toHaveAttribute('href', candidate.url)
  expect(screen.getAllByText('Official price')).toHaveLength(1)
  expect(screen.getByText('Unconfirmed by models.dev')).toBeVisible()
  expect(screen.getByText('Includes a zero rate')).toBeVisible()
})
