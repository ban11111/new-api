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
import { z } from 'zod'

import { api } from '@/lib/api'

import type { ImageProgress, ImageSettings, MessageSource } from '../../types'
import { collectCitations } from './stream-utils'

const result = z.object({
  type: z.literal('image_generation_call'),
  status: z.literal('completed'),
  output_format: z.enum(['png', 'jpeg', 'webp']),
  result: z.string().min(1),
})

function dataURL(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.addEventListener('load', () => resolve(String(reader.result)))
    reader.addEventListener('error', () => reject(reader.error))
    reader.readAsDataURL(blob)
  })
}

// A network chunk may split a UTF-8 code point or contain multiple events.
// The gateway emits a single JSON data line per SSE event.
async function* responseLines(body: ReadableStream<Uint8Array> | string) {
  if (typeof body === 'string') {
    yield* body.split('\n')
    return
  }
  const reader = body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  try {
    while (true) {
      const { done, value } = await reader.read()
      if (done) break
      const lines = (buffer + decoder.decode(value, { stream: true })).split(
        '\n'
      )
      buffer = lines.pop() ?? ''
      yield* lines
    }
    buffer += decoder.decode()
    if (buffer) yield buffer
  } finally {
    await reader.cancel().catch(() => undefined)
    reader.releaseLock()
  }
}

// The bridge repeats the image in the final snapshot. Only a completed
// response commits a new gallery entry, never a partial or duplicate event.
export async function requestImageTurn(
  input: {
    model: string
    group: string
    prompt: string
    quality: ImageSettings['quality']
    size?: ImageSettings['size']
    enhance?: boolean
    chat?: boolean
    upload?: boolean
    search?: boolean
    missingReference?: boolean
    maxOutputTokens?: number
    temperature?: number
    topP?: number
    document?: string
    history?: { role: string; content: string }[]
  },
  source?: Blob | string,
  signal?: AbortSignal,
  onDelta?: (type: 'reasoning' | 'content', chunk: string) => void,
  onPhase?: (phase: ImageProgress['phase']) => void
) {
  const image = source instanceof Blob ? await dataURL(source) : source
  const { data, headers } = await api.post<ReadableStream<Uint8Array>>(
    '/pg/responses',
    { ...input, image },
    { timeout: 250000, signal, adapter: 'fetch', responseType: 'stream' }
  )
  const failure = new Error('No completed image')
  let streamed = ''
  const sources = new Map<string, MessageSource>()
  for await (const line of responseLines(data)) {
    if (!line.startsWith('data:')) continue
    const payload = line.slice(5).trim()
    if (!payload || payload === '[DONE]') continue
    const event = JSON.parse(payload)
    if (event.item?.type === 'image_generation_call') {
      if (
        event.type === 'response.output_item.added' &&
        event.item.status === 'in_progress'
      ) {
        onPhase?.('generating')
      }
      if (
        event.type === 'response.output_item.done' &&
        event.item.status === 'completed'
      ) {
        onPhase?.('receiving')
      }
    }
    if (typeof event.delta === 'string') {
      if (
        event.type === 'response.output_text.delta' ||
        event.type === 'response.refusal.delta'
      ) {
        streamed += event.delta
        onDelta?.('content', event.delta)
      } else if (event.type === 'response.reasoning_summary_text.delta') {
        onDelta?.('reasoning', event.delta)
      }
    }
    if (
      ['response.failed', 'response.incomplete', 'error'].includes(event.type)
    ) {
      throw failure
    }
    if (!['response.completed', 'response.done'].includes(event.type)) continue
    if (event.response?.status !== 'completed' || event.response.error) {
      throw failure
    }
    const requestId = headers?.['x-oneapi-request-id']
    const tokens = event.response.usage?.total_tokens
    let text = ''
    let blob: Blob | undefined
    for (const item of event.response.output) {
      if (item.type === 'message') {
        for (const part of item.content ?? []) {
          collectCitations(part.annotations, sources)
          if (part.type === 'output_text') text += part.text
          if (part.type === 'refusal') text += part.refusal
        }
        continue
      }
      if (item.type !== 'image_generation_call') continue
      const parsed = result.safeParse(item)
      if (!parsed.success) throw failure
      const { result: encoded, output_format: format } = parsed.data
      const bytes = Uint8Array.from(atob(encoded), (c) => c.charCodeAt(0))
      blob = new Blob([bytes], { type: `image/${format}` })
    }
    if (!text) text = streamed
    if (blob || (input.chat && text.trim())) {
      return {
        blob,
        text,
        requestId,
        tokens,
        sources: sources.size ? [...sources.values()] : undefined,
      }
    }
  }
  throw failure
}

export async function requestImage(
  input: Parameters<typeof requestImageTurn>[0],
  source?: Blob,
  onPhase?: (phase: ImageProgress['phase']) => void
) {
  const { blob } = await requestImageTurn(
    input,
    source,
    undefined,
    undefined,
    onPhase
  )
  if (!blob) throw new Error('No completed image')
  return blob
}
