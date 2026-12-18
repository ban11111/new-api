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
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test } from 'vitest'

import { getRoleLabel, ROLE } from '@/lib/roles'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'

import { ProfileDropdown } from '../profile-dropdown'

afterEach(() => {
  useAuthStore.getState().auth.reset()
})

test.each<[string | undefined, string | undefined, string]>([
  ['alice@example.com', 'Alice', 'alice@example.com'],
  ['', 'Alice', 'Alice'],
  [undefined, undefined, 'u_generated'],
])(
  'email %s and display name %s show %s with role and no group',
  async (email, displayName, expected) => {
    useAuthStore.getState().auth.setUser({
      id: 1,
      username: 'u_generated',
      display_name: displayName,
      email,
      role: ROLE.USER,
      group: 'default',
    })
    const client = new QueryClient()
    client.setQueryData(STATUS_QUERY_KEY, { SidebarModulesAdmin: '' })
    const router = createRouter({
      routeTree: createRootRoute({ component: ProfileDropdown }),
      history: createMemoryHistory({ initialEntries: ['/'] }),
    })
    await router.load()
    render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    )
    await userEvent.click(await screen.findByRole('button'))
    expect(await screen.findByRole('menu')).toHaveTextContent(expected)
    expect(screen.getByText(getRoleLabel(ROLE.USER))).toBeVisible()
    expect(screen.queryByText('default')).toBeNull()
  }
)
