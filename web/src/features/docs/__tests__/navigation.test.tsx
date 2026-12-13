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
import { afterEach, expect, it, vi } from 'vitest'

import * as api from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { Route } from '@/routes/docs'

import { Docs } from '../index'

afterEach(() => {
  vi.restoreAllMocks()
})

async function openGuide(
  guide: string,
  address: string | null = 'https://example.org/gw/v1/'
) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  if (address) {
    client.setQueryData(STATUS_QUERY_KEY, {
      api_info: [{ url: address }],
      docs_link: 'https://docs.newapi.pro',
    })
  }
  client.setQueryData(['notice'], { success: true, data: '' })
  const root = createRootRoute()
  const docs = createRoute({
    getParentRoute: () => root,
    path: '/docs',
    validateSearch: Route.options.validateSearch,
    component: Docs,
  })
  const router = createRouter({
    routeTree: root.addChildren([docs]),
    history: createMemoryHistory({ initialEntries: [`/docs?guide=${guide}`] }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  return userEvent.setup()
}

it('opens the built-in guide from both header menus even with a legacy docs URL', async () => {
  const user = await openGuide('codex')
  await user.click(
    screen.getByRole('button', { name: 'Toggle navigation menu' })
  )
  const links = screen.getAllByRole('link', { name: 'Docs' })
  expect(links).toHaveLength(2)
  for (const link of links) {
    expect(link).toHaveAttribute('href', '/docs')
    expect(link).not.toHaveAttribute('target', '_blank')
  }
  await user.click(screen.getByTitle('Docs'))
  expect(
    await screen.findByRole('heading', { name: 'CC Switch' })
  ).toBeVisible()
})

it('falls back to CC Switch for unknown guides and opens a shareable client guide', async () => {
  const user = await openGuide('unknown')
  expect(screen.getByRole('heading', { name: 'CC Switch' })).toBeVisible()
  const article = within(screen.getByRole('article'))
  expect(article.getByText('API Keys').closest('a')).toHaveAttribute(
    'href',
    '/keys'
  )
  const work = screen.getByRole('link', { name: 'WorkBuddy' })
  expect(work).toHaveAttribute('href', '/docs?guide=workbuddy')
  await user.click(work)
  expect(
    await screen.findByText('https://example.org/gw/v1/chat/completions')
  ).toBeVisible()
})

it('switches from a full WorkBuddy endpoint to a base URL and a root URL on mobile', async () => {
  const user = await openGuide('workbuddy')
  const manual = screen.getByRole('tab', { name: 'Manual setup' })
  const select = screen.getByRole('combobox', { name: 'Docs' })
  expect(select).toHaveDisplayValue('WorkBuddy')
  expect(
    screen.getByRole('heading', { name: 'WorkBuddy' }).closest('header')
  ).toHaveClass('max-lg:landscape:sr-only')
  expect(manual).toHaveAttribute('aria-selected', 'false')
  await user.click(manual)
  expect(await screen.findByText('https://example.org/gw/v1')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Copy URL' }))
  expect(await navigator.clipboard.readText()).toBe('https://example.org/gw/v1')
  expect(screen.getByRole('link', { name: 'Codex CLI' })).toHaveAttribute(
    'href',
    '/docs?guide=codex&method=manual'
  )
  await user.selectOptions(select, 'deepseek')
  expect(await screen.findByText(/Custom model API/)).toBeVisible()
  expect(screen.getByRole('article')).not.toHaveTextContent('WorkBuddy')
  expect(screen.getByRole('article')).not.toHaveTextContent('cURL')
  await user.selectOptions(select, 'gemini-cli')
  expect(await screen.findByText('https://example.org/gw')).toBeVisible()
  expect(screen.queryByText(/deepseek-flash/)).not.toBeInTheDocument()
  expect(screen.getByRole('tabpanel')).toHaveTextContent('GEMINI_API_KEY')
})

it('opens a manual Codex link and switches back to import without showing the config', async () => {
  const user = await openGuide('codex&method=manual')
  const tab = screen.getByRole('tab', { name: 'Manual setup' })
  expect(tab).toHaveAttribute('aria-selected', 'true')
  await user.click(screen.getByRole('button', { name: /config.toml/ }))
  await user.click(await screen.findByRole('button', { name: 'Copy code' }))
  const code = await navigator.clipboard.readText()
  expect(code).toContain('base_url = "https://example.org/gw/v1"')
  expect(code).toContain('env_key = "XINGZHI_API_KEY"')
  expect(code).toContain('wire_api = "responses"')
  await user.click(screen.getByRole('tab', { name: 'With CC Switch' }))
  expect(await screen.findByText(/choose Import to CC Switch/)).toBeVisible()
  expect(screen.getByRole('tabpanel')).not.toHaveTextContent('XINGZHI_API_KEY')
})

it('shows direct instructions without a switcher for manual-only tools', async () => {
  await openGuide('cline')
  expect(screen.queryByRole('tablist')).not.toBeInTheDocument()
  expect(screen.getByText('Manual setup')).toBeVisible()
  expect(screen.getByText(/Open Cline settings/)).toBeVisible()
})

it('updates the copied request URL and credentials header when the protocol changes', async () => {
  const user = await openGuide('api')
  const protocol = screen.getByRole('combobox', { name: 'Endpoint' })
  expect(screen.getByText(/curl -sS/)).toHaveTextContent(
    'https://example.org/gw/v1/models'
  )
  await user.selectOptions(protocol, 'Anthropic Messages')
  await user.click(screen.getByRole('button', { name: 'Copy code' }))
  const code = await navigator.clipboard.readText()
  expect(code).toContain('https://example.org/gw/v1/messages')
  expect(code).toContain('x-api-key: $OPENAI_API_KEY')
  expect(code).not.toContain('Bearer')
  await user.selectOptions(protocol, 'Gemini generateContent')
  expect(screen.getByText(/curl -sS/)).toHaveTextContent(
    '/gw/v1beta/models/MODEL_ID:generateContent'
  )
  expect(screen.getByText(/curl -sS/)).toHaveTextContent('x-goog-api-key')
})

it('withholds the copy action until the gateway is known and explains a failed lookup', async () => {
  let fail: (error: Error) => void = () => {}
  const pending = new Promise<never>((_, reject) => {
    fail = reject
  })
  vi.spyOn(api, 'getStatus').mockReturnValue(pending)
  await openGuide('workbuddy', null)
  const article = within(screen.getByRole('article'))
  expect(article.getByRole('status')).toBeInTheDocument()
  expect(
    article.queryByRole('button', { name: 'Copy URL' })
  ).not.toBeInTheDocument()
  fail(new Error('unavailable'))
  expect(await article.findByRole('alert')).toHaveTextContent(/API address/)
  expect(
    article.queryByRole('button', { name: 'Copy URL' })
  ).not.toBeInTheDocument()
})

it('opens the matching DeepSeek setup screenshot and restores keyboard focus on escape', async () => {
  const user = await openGuide('deepseek')
  const trigger = screen.getAllByRole('button', { name: 'View screenshot' })[1]
  await user.click(trigger)
  const dialog = await screen.findByRole('dialog', { name: 'DeepSeek Harness' })
  const image = within(dialog).getByRole('img', {
    name: /OpenAI Chat Completions/,
  })
  expect(image).toHaveAttribute('src', '/guide-images/dsh-form.jpg')
  expect(image.closest('a')).toHaveAttribute(
    'href',
    '/guide-images/dsh-form.jpg'
  )
  await user.keyboard('{Escape}')
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  expect(trigger).toHaveFocus()
})
it('copies shell-specific Gemini commands using the root URL and a hidden key prompt', async () => {
  const user = await openGuide('gemini-cli&method=manual')
  await user.click(screen.getByRole('button', { name: /Windows PowerShell/ }))
  await user.click(await screen.findByRole('button', { name: 'Copy code' }))
  const code = await navigator.clipboard.readText()
  expect(code).toContain(
    "$env:GOOGLE_GEMINI_BASE_URL = 'https://example.org/gw'"
  )
  expect(code).toContain('$env:GEMINI_API_KEY = ')
  expect(code).toContain('-AsSecureString')
  expect(code).toContain('gemini -m MODEL_ID')
})

it('separates the Harness GUI and headless profiles and keeps the chosen setup method', async () => {
  const user = await openGuide('deepseek&method=manual')
  const article = within(screen.getByRole('article'))
  expect(article.getByText(/Set up later/)).toBeVisible()
  expect(
    article.getByRole('link', { name: 'DeepSeek Harness CLI' })
  ).toHaveClass('max-lg:landscape:col-start-2', 'max-lg:landscape:row-start-1')
  expect(article.getByText(/npx @deepseek-ai\/dsh web/)).toBeVisible()
  await user.click(article.getByRole('link', { name: 'DeepSeek Harness CLI' }))
  expect(await screen.findByText(/dsh headless --help/)).toBeVisible()
  expect(screen.getByRole('tab', { name: 'Manual setup' })).toHaveAttribute(
    'aria-selected',
    'true'
  )
  await user.click(screen.getByRole('button', { name: /cordis.patch.yml/ }))
  const config = await screen.findByText(/apiKeyEnv: XINGZHI_API_KEY/)
  expect(config).toHaveTextContent('baseURL: "https://example.org/gw/v1"')
  expect(config).toHaveTextContent('provider: xingzhi')
  await user.click(screen.getByRole('tab', { name: 'With CC Switch' }))
  expect(await screen.findByText(/dsh headless --help/)).toBeVisible()
  expect(screen.getByRole('tabpanel')).not.toHaveTextContent('XINGZHI_API_KEY')
})
it('keeps the DeepSeek cURL request in the API protocol selector', async () => {
  const user = await openGuide('api')
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Endpoint' }),
    'DeepSeek'
  )
  expect(screen.getByText(/curl -sS/)).toHaveTextContent(
    '/gw/v1/chat/completions'
  )
  expect(screen.getByText(/curl -sS/)).toHaveTextContent(
    '"reasoning_effort": "high"'
  )
})
it('keeps a gateway prefix without duplicating the Gemini API version', async () => {
  const user = await openGuide(
    'antigravity&method=manual',
    'https://example.org/gw/v1beta/'
  )
  await user.click(screen.getByRole('button', { name: 'Copy URL' }))
  expect(await navigator.clipboard.readText()).toBe('https://example.org/gw')
  await user.click(screen.getByRole('button', { name: /config.json/ }))
  await user.click(await screen.findByRole('button', { name: 'Copy code' }))
  expect(JSON.parse(await navigator.clipboard.readText()).gateway.url).toBe(
    'https://example.org/gw'
  )
})

it('distinguishes the Antigravity desktop gateway from manual agy configuration', async () => {
  const user = await openGuide('antigravity&method=manual')
  const article = within(screen.getByRole('article'))
  expect(article.getByText(/Google AI Studio/)).toBeVisible()
  const manual = article.getByRole('tab', { name: 'Manual setup' })
  expect(manual).toHaveAttribute('aria-selected', 'true')
  await user.click(article.getByRole('button', { name: /config.json/ }))
  await user.click(await screen.findByRole('button', { name: 'Copy code' }))
  expect(JSON.parse(await navigator.clipboard.readText())).toEqual({
    gateway: {
      enabled: true,
      url: 'https://example.org/gw',
      apiKey: 'API_KEY',
      wireProtocol: 'genai',
    },
    models: {
      defaultModelId: 'gemini-3.8-flash',
      list: [
        { modelId: 'gemini-3.8-flash' },
        { modelId: 'gemini-3.8-flash-low' },
        { modelId: 'gemini-3.8-flash-high' },
      ],
    },
  })
  expect(article.getByText(/Thinking effort/)).toHaveTextContent(
    'Low, Medium or High'
  )
  const screenshots = article.getAllByRole('button', {
    name: 'View screenshot',
  })
  for (const [i, file] of [
    'antigravity',
    'agy-config',
    'agy-effort',
  ].entries()) {
    await user.click(screenshots[i])
    const dialog = within(await screen.findByRole('dialog'))
    expect(dialog.getByRole('img')).toHaveAttribute(
      'src',
      `/guide-images/${file}.jpg`
    )
    await user.keyboard('{Escape}')
  }
  await user.click(article.getByRole('tab', { name: 'With CC Switch' }))
  expect(await article.findByText(/Choose Gemini native/)).toBeVisible()
  expect(
    article.getByText(/Add manually for each missing row/)
  ).toHaveTextContent('gemini-3.8-flash-low and gemini-3.8-flash-high')
  expect(article.getByText(/Thinking effort/)).toHaveTextContent(
    'Low, Medium or High'
  )
  const switchShots = article.getAllByRole('button', {
    name: 'View screenshot',
  })
  for (const [i, file] of [
    'antigravity-model',
    'cc-flash',
    'cc-menu',
  ].entries()) {
    await user.click(switchShots[i])
    expect(
      within(await screen.findByRole('dialog')).getByRole('img')
    ).toHaveAttribute('src', `/guide-images/${file}.jpg`)
    await user.keyboard('{Escape}')
  }
  expect(
    article.queryByRole('button', { name: /config.json/ })
  ).not.toBeInTheDocument()
  await user.click(manual)
  await user.click(article.getByRole('link', { name: 'Antigravity CLI' }))
  expect(await screen.findByText(/modelProvider/)).toBeVisible()
  await user.click(screen.getByRole('button', { name: /Bash/ }))
  const cmd = await screen.findByText(/export GOOGLE_GEMINI_BASE_URL/)
  expect(cmd).toHaveTextContent(
    "GOOGLE_GEMINI_BASE_URL='https://example.org/gw'"
  )
  expect(cmd).toHaveTextContent('agy --model MODEL_ID')
})
it('uses separate client and CLI entries without installing CLI packages on desktop pages', async () => {
  const user = await openGuide('codex-app')
  const select = screen.getByRole('combobox', { name: 'Docs' })
  for (const [app, cli] of [
    ['codex-app', 'codex'],
    ['claude-desktop', 'claude-code'],
    ['cline', 'cline-cli'],
    ['copilot', 'copilot-cli'],
  ]) {
    await user.selectOptions(select, app)
    const article = within(screen.getByRole('article'))
    expect(
      article.queryByRole('button', { name: /Install / })
    ).not.toBeInTheDocument()
    expect(
      article.getAllByRole('button', { name: 'View screenshot' }).length
    ).toBeGreaterThan(0)
    await user.selectOptions(select, cli)
    expect(
      await screen.findByRole('button', { name: /Install .*CLI/ })
    ).toBeVisible()
  }
})
