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
import {
  focusManager,
  QueryClient,
  QueryClientProvider,
} from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import {
  flexRender,
  getCoreRowModel,
  useReactTable,
} from '@tanstack/react-table'
import {
  act,
  cleanup,
  render,
  screen,
  within,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { Toaster, toast } from 'sonner'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { apiKeySchema, type ApiKey } from '../../types'
import { ApiKeyQuotaCell } from '../api-key-quota-cell'
import { useApiKeysColumns } from '../api-keys-columns'
import { ApiKeysDialogs } from '../api-keys-dialogs'
import { ApiKeysProvider } from '../api-keys-provider'
import { ApiKeysTable } from '../api-keys-table'
import { MobileSetup } from '../mobile-setup'

vi.mock('@/features/pricing/components/model-details', () => ({
  ModelDetailsContent: () => null,
}))

const now = 1_700_000_000_000
const key = apiKeySchema.parse({
  id: 7,
  name: 'production',
  key: 'demo********1234',
  status: 1,
  remain_quota: 40_000_000,
  used_quota: 60_000_000,
  unlimited_quota: false,
  expired_time: -1,
  created_time: 0,
  accessed_time: 0,
  group: 'default',
  model_limits_enabled: false,
})
const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})
const clients: QueryClient[] = []

function QuotaTable(props: { apiKey: ApiKey }) {
  const columns = useApiKeysColumns(now).filter(
    (column) => column.id === 'quota'
  )
  const table = useReactTable({
    columns,
    data: [props.apiKey],
    getCoreRowModel: getCoreRowModel(),
  })
  return (
    <table>
      <thead>
        {table.getHeaderGroups().map((group) => (
          <tr key={group.id}>
            {group.headers.map((header) => (
              <th key={header.id}>
                {flexRender(
                  header.column.columnDef.header,
                  header.getContext()
                )}
              </th>
            ))}
          </tr>
        ))}
      </thead>
      <tbody>
        {table.getRowModel().rows.map((row) => (
          <tr key={row.id}>
            {row.getVisibleCells().map((cell) => (
              <td key={cell.id}>
                {flexRender(cell.column.columnDef.cell, cell.getContext())}
              </td>
            ))}
          </tr>
        ))}
      </tbody>
    </table>
  )
}

function renderQuota(apiKey: ApiKey = key) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, enabled: false } },
  })
  clients.push(client)
  return render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <QuotaTable apiKey={apiKey} />
      </QueryClientProvider>
    </I18nextProvider>
  )
}

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  localStorage.clear()
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
  vi.spyOn(api, 'get').mockResolvedValue({ data: { success: true, data: {} } })
})
afterEach(() => {
  vi.unstubAllGlobals()
  cleanup()
  toast.dismiss()
  localStorage.clear()
  clients.splice(0).forEach((client) => client.clear())
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
})

it('shows desktop remaining and used amounts side by side without labels, with the currency only in the header', () => {
  renderQuota()
  expect(
    screen.getByRole('columnheader', { name: 'Quota ($)' })
  ).toBeInTheDocument()
  const trigger = screen.getByRole('button', {
    name: /Remaining 80; Remaining percentage 40%; Used amount 120/,
  })
  expect(trigger).toHaveTextContent('80120')
  expect(trigger).not.toHaveTextContent(/Remaining|Used amount/)
  expect(
    trigger.querySelector('[data-slot="api-key-quota-values"]')
  ).toHaveClass('grid-cols-2')
  expect(within(trigger).getByText('80')).toHaveClass('text-left')
  expect(within(trigger).getByText('120')).toHaveClass('text-right')
  expect(trigger.parentElement).toHaveClass('max-w-45')
  expect(trigger).not.toHaveTextContent('$')
  expect(trigger.querySelector('svg')).toBeNull()
  expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '40')
})

it.each([
  ['unused', 500000, 0, 100, 'text-emerald-500'],
  ['low remaining', 150000, 350000, 30, 'text-amber-500'],
  ['critical remaining', 50000, 450000, 10, 'text-rose-500'],
  ['exhausted', 0, 500000, 0, null],
  ['overdrawn', -50000, 500000, 0, null],
  ['zero total', 0, 0, 0, null],
  ['negative total', -500000, 100000, 0, null],
])(
  'renders the %s progress without invalid values or hiding negative balances',
  (_label, remaining, used, percentage, color) => {
    renderQuota({ ...key, remain_quota: remaining, used_quota: used })
    const button = screen.getByRole('button')
    const progress = screen.getByRole('progressbar')
    expect(progress).toHaveAttribute('aria-valuenow', String(percentage))
    if (color) expect(progress).toHaveClass(color)
    if (remaining < 0) {
      expect(
        within(button).getByText(remaining === -500000 ? '-1' : '-0.1')
      ).toHaveClass('text-destructive')
    }
  }
)

it('shows unlimited with cumulative usage and explains it on demand', async () => {
  renderQuota({ ...key, unlimited_quota: true })
  const button = screen.getByRole('button', { name: /Unlimited/ })
  expect(button).toHaveTextContent('Unlimited')
  expect(button).toHaveTextContent('Unlimited120')
  expect(button).not.toHaveTextContent(/Remaining|Used amount/)
  expect(within(button).getByText('Unlimited')).toHaveClass('text-left')
  expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
  await userEvent.click(button)
  const detail = await screen.findByRole('dialog')
  expect(within(detail).getByText('120')).toBeInTheDocument()
  expect(detail).toHaveTextContent(
    'This API key has no quota limit. Requests still require available wallet or subscription quota.'
  )
})

it('keeps small custom-currency amounts exact and shows full values in the detail', async () => {
  useSystemConfigStore.getState().setConfig({
    currency: {
      ...DEFAULT_CURRENCY_CONFIG,
      quotaDisplayType: 'CUSTOM',
      customCurrencySymbol: '🐱',
    },
  })
  renderQuota({ ...key, remain_quota: 1900, used_quota: 1100 })
  expect(
    screen.getByRole('columnheader', { name: 'Quota (🐱)' })
  ).toBeInTheDocument()
  const button = screen.getByRole('button')
  expect(button).toHaveTextContent('0.0038')
  expect(button).not.toHaveTextContent('🐱')
  await userEvent.click(button)
  const detail = await screen.findByRole('dialog')
  expect(within(detail).getByText('0.0022')).toBeInTheDocument()
  expect(within(detail).getByText('0.006')).toBeInTheDocument()
})

