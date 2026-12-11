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
const copyAction = { name: 'Copy models' }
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
      {
        model_name: 'first',
        supported_endpoint_types: ['openai'],
        capabilities: ['function_calling'],
        output_modalities: ['image'],
        context_length: 16000,
        max_output_tokens: 4000,
      },
      {
        model_name: 'preferred',
        supported_endpoint_types: ['openai', 'anthropic'],
        preferred_endpoint_type: 'anthropic',
        input_modalities: ['image'],
      },
      { model_name: 'catalog-only', supported_endpoint_types: ['openai'] },
      { model_name: 'embedding', supported_endpoint_types: ['embeddings'] },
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

it('copies all compatible models for this key as model entries with their own protocols', async () => {
  const user = userEvent.setup()
  const revealKey = vi.spyOn(keyApi, 'fetchTokenKey')
  setTokenModels(['first', 'preferred', 'embedding'], 'preferred')
  renderDialog()
  expect(screen.getByRole('dialog')).toHaveAccessibleDescription(
    /chatLanguageModels\.json.*replace the models array.*\[ and \]/
  )

  await user.click(await screen.findByRole('button', copyAction))
  const models = JSON.parse(await navigator.clipboard.readText())
  expect(models).toHaveLength(2)
  expect(models).toEqual(
    expect.arrayContaining([
      expect.objectContaining({
        id: 'first',
        apiType: 'chat-completions',
        toolCalling: true,
        vision: false,
        maxInputTokens: 12000,
        maxOutputTokens: 4000,
        url: 'https://api.example.com/team/v1/chat/completions',
      }),
      expect.objectContaining({
        id: 'preferred',
        apiType: 'messages',
        toolCalling: false,
        vision: true,
        url: 'https://api.example.com/team/v1/messages',
      }),
    ])
  )
  for (const model of models) {
    expect(model).not.toHaveProperty('apiKey')
    expect(model).not.toHaveProperty('vendor')
    expect(model).not.toHaveProperty('models')
  }
  expect(await screen.findByRole('button', { name: 'Copied' })).toBeVisible()
  expect(revealKey).not.toHaveBeenCalled()
})

it('copies only the selected entries and stops offering a usable copy after the selection is cleared', async () => {
  const user = userEvent.setup()
  setTokenModels(['first', 'preferred'])
  renderDialog()

  await user.click(screen.getByRole('combobox', { name: 'Select models' }))
  await user.click(await screen.findByRole('option', { name: 'preferred' }))
  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('button', copyAction))
  const subset = JSON.parse(await navigator.clipboard.readText())
  expect(subset).toMatchObject([{ id: 'first' }])

  await user.click(screen.getByRole('button', { name: 'Select all' }))
  await user.click(screen.getByRole('button', { name: 'Clear all' }))
  expect(screen.getByRole('button', copyAction)).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Select all' }))
  await user.click(screen.getByRole('button', copyAction))
  const all = JSON.parse(await navigator.clipboard.readText())
  expect(all).toHaveLength(2)
  expect(all).toEqual(
    expect.arrayContaining([expect.objectContaining({ id: 'preferred' })])
  )
})

