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
import { assert, expect, it } from 'vitest'

import { mobileConfig, mobileModels } from '../mobile-import'

const root = 'https://example.org/gateway'
const models = ['claude-sonnet', 'gpt-5', 'gemini-flash']

it('keeps the selected model first and includes all permitted chat models', () => {
  expect(
    mobileModels('claude-sonnet', [
      'claude-other',
      'gpt-5',
      'gpt-4',
      'claude-sonnet',
      'gemini-flash',
    ])
  ).toEqual([models[0], 'claude-other', 'gpt-5', 'gpt-4', 'gemini-flash'])
  expect(mobileModels('custom', ['custom'])).toEqual(['custom'])
  expect(mobileModels('not-allowed', models)).toEqual(models)
})

it('round trips a Chatbox link and its clipboard fallback with UTF-8 and a gateway prefix', () => {
  const result = mobileConfig(
    'chatbox',
    `${root}/v1`,
    '星织',
    'fixture',
    models,
    '7',
    new Set(['gpt-5', 'not-allowed'])
  )
  assert.isNotNull(result)
  const url = new URL(result.value)
  expect(result.value).toMatch(/^chatbox:\/\/provider\/import\?config=/)
  const json = new TextDecoder().decode(
    Uint8Array.from(atob(url.searchParams.get('config') ?? ''), (c) =>
      c.charCodeAt(0)
    )
  )
  expect(json).toBe(result.json)
  expect(json).not.toContain('not-allowed')
  expect(
    JSON.parse(json).settings.models.filter(
      (m: { capabilities?: string[] }) => m.capabilities
    )
  ).toHaveLength(1)
  expect(JSON.parse(json)).toMatchObject({
    name: '星织',
    type: 'openai',
    settings: {
      apiHost: `${root}/v1`,
      apiKey: 'fixture',
      apiPath: '/chat/completions',
      models: [
        { modelId: 'claude-sonnet' },
        { modelId: 'gpt-5', capabilities: ['tool_use'] },
        { modelId: 'gemini-flash' },
      ],
    },
  })
})

it('encodes the RikkaHub provider discriminator, key and models with a single v1 path', () => {
  const result = mobileConfig('rikkahub', `${root}/v1/`, 'Test', 'fixture', [
    'gpt-5',
  ])
  assert.isNotNull(result)
  expect(result.value).toMatch(/^ai-provider:v1:/)
  expect(JSON.parse(atob(result.value.split(':')[2]))).toEqual({
    type: 'openai',
    name: 'Test',
    apiKey: 'fixture',
    customHeaders: [{ name: 'X-Starlace-Models', value: 'chat' }],
    baseUrl: `${root}/v1`,
    models: [{ modelId: 'gpt-5', displayName: 'gpt-5' }],
  })
})

it('rejects insecure hosts, empty models and oversized QR payloads', () => {
  expect(
    mobileConfig('chatbox', 'http://example.org', 'Test', 'fixture', models)
  ).toBeNull()
  expect(mobileConfig('chatbox', root, 'Test', 'fixture', [])).toBeNull()
  expect(
    mobileConfig('rikkahub', root, 'Test', 'fixture', ['大'.repeat(800)])
  ).toBeNull()
})

it('keeps full Chatbox clipboard data even if launching the URL is unsafe', () => {
  const ids = Array.from(
    { length: 300 },
    (_, i) => `custom-long-chat-model-${i}`
  )
  const config = mobileConfig('chatbox', root, 'test', 'fixture', ids)
  expect(config?.value).toBe('')
  assert.isNotNull(config)
  expect(JSON.parse(config.json).settings.models).toHaveLength(ids.length)
})

it('exports only the fields Kelivo imports, with a single v1 suffix', () => {
  const config = mobileConfig(
    'kelivo',
    `${root}/v1/`,
    '星织',
    'fixture',
    models
  )
  assert.isNotNull(config)
  const data = Uint8Array.from(
    atob(config.value.slice('ai-provider:v1:'.length)),
    (c) => c.charCodeAt(0)
  )
  expect(JSON.parse(new TextDecoder().decode(data))).toEqual({
    type: 'openai',
    name: '星织',
    apiKey: 'fixture',
    baseUrl: `${root}/v1`,
  })
  expect(
    mobileConfig('kelivo', 'http://example.org', 'Test', 'fixture', models)
  ).toBeNull()
  expect(mobileConfig('kelivo', root, 'Test', '', models)).toBeNull()
})

it('keeps image models separate from chat and preserves RikkaHub tools in a compact QR', () => {
  const args = [
    root,
    'test',
    'fixture',
    ['gpt-5'] as string[],
    '7',
    new Set(['gpt-5']),
    ['gpt-image-2', 'gpt-image-2'] as string[],
  ] as const
  const chat = mobileConfig('chatbox', ...args)
  assert.isNotNull(chat)
  expect(JSON.parse(chat.json).settings.models).toEqual([
    { modelId: 'gpt-5', capabilities: ['tool_use'] },
    { modelId: 'gpt-image-2', type: 'image' },
  ])
  const qr = mobileConfig('rikkahub', ...args)
  assert.isNotNull(qr)
  expect(JSON.parse(atob(qr.value.split(':')[2])).models).toEqual([
    { modelId: 'gpt-5', displayName: 'gpt-5', abilities: ['TOOL'] },
    {
      modelId: 'gpt-image-2',
      displayName: 'gpt-image-2',
      type: 'IMAGE',
      outputModalities: ['IMAGE'],
    },
  ])
  expect(
    JSON.parse(mobileConfig('kelivo', ...args)?.json ?? '{}')
  ).not.toHaveProperty('models')
})