it.each([
  ['disabled', { status: 2 }],
  ['expired status', { status: 3 }],
  ['exhausted status', { status: 4 }],
  ['expired timestamp', { expired_time: now / 1000 - 1 }],
])('renders the %s progress bar in a neutral color', (_label, overrides) => {
  renderQuota({ ...key, ...overrides })
  expect(screen.getByRole('progressbar')).toHaveClass(
    'text-muted-foreground/60'
  )
})

it('recalculates the progress when remaining quota is edited', () => {
  const { rerender } = render(
    <I18nextProvider i18n={i18n}>
      <ApiKeyQuotaCell apiKey={key} now={now} />
    </I18nextProvider>
  )
  expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '40')
  rerender(
    <I18nextProvider i18n={i18n}>
      <ApiKeyQuotaCell
        apiKey={{ ...key, remain_quota: 90_000_000 }}
        now={now}
      />
    </I18nextProvider>
  )
  expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '60')
  expect(screen.getByText('180')).toBeInTheDocument()
})

it('opens details with the keyboard and restores focus when Escape closes them', async () => {
  renderQuota()
  const user = userEvent.setup()
  const button = screen.getByRole('button')
  act(() => button.focus())
  await user.keyboard('{Enter}')
  const detail = await screen.findByRole('dialog')
  expect(within(detail).getByText('80')).toBeInTheDocument()
  expect(within(detail).getByText('120')).toBeInTheDocument()
  expect(within(detail).getByText('200')).toBeInTheDocument()
  expect(within(detail).getByText('Remaining percentage')).toBeInTheDocument()
  expect(within(detail).getByText('40%')).toBeInTheDocument()
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  expect(button).toHaveFocus()
})

it('keeps a long amount within its column while showing the full amount in details', async () => {
  renderQuota({ ...key, remain_quota: 123456789000000, used_quota: 0 })
  const button = screen.getByRole('button')
  expect(button).toHaveClass('w-full', 'min-w-0')
  expect(within(button).getByText('246,913,578')).toHaveClass('truncate')
  await userEvent.click(button)
  expect(
    within(await screen.findByRole('dialog')).getAllByText('246,913,578')
  ).toHaveLength(2)
})

function KeysPage() {
  return (
    <ApiKeysProvider>
      <ApiKeysTable />
      <ApiKeysDialogs />
      <Toaster />
    </ApiKeysProvider>
  )
}

async function renderKeysPage(
  status = 1,
  overrides: Partial<ApiKey> = {},
  groupMetadata = () => ({ default: { ratio: 1 } })
) {
  let currentKey = { ...key, status, ...overrides }
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/pricing') {
      return {
        data: {
          success: true,
          data: [
            { model_name: 'gpt-5.4', supported_endpoint_types: ['openai'] },
          ],
          supported_endpoint: {},
        },
      }
    }
    if (url === '/api/user/models') {
      return {
        data: { success: true, data: ['gpt-5.4'], default_model: 'gpt-5.4' },
      }
    }
    if (url.startsWith('/api/token/')) {
      return {
        data: { success: true, data: { items: [currentKey], total: 1 } },
      }
    }
    if (url === '/api/user/self/groups') {
      return { data: { success: true, data: groupMetadata() } }
    }
    return { data: { success: true, data: {} } }
  })
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        key: 'fake-key-for-test-only',
        models: ['gpt-5.4'],
        samples: ['gpt-5.4'],
      },
    },
  })
  const put = vi.spyOn(api, 'put').mockImplementation(async (_url, data) => {
    const update = data as { id: number; status: number }
    currentKey = { ...currentKey, status: update.status }
    return { data: { success: true, data: currentKey } }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(['status'], { server_address: 'https://example.org' })
  clients.push(client)
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const keysRoute = createRoute({
    getParentRoute: () => auth,
    path: 'keys/',
    component: KeysPage,
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([keysRoute])]),
    history: createMemoryHistory({ initialEntries: ['/keys/'] }),
  })
  await router.load()
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>
  )
  await screen.findByText(currentKey.name)
  return { post, put, client }
}

it.each([
  ['', '80% of official price'],
  ['beta', '80% of base price'],
  ['unknown', '80% of base price'],
  ['alpha', '80% of official price'],
  ['alpha,beta', '80% of official price'],
  ['alpha,unknown', '80% of official price'],
])(
  'prefers an official comparison when selection %j includes a verified model',
  async (limits, label) => {
    const { client } = await renderKeysPage(
      1,
      { model_limits_enabled: !!limits, model_limits: limits },
      () => ({ default: { ratio: 0.8 } })
    )
    await screen.findByText('80% of base price')
    const source = { url: 'https://example.org/prices', date: '2026-12-01' }
    act(() => {
      client.setQueryData(['pricing'], {
        success: true,
        data: [
          { model_name: 'alpha', enable_groups: ['default'], source },
          {
            model_name: 'beta',
            enable_groups: ['default'],
            source: { ...source, preset: true },
          },
        ],
      })
    })
    const link = await screen.findByRole('link', { name: label })
    expect(link).toHaveAttribute('href', '/pricing?group=default')
    expect(screen.queryByText('0.8x')).not.toBeInTheDocument()
  }
)

it.each([
  ['', 'From 50% of official price'],
  ['beta', '75% of official price'],
  ['beta,gamma', 'From 75% of official price'],
  ['gamma', 'Official list price'],
])('uses the lowest eligible model rate for %j', async (limits, label) => {
  const { client } = await renderKeysPage(1, {
    model_limits_enabled: !!limits,
    model_limits: limits,
  })
  const source = {
    url: 'https://models.dev/api.json',
    date: '2026-12-21',
    preset: true,
  }
  act(() => {
    client.setQueryData(['pricing'], {
      success: true,
      vendors: [],
      group_ratio: { default: 1 },
      data: [
        {
          model_name: 'alpha',
          enable_groups: ['default'],
          source,
          line_ratios: { default: 0.5 },
        },
        {
          model_name: 'beta',
          enable_groups: ['default'],
          source,
          line_ratios: { default: 0.75 },
        },
        {
          model_name: 'gamma',
          enable_groups: ['default'],
          source: { ...source, preset: false },
        },
      ],
    })
  })
  expect(await screen.findByRole('link', { name: label })).toBeVisible()
  if (limits === 'beta,gamma') {
    await userEvent.click(screen.getByRole('link', { name: label }))
    await userEvent.click(
      await screen.findByRole('button', { name: /beta.*75%/ })
    )
    await userEvent.click(await screen.findByRole('button', { name: 'Back' }))
    expect(screen.getByRole('button', { name: /gamma.*100%/ })).toBeVisible()
    expect(screen.queryByRole('button', { name: /alpha/ })).toBeNull()
  }
})

