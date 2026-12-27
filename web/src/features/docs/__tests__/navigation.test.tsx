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
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { parse } from 'yaml'

import * as api from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { Route } from '@/routes/docs'

import { Docs } from '../index'

beforeEach(() => {
  vi.spyOn(navigator, 'platform', 'get').mockReturnValue('Linux x86_64')
})

afterEach(() => {
  vi.unstubAllGlobals()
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
  const desktopLink = screen.getByRole('link', { name: 'Docs' })
  await user.click(
    screen.getByRole('button', { name: 'Toggle navigation menu' })
  )
  const menu = await screen.findByRole('dialog')
  const mobileLink = within(menu).getByRole('link', { name: 'Docs' })
  for (const link of [desktopLink, mobileLink]) {
    expect(link).toHaveAttribute('href', '/docs')
    expect(link).not.toHaveAttribute('target', '_blank')
  }
  await user.click(mobileLink)
  expect(
    await screen.findByRole('heading', { name: 'CC Switch' })
  ).toBeVisible()
})

it('falls back to CC Switch for unknown guides and opens a shareable client guide', async () => {
  const user = await openGuide('unknown')
  expect(screen.getByRole('heading', { name: 'CC Switch' })).toBeVisible()
  const article = within(screen.getByRole('article'))
  await user.click(article.getByRole('button', { name: 'Create API Key' }))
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

it.each([
  [
    'workbuddy',
    'https://www.starlace-ai.com/v1/chat/completions',
    'import-workbuddy',
  ],
  ['antigravity', 'https://www.starlace-ai.com', 'import-agy'],
  ['antigravity-cli', 'https://www.starlace-ai.com', 'import-agy'],
])(
  'shows the www import address and app picker for %s',
  async (guide, endpoint, image) => {
    const user = await openGuide(guide, 'https://starlace-ai.com')
    expect(screen.getByText(endpoint)).toBeVisible()
    await user.click(
      screen.getAllByRole('button', { name: 'View screenshot' })[0]
    )
    expect(
      within(await screen.findByRole('dialog')).getByRole('img')
    ).toHaveAttribute('src', `/guide-images/${image}.jpg`)
  }
)

it('switches from a full WorkBuddy endpoint to a base URL and a root URL on mobile', async () => {
  const user = await openGuide('workbuddy')
  const manual = screen.getByRole('tab', { name: 'Manual setup' })
  const select = screen.getByRole('combobox', { name: 'Docs' })
  expect(select).toHaveDisplayValue('WorkBuddy')
  expect(
    screen.getByText(/Choose WorkBuddy and a Chat Completions model/)
  ).toHaveTextContent('gpt-6.3-astra')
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
  expect(code).not.toContain('model_reasoning_effort')
  expect(code).not.toMatch(/approval_policy|approvals_reviewer/)
  await user.click(screen.getByRole('tab', { name: 'With CC Switch' }))
  expect(
    await screen.findByText(/Choose CC Switch next to your key/)
  ).toBeVisible()
  expect(screen.getByRole('tabpanel')).not.toHaveTextContent('XINGZHI_API_KEY')
})

it.each([
  ['MacIntel', 'codex', 'macOS Keychain'],
  ['Win32', 'codex-app', 'Windows'],
])(
  'defaults to persistent storage on %s for %s',
  async (platform, id, name) => {
    vi.spyOn(navigator, 'platform', 'get').mockReturnValue(platform)
    await openGuide(`${id}&method=manual`)
    expect(screen.getByRole('radio', { name })).toBeChecked()
    expect(screen.queryByRole('button', { name: /Bash/ })).toBeNull()
  }
)

it('sets up Keychain once for macOS and preserves Windows user variables as a separate choice', async () => {
  vi.spyOn(navigator, 'platform', 'get').mockReturnValue('MacIntel')
  const user = await openGuide('codex-app&method=manual')
  const steps = within(screen.getByRole('article')).getAllByRole('listitem')
  expect(steps).toHaveLength(4)
  const keys = within(steps[1]).getByRole('button', { name: /At the prompt/ })
  expect(keys).toHaveAttribute('target', '_blank')
  expect(keys).toHaveAttribute('href', '/keys')
  expect(screen.getByRole('radio', { name: 'macOS Keychain' })).toBeChecked()
  await user.click(
    within(steps[0]).getByRole('button', { name: 'Run the Terminal command' })
  )
  const prompt = within(await screen.findByRole('dialog'))
  expect(prompt.getByText(/password data for new item/)).toBeVisible()
  expect(prompt.getByText(/To change the key/)).toHaveTextContent(
    'fully quit and restart Codex'
  )
  await user.click(prompt.getByRole('button', { name: 'Copy code' }))
  expect(await navigator.clipboard.readText()).toBe(
    "/usr/bin/security add-generic-password -U -s 'Starlace AI' -a codex -w"
  )
  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('button', { name: /config.toml/ }))
  await user.click(await screen.findByRole('button', { name: 'Copy code' }))
  const config = await navigator.clipboard.readText()
  expect(config).toContain('[model_providers.gateway.auth]')
  expect(config).toContain('command = "/usr/bin/security"')
  expect(config).toContain(
    'args = ["find-generic-password", "-s", "Starlace AI", "-a", "codex", "-w"]'
  )
  expect(config).not.toMatch(/env_key|experimental_bearer_token/)
  const setup = within(screen.getByRole('dialog'))
  await user.click(setup.getByRole('tab', { name: 'Existing file' }))
  await user.click(setup.getByRole('button', { name: 'Copy code' }))
  expect(await navigator.clipboard.readText()).toBe(
    config.slice(config.indexOf('[model_providers.gateway]'))
  )
  await user.keyboard('{Escape}')
  for (const [index, image] of [
    [0, 'codex-terminal'],
    [2, 'codex-keychain'],
  ] as const) {
    await user.click(
      within(steps[index]).getByRole('button', { name: 'View screenshot' })
    )
    const viewer = within(await screen.findByRole('dialog'))
    expect(viewer.getByRole('img')).toHaveAttribute(
      'src',
      `/guide-images/${image}.jpg`
    )
    if (index === 0) {
      const command = viewer.getByRole('button', { name: '1 Command' })
      const region = viewer.getByRole('region')
      await user.click(command)
      expect(command).toHaveAttribute('aria-pressed', 'true')
      expect(region).not.toHaveTextContent('1')
      region.scrollLeft = 120
      await user.click(command)
      expect(region.scrollLeft).toBe(0)
      expect(region).toHaveTextContent('1')
    } else {
      expect(viewer.getByText('"https://example.org/gw/v1"')).toBeVisible()
      expect(viewer.getByText('"gpt-6.3-astra"')).toBeVisible()
    }
    await user.keyboard('{Escape}')
  }
  await user.click(screen.getByRole('radio', { name: 'Windows' }))
  expect(await screen.findByText(/User variables/)).toHaveTextContent(
    'XINGZHI_API_KEY'
  )
  expect(
    screen.queryByRole('button', {
      name: 'Run the Terminal command',
    })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('tab', { name: 'With CC Switch' }))
  expect(screen.getByRole('tabpanel')).not.toHaveTextContent('XINGZHI_API_KEY')
})

it('remembers CLI and desktop storage separately when switching guides on a Mac', async () => {
  vi.spyOn(navigator, 'platform', 'get').mockReturnValue('MacIntel')
  const user = await openGuide('codex&method=manual')
  const choose = screen.getByRole('combobox', { name: 'Docs' })
  await user.click(screen.getByRole('radio', { name: 'Environment variables' }))
  await user.selectOptions(choose, 'codex-app')
  expect(
    await screen.findByRole('radio', { name: 'Windows' })
  ).not.toBeChecked()
  expect(screen.getByRole('radio', { name: 'macOS Keychain' })).toBeChecked()
  expect(screen.queryByText(/User variables/)).not.toBeInTheDocument()
  await user.click(screen.getByRole('radio', { name: 'Save in config.toml' }))
  await user.selectOptions(choose, 'codex')
  expect(
    await screen.findByRole('radio', { name: 'Environment variables' })
  ).toBeChecked()
  await user.selectOptions(choose, 'codex-app')
  expect(
    await screen.findByRole('radio', { name: 'Windows' })
  ).not.toBeChecked()
  expect(
    screen.getByRole('radio', { name: 'Save in config.toml' })
  ).toBeChecked()
})

it.each([
  ['codex', 'XINGZHI_API_KEY', 'codex'],
  ['deepseek-cli', 'XINGZHI_API_KEY', 'dsh headless "Reply OK"'],
  ['claude-code', 'ANTHROPIC_AUTH_TOKEN', 'claude --model MODEL_ID'],
  ['gemini-cli', 'GEMINI_API_KEY', 'gemini -m MODEL_ID'],
  ['antigravity-cli', 'GEMINI_API_KEY', 'agy --model MODEL_ID'],
])(
  'copies a complete, session-scoped Bash and zsh launch for %s',
  async (id, key, launch) => {
    const user = await openGuide(`${id}&method=manual`)
    await user.click(screen.getByRole('button', { name: /Bash/ }))
    await user.click(await screen.findByRole('button', { name: 'Copy code' }))
    const code = await navigator.clipboard.readText()
    expect(code).toContain(`read -rs ${key}`)
    expect(code).toContain(`export ${key}`)
    expect(code).toContain(launch)
    expect(code).not.toContain('read -rsp')
  }
)

it.each(['codex', 'codex-app'])(
  'offers optional auto-review separately for CC Switch and manual setup in %s',
  async (id) => {
    const user = await openGuide(id)
    const trigger = () => screen.getByRole('button', { name: 'Auto-review' })
    const dialog = { name: 'Codex auto-review (optional)' }
    expect(
      screen.queryByRole('button', { name: 'Auto-review' })
    ).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Advanced Settings' }))
    const providerTrigger = trigger()
    await user.click(providerTrigger)
    const provider = await screen.findByRole('dialog', dialog)
    expect(provider).toHaveTextContent(/In CC Switch, edit config.toml/)
    await user.click(
      within(provider).getByRole('button', { name: 'Copy code' })
    )
    await user.keyboard('{Escape}')
    await waitFor(() => expect(providerTrigger).toHaveFocus())
    await user.click(screen.getByRole('tab', { name: 'Manual setup' }))
    await screen.findByRole('radio', { name: 'macOS Keychain' })
    await user.click(screen.getByRole('button', { name: 'Advanced Settings' }))
    trigger().focus()
    await user.keyboard('{Enter}')
    const manual = await screen.findByRole('dialog', dialog)
    expect(manual).toHaveTextContent('~/.codex/config.toml')
    expect(manual).toHaveTextContent('before the first [section]')
    expect(manual).toHaveTextContent('codex-auto-review')
    await user.click(within(manual).getByRole('button', { name: 'Copy code' }))
    expect(await navigator.clipboard.readText()).toBe(
      'approval_policy = "on-request"\napprovals_reviewer = "auto_review"'
    )
  }
)

it.each(['codex', 'codex-app'])(
  'separates CC Switch edits from a complete manual effort example for %s',
  async (id) => {
    const user = await openGuide(id)
    const toggle = () =>
      screen.getByRole('button', { name: 'Advanced Settings' })
    const full = { name: 'Full config.toml example' }
    expect(toggle()).toHaveAttribute('aria-expanded', 'false')
    await user.click(toggle())
    expect(toggle()).toHaveAttribute('aria-expanded', 'true')
    expect(
      screen.getByText(/In CC Switch, edit your Codex provider/)
    ).toBeVisible()
    expect(screen.queryByRole('button', full)).not.toBeInTheDocument()
    await user.click(await screen.findByRole('button', { name: 'Copy code' }))
    expect(await navigator.clipboard.readText()).toBe(
      'model_reasoning_effort = "high"'
    )
    await user.click(screen.getByRole('tab', { name: 'Manual setup' }))
    expect(toggle()).toHaveAttribute('aria-expanded', 'false')
    await user.click(toggle())
    expect(
      screen.getByText(/at the top of ~\/.codex\/config.toml/)
    ).toBeVisible()
    const example = screen.getByRole('button', full)
    await user.click(example)
    const dialog = within(await screen.findByRole('dialog', full))
    await user.click(dialog.getByRole('button', { name: 'Copy code' }))
    const [defaults, provider] = (await navigator.clipboard.readText()).split(
      '[model_providers.gateway]'
    )
    expect(defaults).toContain('model = "gpt-6.3-astra"')
    expect(defaults).toMatch(/^model_reasoning_effort = "high"$/m)
    expect(provider).toContain('base_url = "https://example.org/gw/v1"')
    if (id === 'codex-app') {
      expect(provider).toContain('[model_providers.gateway.auth]')
      expect(provider).not.toMatch(/env_key|experimental_bearer_token/)
    } else {
      expect(provider).toContain('env_key = "XINGZHI_API_KEY"')
    }
    expect(provider).toContain('wire_api = "responses"')
    expect(provider).not.toContain('model_reasoning_effort')
    await user.click(dialog.getByRole('tab', { name: 'Existing file' }))
    expect(dialog.getByText(/model_reasoning_effort = "high"/)).toBeVisible()
    await user.click(dialog.getByRole('button', { name: 'Copy code' }))
    expect(await navigator.clipboard.readText()).toBe(
      `[model_providers.gateway]${provider}`
    )
    await user.keyboard('{Escape}')
    expect(example).toHaveFocus()
  }
)

it.each(['codex-app', 'codex'])(
  'keeps %s key storage and model consistent across manual examples',
  async (id) => {
    const user = await openGuide(`${id}&method=manual`)
    const article = within(screen.getByRole('article'))
    const env = article.getByRole('radio', {
      name: id === 'codex-app' ? 'Windows' : 'Environment variables',
    })
    const models = article.getByRole('combobox', { name: 'Default model' })
    expect(
      within(models)
        .getAllByRole('option')
        .map((o) => o.textContent)
    ).toEqual(['gpt-6.3-astra', 'gpt-6.2-sol', 'gpt-6.2-astra'])
    await user.click(
      article.getByRole('radio', { name: 'Save in config.toml' })
    )
    await user.click(article.getByRole('button', { name: /config.toml/ }))
    await user.selectOptions(models, 'gpt-6.2-sol')
    await user.click(article.getByRole('button', { name: 'Copy code' }))
    const plain = await navigator.clipboard.readText()
    expect(plain).toContain('experimental_bearer_token = "API_KEY"')
    expect(plain).toContain('model = "gpt-6.2-sol"')
    expect(plain).not.toMatch(/env_key|gateway.auth/)
    expect(
      article.queryByRole('button', { name: /Windows/ })
    ).not.toBeInTheDocument()
    await user.click(article.getByRole('button', { name: 'Advanced Settings' }))
    await user.click(
      article.getByRole('button', { name: 'Full config.toml example' })
    )
    await user.click(
      within(await screen.findByRole('dialog')).getByRole('button', {
        name: 'Copy code',
      })
    )
    expect(
      (await navigator.clipboard.readText()).replace(
        '\nmodel_reasoning_effort = "high"',
        ''
      )
    ).toBe(plain)
    await user.keyboard('{Escape}')
    await user.click(article.getByRole('button', { name: 'Advanced Settings' }))
    await user.click(env)
    await user.click(article.getByRole('button', { name: 'Copy code' }))
    const restored = await navigator.clipboard.readText()
    expect(restored).toContain('env_key = "XINGZHI_API_KEY"')
    expect(restored).not.toMatch(/experimental_bearer_token|gateway.auth/)
    expect(restored).toContain('model = "gpt-6.2-sol"')
    await user.click(article.getByRole('tab', { name: 'With CC Switch' }))
    expect(article.queryByRole('radio')).not.toBeInTheDocument()
  }
)

it('shows how to switch the CLI model without rewriting the gateway', async () => {
  const user = await openGuide('codex&method=manual')
  await user.click(screen.getByRole('button', { name: 'Switch models' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByRole('img')).toHaveAttribute(
    'src',
    '/guide-images/codex-models.jpg'
  )
  expect(dialog.getByText(/codex -m gpt-6.2-sol/)).toBeVisible()
})

it('opens the Codex CLI effort picker screenshot and returns to its trigger', async () => {
  const user = await openGuide('codex&method=manual')
  await user.click(screen.getByRole('button', { name: 'Advanced Settings' }))
  const trigger = screen.getByRole('button', { name: 'View screenshot' })
  await user.click(trigger)
  const dialog = within(
    await screen.findByRole('dialog', { name: 'Codex CLI' })
  )
  expect(dialog.getByRole('img', { name: /\/model/ })).toHaveAttribute(
    'src',
    '/guide-images/codex-effort.jpg'
  )
  await user.keyboard('{Escape}')
  expect(trigger).toHaveFocus()
})

it('distinguishes the Copilot editor and CLI model capabilities when copying effort settings', async () => {
  const user = await openGuide('copilot')
  await user.click(screen.getByRole('button', { name: 'Reasoning Effort' }))
  await user.click(await screen.findByRole('button', { name: 'Copy code' }))
  const levels = ['low', 'medium', 'high']
  expect(JSON.parse(await navigator.clipboard.readText())).toEqual({
    supportsReasoningEffort: levels,
  })
  await user.click(screen.getByRole('button', { name: 'Full example' }))
  const editor = within(await screen.findByRole('dialog'))
  await user.click(editor.getByRole('button', { name: 'Copy code' }))
  expect(
    JSON.parse(await navigator.clipboard.readText())[0].models[0]
  ).toMatchObject({
    url: 'https://example.org/gw/v1/chat/completions',
    supportsReasoningEffort: levels,
    reasoningEffortFormat: 'chat-completions',
  })
  await user.keyboard('{Escape}')
  await user.click(
    within(screen.getByRole('article')).getByRole('link', {
      name: 'GitHub Copilot CLI',
    })
  )
  await user.click(
    await screen.findByRole('button', { name: 'Reasoning Effort' })
  )
  await user.click(await screen.findByRole('button', { name: 'Copy code' }))
  expect(JSON.parse(await navigator.clipboard.readText())).toEqual({
    capabilities: { supports: { reasoning_effort: levels } },
  })
  await user.click(screen.getByRole('tab', { name: 'Manual setup' }))
  await user.click(screen.getByRole('button', { name: 'Reasoning Effort' }))
  await user.click(await screen.findByRole('button', { name: 'Full example' }))
  const cli = within(await screen.findByRole('dialog'))
  await user.click(cli.getByRole('button', { name: 'Copy code' }))
  const config = JSON.parse(await navigator.clipboard.readText())
  expect(config.providers[0].baseUrl).toBe('https://example.org/gw/v1')
  expect(config.models[0].capabilities.supports.reasoning_effort).toEqual(
    levels
  )
})

it('pairs the headless model and default effort in the complete YAML example', async () => {
  const user = await openGuide('deepseek-cli&method=manual')
  await user.click(screen.getByRole('button', { name: 'Reasoning Effort' }))
  await user.click(await screen.findByRole('button', { name: 'Full example' }))
  const dialog = within(await screen.findByRole('dialog'))
  await user.click(dialog.getByRole('button', { name: 'Copy code' }))
  const [provider, agent] = parse(await navigator.clipboard.readText())
  const settings = provider.config.providers[agent.config.provider]
  expect(settings.baseURL).toBe('https://example.org/gw/v1')
  expect(settings.apiKeyEnv).toBe('XINGZHI_API_KEY')
  expect(settings.models[0].id).toBe(agent.config.model)
  expect(
    settings.models[0].reasoningEfforts[agent.config.reasoningEffort]
  ).toBe('high')
})

it('shows the Gemini override with CC Switch and preserves the required case', async () => {
  const user = await openGuide('gemini-cli')
  await user.click(screen.getByRole('button', { name: 'Reasoning Effort' }))
  await user.click(await screen.findByRole('button', { name: 'Full example' }))
  const dialog = within(await screen.findByRole('dialog'))
  await user.click(dialog.getByRole('button', { name: 'Copy code' }))
  const [override] = JSON.parse(await navigator.clipboard.readText())
    .modelConfigs.customOverrides
  expect(override.match.model).toBe('MODEL_ID')
  expect(
    override.modelConfig.generateContentConfig.thinkingConfig.thinkingLevel
  ).toBe('HIGH')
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
    'https://example.org/gw/v1/chat/completions'
  )
  await user.selectOptions(protocol, 'GET /v1/models')
  expect(screen.getByText(/curl -sS/)).toHaveTextContent(
    'https://example.org/gw/v1/models'
  )
  await user.selectOptions(protocol, 'Anthropic Messages')
  await user.click(screen.getByRole('button', { name: 'Copy code' }))
  const code = await navigator.clipboard.readText()
  expect(code).toContain('https://example.org/gw/v1/messages')
  expect(code).toContain('x-api-key: $OPENAI_API_KEY')
  expect(code).toContain('read -rs OPENAI_API_KEY')
  expect(code).toContain('-H @-')
  expect(code).not.toContain('Bearer')
  await user.selectOptions(protocol, 'Gemini generateContent')
  expect(screen.getByText(/curl -sS/)).toHaveTextContent(
    '/gw/v1beta/models/MODEL_ID:generateContent'
  )
  expect(screen.getByText(/curl -sS/)).toHaveTextContent('x-goog-api-key')
})

it('keeps effort instructions available but withholds the URL during lookup and after failure', async () => {
  let fail: (error: Error) => void = () => {}
  const pending = new Promise<never>((_, reject) => {
    fail = reject
  })
  vi.spyOn(api, 'getStatus').mockReturnValue(pending)
  const user = await openGuide('codex&method=manual', null)
  const article = within(screen.getByRole('article'))
  expect(article.getByRole('status')).toBeInTheDocument()
  await user.click(article.getByRole('button', { name: 'Advanced Settings' }))
  expect(article.getByText('model_reasoning_effort = "high"')).toBeVisible()
  expect(
    article.queryByRole('button', { name: 'Copy URL' })
  ).not.toBeInTheDocument()
  expect(
    article.queryByRole('button', { name: 'Full config.toml example' })
  ).not.toBeInTheDocument()
  fail(new Error('unavailable'))
  expect(await article.findByRole('alert')).toHaveTextContent(/API address/)
  expect(article.getByText('model_reasoning_effort = "high"')).toBeVisible()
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
  const view = within(dialog)
  const base = view.getByRole('button', { name: /3 Base URL/ })
  expect(base).toHaveAttribute('aria-pressed', 'false')
  await user.click(base)
  expect(base).toHaveAttribute('aria-pressed', 'true')
  const region = view.getByRole('region')
  expect(region).toHaveAttribute('tabindex', '0')
  expect(region).toHaveTextContent('https://example.org/gw/v1')
  await user.click(view.getByRole('button', { name: 'Copy URL' }))
  expect(await navigator.clipboard.readText()).toBe('https://example.org/gw/v1')
  await user.click(base)
  expect(region).not.toHaveAttribute('tabindex')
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
    await waitFor(() => expect(screenshots[i]).toHaveFocus())
  }
  await user.click(article.getByRole('tab', { name: 'With CC Switch' }))
  expect(
    await article.findByText(/Choose Antigravity and a Gemini API model/)
  ).toBeVisible()
  expect(
    article.getByText(/Choose Antigravity and a Gemini API model/)
  ).toHaveTextContent('gemini-4-carbon')
  expect(article.queryByText(/3\.8-flash/)).not.toBeInTheDocument()
  expect(article.getByText(/Thinking effort/)).toHaveTextContent(
    'Low, Medium or High'
  )
  const switchShots = article.getAllByRole('button', {
    name: 'View screenshot',
  })
  for (const [i, file] of ['import-agy', 'confirm-agy'].entries()) {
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
  await user.click(await screen.findByRole('button', { name: /settings.json/ }))
  expect(await screen.findByText(/"modelProvider": "gemini"/)).toBeVisible()
  await user.click(screen.getByRole('button', { name: /settings.json/ }))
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

it('keeps the full configured endpoint available if the annotated image fails and can be retried', async () => {
  const root = 'https://gateway.example.org/region/very-long-deployment-prefix'
  const user = await openGuide('workbuddy', `${root}/v1/chat/completions`)
  await user.click(
    screen.getAllByRole('button', { name: 'View screenshot' })[1]
  )
  const view = within(await screen.findByRole('dialog'))
  const address = `${root}/v1/chat/completions`
  expect(view.getByRole('region')).toHaveTextContent(address)
  fireEvent.error(view.getByRole('img'))
  expect(view.getByText('Failed to load image')).toBeVisible()
  await user.click(view.getByRole('button', { name: 'Copy URL' }))
  expect(await navigator.clipboard.readText()).toBe(address)
  await user.click(view.getByRole('button', { name: 'Retry' }))
  expect(view.getByRole('img')).toBeVisible()
})

it('copies a root, SDK base or selected operation without duplicating the gateway prefix', async () => {
  const user = await openGuide('addresses')
  const article = within(screen.getByRole('article'))
  await user.selectOptions(
    article.getByRole('combobox', { name: 'Endpoint' }),
    '/v1/messages'
  )
  for (const [label, path] of [
    ['Root URL', ''],
    ['Base URL', '/v1'],
    ['Endpoint', '/v1/messages'],
  ]) {
    await user.click(
      article.getByRole('button', { name: `Copy URL · ${label}` })
    )
    expect(await navigator.clipboard.readText()).toBe(
      `https://example.org/gw${path}`
    )
  }
})

it('waits for current status before exposing a saved address from another deployment', async () => {
  localStorage.setItem(
    'status',
    JSON.stringify({ server_address: 'https://old.example.org' })
  )
  try {
    let finish: (value: Record<string, unknown>) => void = () => {}
    vi.spyOn(api, 'getStatus').mockReturnValue(
      new Promise((resolve) => {
        finish = resolve
      })
    )
    await openGuide('addresses', null)
    const article = within(screen.getByRole('article'))
    expect(article.getByRole('status')).toBeInTheDocument()
    expect(
      article.queryByRole('button', { name: /Copy URL/ })
    ).not.toBeInTheDocument()
    finish({ server_address: 'https://new.example.org' })
    expect(await article.findByText('https://new.example.org/v1')).toBeVisible()
    expect(screen.getByRole('article')).not.toHaveTextContent('old.example.org')
  } finally {
    localStorage.removeItem('status')
  }
})

it.each([
  ['python', 'demo.py', 'base_url='],
  ['node', 'demo.mjs', 'baseURL: '],
  ['opencode', 'opencode.jsonc', '"baseURL": '],
])('copies the live SDK base in the %s example', async (id, file, prefix) => {
  const user = await openGuide(id)
  await user.click(screen.getByRole('button', { name: `Example · ${file}` }))
  await user.click(
    within(await screen.findByRole('dialog')).getByRole('button', {
      name: 'Copy code',
    })
  )
  const code = await navigator.clipboard.readText()
  expect(code).toContain(`${prefix}"https://example.org/gw/v1"`)
  expect(code).toContain('MODEL_ID')
})

it('uses the same versioned URL in the Aider terminal command and the guide', async () => {
  const user = await openGuide('aider')
  await user.click(screen.getByRole('button', { name: /Bash/ }))
  expect(await screen.findByText(/export OPENAI_API_BASE/)).toHaveTextContent(
    "OPENAI_API_BASE='https://example.org/gw/v1'"
  )
})

it('links quick start to the annotated key form without exposing any credentials', async () => {
  const user = await openGuide('cc-switch')
  const panel = within(screen.getByRole('tabpanel'))
  expect(
    panel.getByText('Download CC Switch', { selector: 'a' })
  ).toHaveAttribute(
    'href',
    'https://github.com/farion1231/cc-switch/releases/latest'
  )
  await user.click(
    panel.getByRole('button', { name: 'Install one desktop app' })
  )
  for (const app of ['Codex', 'Claude Desktop', 'Antigravity', 'WorkBuddy']) {
    expect(panel.getByText(app).closest('a')).toHaveAttribute(
      'href',
      expect.stringMatching(/^https:/)
    )
  }
  await user.click(panel.getByRole('button', { name: 'Create API Key' }))
  await user.click(
    within(screen.getByRole('article')).getByRole('button', {
      name: 'Keys and models',
    })
  )
  await user.click(
    await screen.findByRole('button', { name: 'View screenshot' })
  )
  const dialog = within(await screen.findByRole('dialog'))
  const save = dialog.getByRole('button', { name: '5 Save changes' })
  save.focus()
  await user.keyboard('{Enter}')
  expect(save).toHaveAttribute('aria-pressed', 'true')
  expect(dialog.getByRole('img')).toHaveAttribute(
    'src',
    '/guide-images/create-key.jpg'
  )
  expect(dialog.queryByRole('textbox')).not.toBeInTheDocument()
  expect(
    dialog.queryByRole('button', { name: 'Copy URL' })
  ).not.toBeInTheDocument()
})

it.each(['cc-switch', 'claude-desktop'])(
  'shows how to activate routing for non-Claude models in %s',
  async (guide) => {
    const user = await openGuide(guide)
    const panel = within(screen.getByRole('tabpanel'))
    if (guide === 'cc-switch') {
      await user.click(
        panel.getByRole('button', { name: 'Activate the provider' })
      )
    }
    expect(await panel.findByText(/For non-Claude models/)).toBeVisible()
    await user.click(
      panel.getAllByRole('button', {
        name: 'View screenshot',
      })[0]
    )
    const dialog = within(await screen.findByRole('dialog'))
    expect(dialog.getByRole('img')).toHaveAttribute(
      'src',
      '/guide-images/claude-routing.jpg'
    )
    const start = dialog.getByRole('button', { name: '2 Start routing' })
    await user.click(start)
    expect(start).toHaveAttribute('aria-pressed', 'true')
  }
)

it.each([
  ['kelivo', 'https://kelivo.psycheas.top/downloads'],
  ['chatbox', 'https://chatboxai.app/en/download'],
  ['rikkahub', 'https://rikka-ai.com/download'],
])(
  'links from the %s tutorial to mobile setup and download without a manual setup prompt',
  async (guide, download) => {
    const user = userEvent.setup()
    await openGuide(guide)
    const article = within(screen.getByRole('article'))
    expect(
      article.getByText('Use AI on your phone').closest('a')
    ).toHaveAttribute('href', '/keys?mobile=true')
    expect(article.getByText('Download').closest('a')).toHaveAttribute(
      'href',
      download
    )
    expect(article.queryByText('Manual setup')).toBeNull()
    const help = article.getByRole('button', { name: 'Troubleshooting' })
    expect(help).toHaveAttribute('aria-expanded', 'true')
    await user.click(help)
    expect(help).toHaveAttribute('aria-expanded', 'false')
    await user.click(help)
    expect(help).toHaveAttribute('aria-expanded', 'true')
    if (guide === 'kelivo') {
      expect(article.getByText(/Models → Fetch/)).toBeVisible()
      const screenshots = article.getAllByRole('button', {
        name: 'View screenshot',
      })
      await user.click(screenshots[1])
      expect(await screen.findByRole('dialog')).toHaveAccessibleDescription(
        /A check mark means it is already added/
      )
      await user.keyboard('{Escape}')
      expect(article.getByText(/scroll to Connection Test/)).toBeVisible()
      for (const [name, content, image] of [
        ['Setting up Web Search', /select Bing/, 'search'],
        ['Using local tools in chat', /expand Local Tools/, 'tools'],
      ] as const) {
        const toggle = article.getByRole('button', { name })
        await user.click(toggle)
        expect(article.getByText(content)).toBeVisible()
        const buttons = article.getAllByRole('button', {
          name: 'View screenshot',
        })
        expect(buttons).toHaveLength(5)
        await user.click(buttons[4])
        const dialog = within(await screen.findByRole('dialog'))
        expect(dialog.getByRole('img')).toHaveAttribute(
          'src',
          `/guide-images/kelivo-${image}.jpg`
        )
        await user.keyboard('{Escape}')
        await user.click(toggle)
      }
    }
    if (guide === 'chatbox') {
      const work = article.getByRole('button', { name: 'Using Work Mode' })
      expect(work).toHaveAttribute('aria-expanded', 'false')
      await user.click(work)
      expect(article.getByText(/Before sending anything/)).toBeVisible()
      await user.click(
        article.getByRole('button', { name: 'Setting up Web Search' })
      )
      expect(article.getByText(/Web Search Settings/)).toBeVisible()
      expect(help).toHaveAttribute('aria-expanded', 'true')
      const buttons = article.getAllByRole('button', {
        name: 'View screenshot',
      })
      expect(buttons).toHaveLength(4)
      for (const [index, id] of ['key', 'import', 'save', 'model'].entries()) {
        await user.click(buttons[index])
        const dialog = within(await screen.findByRole('dialog'))
        expect(dialog.getByRole('img')).toHaveAttribute(
          'src',
          `/guide-images/chatbox-${id}.jpg`
        )
        await user.keyboard('{Escape}')
      }
    }
    expect(article.getByText(/Choose an existing key/)).toBeVisible()
  }
)

it('groups client tutorials by device and editor in both navigation controls', async () => {
  await openGuide('chatbox')
  for (const [section, title] of [
    ['Mobile apps', 'Kelivo · iOS / Android'],
    ['Mobile apps', 'Chatbox · iOS / Android'],
    ['Mobile apps', 'RikkaHub · Android'],
    ['Desktop apps', 'Cherry Studio'],
    ['Editor extensions', 'Cline · VS Code'],
  ]) {
    const heading = screen.getByRole('heading', { name: section })
    expect(heading.parentElement).toHaveTextContent(title)
    const option = screen.getByRole('option', { name: title })
    expect(option.closest('optgroup')).toHaveAttribute('label', section)
  }
})

it('copies documentation addresses on the active domestic route despite a configured gateway', async () => {
  vi.stubGlobal('location', new URL('https://www.starlace-ai.com/docs'))
  const user = await openGuide('addresses')
  const article = within(screen.getByRole('article'))
  await user.selectOptions(
    article.getByRole('combobox', { name: 'Endpoint' }),
    '/v1/messages'
  )
  await user.click(article.getByRole('button', { name: 'Copy URL · Endpoint' }))
  expect(await navigator.clipboard.readText()).toBe(
    'https://www.starlace-ai.com/v1/messages'
  )
})
