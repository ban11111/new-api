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
import { act, cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'

import { SidebarProvider } from '@/components/ui/sidebar'
import { ROLE } from '@/lib/roles'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'

import { Logo } from '../logo'
import { SystemBrand } from '../system-brand'

afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.reset()
})

test.each([ROLE.ADMIN, ROLE.SUPER_ADMIN])(
  'brand versions follow administrator role %i through sign-in, downgrade and sign-out',
  async (role) => {
    const client = new QueryClient()
    client.setQueryData(STATUS_QUERY_KEY, {
      system_name: 'Site',
      version: 'v1.2.3',
    })
    const auth = useAuthStore.getState().auth
    auth.reset('idle')
    render(
      <QueryClientProvider client={client}>
        <SidebarProvider>
          <SystemBrand defaultVersion='v0.1.0' />
          <Logo image={() => <svg />} name='Gateway' version='v4.5.6' />
        </SidebarProvider>
      </QueryClientProvider>
    )
    expect(screen.getByText('Site')).toBeVisible()
    expect(screen.getByText('Gateway')).toBeVisible()
    expect(screen.queryByText('v1.2.3')).not.toBeInTheDocument()
    expect(screen.queryByText('v4.5.6')).not.toBeInTheDocument()

    act(() => auth.setUser({ id: 1, username: 'admin', role }))
    expect(screen.getByText('v1.2.3')).toBeVisible()
    expect(screen.getByText('v4.5.6')).toBeVisible()

    act(() => auth.setUser({ id: 1, username: 'user', role: ROLE.USER }))
    expect(screen.queryByText('v1.2.3')).not.toBeInTheDocument()
    expect(screen.queryByText('v4.5.6')).not.toBeInTheDocument()
    act(() => auth.setUser({ id: 1, username: 'admin', role }))
    act(() => auth.reset())
    expect(screen.queryByText('v1.2.3')).not.toBeInTheDocument()
    expect(screen.queryByText('v4.5.6')).not.toBeInTheDocument()
    act(() => {
      client.setQueryData(STATUS_QUERY_KEY, { system_name: 'Updated' })
    })
    await screen.findByText('Updated')
    expect(screen.queryByText('v0.1.0')).not.toBeInTheDocument()
    client.clear()
  }
)