it('shows list price at 1x until the last verified model leaves the line', async () => {
  const { client } = await renderKeysPage()
  await screen.findByText('1x')
  const name = 'Official list price'
  expect(screen.queryByRole('link', { name })).not.toBeInTheDocument()
  const source = { url: 'https://example.org/prices', date: '2026-12-01' }
  const model = { model_name: 'alpha', enable_groups: ['default'], source }
  act(() => {
    client.setQueryData(['pricing'], { success: true, data: [model] })
  })
  expect(await screen.findByRole('link', { name })).toHaveAttribute(
    'href',
    '/pricing?group=default'
  )
  expect(screen.queryByText('1x')).not.toBeInTheDocument()
  act(() => {
    client.setQueryData(['pricing'], {
      success: true,
      data: [
        { ...model, enable_groups: ['other'] },
        { model_name: 'beta', enable_groups: ['default'] },
      ],
    })
  })
  await waitFor(() =>
    expect(screen.queryByRole('link', { name })).not.toBeInTheDocument()
  )
  expect(screen.getByText('1x')).toBeVisible()
})

it('offers a filtered price link only when the custom line can open pricing', async () => {
  const { client } = await renderKeysPage(1, {}, () => ({
    default: { ratio: 1, custom_line: true },
  }))
  expect(
    await screen.findByRole('link', { name: 'View prices' })
  ).toHaveAttribute('href', '/pricing?group=default')
  act(() => {
    client.setQueryData(['pricing'], {
      success: true,
      data: [
        {
          model_name: 'alpha',
          enable_groups: ['default'],
          source: { url: 'https://example.org', date: '2026-12-01' },
        },
      ],
      group_ratio: { default: 0.75 },
      custom_lines: { default: true },
    })
  })
  expect(
    await screen.findByRole('link', { name: 'View prices × 0.75' })
  ).toBeVisible()
  act(() => {
    client.setQueryData(['status'], {
      HeaderNavModules: JSON.stringify({ pricing: { enabled: false } }),
    })
  })
  expect(await screen.findByText(/Custom pricing/)).toBeVisible()
  expect(screen.queryByRole('link', { name: /View prices/ })).toBeNull()
})

it.each([1, 1.25])(
  'keeps the actual %sx multiplier without a discount link',
  async (ratio) => {
    await renderKeysPage(1, {}, () => ({ default: { ratio } }))
    expect(await screen.findByText(`${ratio}x`)).toBeVisible()
    expect(screen.queryByRole('link', { name: /% of/ })).not.toBeInTheDocument()
  }
)

it.each(['default', ''])(
  'refreshes the visible name without changing the %j key binding',
  async (group) => {
    const auth = useAuthStore.getState().auth
    const previous = auth.user
    auth.setUser({ id: 23, role: 1, username: 'tester', group: 'default' })
    try {
      const groupMetadata: {
        display_name?: string
        ratio: number
        color: string
      } = { ratio: 0.5, color: 'teal' }
      await renderKeysPage(1, { group }, () => ({
        default: { ...groupMetadata },
      }))
      await screen.findByText('50% of base price')
      act(() => focusManager.setFocused(false))
      groupMetadata.display_name = 'Studio alias'
      await act(async () => focusManager.setFocused(true))
      const alias = await screen.findByText('Studio alias')
      expect(alias.closest('[data-slot="status-badge"]')).toHaveClass(
        'bg-teal-500/10'
      )
      expect(screen.getByText('50% of base price')).toBeVisible()
      expect(screen.queryByText('0.5x')).not.toBeInTheDocument()
      if (!group) {
        await userEvent.hover(alias)
        expect(await screen.findByText('Default line')).toBeVisible()
      }
      expect(api.put).not.toHaveBeenCalled()
    } finally {
      focusManager.setFocused(undefined)
      auth.setUser(previous)
    }
  }
)

it('offers first-key creation only after an unfiltered list loads successfully', async () => {
  const { client } = await renderKeysPage()
  vi.mocked(api.get).mockResolvedValue({
    data: { success: true, data: { items: [], total: 0 } },
  })
  await act(() => client.invalidateQueries({ queryKey: ['keys'] }))
  await screen.findByText('Create your first API key')
  expect(
    screen.getByRole('button', { name: 'Use AI on your phone' })
  ).toHaveAttribute('href', expect.stringContaining('mobile=true'))
  expect(
    screen.getAllByRole('button', { name: 'Create API Key' })
  ).toHaveLength(1)
  expect(
    screen.queryByPlaceholderText('Filter by name...')
  ).not.toBeInTheDocument()
  expect(screen.queryByRole('table')).not.toBeInTheDocument()
})

it('keeps filters available when a search has no matches', async () => {
  await renderKeysPage()
  vi.mocked(api.get).mockResolvedValue({
    data: { success: true, data: { items: [], total: 0 } },
  })
  const input = screen.getByPlaceholderText('Filter by name...')
  await userEvent.type(input, 'another-project')
  await screen.findByText('No records found. Try adjusting your filters.')
  expect(
    screen.getByRole('button', { name: 'Use AI on your phone' })
  ).toHaveAttribute('href', expect.stringContaining('mobile=true'))
  expect(input).toBeVisible()
  expect(
    screen.queryByText('Create your first API key')
  ).not.toBeInTheDocument()
})

it('combines creation and last use while keeping expiry, models and IP restrictions separate', async () => {
  await renderKeysPage()
  for (const name of ['Name', 'API Key', 'Group', 'Models', 'IP Restriction']) {
    expect(screen.getByRole('columnheader', { name })).toBeInTheDocument()
  }
  expect(screen.getByRole('columnheader', { name: 'Time' })).toBeInTheDocument()
  expect(
    screen.getByRole('columnheader', { name: 'Expires' })
  ).toBeInTheDocument()
  const timeCell = screen.getByRole('cell', { name: /Created.*Last Used/ })
  expect(within(timeCell).getByText('Last Used')).toBeInTheDocument()
  const quotaHeader = screen.getByRole('columnheader', { name: 'Quota ($)' })
  const quotaTrigger = screen.getByRole('button', {
    name: /Remaining 80; Remaining percentage 40%; Used amount 120/,
  })
  expect(quotaHeader).not.toHaveClass('pr-8')
  expect(quotaTrigger.closest('td')).not.toHaveClass('pr-8')
})

