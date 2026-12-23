import { z } from 'zod'

import { api } from '@/lib/api'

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

// The bridge repeats the image in the final snapshot. Only a completed
// response commits a new gallery entry, never a partial or duplicate event.
export async function requestImageTurn(
  input: {
    model: string
    group: string
    prompt: string
    quality: string
    chat?: boolean
    history?: { role: string; content: string }[]
  },
  source?: Blob | string,
  signal?: AbortSignal
) {
  const image = source instanceof Blob ? await dataURL(source) : source
  const { data, headers } = await api.post<string>(
    '/pg/responses',
    { ...input, image },
    { timeout: 250000, signal }
  )
  const failure = new Error('No completed image')
  for (const line of data.split('\n')) {
    if (!line.startsWith('data:')) continue
    const payload = line.slice(5).trim()
    if (!payload || payload === '[DONE]') continue
    const event = JSON.parse(payload)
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
    if (blob || (input.chat && text.trim())) {
      return { blob, text, requestId, tokens }
    }
  }
  throw failure
}

export async function requestImage(
  input: Parameters<typeof requestImageTurn>[0],
  source?: Blob
) {
  const { blob } = await requestImageTurn(input, source)
  if (!blob) throw new Error('No completed image')
  return blob
}
