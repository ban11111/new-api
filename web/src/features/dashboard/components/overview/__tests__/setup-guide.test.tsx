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
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { OverviewDashboard } from '../overview-dashboard'

let client: QueryClient

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  window.localStorage.clear()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'dashboard-user',
    role: 1,
    quota: 1000000,
    used_quota: 1000,
    request_count: 1,
  })
  client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url.startsWith('/api/log/self')) {
      return {
        data: {
          success: true,
          data: url.includes('/stat')
            ? { quota: 1 }
            : { items: [], total: url.includes('type=5') ? 2 : 3 },
        },
      }
    }
    switch (url) {
      case '/api/user/self':
        return {
          data: { success: true, data: useAuthStore.getState().auth.user },
        }
      case '/api/status':
        return {
          data: {
            data: {
              api_info_enabled: false,
              announcements_enabled: false,
              faq_enabled: false,
              uptime_kuma_enabled: false,
            },
          },
        }
      case '/api/data/self':
        return { data: { success: true, data: [] } }
      default:
        throw new Error(`Unexpected dashboard request: ${url}`)
    }
  })
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  client.clear()
  useAuthStore.setState(useAuthStore.getInitialState(), true)
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
  window.localStorage.clear()
})

async function renderOverview() {
  const router = createRouter({
    routeTree: createRootRoute({ component: OverviewDashboard }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  await router.load()
  return render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

describe('overview setup guide', () => {
  it('links the personal error count to the same 24 hours without looking up credentials', async () => {
    await renderOverview()
    const link = await screen.findByRole('link', { name: /Error records.*2/ })
    const url = new URL(link.getAttribute('href') ?? '', 'https://example.com')
    expect(url.searchParams.get('scope')).toBe('self')
    expect(url.searchParams.get('type')).toContain('5')
    expect(
      Number(url.searchParams.get('endTime')) -
        Number(url.searchParams.get('startTime'))
    ).toBe(86400000)
    expect(screen.getByRole('button', { name: 'Setup guide' })).toHaveAttribute(
      'aria-expanded',
      'false'
    )
    expect(
      vi.mocked(api.get).mock.calls.some(([url]) => url.includes('/api/token'))
    ).toBe(false)
  })

  it('toggles the completed guide with the keyboard and restores focus after hiding it', async () => {
    const user = userEvent.setup()
    await renderOverview()
    const toggle = await screen.findByRole('button', { name: 'Setup guide' })

    await user.tab()
    expect(toggle).toHaveFocus()
    await user.keyboard('{Enter}')
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    expect(
      document.querySelector(`[id="${toggle.getAttribute('aria-controls')}"]`)
    ).toBeVisible()
    expect(
      screen.getByRole('heading', {
        name: 'Get started',
      })
    ).toBeVisible()
    expect(screen.getByRole('link', { name: /^API Keys/ })).toHaveAttribute(
      'href',
      '/keys'
    )

    await user.keyboard(' ')
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(toggle).toHaveFocus()
    await user.click(toggle)
    await user.click(screen.getByRole('button', { name: 'Hide setup guide' }))
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(toggle).toHaveFocus()
  })

  it('lets setup instructions wrap on narrow screens', async () => {
    await renderOverview()
    await userEvent.click(
      await screen.findByRole('button', { name: 'Setup guide' })
    )
    const instruction = screen.getByText(/Choose a model and send a message/)
    expect(instruction).toHaveClass('wrap-anywhere')
    expect(instruction).not.toHaveClass('line-clamp-1')
  })

  it('restores the completed guide preference after remounting', async () => {
    const user = userEvent.setup()
    const first = await renderOverview()
    await user.click(await screen.findByRole('button', { name: 'Setup guide' }))
    first.unmount()

    const second = await renderOverview()
    expect(
      await screen.findByRole('button', { name: 'Setup guide' })
    ).toHaveAttribute('aria-expanded', 'true')
    await user.click(screen.getByRole('button', { name: 'Hide setup guide' }))
    second.unmount()

    await renderOverview()
    expect(
      await screen.findByRole('button', { name: 'Setup guide' })
    ).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByText('Setup guide complete')).not.toBeInTheDocument()
  })

  it('offers a direct trial and a separate key workflow before the first call', async () => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'new-user', role: 1 })
    await renderOverview()
    expect(
      await screen.findByRole('link', { name: /Try online/ })
    ).toHaveAttribute('href', '/playground')
    expect(screen.getByRole('link', { name: /^API Keys/ })).toHaveAttribute(
      'href',
      '/keys'
    )
    expect(
      screen.getByRole('button', { name: 'Create API Key' })
    ).toHaveAttribute('href', '/keys?create=true')
    expect(screen.queryByText(/Bearer/)).not.toBeInTheDocument()
    expect(
      vi.mocked(api.get).mock.calls.some(([url]) => url.includes('/api/token'))
    ).toBe(false)
  })
})