it('restores dates hidden by the old default and preserves unrelated column preferences', async () => {
  localStorage.setItem(
    'api-keys:column-visibility',
    JSON.stringify({
      created_time: false,
      accessed_time: false,
      expired_time: false,
      model_limits: false,
    })
  )
  await renderKeysPage()
  expect(screen.getByRole('columnheader', { name: 'Time' })).toBeInTheDocument()
  expect(
    screen.getByRole('columnheader', { name: 'Expires' })
  ).toBeInTheDocument()
  expect(
    screen.queryByRole('columnheader', { name: 'Models' })
  ).not.toBeInTheDocument()
})

it.each([
  [1, 'Disable', 2, 'Disabled'],
  [2, 'Enable', 1, 'Enabled'],
])(
  'keeps status %s toggling at its original row button without fetching a full key',
  async (status, action, nextStatus, nextLabel) => {
    const { post, put } = await renderKeysPage(status)
    const user = userEvent.setup()
    const button = screen.getByRole('button', { name: action })
    act(() => button.focus())
    await user.keyboard('{Enter}')
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith('/api/token/?status_only=true', {
        id: 7,
        status: nextStatus,
      })
    )
    await screen.findByText(nextLabel)
    expect(post).not.toHaveBeenCalled()
  }
)

it('keeps expired status when the server refuses reactivation', async () => {
  const { put, post } = await renderKeysPage(3)
  put.mockResolvedValue({ data: { success: false, message: 'Token expired' } })
  await userEvent.click(screen.getByRole('button', { name: 'Enable' }))
  await screen.findByText('Token expired')
  expect(screen.getByText('Expired')).toBeInTheDocument()
  expect(screen.queryByText('Enabled')).not.toBeInTheDocument()
  expect(post).not.toHaveBeenCalled()
})

it('copies from the labeled list action and keeps both masked ends visible through loading and success', async () => {
  const user = userEvent.setup()
  const { post } = await renderKeysPage()
  const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
  let finish!: () => void
  post.mockImplementation(
    () =>
      new Promise((resolve) => {
        finish = () =>
          resolve({
            data: { success: true, data: { key: 'test-only-copy-value' } },
          })
      })
  )
  const button = screen.getByRole('button', { name: 'Copy API key' })
  expect(button).toHaveTextContent(/^Copy$/)
  expect(screen.getByText('sk-demo•••1234')).toBeVisible()
  expect(post).not.toHaveBeenCalled()
  button.focus()
  await user.keyboard('{Enter}')
  expect(button).toBeDisabled()
  expect(button).toHaveAttribute('aria-busy', 'true')
  await act(async () => finish())
  expect(
    await screen.findByRole('button', { name: 'Copied' })
  ).toHaveTextContent(/^Copied$/)
  expect(copy).toHaveBeenCalledWith('sk-test-only-copy-value')
  expect(
    screen.queryByDisplayValue('sk-test-only-copy-value')
  ).not.toBeInTheDocument()
})

it('offers a visible retry on the same row after key access or clipboard copy fails', async () => {
  const user = userEvent.setup()
  const { post } = await renderKeysPage()
  post.mockResolvedValueOnce({
    data: { success: false, message: 'Verification required' },
  })
  post.mockResolvedValue({
    data: { success: true, data: { key: 'test-only-retry' } },
  })
  const copy = vi
    .spyOn(navigator.clipboard, 'writeText')
    .mockRejectedValueOnce(new Error('Clipboard unavailable'))
    .mockResolvedValue()
  await user.click(screen.getByRole('button', { name: 'Copy API key' }))
  const retry = await screen.findByRole('button', { name: 'Retry' })
  expect(retry).toHaveTextContent(/^Retry$/)
  expect(copy).not.toHaveBeenCalled()
  await user.click(retry)
  await waitFor(() => expect(copy).toHaveBeenCalledTimes(1))
  await user.click(await screen.findByRole('button', { name: 'Retry' }))
  expect(await screen.findByRole('button', { name: 'Copied' })).toBeVisible()
  expect(post).toHaveBeenCalledTimes(2)
  expect(copy).toHaveBeenLastCalledWith('sk-test-only-retry')
})

it.each([true, false])(
  'fetches a full key only on explicit copy and honors permission success=%s',
  async (success) => {
    const user = userEvent.setup()
    const { post } = await renderKeysPage()
    post.mockResolvedValue(
      success
        ? {
            data: {
              success: true,
              data: {
                key: 'fake-key-for-test-only',
                models: ['gpt-5.4'],
                samples: ['gpt-5.4'],
              },
            },
          }
        : { data: { success: false, message: 'Verification required' } }
    )
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    expect(post).not.toHaveBeenCalled()
    await user.click(screen.getByRole('menuitem', { name: 'Copy Key' }))
    await waitFor(() => expect(post).toHaveBeenCalledWith('/api/token/7/key'))
    if (success) {
      await waitFor(() =>
        expect(copy).toHaveBeenCalledWith('sk-fake-key-for-test-only')
      )
    } else {
      await screen.findByText('Verification required')
      expect(copy).not.toHaveBeenCalled()
    }
  }
)

