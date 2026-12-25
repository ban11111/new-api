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
import { render, screen, within } from '@testing-library/react'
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

  expect(
    screen.getByRole('button', { name: 'Use AI on your phone' })
  ).toHaveAttribute('href', '/keys?mobile=true')
  const steps = screen.getByRole('list', { name: 'Set up with CC Switch' })
  expect(steps).toHaveClass('grid', 'grid-cols-3')
  expect(
    within(steps)
      .getAllByRole('listitem')
      .map((step) => step.textContent)
  ).toEqual([
    'Install a suggested app',
    'Sign in and create an API key',
    'Import in one click to finish setup',
  ])
  expect(
    screen.queryByRole('button', { name: 'Copy API URL' })
  ).not.toBeInTheDocument()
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

  expect(
    screen.getByRole('button', { name: '推荐客户端与接入教程' })
  ).toBeEnabled()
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

it.each([false, true])(
  'links to CC Switch after the guide menu for signedIn=%s',
  async (signedIn) => {
    await renderHero({ signedIn })
    const quick = screen.getByRole('link', {
      name: 'CC Switch import guide',
    })
    expect(quick).toHaveAttribute('href', '/docs?guide=cc-switch')
    const menu = screen.getByRole('button', {
      name: 'Recommended apps and guides',
    })
    expect(
      menu.compareDocumentPosition(quick) & Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy()
  }
)

it('prioritizes the four desktop guides in the sheet without duplicating Codex', async () => {
  const user = userEvent.setup()
  await renderHero({ language: 'zh' })
  const steps = screen.getByRole('list', { name: '通过 CC Switch 接入' })
  expect(
    within(steps)
      .getAllByRole('listitem')
      .map((step) => step.textContent)
  ).toEqual([
    '安装任意\n推荐客户端',
    '登录并创建\nAPI 密钥',
    '一键导入\n完成配置',
  ])
  expect(screen.getByRole('link', { name: 'CC Switch 导入指南' })).toBeVisible()
  await user.click(screen.getByRole('button', { name: '推荐客户端与接入教程' }))
  const sheet = within(await screen.findByRole('dialog'))
  const links = sheet.getAllByRole('link')
  expect(links.slice(0, 4).map((link) => link.getAttribute('href'))).toEqual([
    '/docs?guide=codex-app',
    '/docs?guide=claude-desktop',
    '/docs?guide=antigravity',
    '/docs?guide=workbuddy',
  ])
  expect(links[0]).toHaveAccessibleName('Codex · 桌面版')
  expect(links[1]).toHaveAccessibleName('Claude · 桌面版')
  expect(
    links.filter(
      (link) => link.getAttribute('href') === '/docs?guide=codex-app'
    )
  ).toHaveLength(1)
  expect(
    sheet.queryByRole('link', { name: /Codex CLI|Claude Code/ })
  ).not.toBeInTheDocument()
})

it('opens the built-in guides when there is no external documentation link', async () => {
  const user = userEvent.setup()
  await renderHero({ signedIn: true, docsLink: '' })
  const trigger = screen.getByRole('button', {
    name: 'Recommended apps and guides',
  })
  await user.click(trigger)
  expect(
    await screen.findByRole('dialog', { name: 'Client setup guides' })
  ).toBeVisible()
  for (const name of ['Kelivo', 'Chatbox', 'RikkaHub']) {
    expect(screen.getByRole('link', { name })).toHaveAttribute(
      'href',
      `/docs?guide=${name.toLowerCase()}`
    )
  }
  expect(screen.getByRole('link', { name: 'GitHub Copilot' })).toHaveAttribute(
    'href',
    '/docs?guide=copilot'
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
  await user.click(
    screen.getByRole('button', { name: 'Recommended apps and guides' })
  )
  expect(await screen.findByRole('link', { name: 'API Keys' })).toHaveAttribute(
    'href',
    '/docs?guide=keys'
  )
})

it('keeps the setup steps visible when the docs module is hidden', async () => {
  await renderHero({ docs: false })
  expect(
    screen.queryByRole('link', { name: /CC Switch/ })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('link', { name: 'Codex CLI' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'Recommended apps and guides' })
  ).not.toBeInTheDocument()
  expect(screen.getByText(/Create a key →/)).toBeVisible()
})

it('keeps guides available without presenting a copyable address when status is unavailable', async () => {
  await renderHero({ unavailable: true })
  expect(
    screen.queryByRole('button', { name: 'Copy API URL' })
  ).not.toBeInTheDocument()
  expect(
    screen.getByRole('button', { name: 'Recommended apps and guides' })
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
