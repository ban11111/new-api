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
// @vitest-environment-options {"url":"https://gateway.example.com/keys"}
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  act,
  cleanup,
  render,
  screen,
  within,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { STATUS_QUERY_KEY, type StatusData } from '@/lib/status-query'

import { ApiKeyAddresses } from '../api-key-addresses'
import { ApiKeysProvider } from '../api-keys-provider'

let client: QueryClient

beforeEach(() => {
  localStorage.clear()
  client = new QueryClient({
    defaultOptions: { queries: { enabled: false, retry: false } },
  })
})

afterEach(() => {
  vi.unstubAllGlobals()
  cleanup()
  client.clear()
  localStorage.clear()
})

function renderAddresses(status: StatusData) {
  client.setQueryData(STATUS_QUERY_KEY, status)
  return render(
    <QueryClientProvider client={client}>
      <ApiKeysProvider>
        <ApiKeyAddresses />
      </ApiKeysProvider>
    </QueryClientProvider>
  )
}

it('shows every configured address and copies only the chosen visible URL', async () => {
  const user = userEvent.setup()
  const writeText = vi.spyOn(navigator.clipboard, 'writeText')
  renderAddresses({
    server_address: 'https://console.example.com',
    api_info_enabled: true,
    api_info: [
      {
        route: 'Global',
        description: 'Worldwide access',
        url: 'https://api.example.com/v1',
        color: 'blue',
      },
      {
        route: 'Asia',
        description: 'Regional access',
        url: 'https://asia.example.com/gateway/v1/',
        color: 'green',
      },
    ],
  })

  const list = await screen.findByRole('list', { name: 'API Addresses' })
  const rows = within(list).getAllByRole('listitem')
  expect(rows).toHaveLength(4)
  expect(
    within(list).getByText('https://api.example.com/v1/chat/completions')
  ).toBeVisible()
  expect(rows[0]).toHaveTextContent('Global')
  expect(rows[0]).toHaveTextContent('Worldwide access')
  expect(within(rows[0]).getByText('https://api.example.com/v1')).toBeVisible()
  expect(rows[1]).toHaveTextContent('Asia')
  expect(rows[1]).toHaveTextContent('Regional access')
  expect(
    within(rows[1]).getByText('https://asia.example.com/gateway/v1/')
  ).toBeVisible()
  expect(writeText).not.toHaveBeenCalled()

  await user.click(
    within(rows[1]).getByRole('button', {
      name: 'Copy API URL: https://asia.example.com/gateway/v1/',
    })
  )
  expect(writeText).toHaveBeenCalledWith('https://asia.example.com/gateway/v1/')
  expect(
    await within(rows[1]).findByRole('button', { name: 'Copied' })
  ).toBeVisible()
  expect(
    within(rows[0]).getByRole('button', {
      name: 'Copy API URL: https://api.example.com/v1',
    })
  ).toBeVisible()
})

it.each([
  {
    status: {
      api_info: [],
      server_address: 'https://gateway.example.com/proxy/',
    },
    label: 'Default API address',
    url: 'https://gateway.example.com/proxy/',
  },
  {
    status: { api_info: [] },
    label: 'Current domain',
    url: window.location.origin,
  },
  {
    status: {
      api_info_enabled: false,
      api_info: [
        {
          route: 'Hidden',
          description: 'Disabled address',
          url: 'https://hidden.example.com',
          color: 'blue',
        },
      ],
      server_address: 'https://gateway.example.com',
    },
    label: 'Default API address',
    url: 'https://gateway.example.com',
  },
])(
  'shows and copies the fallback $label when no configured addresses are available',
  async ({ status, url }) => {
    const user = userEvent.setup()
    const writeText = vi.spyOn(navigator.clipboard, 'writeText')
    renderAddresses(status)

    const list = await screen.findByRole('list', { name: 'API Addresses' })
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(within(list).getByText(url)).toBeVisible()
    expect(within(list).queryByText(/hidden.example/)).not.toBeInTheDocument()
    await user.tab()
    const copy = within(list).getByRole('button', {
      name: `Copy API URL: ${url}`,
    })
    await waitFor(() => expect(copy).toHaveFocus())
    await user.keyboard('{Enter}')
    expect(writeText).toHaveBeenCalledWith(url)
  }
)

it('keeps long addresses readable inline and updates when configuration changes', async () => {
  const user = userEvent.setup()
  const url =
    'https://regional-api-gateway.example.com/organization/production/openai-compatible/v1/'
  renderAddresses({
    api_info: [
      {
        route: 'Regional gateway',
        description: 'Regional production gateway',
        url,
        color: 'blue',
      },
    ],
  })
  const list = await screen.findByRole('list', { name: 'API Addresses' })
  expect(within(list).getByText(url)).toHaveClass('wrap-anywhere')
  expect(within(list).getByText(url)).not.toHaveClass('truncate')

  act(() => {
    client.setQueryData(STATUS_QUERY_KEY, {
      api_info: [
        {
          route: 'Replacement',
          description: 'Updated gateway',
          url: 'https://new.example.com',
          color: 'blue',
        },
      ],
    })
  })
  expect(await within(list).findByText('https://new.example.com')).toBeVisible()
  expect(within(list).queryByText(url)).not.toBeInTheDocument()
  await user.click(
    within(list).getByRole('button', {
      name: 'Copy API URL: https://new.example.com',
    })
  )
  expect(await navigator.clipboard.readText()).toBe('https://new.example.com')
})

it('excludes invalid nodes and replaces a loopback node with the public site origin', async () => {
  renderAddresses({
    api_info: [
      { route: 'Invalid', url: 'file:///gateway' },
      { route: 'Global', url: 'http://127.0.0.1:3000/proxy/v1/' },
    ],
  })
  const list = await screen.findByRole('list', { name: 'API Addresses' })
  expect(within(list).getAllByRole('listitem')).toHaveLength(3)
  expect(
    within(list).getByText('https://gateway.example.com/proxy/v1/')
  ).toBeVisible()
})

it('copies the site root and chat endpoint directly without duplicating protocol paths', async () => {
  const user = userEvent.setup()
  const root = 'https://starlace-ai.com'
  const endpoint = `${root}/v1/chat/completions`
  renderAddresses({ server_address: root })
  expect(screen.getAllByRole('listitem')).toHaveLength(3)
  expect(screen.getByText('OpenAI-compatible Base URL')).toBeVisible()
  for (const url of [root, `${root}/v1`, endpoint]) {
    expect(screen.getByText(url)).toBeVisible()
    await user.click(
      screen.getByRole('button', { name: `Copy API URL: ${url}` })
    )
    expect(await navigator.clipboard.readText()).toBe(url)
  }
})

it.each([
  ['https://www.starlace-ai.com', 'https://starlace-ai.com'],
  ['https://starlace-ai.com', 'https://www.starlace-ai.com'],
])(
  'shows and copies only the active route %s despite a different server address',
  async (origin, configured) => {
    vi.stubGlobal('location', new URL(`${origin}/keys`))
    const user = userEvent.setup()
    renderAddresses({
      server_address: configured,
      api_info_enabled: true,
      api_info:
        origin === 'https://starlace-ai.com' ? [{ url: configured }] : [],
    })
    expect(screen.getAllByRole('listitem')).toHaveLength(3)
    for (const url of [
      origin,
      `${origin}/v1`,
      `${origin}/v1/chat/completions`,
    ]) {
      expect(screen.getByText(url)).toBeVisible()
      await user.click(
        screen.getByRole('button', { name: `Copy API URL: ${url}` })
      )
      expect(await navigator.clipboard.readText()).toBe(url)
    }
  }
)