it.each(['key cell', 'hidden key column', 'mobile card', 'chat preset'])(
  'opens the selected key’s import dialog from the %s',
  async (entry) => {
    const user = userEvent.setup()
    const launch = vi.spyOn(window, 'open').mockReturnValue(null)
    if (entry === 'hidden key column') {
      localStorage.setItem(
        'api-keys:column-visibility',
        JSON.stringify({ key: false })
      )
    } else if (entry === 'mobile card') {
      const matchMedia = window.matchMedia
      vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
        ...matchMedia(query),
        matches: query.includes('max-width'),
      }))
    }
    const { client } = await renderKeysPage()
    if (entry === 'chat preset') {
      await act(async () => {
        client.setQueryData(['status'], {
          chats: [{ 'CC Switch': 'ccswitch' }],
        })
      })
      await user.click(screen.getByRole('button', { name: 'Open menu' }))
      screen.getByRole('menuitem', { name: 'Third-party chat tools' }).focus()
      await user.keyboard('{ArrowRight}')
      const preset = await screen.findByRole('menuitem', { name: 'CC Switch' })
      preset.focus()
      await user.keyboard('{Enter}')
    } else {
      const button = screen.getByRole('button', { name: 'CC Switch' })
      if (entry === 'key cell') {
        expect(button.closest('td')).toContainElement(
          screen.getByRole('button', { name: `sk-${key.key}` })
        )
      } else if (entry === 'mobile card') {
        expect(screen.queryByRole('table')).not.toBeInTheDocument()
      } else {
        expect(
          screen.queryByRole('columnheader', { name: 'API Key' })
        ).not.toBeInTheDocument()
      }
      await user.click(button)
    }
    const dialog = await screen.findByRole('dialog', {
      name: 'Import to CC Switch',
    })
    await waitFor(() =>
      expect(
        within(dialog).getByRole('combobox', { name: 'Primary Model' })
      ).toHaveValue('gpt-5.4')
    )
    expect(api.get).toHaveBeenCalledWith('/api/user/models', {
      params: { token_id: 7 },
    })
    expect(launch).not.toHaveBeenCalled()
  }
)

it.each(['key cell', 'hidden key column', 'mobile card', 'connection dialog'])(
  'opens Copilot for the selected token from the %s without retrieving its secret',
  async (entry) => {
    if (entry === 'hidden key column') {
      localStorage.setItem(
        'api-keys:column-visibility',
        JSON.stringify({ key: false })
      )
    } else if (entry === 'mobile card') {
      const matchMedia = window.matchMedia
      vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
        ...matchMedia(query),
        matches: query.includes('max-width'),
      }))
    }
    const user = userEvent.setup()
    const { post } = await renderKeysPage()
    let controls: Pick<typeof screen, 'getByRole'> = screen
    if (entry === 'connection dialog') {
      await user.click(screen.getByRole('button', { name: 'Open menu' }))
      await user.click(screen.getByRole('menuitem', { name: 'Setup details' }))
      const dialog = await screen.findByRole('dialog', {
        name: 'Setup details',
      })
      controls = within(dialog)
    } else {
      await user.click(screen.getByRole('button', { name: 'Setup details' }))
    }
    await user.click(
      await screen.findByRole('button', { name: 'More clients' })
    )
    const copilot = controls.getByRole('button', {
      name: 'Copy GitHub Copilot config',
    })
    expect(copilot).toHaveAttribute('aria-haspopup', 'dialog')
    expect(
      controls.getByRole('button', { name: 'Import to CC Switch' })
    ).toBeVisible()
    await user.click(copilot)
    expect(
      await screen.findByRole('dialog', { name: 'Copy GitHub Copilot config' })
    ).toBeVisible()
    await waitFor(() =>
      expect(api.get).toHaveBeenCalledWith('/api/user/models', {
        params: { token_id: key.id },
      })
    )
    expect(post).not.toHaveBeenCalled()
  }
)

it('keeps full mobile information without group or quota section headings', async () => {
  const matchMedia = window.matchMedia
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...matchMedia(query),
    matches: query.includes('max-width'),
  }))
  i18n.addResourceBundle('zh', 'translation', zh.translation)
  await i18n.changeLanguage('zh')
  try {
    await renderKeysPage()
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
    expect(screen.queryByText('额度 ($)')).not.toBeInTheDocument()
    expect(screen.getByText('($)')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /剩余 80;/ })).toBeInTheDocument()
    expect(screen.getByText('80')).toBeInTheDocument()
    expect(
      screen.queryByText(zh.translation['Created'])
    ).not.toBeInTheDocument()
    await userEvent.click(
      screen.getByRole('button', { name: zh.translation['Details'] })
    )
    expect(screen.getByText(/120/)).toBeVisible()
    expect(screen.getByText(zh.translation['Created'])).toBeInTheDocument()
    expect(screen.getByText(zh.translation['Last Used'])).toBeInTheDocument()
    expect(screen.getByText(zh.translation['Expires'])).toBeInTheDocument()
    expect(
      screen.queryByText(zh.translation['Group'], { exact: true })
    ).not.toBeInTheDocument()
    expect(screen.getByText('default')).toBeInTheDocument()
    expect(screen.getByText('1x')).toBeInTheDocument()
    expect(screen.getByText(zh.translation['Models'])).toBeInTheDocument()
    expect(
      screen.getByText(zh.translation['IP Restriction'])
    ).toBeInTheDocument()
  } finally {
    await i18n.changeLanguage('en')
  }
})

it.each(['portrait', 'short landscape'])(
  'keeps the import action, group multiplier and bulk selection available on %s tablet cards',
  async (orientation) => {
    const matchMedia = window.matchMedia
    vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
      ...matchMedia(query),
      matches:
        query.includes('max-width: 1023px') ||
        (orientation === 'short landscape' &&
          query.includes('orientation: landscape')),
    }))
    await renderKeysPage()
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
    const importButton = screen.getByRole('button', {
      name: 'CC Switch',
    })
    const keyButton = screen.getByRole('button', { name: `sk-${key.key}` })
    expect(importButton).toBeVisible()
    if (orientation === 'short landscape') {
      expect(importButton).toAppearBefore(keyButton)
      expect(screen.getByText('1x')).toAppearBefore(keyButton)
    } else {
      expect(keyButton).toAppearBefore(importButton)
    }
    expect(screen.getByText('default')).toBeVisible()
    expect(screen.getByText('1x')).toBeVisible()
    await userEvent.click(screen.getByRole('checkbox', { name: 'Select all' }))
    expect(screen.getByRole('checkbox', { name: 'Select row' })).toBeChecked()
    expect(
      screen.getByRole('button', { name: 'Copy selected keys' })
    ).toBeVisible()
    expect(
      screen.getByRole('button', { name: 'Delete selected API keys' })
    ).toBeVisible()
  }
)

