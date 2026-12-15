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
import { render, screen } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, expect, it } from 'vitest'

import zh from '@/i18n/locales/zh.json'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { Hero } from '../components/sections/hero'

async function renderHero(
  isAuthenticated: boolean,
  language = 'en',
  docsLink = 'https://docs.newapi.pro',
  registration = true
) {
  const translations = createInstance()
  await translations.init({
    lng: language,
    resources: { en: { translation: {} }, zh },
  })
  const client = new QueryClient()
  client.setQueryData(STATUS_QUERY_KEY, {
    docs_link: docsLink,
    register_enabled: registration,
    server_address: 'https://example.test/gateway/v1',
  })

  const root = createRootRoute()
  const home = createRoute({
    getParentRoute: () => root,
    path: '/',
    component: () => <Hero isAuthenticated={isAuthenticated} />,
  })
  const router = createRouter({
    routeTree: root.addChildren([home]),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  await router.load()
  return render(
    <I18nextProvider i18n={translations}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>
  )
}

afterEach(() => {
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
  localStorage.removeItem('system-config-storage')
})

it('presents the default site name and onboarding links to visitors', async () => {
  await renderHero(false)
  expect(screen.getByRole('button', { name: 'Docs' })).toHaveAttribute(
    'href',
    '/docs'
  )

  expect(screen.getByText('https://example.test/gateway/v1')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Copy API URL' })).toBeEnabled()
  expect(screen.getByRole('link', { name: 'Claude' })).toHaveAttribute(
    'href',
    '/pricing?search=claude'
  )
  expect(screen.getByRole('link', { name: 'Claude Code' })).toHaveAttribute(
    'href',
    '/docs?guide=claude-code'
  )
  expect(
    screen.getByRole('heading', { level: 1, name: 'Starlace AI' })
  ).toBeVisible()
  expect(screen.getByRole('button', { name: 'Get Started' })).toHaveAttribute(
    'href',
    '/sign-up'
  )
  expect(screen.getByRole('button', { name: 'View Pricing' })).toHaveAttribute(
    'href',
    '/pricing'
  )
})

it('preserves the configured site name in Chinese and links signed-in users to the dashboard', async () => {
  useSystemConfigStore.getState().setConfig({ systemName: '演示站' })
  await renderHero(true, 'zh')

  expect(
    screen.getByRole('button', { name: zh.translation.Docs })
  ).toHaveAttribute('href', '/docs')
  expect(screen.getByText('一个 API，连接多种模型')).toBeVisible()
  expect(
    screen.getByRole('heading', { level: 1, name: '演示站' })
  ).toBeVisible()
  expect(
    screen.getByRole('button', { name: zh.translation['Go to Dashboard'] })
  ).toHaveAttribute('href', '/dashboard')
  expect(
    screen.queryByRole('button', { name: zh.translation['Get Started'] })
  ).not.toBeInTheDocument()
})

it('opens the built-in guides when there is no external documentation link', async () => {
  await renderHero(true, 'en', '')
  expect(screen.getByRole('button', { name: 'Docs' })).toHaveAttribute(
    'href',
    '/docs'
  )
})

it('offers sign-in when the site does not accept new accounts', async () => {
  await renderHero(false, 'en', '', false)
  expect(screen.getByRole('button', { name: 'Get Started' })).toHaveAttribute(
    'href',
    '/sign-in'
  )
})
