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
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRouter,
} from '@tanstack/react-router'
import { render, screen } from '@testing-library/react'
import { afterEach, expect, it } from 'vitest'

import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { Footer } from '../components/footer'

afterEach(() => {
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
  localStorage.removeItem('system-config-storage')
})

it.each([
  ['default', ''],
  ['custom', '<p>Site contact</p>'],
])(
  'keeps the upstream attribution linked in the %s footer',
  async (_, footerHtml) => {
    useSystemConfigStore.getState().setConfig({ footerHtml })
    const client = new QueryClient()
    client.setQueryData(STATUS_QUERY_KEY, {})
    const router = createRouter({
      routeTree: createRootRoute({ component: Footer }),
      history: createMemoryHistory({ initialEntries: ['/'] }),
    })
    await router.load()
    render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    )

    const link = await screen.findByRole('link', {
      name: 'Frontend design and development by New API contributors.',
    })
    expect(link).toBeVisible()
    expect(link).toHaveAttribute(
      'href',
      'https://github.com/QuantumNous/new-api'
    )
  }
)