it('keeps mobile quota readable and opens complete model and IP restrictions by tapping', async () => {
  const matchMedia = window.matchMedia
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...matchMedia(query),
    matches: query.includes('max-width'),
  }))
  await renderKeysPage(1, {
    name: 'production-with-a-long-key-name',
    used_quota: 2245080000,
    unlimited_quota: true,
    model_limits_enabled: true,
    model_limits: 'model-alpha,model-beta-with-a-long-name',
    allow_ips: '192.0.2.1\n2001:db8::1',
  })
  const quota = screen.getByRole('button', {
    name: /Unlimited; Used amount 4,490.16/,
  })
  expect(quota).toHaveTextContent('Remaining($)Unlimited')
  expect(quota.parentElement).toHaveClass('w-full')
  expect(quota.parentElement).not.toHaveClass('max-w-45')
  expect(quota.querySelector('[data-slot="api-key-quota-values"]')).toHaveClass(
    'grid-cols-[auto_minmax(0,1fr)]'
  )
  expect(within(quota).getByText('Unlimited')).toHaveClass(
    'text-right',
    'text-sm',
    'font-normal'
  )
  expect(screen.queryByText('Used amount')).not.toBeInTheDocument()
  await userEvent.click(screen.getByRole('button', { name: 'Details' }))
  expect(screen.getByText(/4,490.16/)).toBeVisible()
  await userEvent.click(screen.getByRole('button', { name: /Models: 2 model/ }))
  let details = await screen.findByRole('dialog')
  expect(within(details).getByText('model-alpha')).toBeVisible()
  expect(within(details).getByText('model-beta-with-a-long-name')).toBeVisible()
  await userEvent.keyboard('{Escape}')
  await userEvent.click(
    screen.getByRole('button', { name: /IP Restriction: 2 IP/ })
  )
  details = await screen.findByRole('dialog')
  expect(within(details).getByText('192.0.2.1')).toBeVisible()
  expect(within(details).getByText('2001:db8::1')).toBeVisible()
})

it('lists and copies the selected key’s exact model IDs without fetching its secret', async () => {
  const user = userEvent.setup()
  const { post } = await renderKeysPage()
  const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
  const latest = 'deepseek-v4.1-flash'
  const snapshot = 'deepseek-v4.1-flash-1214'
  await user.click(screen.getByRole('button', { name: 'Open menu' }))
  vi.mocked(api.get).mockResolvedValueOnce({
    data: { success: true, data: [snapshot, latest] },
  })
  await user.click(screen.getByRole('menuitem', { name: 'View model IDs' }))
  const dialog = within(
    await screen.findByRole('dialog', { name: 'View model IDs' })
  )
  await dialog.findByText(snapshot)
  expect(api.get).toHaveBeenCalledWith('/api/user/models', {
    params: { token_id: key.id },
  })
  expect(dialog.getByText(latest)).toBeVisible()
  await user.click(dialog.getByRole('button', { name: 'Copy all models' }))
  expect(copy).toHaveBeenCalledWith([latest, snapshot].join('\n'))
  const search = dialog.getByRole('searchbox', { name: 'Search models' })
  await user.type(search, 'FLASH-1214')
  expect(dialog.queryByText(latest)).not.toBeInTheDocument()
  await user.click(
    dialog.getByRole('button', { name: `Copy model name ${snapshot}` })
  )
  expect(copy).toHaveBeenLastCalledWith(snapshot)
  await user.type(search, 'x')
  expect(dialog.getByText('No models match your search')).toBeVisible()
  expect(post).not.toHaveBeenCalled()
})

it('retries the key model list and handles a key with no available models', async () => {
  const user = userEvent.setup()
  const { post } = await renderKeysPage(2)
  await user.click(screen.getByRole('button', { name: 'Open menu' }))
  vi.mocked(api.get)
    .mockResolvedValueOnce({ data: { success: false, message: 'Unavailable' } })
    .mockResolvedValueOnce({ data: { success: true, data: [] } })
  await user.click(screen.getByRole('menuitem', { name: 'View model IDs' }))
  await user.click(await screen.findByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('No models available')).toBeVisible()
  expect(post).not.toHaveBeenCalled()
})

it('retrieves a key on client selection and reveals the QR only after confirmation', async () => {
  const user = userEvent.setup()
  const { post } = await renderKeysPage()
  await user.click(screen.getByRole('button', { name: 'Setup details' }))
  const rikka = await screen.findByRole('button', { name: 'RikkaHub' })
  expect(post).not.toHaveBeenCalled()
  await user.click(rikka)
  const show = await screen.findByRole('button', { name: 'Show QR code' })
  expect(post).toHaveBeenCalledWith('/api/token/7/key?mobile=true')
  expect(screen.queryByRole('img', { name: 'RikkaHub import code' })).toBeNull()
  await user.click(show)
  expect(
    screen.getByRole('img', { name: 'RikkaHub import code' })
  ).toBeVisible()
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(
      screen.queryByRole('img', { name: 'RikkaHub import code' })
    ).toBeNull()
  )
  expect(screen.getByRole('button', { name: 'Kelivo' })).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Chatbox' }))
  expect(
    await screen.findByRole('button', { name: 'Open Chatbox' })
  ).toBeEnabled()
  expect(document.body.innerHTML).not.toContain('fake-key-for-test-only')
})

it('keeps Chatbox unavailable after a failed key request until a successful retry', async () => {
  const user = userEvent.setup()
  const { post } = await renderKeysPage()
  post.mockResolvedValueOnce({
    data: { success: false, message: 'Unavailable' },
  })
  await user.click(screen.getByRole('button', { name: 'Setup details' }))
  await user.click(await screen.findByRole('button', { name: 'Chatbox' }))
  const retry = await screen.findByRole('button', { name: 'Retry' })
  expect(screen.queryByRole('button', { name: 'Open Chatbox' })).toBeNull()
  await user.click(retry)
  expect(
    await screen.findByRole('button', { name: 'Open Chatbox' })
  ).toBeEnabled()
})

