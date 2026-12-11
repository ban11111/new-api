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
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import * as keyApi from '@/features/keys/api'
import * as api from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'

import { CopilotDialog } from '../copilot-dialog'

const tokenId = 42
const copyAction = { name: 'Copy GitHub Copilot config' }
let client: QueryClient

beforeEach(() => {
  client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  client.setQueryData(STATUS_QUERY_KEY, {
    api_info: [{ url: 'https://api.example.com/team/v1/' }],
  })
  client.setQueryData(['pricing'], {
    success: true,
    data: [
      { model_name: 'first', supported_endpoint_types: ['openai'] },
      {
        model_name: 'preferred',
        supported_endpoint_types: ['anthropic', 'openai'],
      },
      { model_name: 'catalog-only', supported_endpoint_types: ['openai'] },
    ],
    vendors: [],
    supported_endpoint: {
      openai: { path: '/v1/chat/completions', method: 'POST' },
      anthropic: { path: '/v1/messages', method: 'POST' },
    },
  })
})

afterEach(() => {
  cleanup()
  client.clear()
  vi.restoreAllMocks()
})

function renderDialog() {
  return render(
    <QueryClientProvider client={client}>
      <CopilotDialog tokenId={tokenId} onOpenChange={vi.fn()} />
    </QueryClientProvider>
  )
}

function setTokenModels(names: string[], defaultModel?: string) {
  client.setQueryData(['api-key-models', tokenId], {
    success: true,
    data: names,
    default_model: defaultModel,
  })
}

it.each([
  ['preferred', 'preferred'],
  ['catalog-only', 'first'],
  [undefined, 'first'],
])(
  'preselects an allowed default or the first model for key default %s',
  async (configured, expected) => {
    const user = userEvent.setup()
    setTokenModels(['first', 'preferred'], configured)
    renderDialog()
    const model = screen.getByRole('combobox', { name: 'Primary Model' })
    expect(model).toHaveValue(expected)
    await user.click(model)
    expect(await screen.findByRole('option', { name: 'first' })).toBeVisible()
    expect(screen.getByRole('option', { name: 'preferred' })).toBeVisible()
    expect(
      screen.queryByRole('option', { name: 'catalog-only' })
    ).not.toBeInTheDocument()
  }
)

it('copies the chosen key model and published gateway, keeping the API key in VS Code', async () => {
  const user = userEvent.setup()
  const revealKey = vi.spyOn(keyApi, 'fetchTokenKey')
  setTokenModels(['preferred'], 'preferred')
  renderDialog()

  await user.click(await screen.findByRole('button', copyAction))
  const [config] = JSON.parse(await navigator.clipboard.readText())
  expect(config.apiKey).toMatch(/^\$\{input:[^}]+\}$/)
  expect(config.models[0]).toMatchObject({
    id: 'preferred',
    url: 'https://api.example.com/team/v1/messages',
  })
  expect(await screen.findByRole('button', { name: 'Copied' })).toBeVisible()
  expect(revealKey).not.toHaveBeenCalled()
})

it('requires a protocol for a key model missing from the catalog and copies the chosen tool support', async () => {
  const user = userEvent.setup()
  setTokenModels(['private-deployment'])
  renderDialog()

  const endpoint = screen.getByRole('combobox', { name: 'Endpoint Type' })
  expect(endpoint).toHaveDisplayValue('Select an API format')
  expect(screen.queryByRole('button', copyAction)).not.toBeInTheDocument()
  await user.selectOptions(
    endpoint,
    screen.getByRole('option', { name: /Responses/i })
  )
  const tools = screen.getByRole('checkbox', {
    name: 'Enable tool calling for Copilot Agent',
  })
  expect(tools).not.toBeChecked()
  await user.click(tools)
  await user.click(await screen.findByRole('button', copyAction))
  const [provider] = JSON.parse(await navigator.clipboard.readText())
  expect(provider.models[0]).toMatchObject({
    id: 'private-deployment',
    url: 'https://api.example.com/team/v1/responses',
    toolCalling: true,
  })
})

it('retries a failed request for this exact key and enables copying after recovery', async () => {
  const user = userEvent.setup()
  const load = vi
    .spyOn(api, 'getUserModels')
    .mockRejectedValueOnce(new Error('Unavailable'))
    .mockResolvedValue({ success: true, data: ['first'] })
  renderDialog()
  await user.click(await screen.findByRole('button', { name: 'Retry' }))
  expect(await screen.findByRole('button', copyAction)).toBeEnabled()
  expect(load.mock.calls).toEqual([[tokenId], [tokenId]])
})

it('does not offer a catalog model when the key permits no models', () => {
  setTokenModels([])
  renderDialog()
  expect(screen.getByText('No models available')).toBeVisible()
  expect(screen.queryByRole('button', copyAction)).not.toBeInTheDocument()
})
