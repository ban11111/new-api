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
  createRoute,
  createRouter,
} from '@tanstack/react-router'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test } from 'vitest'

import { AuthLayout } from '@/features/auth/auth-layout'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { PublicHeader } from '../components/public-header'
import { TopNav } from '../components/top-nav'

afterEach(() => {
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
  localStorage.removeItem('system-config-storage')
})

test('opens the scrollable mobile menu and keeps the site link in the safe area on the sign-in page', async () => {
  const client = new QueryClient()
  client.setQueryData(STATUS_QUERY_KEY, {})
  client.setQueryData(['notice'], { success: true, data: '' })
  useSystemConfigStore.getState().setLoading(false)
  const root = createRootRoute()
  const home = createRoute({
    getParentRoute: () => root,
    path: '/',
    component: () => (
      <PublicHeader showNotifications={false} showThemeSwitch={false} />
    ),
  })
  const signIn = createRoute({
    getParentRoute: () => root,
    path: '/sign-in',
    component: () => <AuthLayout>Sign-in form</AuthLayout>,
  })
  const router = createRouter({
    routeTree: root.addChildren([home, signIn]),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )

  const user = userEvent.setup()
  const header = screen.getByRole('banner')
  const current = header.querySelectorAll('.top-section[aria-current]')
  expect(current).toHaveLength(1)
  expect(current[0]).toHaveAttribute('href', '/')
  expect(
    within(header).getByRole('button', { name: 'Search models' })
  ).toHaveAttribute('href', '/pricing')
  expect(header).toHaveClass(
    'top-[env(safe-area-inset-top,0px)]',
    'left-[env(safe-area-inset-left,0px)]'
  )
  const toggle = within(header).getByRole('button', {
    name: 'Toggle navigation menu',
  })
  expect(toggle).toHaveAttribute('aria-expanded', 'false')
  await user.click(toggle)
  const sheet = await screen.findByRole('dialog', { name: 'Starlace AI' })
  expect(
    within(sheet).getByRole('button', { name: 'Change language' })
  ).toBeVisible()
  expect(toggle).toHaveAttribute('aria-expanded', 'true')
  await user.keyboard('{Escape}')
  await waitFor(() => expect(toggle).toHaveFocus())
  await user.click(toggle)
  const menuLink = await screen.findByRole('link', { name: 'Sign in' })
  const menu = menuLink.closest('.overflow-y-auto')
  expect(menu).toBeInTheDocument()
  expect(menu?.querySelector('nav')).toHaveClass('landscape:grid-cols-2')
  await user.click(menuLink)
  const brand = await screen.findByRole('heading', { name: 'Starlace AI' })
  expect(brand.closest('.absolute')).toHaveClass(
    'top-[max(var(--brand-inset),env(safe-area-inset-top,0px))]',
    'left-[max(var(--brand-inset),env(safe-area-inset-left,0px))]'
  )
  expect(brand.closest('.min-h-svh')).toContainElement(
    screen.getByText('Sign-in form')
  )
})

test('marks Console as current when managing keys and switches to pricing on navigation', async () => {
  const root = createRootRoute()
  const component = () => (
    <TopNav
      links={[
        { title: 'Console', href: '/dashboard' },
        { title: 'Pricing', href: '/pricing' },
      ]}
    />
  )
  const routes = ['/keys', '/pricing'].map((path) =>
    createRoute({ getParentRoute: () => root, path, component })
  )
  const router = createRouter({
    routeTree: root.addChildren(routes),
    history: createMemoryHistory({ initialEntries: ['/keys'] }),
  })
  await router.load()
  render(<RouterProvider router={router} />)
  expect(screen.getByRole('link', { name: 'Console' })).toHaveClass(
    'top-section'
  )
  expect(screen.getByRole('link', { name: 'Console' })).toHaveAttribute(
    'aria-current',
    'location'
  )
  await userEvent.setup().click(screen.getByRole('link', { name: 'Pricing' }))
  await waitFor(() =>
    expect(screen.getByRole('link', { name: 'Console' })).not.toHaveAttribute(
      'aria-current'
    )
  )
  expect(screen.getByRole('link', { name: 'Pricing' })).toHaveAttribute(
    'aria-current'
  )
})