async function renderMobile(items: unknown[]) {
  const user = userEvent.setup()
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  client.setQueryData(['status'], { server_address: 'https://example.org' })
  const root = createRootRoute()
  const page = createRoute({
    getParentRoute: () => root,
    path: 'keys',
    component: MobileSetup,
  })
  const router = createRouter({
    routeTree: root.addChildren([page]),
    history: createMemoryHistory({ initialEntries: ['/keys?mobile=true'] }),
  })

  const models = ['claude-sonnet', 'gpt-6', 'gemini-flash']
  vi.mocked(api.get).mockImplementation(async (url) => {
    const replies: Record<string, unknown> = {
      '/api/pricing': models.map((model_name, i) => ({
        model_name,
        enable_groups: [String(i)],
        supported_endpoint_types: ['openai'],
      })),
      '/api/user/self/groups': {
        '0': { display_name: 'claude' },
        '1': { display_name: 'gpt' },
        '2': { display_name: 'gemini' },
        auto: {},
      },
      '/api/token/auto-groups': { max_count: 3 },
      '/api/token/': { items: items.slice(0, 5), total: items.length },
      '/api/token/search': { items, total: items.length },
      '/api/user/models': models,
    }
    return { data: { success: true, data: replies[url.split('?')[0]] } }
  })
  let fail = false
  const post = vi.spyOn(api, 'post').mockImplementation(async (url, body) => {
    if (url === '/api/token/') {
      items.push({ ...(body as object), id: 7, status: 1 })
      return { data: { success: true, data: { id: 7 } } }
    }
    if (fail) return { data: { success: false, message: 'Please retry' } }
    return {
      data: {
        success: true,
        data: { key: 'test-only', models, samples: models },
      },
    }
  })
  await router.load()
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>
  )
  return {
    user,
    post,
    setFail: (v: boolean) => {
      fail = v
    },
  }
}

it('requires a choice even for one key and never silently replaces unavailable keys', async () => {
  const { user, post } = await renderMobile([
    key,
    { ...key, id: 9, status: 2, name: 'old' },
  ])
  expect(
    await screen.findByRole('button', { name: /old.*Disabled/ })
  ).toBeDisabled()
  expect(screen.queryByRole('button', { name: 'Show QR code' })).toBeNull()
  await user.click(screen.getByRole('button', { name: /production/ }))
  expect(post).not.toHaveBeenCalled()
  expect(screen.getByText('••••1234')).toBeVisible()
  expect(screen.getAllByText('Guide')[0].closest('a')).toHaveAttribute(
    'target',
    '_blank'
  )
  await user.click(screen.getByRole('button', { name: 'Show QR code' }))
  expect(
    await screen.findByRole('img', { name: 'RikkaHub import code' })
  ).toBeVisible()
  expect(post).toHaveBeenCalledExactlyOnceWith('/api/token/7/key?mobile=true')
})

it('lists Kelivo first and reveals its provider only on explicit copy or scan', async () => {
  const { user, post } = await renderMobile([key])
  await user.click(await screen.findByRole('button', { name: /production/ }))
  expect(
    screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent)
  ).toEqual(['Kelivo', 'Chatbox', 'RikkaHub'])
  expect(screen.getByText('Recommended')).toBeVisible()
  expect(screen.getByText('Free on-device web search')).toBeVisible()
  expect(post).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Import to Kelivo' }))
  const dialog = within(await screen.findByRole('dialog', { name: 'Kelivo' }))
  const copy = await dialog.findByRole('button', {
    name: 'Copy configuration (includes key)',
  })
  expect(dialog.queryByRole('img')).toBeNull()
  expect(dialog.queryByText(/sk-test-only/)).toBeNull()
  await user.click(copy)
  expect(await navigator.clipboard.readText()).toMatch(/^ai-provider:v1:/)
  await user.click(dialog.getByRole('button', { name: 'Show QR code' }))
  expect(dialog.getByRole('img', { name: 'Kelivo import code' })).toBeVisible()
  expect(post).toHaveBeenCalledExactlyOnceWith('/api/token/7/key?mobile=true')
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(screen.queryByRole('img', { name: 'Kelivo import code' })).toBeNull()
  )
})

it('shows the Kelivo code on desktop only after an explicit request and switches to copy without refetching', async () => {
  const matchMedia = window.matchMedia
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...matchMedia(query),
    matches: query.includes('pointer: fine'),
  }))
  const { user, post } = await renderMobile([key])
  await user.click(await screen.findByRole('button', { name: /production/ }))
  expect(post).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Show Kelivo QR code' }))
  const dialog = within(await screen.findByRole('dialog', { name: 'Kelivo' }))
  expect(
    await dialog.findByRole('img', { name: 'Kelivo import code' })
  ).toBeVisible()
  await user.click(dialog.getByRole('button', { name: 'Switch to copy' }))
  expect(dialog.queryByRole('img')).toBeNull()
  expect(
    dialog.getByRole('button', { name: 'Copy configuration (includes key)' })
  ).toBeVisible()
  expect(post).toHaveBeenCalledTimes(1)
})

it('withholds Kelivo configuration on failure or when no models are allowed', async () => {
  const { user, post, setFail } = await renderMobile([key])
  await user.click(await screen.findByRole('button', { name: /production/ }))
  setFail(true)
  await user.click(screen.getByRole('button', { name: 'Import to Kelivo' }))
  const dialog = within(await screen.findByRole('dialog', { name: 'Kelivo' }))
  const retry = await dialog.findByRole('button', { name: 'Retry' })
  expect(
    dialog.queryByRole('button', { name: /Copy configuration/ })
  ).toBeNull()
  post.mockResolvedValueOnce({
    data: { success: false, message: 'No available models' },
  })
  await user.click(retry)
  expect(await dialog.findByRole('alert')).toHaveTextContent(
    /no available chat models/
  )
  expect(
    dialog.queryByRole('button', { name: /Copy configuration|Show QR code/ })
  ).toBeNull()
})

it('offers both Chatbox QR codes without retrieving the selected API key', async () => {
  const { user, post } = await renderMobile([key])
  await user.click(await screen.findByRole('button', { name: /production/ }))
  await user.click(screen.getByRole('button', { name: 'Download / Scan' }))
  const dialog = within(
    await screen.findByRole('dialog', { name: 'Set up Chatbox on your phone' })
  )
  expect(dialog.getByRole('img', { name: 'Download' })).toBeVisible()
  expect(
    dialog.getByRole('img', { name: 'Scan to open the import page' })
  ).toBeVisible()
  expect(dialog.getByRole('button', { name: 'Download' })).toHaveAttribute(
    'href',
    'https://chatboxai.app/en/download'
  )
  expect(post).not.toHaveBeenCalled()
})

