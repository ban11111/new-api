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
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, expect, it } from 'vitest'

import zh from '@/i18n/locales/zh.json'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { Hero } from '../components/sections/hero'

async function renderHero(
  options: {
    signedIn?: boolean
    language?: string
    docsLink?: string
    registration?: boolean
    pricing?: boolean
    docs?: boolean
    unavailable?: boolean
  } = {}
) {
  const translations = createInstance()
  await translations.init({
    lng: options.language ?? 'en',
    resources: { en: { translation: {} }, zh },
  })
  const client = new QueryClient()
  client.setQueryData(
    STATUS_QUERY_KEY,
    options.unavailable
      ? null
      : {
          docs_link: options.docsLink ?? 'https://docs.newapi.pro',
          HeaderNavModules: {
            pricing: options.pricing ?? true,
            docs: options.docs ?? true,
          },
          register_enabled: options.registration ?? true,
          server_address: 'https://example.test/gateway/v1',
        }
  )

  const root = createRootRoute()
  const home = createRoute({
    getParentRoute: () => root,
    path: '/',
    component: () => <Hero isAuthenticated={options.signedIn} />,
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

it('shows the gateway headline and onboarding links to visitors', async () => {
  await renderHero()

  expect(screen.getByText('OpenAI-compatible Base URL')).toBeVisible()
  expect(screen.getByText('https://example.test/gateway/v1')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Copy API URL' })).toBeEnabled()
  expect(screen.getByRole('link', { name: 'GLM' })).toHaveAttribute(
    'href',
    '/pricing?search=glm'
  )
  expect(screen.queryByRole('link', { name: 'Qwen' })).not.toBeInTheDocument()
  expect(screen.getByRole('link', { name: 'Claude' })).toHaveAttribute(
    'href',
    '/pricing?search=claude'
  )
  expect(
    screen.getByRole('heading', {
      level: 1,
      name: 'Starlace AI',
    })
  ).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'Sign up for free' })
  ).toHaveAttribute('href', '/sign-up')
  expect(
    screen.getByRole('button', { name: 'Models & pricing' })
  ).toHaveAttribute('href', '/pricing')
})

it('keeps the English wordmark for the original Chinese site name', async () => {
  useSystemConfigStore.getState().setConfig({ systemName: '星织' })
  await renderHero({ language: 'zh' })

  expect(
    screen.getByRole('heading', { level: 1, name: 'Starlace AI' })
  ).toBeVisible()
  expect(screen.getByText('一个密钥，调用多种 AI 模型')).toBeVisible()
})

it('preserves the configured site name in Chinese and links signed-in users to the dashboard', async () => {
  useSystemConfigStore.getState().setConfig({ systemName: '演示站' })
  await renderHero({ signedIn: true, language: 'zh' })

  expect(screen.getByRole('button', { name: '接入指南' })).toBeEnabled()
  expect(screen.getByText('一个密钥，调用多种 AI 模型')).toBeVisible()
  expect(
    screen.getByRole('heading', { level: 1, name: '演示站' })
  ).toBeVisible()
  expect(
    screen.getByRole('button', { name: zh.translation.Console })
  ).toHaveAttribute('href', '/dashboard')
  expect(
    screen.queryByRole('button', { name: zh.translation['Sign up for free'] })
  ).not.toBeInTheDocument()
})

it('opens the built-in guides when there is no external documentation link', async () => {
  const user = userEvent.setup()
  await renderHero({ signedIn: true, docsLink: '' })
  const trigger = screen.getByRole('button', { name: 'Connection guides' })
  await user.click(trigger)
  expect(
    await screen.findByRole('dialog', { name: 'Connection guides' })
  ).toBeVisible()
  expect(screen.getByRole('link', { name: 'Claude Code' })).toHaveAttribute(
    'href',
    '/docs?guide=claude-code'
  )
  expect(screen.getByRole('link', { name: 'API Keys' })).toHaveAttribute(
    'href',
    '/keys'
  )
  expect(screen.getByRole('link', { name: 'Docs' })).toHaveAttribute(
    'href',
    '/docs'
  )
})

it('offers sign-in when the site does not accept new accounts', async () => {
  await renderHero({ registration: false })
  expect(screen.getByRole('button', { name: 'Sign in' })).toHaveAttribute(
    'href',
    '/sign-in'
  )
})

it('keeps the key guide accessible to visitors when pricing is disabled', async () => {
  const user = userEvent.setup()
  await renderHero({ pricing: false })
  expect(
    screen.queryByRole('button', { name: 'Models & pricing' })
  ).not.toBeInTheDocument()
  expect(screen.queryByRole('link', { name: 'Claude' })).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Connection guides' }))
  expect(await screen.findByRole('link', { name: 'API Keys' })).toHaveAttribute(
    'href',
    '/docs?guide=keys'
  )
})

it('copies the configured gateway URL and confirms the action', async () => {
  const user = userEvent.setup()
  await renderHero()
  await user.click(screen.getByRole('button', { name: 'Copy API URL' }))
  expect(await navigator.clipboard.readText()).toBe(
    'https://example.test/gateway/v1'
  )
  expect(await screen.findByRole('button', { name: 'Copied' })).toBeVisible()
})

it('keeps the endpoint available when the docs module is hidden', async () => {
  await renderHero({ docs: false })
  expect(
    screen.queryByRole('link', { name: 'Codex CLI' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'Connection guides' })
  ).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Copy API URL' })).toBeEnabled()
})

it('keeps guides available without presenting a copyable address when status is unavailable', async () => {
  await renderHero({ unavailable: true })
  expect(screen.getByRole('status')).toHaveTextContent(
    'Could not load the API address'
  )
  expect(
    screen.queryByRole('button', { name: 'Copy API URL' })
  ).not.toBeInTheDocument()
  expect(
    screen.getByRole('button', { name: 'Connection guides' })
  ).toBeEnabled()
})

it('links from models to individual tool guides without opening the quick menu', async () => {
  await renderHero()
  expect(
    screen.getByRole('heading', { level: 2, name: 'Connect your tools' })
  ).toBeVisible()
  expect(screen.getByRole('link', { name: 'Codex App' })).toHaveAttribute(
    'href',
    '/docs?guide=codex-app'
  )
  expect(screen.getByRole('link', { name: 'Codex CLI' })).toHaveAttribute(
    'href',
    '/docs?guide=codex'
  )
  expect(screen.getByRole('link', { name: 'API Keys' })).toHaveAttribute(
    'href',
    '/docs?guide=keys'
  )
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
})