it('requires a format for every uncatalogued model and preserves the protocol and tool choice for each model', async () => {
  const user = userEvent.setup()
  setTokenModels(['first', 'private-a', 'private-b'])
  renderDialog()

  const settingsModel = screen.getByRole('combobox', { name: 'Model' })
  expect(settingsModel).toHaveValue('private-a')
  const endpoint = screen.getByRole('combobox', { name: 'Endpoint Type' })
  expect(endpoint).toHaveDisplayValue('Select an API format')
  expect(screen.getByRole('button', copyAction)).toBeDisabled()
  const tools = screen.getByRole('checkbox', {
    name: 'Enable tool calling for Copilot Agent',
  })
  expect(tools).not.toBeChecked()
  expect(
    screen.getByRole('checkbox', { name: 'Image input' })
  ).not.toBeChecked()
  await user.click(tools)
  await user.selectOptions(
    endpoint,
    screen.getByRole('option', { name: /Responses/i })
  )
  expect(screen.getByRole('button', copyAction)).toBeDisabled()
  expect(settingsModel).toHaveValue('private-b')
  expect(
    screen.getByRole('checkbox', {
      name: 'Enable tool calling for Copilot Agent',
    })
  ).not.toBeChecked()
  const image = screen.getByRole('checkbox', { name: 'Image input' })
  expect(image).not.toBeChecked()
  await user.click(image)
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Endpoint Type' }),
    'messages'
  )
  await user.click(await screen.findByRole('button', copyAction))
  const models = JSON.parse(await navigator.clipboard.readText())
  expect(models).toHaveLength(3)
  expect(models).toEqual(
    expect.arrayContaining([
      expect.objectContaining({ id: 'first', apiType: 'chat-completions' }),
      expect.objectContaining({
        id: 'private-a',
        apiType: 'responses',
        url: 'https://api.example.com/team/v1/responses',
        toolCalling: true,
        vision: false,
      }),
      expect.objectContaining({
        id: 'private-b',
        apiType: 'messages',
        url: 'https://api.example.com/team/v1/messages',
        toolCalling: false,
        vision: true,
      }),
    ])
  )
})

it('opens model settings to override a discovered protocol for just the chosen model', async () => {
  const user = userEvent.setup()
  setTokenModels(['first', 'preferred'])
  renderDialog()
  expect(
    screen.queryByRole('combobox', { name: 'Model' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Model settings' }))
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Model' }),
    'preferred'
  )
  const format = screen.getByRole('combobox', { name: 'Endpoint Type' })
  expect(format).toHaveValue('messages')
  expect(screen.getByRole('checkbox', { name: 'Image input' })).toBeChecked()
  expect(
    screen.getByRole('checkbox', {
      name: 'Enable tool calling for Copilot Agent',
    })
  ).not.toBeChecked()
  await user.selectOptions(format, 'chat-completions')
  await user.click(screen.getByRole('button', copyAction))
  const models = JSON.parse(await navigator.clipboard.readText())
  expect(models).toHaveLength(2)
  expect(models).toEqual(
    expect.arrayContaining([
      expect.objectContaining({ id: 'first', apiType: 'chat-completions' }),
      expect.objectContaining({
        id: 'preferred',
        apiType: 'chat-completions',
        url: 'https://api.example.com/team/v1/chat/completions',
      }),
    ])
  )
})

it('blocks invalid model budgets and copies the corrected per-model input and output limits', async () => {
  const user = userEvent.setup()
  setTokenModels(['first', 'preferred'])
  renderDialog()
  await user.click(screen.getByRole('button', { name: 'Model settings' }))
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Model' }),
    'first'
  )
  const input = screen.getByLabelText('Input tokens')
  const output = screen.getByLabelText('Output tokens')
  const copy = screen.getByRole('button', copyAction)

  await user.clear(output)
  await user.type(output, '4000')
  for (const invalid of ['0', '1.5', '15000']) {
    await user.clear(input)
    await user.type(input, invalid)
    expect(copy).toBeDisabled()
  }
  await user.clear(input)
  await user.type(input, '8000')
  expect(copy).toBeEnabled()
  await user.clear(output)
  await user.type(output, '4001')
  expect(copy).toBeDisabled()
  await user.clear(output)
  await user.type(output, '2000')
  await user.click(copy)
  const models = JSON.parse(await navigator.clipboard.readText())
  expect(models).toEqual(
    expect.arrayContaining([
      expect.objectContaining({
        id: 'first',
        maxInputTokens: 8000,
        maxOutputTokens: 2000,
      }),
    ])
  )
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
  expect(screen.getByRole('button', copyAction)).toBeDisabled()
})