it('creates only after confirmation and never issues a second key for QR retries', async () => {
  const items: unknown[] = []
  const { user, post, setFail } = await renderMobile(items)
  expect(await screen.findByLabelText('Key name')).toHaveValue('My API key')
  expect(await screen.findByRole('button', { name: 'GPT' })).toHaveAttribute(
    'aria-pressed',
    'true'
  )
  await user.click(screen.getByRole('button', { name: 'Select all' }))
  expect(post).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Create and continue' }))
  setFail(true)
  await user.click(await screen.findByRole('button', { name: 'Show QR code' }))
  expect(await screen.findByRole('button', { name: 'Retry' })).toBeEnabled()
  setFail(false)
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(
    await screen.findByRole('img', { name: 'RikkaHub import code' })
  ).toBeVisible()
  expect(items).toEqual([
    expect.objectContaining({
      group: 'auto',
      auto_groups: ['1', '0', '2'],
      model_limits_enabled: false,
      unlimited_quota: true,
      expired_time: -1,
      allow_user_quota_query: false,
    }),
  ])
})

it('continues the default sequence while keeping a custom key name on submit', async () => {
  const items = [
    'My API key',
    'My API key 10 backup',
    'app',
    'office',
    'home',
    'My API key 3',
    'work',
  ].map((name, id) => ({ ...key, id: id + 1, name }))
  const { user } = await renderMobile(items)
  await user.click(
    await screen.findByRole('button', { name: 'Create API Key' })
  )
  const input = await screen.findByLabelText('Key name')
  await waitFor(() => expect(input).toHaveValue('My API key 4'))
  await user.clear(input)
  await user.type(input, 'Personal')
  await user.click(screen.getByRole('button', { name: 'Create and continue' }))
  await screen.findByRole('button', { name: 'Show QR code' })
  expect(items.at(-1)?.name).toBe('Personal')
})

it('rechecks an uncertain creation without submitting again and preserves the draft', async () => {
  const { user, post } = await renderMobile([])
  const input = await screen.findByLabelText('Key name')
  await user.clear(input)
  await user.type(input, 'saved draft')
  await user.click(screen.getByRole('button', { name: 'Claude' }))
  post.mockRejectedValueOnce(new Error('offline'))
  await user.click(screen.getByRole('button', { name: 'Create and continue' }))
  await user.click(await screen.findByRole('button', { name: 'Check again' }))
  await user.click(await screen.findByRole('button', { name: 'Resume draft' }))
  expect(await screen.findByLabelText('Key name')).toHaveValue('saved draft')
  expect(screen.getByRole('button', { name: 'Claude' })).toHaveAttribute(
    'aria-pressed',
    'true'
  )
  expect(post).toHaveBeenCalledTimes(1)
})

it('shows the confirmed server name and only its key suffix after concurrent creation', async () => {
  const { user, post } = await renderMobile([])
  post.mockResolvedValueOnce({
    data: {
      success: true,
      data: { id: 17, name: 'My API key 2', key_tail: '6789' },
    },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Create and continue' })
  )
  expect(await screen.findByText('My API key 2')).toBeVisible()
  expect(screen.getByText('••••6789')).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/token/',
    expect.objectContaining({
      default_name: 'My API key',
      return_summary: true,
    })
  )
})

it('prices the selected groups and keeps the key model restrictions when switching groups', async () => {
  const { client } = await renderKeysPage(
    1,
    {
      group: 'auto',
      auto_groups: ['default', 'other'],
      model_limits_enabled: true,
      model_limits: 'alpha,beta,foreign',
    },
    () => ({ default: { ratio: 0.5 }, auto: { ratio: 1 }, other: { ratio: 1 } })
  )
  const source = {
    url: 'https://models.dev/api.json',
    date: '2026-12-21',
    preset: true,
  }
  act(() => {
    client.setQueryData(['pricing'], {
      success: true,
      vendors: [],
      auto_groups: ['default'],
      group_display_names: { default: 'GPT', other: 'Other' },
      group_ratio: { default: 0.5, other: 1, excluded: 0.01 },
      data: [
        { model_name: 'alpha', enable_groups: ['default'], source },
        {
          model_name: 'beta',
          enable_groups: ['other'],
          line_ratios: { other: 0.2 },
          source,
        },
        {
          model_name: 'blocked',
          enable_groups: ['other'],
          line_ratios: { other: 0.1 },
          source,
        },
        { model_name: 'foreign', enable_groups: ['excluded'], source },
      ],
    })
  })
  await userEvent.click(
    await screen.findByRole('link', { name: 'From 20% of official price' })
  )
  const panel = within(await screen.findByRole('dialog'))
  expect(await panel.findByRole('button', { name: /beta.*20%/ })).toBeVisible()
  expect(panel.getByRole('button', { name: /alpha.*50%/ })).toBeVisible()
  expect(panel.queryByRole('button', { name: /blocked|foreign/ })).toBeNull()
  await userEvent.click(panel.getByRole('tab', { name: 'Other' }))
  expect(panel.queryByRole('button', { name: /alpha/ })).toBeNull()
  act(() => {
    client.setQueryData(['pricing'], (previous: object | undefined) => ({
      ...previous,
      group_ratio: { default: 0.5, other: 0.5, excluded: 0.01 },
    }))
  })
  expect(await panel.findByRole('button', { name: /beta.*10%/ })).toBeVisible()
  await userEvent.click(panel.getByRole('button', { name: /beta/ }))
  await userEvent.click(await panel.findByRole('button', { name: 'Back' }))
  expect(
    panel.getByRole('tab', { name: 'Other', selected: true })
  ).toBeVisible()
  await userEvent.click(panel.getByRole('tab', { name: 'GPT' }))
  expect(panel.queryByRole('button', { name: /beta/ })).toBeNull()
  await userEvent.click(panel.getByRole('tab', { name: 'All' }))
  expect(panel.getByRole('button', { name: /beta/ })).toBeVisible()
})

it('copies the current route for manual setup and its cURL example', async () => {
  vi.stubGlobal('location', new URL('https://www.starlace-ai.com/keys'))
  const user = userEvent.setup()
  await renderKeysPage()
  await user.click(screen.getByRole('button', { name: 'Open menu' }))
  await user.click(screen.getByRole('menuitem', { name: 'Setup details' }))
  const dialog = within(
    await screen.findByRole('dialog', { name: 'Setup details' })
  )
  const base = 'https://www.starlace-ai.com/v1'
  expect(dialog.getByText(base)).toBeVisible()
  await user.click(dialog.getByRole('button', { name: 'Copy base URL' }))
  expect(await navigator.clipboard.readText()).toBe(base)
  await user.click(
    await dialog.findByRole('button', { name: 'Copy cURL command' })
  )
  expect(await navigator.clipboard.readText()).toContain(
    `${base}/chat/completions`
  )
})
