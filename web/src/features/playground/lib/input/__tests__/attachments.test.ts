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
import { expect, test } from 'vitest'

import { DEFAULT_CONFIG, DEFAULT_PARAMETER_ENABLED } from '../../../constants'
import { appendUserMessagePair } from '../../message/conversation-message-utils'
import { buildChatCompletionPayload } from '../../streaming/payload-builder'
import { prepareAttachment } from '../input-tool-utils'

test.each([true, false])(
  'sends the image only on the attached turn (stream %s)',
  (stream) => {
    const config = { ...DEFAULT_CONFIG, stream }
    const image = {
      kind: 'image' as const,
      name: 'clipboard.png',
      value: 'data:image/png;base64,c2VjcmV0',
    }
    const history = appendUserMessagePair([], 'describe', image.kind)
    const payload = buildChatCompletionPayload(
      history,
      config,
      DEFAULT_PARAMETER_ENABLED,
      image
    )
    expect(payload.messages).toEqual([
      {
        role: 'user',
        content: [
          { type: 'text', text: 'describe' },
          { type: 'image_url', image_url: { url: image.value } },
        ],
      },
    ])
    const next = appendUserMessagePair(history, 'continue')
    expect(
      buildChatCompletionPayload(next, config, DEFAULT_PARAMETER_ENABLED)
        .messages
    ).toEqual([
      { role: 'user', content: 'describe' },
      { role: 'user', content: 'continue' },
    ])
    expect(JSON.stringify(history)).not.toContain(image.value)
  }
)

test('keeps a text-only attachment out of subsequent requests and history', () => {
  const history = appendUserMessagePair([], '', 'text')
  const file = {
    kind: 'text' as const,
    name: 'sample.ts',
    value: 'const secret = 1',
  }
  const { messages } = buildChatCompletionPayload(
    history,
    DEFAULT_CONFIG,
    DEFAULT_PARAMETER_ENABLED,
    file
  )
  expect(messages[0].content).toContain(file.value)
  expect(JSON.stringify(history)).not.toContain(file.value)
  expect(
    buildChatCompletionPayload(
      appendUserMessagePair(history, 'next'),
      DEFAULT_CONFIG,
      DEFAULT_PARAMETER_ENABLED
    ).messages
  ).toEqual([{ role: 'user', content: 'next' }])
})

test('accepts 20,000 Unicode characters and rejects excess text without truncation', async () => {
  const value = '🌱'.repeat(20000)
  await expect(
    prepareAttachment(new File([value], 'sample.md'))
  ).resolves.toMatchObject({ kind: 'text', value })
  await expect(
    prepareAttachment(new File([`${value}a`], 'sample.md'))
  ).rejects.toThrow(/20,000/)
})

test.each([
  ['fake.txt', 'a\0b'],
  ['a.pdf', 'test'],
  ['a.svg', '<svg/>'],
  ['empty.ts', ' '],
  ['fake.png', 'not an image'],
])('rejects invalid attachment %s', async (name, value) => {
  await expect(prepareAttachment(new File([value], name))).rejects.toThrow()
})

test('rejects files over 10 MiB before attempting to read their contents', async () => {
  await expect(
    prepareAttachment(
      new File([new Uint8Array(10 * 1024 * 1024 + 1)], 'large.png')
    )
  ).rejects.toThrow(/10 MiB/)
})

test.each([true, false])(
  'search is opt-in on each request, stream %s',
  (stream) => {
    const config = { ...DEFAULT_CONFIG, stream }
    const messages = appendUserMessagePair([], 'check this', 'text')
    const file = {
      kind: 'text' as const,
      name: 'sample.pdf',
      value: '[Page 1]\nSample',
    }
    const payload = buildChatCompletionPayload(
      messages,
      config,
      DEFAULT_PARAMETER_ENABLED,
      file,
      true
    )
    expect(payload.web_search_options).toEqual({
      search_context_size: 'medium',
    })
    expect(payload.messages[0].content).toContain(file.value)
    const next = buildChatCompletionPayload(
      appendUserMessagePair(messages, 'continue'),
      config,
      DEFAULT_PARAMETER_ENABLED
    )
    expect(next).not.toHaveProperty('web_search_options')
    expect(JSON.stringify(next)).not.toContain('Sample')
  }
)
