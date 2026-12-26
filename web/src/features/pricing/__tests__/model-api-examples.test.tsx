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
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterContextProvider,
} from '@tanstack/react-router'
import { act, cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import * as clipboard from '@/lib/copy-to-clipboard'
import { STATUS_QUERY_KEY } from '@/lib/status-query'

import { ModelDetailsApi } from '../components/model-details-api'
import type { PricingModel } from '../types'

const router = createRouter({
  routeTree: createRootRoute(),
  history: createMemoryHistory({ initialEntries: ['/'] }),
})

const endpoints = {
  openai: { path: '/v1/chat/completions' },
  'openai-response': { path: '/v1/responses' },
  anthropic: { path: '/v1/messages' },
  gemini: { path: '/v1beta/models/{model}:generateContent' },
}
const gateway = {
  server_address: 'http://localhost:3000',
  api_info: [{ url: 'https://api.example.com/gateway/v1/' }],
}
const copyCopilot = { name: 'Copy GitHub Copilot config' }
let client: QueryClient

beforeEach(() => {
  client = new QueryClient({
    defaultOptions: { queries: { enabled: false, retry: false } },
  })
  client.setQueryData(STATUS_QUERY_KEY, gateway)
})

afterEach(() => {
  vi.unstubAllGlobals()
  cleanup()
  client.clear()
})

function renderExamples(
  model: Pick<PricingModel, 'model_name'> & Partial<PricingModel>,
  endpointMap: Record<string, { path: string; method?: string }> = endpoints
) {
  return render(
    <QueryClientProvider client={client}>
      <RouterContextProvider router={router}>
        <ModelDetailsApi
          model={{
            id: 1,
            model_ratio: 1,
            completion_ratio: 1,
            quota_type: 0,
            enable_groups: [],
            ...model,
          }}
          endpointMap={endpointMap}
        />
      </RouterContextProvider>
    </QueryClientProvider>
  )
}

it.each(['cURL', 'Python', 'TypeScript', 'JavaScript'])(
  'copies a Gemini %s example directed at the published gateway',
  async (language) => {
    const user = userEvent.setup()
    renderExamples({
      model_name: 'gemini-demo',
      supported_endpoint_types: ['gemini'],
    })
    await user.click(screen.getByRole('tab', { name: language }))
    await user.click(screen.getByRole('button', { name: 'Copy code' }))
    const code = await navigator.clipboard.readText()
    expect(code).toContain(
      'https://api.example.com/gateway/v1beta/models/gemini-demo:generateContent'
    )
    expect(code).toContain('x-goog-api-key')
    expect(code).toContain('NEW_API_KEY')
    expect(screen.getByText(/Set NEW_API_KEY/)).toBeVisible()
    expect(screen.getByRole('link', { name: 'API Keys' })).toHaveAttribute(
      'href',
      '/keys?model=gemini-demo'
    )
  }
)

it.each([
  ['openai', 'chat-completions', '/v1/chat/completions'],
  ['openai-response', 'responses', '/v1/responses'],
  ['anthropic', 'messages', '/v1/messages'],
])(
  'copies one VS Code model entry for the selected %s endpoint',
  async (endpoint, apiType, path) => {
    const user = userEvent.setup()
    const modelName = 'vendor/chat-"beta"'
    renderExamples({
      model_name: modelName,
      supported_endpoint_types: Object.keys(endpoints),
      context_length: 32768,
      max_output_tokens: 4096,
      capabilities: ['function_calling', 'vision'],
      input_modalities: ['text', 'image'],
    })

    await user.click(screen.getByRole('tab', { name: endpoint }))
    await user.click(screen.getByRole('button', copyCopilot))
    const config = JSON.parse(await navigator.clipboard.readText())
    expect(config).toHaveLength(1)
    const [model] = config
    expect(model).not.toHaveProperty('apiKey')
    expect(model).not.toHaveProperty('vendor')
    expect(model).not.toHaveProperty('models')
    expect(model).toMatchObject({
      id: modelName,
      apiType,
      url: `https://api.example.com/gateway${path}`,
      vision: true,
      toolCalling: true,
      maxOutputTokens: 4096,
    })
    expect(
      model.contextWindow ?? model.maxInputTokens + model.maxOutputTokens
    ).toBe(32768)
    if (apiType === 'responses') expect(model.statefulResponses).toBe(false)
  }
)

it('removes the Copilot action when switching to a Gemini-native endpoint', async () => {
  const user = userEvent.setup()
  renderExamples({
    model_name: 'multi-protocol-chat',
    supported_endpoint_types: ['openai', 'gemini'],
  })
  expect(screen.getByRole('button', copyCopilot)).toBeEnabled()
  await user.click(screen.getByRole('tab', { name: 'gemini' }))
  expect(screen.queryByRole('button', copyCopilot)).not.toBeInTheDocument()
})

it.each([
  { method: 'GET', path: '/v1/chat/completions' },
  { method: 'POST', path: '/v1/embeddings' },
])(
  'omits the Copilot action for an incompatible $method $path endpoint',
  (openai) => {
    renderExamples(
      { model_name: 'custom-model', supported_endpoint_types: ['openai'] },
      { openai }
    )
    expect(screen.queryByRole('button', copyCopilot)).not.toBeInTheDocument()
  }
)

it.each([undefined, 2048])(
  'reserves a usable prompt and output budget for a legacy model with context length %s',
  async (contextLength) => {
    const user = userEvent.setup()
    renderExamples({
      model_name: 'legacy-chat',
      supported_endpoint_types: ['openai'],
      context_length: contextLength,
    })
    await user.click(screen.getByRole('button', copyCopilot))
    const [model] = JSON.parse(await navigator.clipboard.readText())
    expect(model.toolCalling).toBe(false)
    expect(model.vision).toBe(false)
    expect(model.maxInputTokens).toBeGreaterThan(0)
    expect(model.maxOutputTokens).toBeGreaterThan(0)
    if (contextLength) {
      expect(model.maxInputTokens + model.maxOutputTokens).toBeLessThanOrEqual(
        contextLength
      )
    }
  }
)

it('waits for the published endpoint before offering its configuration', async () => {
  client.removeQueries({ queryKey: STATUS_QUERY_KEY })
  let resolveStatus!: (status: typeof gateway) => void
  const request = client.fetchQuery({
    queryKey: STATUS_QUERY_KEY,
    queryFn: () =>
      new Promise<typeof gateway>((resolve) => {
        resolveStatus = resolve
      }),
  })
  renderExamples({
    model_name: 'gateway-chat',
    supported_endpoint_types: ['openai'],
  })

  expect(screen.getByRole('button', copyCopilot)).toBeDisabled()
  await act(async () => {
    resolveStatus(gateway)
    await request
  })
  expect(await screen.findByRole('button', copyCopilot)).toBeEnabled()
})

it('keeps the copy action available after a clipboard failure and allows retry', async () => {
  const user = userEvent.setup()
  await navigator.clipboard.writeText('previous clipboard')
  vi.spyOn(clipboard, 'copyToClipboard').mockResolvedValueOnce(false)
  renderExamples({
    model_name: 'gateway-chat',
    supported_endpoint_types: ['openai'],
  })

  await user.click(screen.getByRole('button', copyCopilot))
  expect(await navigator.clipboard.readText()).toBe('previous clipboard')
  await user.click(screen.getByRole('button', copyCopilot))
  const [model] = JSON.parse(await navigator.clipboard.readText())
  expect(model.id).toBe('gateway-chat')
})

it('copies API examples and Copilot configuration for the selected domestic route', async () => {
  vi.stubGlobal('location', new URL('https://www.starlace-ai.com/pricing'))
  const user = userEvent.setup()
  renderExamples({
    model_name: 'chat-demo',
    supported_endpoint_types: ['openai'],
  })
  await user.click(screen.getByRole('tab', { name: 'cURL' }))
  await user.click(screen.getByRole('button', { name: 'Copy code' }))
  const endpoint = 'https://www.starlace-ai.com/v1/chat/completions'
  expect(await navigator.clipboard.readText()).toContain(endpoint)
  await user.click(screen.getByRole('button', copyCopilot))
  expect(JSON.parse(await navigator.clipboard.readText())[0].url).toBe(endpoint)
})
