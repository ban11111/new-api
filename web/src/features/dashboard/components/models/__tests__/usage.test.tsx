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
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { act, cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { afterEach, it, expect, vi } from 'vitest'

import { api } from '@/lib/api'

import { LogStatCards } from '../log-stat-cards'

afterEach(async () => {
  cleanup()
  vi.restoreAllMocks()
  await i18next.changeLanguage('en')
})

async function showAnalytics() {
  const filters = {
    start_timestamp: new Date(1700000000000),
    end_timestamp: new Date(1700086400000),
  }
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  const router = createRouter({
    routeTree: createRootRoute({
      component: () => <LogStatCards filters={filters} />,
    }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  await router.load()
  render(<RouterProvider router={router} />)
}

it('keeps tiny spending visible and opens the same consumption period, with rates behind the advanced control', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: [{ quota: 1, token_used: 25, count: 1 }] },
  })
  await showAnalytics()
  expect(await screen.findByText('$0.000002')).toBeVisible()
  const url = new URL(
    screen.getByRole('link', { name: 'Usage Logs' }).getAttribute('href') ?? '',
    'https://example.com'
  )
  expect(url.searchParams.get('startTime')).toBe('1700000000000')
  expect(url.searchParams.get('endTime')).toBe('1700086400000')
  expect(url.searchParams.get('type')).toContain('2')
  expect(screen.queryByText('Average RPM')).not.toBeInTheDocument()
  const toggle = screen.getByRole('button', { name: 'Advanced metrics' })
  await userEvent.click(toggle)
  expect(toggle).toHaveAttribute('aria-expanded', 'true')
  expect(screen.getByText('Average RPM')).toBeVisible()
})

it('updates number separators when switching languages and accepts an invalid locale', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: [{ count: 1234 }] },
  })
  await showAnalytics()
  await screen.findByText('1,234')
  for (const [lang, expected] of [
    ['zhCN', '1,234'],
    ['zhTW', '1,234'],
    ['fr', '1 234'],
    ['ru', '1 234'],
    ['vi', '1.234'],
    ['ja', '1,234'],
    ['en', '1,234'],
    ['invalid locale', '1,234'],
  ]) {
    await act(async () => {
      await i18next.changeLanguage(lang)
    })
    expect(
      within(
        screen.getByRole('group', { name: i18next.t('Requests') })
      ).getByText(expected, { normalizer: (text) => text })
    ).toBeVisible()
  }
})

it('retries a failed analytics response instead of reporting zero usage', async () => {
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce({ data: { success: false, message: 'unavailable' } })
    .mockResolvedValue({ data: { success: true, data: [] } })
  await showAnalytics()
  await userEvent.click(await screen.findByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('$0')).toBeVisible()
})
