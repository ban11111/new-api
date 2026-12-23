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
export async function requestImage(
  input: { model: string; group: string; prompt: string; quality: string },
  source?: Blob
): Promise<Blob> {
  const image = source ? await dataURL(source) : undefined
  const { data } = await api.post<string>(
    '/pg/responses',
    { ...input, image },
    { timeout: 250000 }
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
    for (const item of event.response.output) {
      const parsed = result.safeParse(item)
      if (!parsed.success) continue
      const { result: encoded, output_format: format } = parsed.data
      const bytes = Uint8Array.from(atob(encoded), (c) => c.charCodeAt(0))
      return new Blob([bytes], { type: `image/${format}` })
    }
  }
  throw failure
}
