import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { appendUserMessagePair } from '../../../lib/message/conversation-message-utils'
import * as storage from '../../../lib/storage/images'
import { requestImageTurn } from '../../../lib/streaming/image-response'
import { imageTurn } from '../../../lib/streaming/image-turn'
import { PlaygroundImages } from '../playground-images'

beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'A', role: 1 })
  vi.spyOn(storage, 'imageHistory').mockResolvedValue([])
  vi.stubGlobal('createImageBitmap', async () => ({ close: () => undefined }))
  vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:local')
  vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => undefined)
})
afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  useAuthStore.getState().auth.reset()
})
const props = { model: 'gpt-test', group: 'default', enabled: true }
test('an unavailable line still allows viewing local images but cannot start a paid request', async () => {
  const user = userEvent.setup()
  render(<PlaygroundImages {...props} enabled={false} />)
  await user.click(screen.getByRole('button', { name: 'Images' }))
  expect(await screen.findByText(/Select a GPT model/)).toBeVisible()
  await user.type(screen.getByLabelText('Describe the image'), 'fox')
  expect(screen.getByRole('button', { name: 'Generate image' })).toBeDisabled()
})
test('an image restored for this account is sent only when explicitly selected for editing and a failed response retains it', async () => {
  const user = userEvent.setup()
  const image = {
    id: 'test',
    created: 1,
    user: '1',
    blob: new Blob(['foo'], { type: 'image/png' }),
  }
  vi.mocked(storage.imageHistory).mockResolvedValue([image])
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: 'data: {"type":"response.failed"}\n\n' })
  render(<PlaygroundImages {...props} />)
  await user.click(screen.getByRole('button', { name: 'Images' }))
  await user.click(await screen.findByRole('button', { name: 'Edit image' }))
  await user.type(screen.getByLabelText('Describe the changes'), 'green')
  await user.click(screen.getByRole('button', { name: 'High' }))
  await user.click(screen.getByText('Edit image'))
  expect(await screen.findByRole('alert')).toHaveTextContent(
    /No image received/
  )
  expect(post).toHaveBeenCalledWith(
    '/pg/responses',
    {
      model: 'gpt-test',
      group: 'default',
      prompt: 'green',
      quality: 'high',
      image: 'data:image/png;base64,Zm9v',
    },
    expect.anything()
  )
  expect(screen.getByLabelText('Describe the changes')).toHaveValue('green')
  expect(screen.getByLabelText('Download')).toHaveAttribute(
    'download',
    'starlace-1.png'
  )
})
test('a completed image remains downloadable when local persistence fails', async () => {
  const user = userEvent.setup()
  const item = {
    type: 'image_generation_call',
    status: 'completed',
    result: 'Zm9v',
    output_format: 'png',
  }
  vi.spyOn(api, 'post').mockResolvedValue({
    data: `data: ${JSON.stringify({
      type: 'response.completed',
      response: { status: 'completed', output: [item] },
    })}\n\n`,
  })
  vi.mocked(storage.imageHistory).mockImplementation(async (_, change) => {
    if (change) throw new Error('quota exceeded')
    return []
  })
  render(<PlaygroundImages {...props} />)
  await user.click(screen.getByRole('button', { name: 'Images' }))
  const send = screen.getByRole('button', { name: 'Generate image' })
  expect(send).toBeDisabled()
  await user.type(screen.getByLabelText('Describe the image'), 'fox')
  await user.click(send)
  expect(await screen.findByRole('alert')).toHaveTextContent(
    /Local storage unavailable/
  )
  await waitFor(() =>
    expect(screen.getByLabelText('Download')).toHaveAttribute(
      'href',
      'blob:local'
    )
  )
  await user.click(screen.getByRole('button', { name: 'Preview image' }))
  expect(
    await screen.findByRole('dialog', { name: 'Preview image' })
  ).toBeVisible()
})

test('all wording offers the same optional tool and the latest reference', () => {
  const start = appendUserMessagePair([], '你可以随便生成一张猫咪图片吗')
  expect(imageTurn(start)?.prompt).toContain('猫咪')
  const first = { ...start[1], imageId: 'cat' }
  const edit = appendUserMessagePair([start[0], first], '换成蓝色背景')
  expect(imageTurn(edit)?.reference).toEqual(first)
  const last = { ...edit[3], imageId: 'blue' }
  const next = (text: string) =>
    imageTurn(appendUserMessagePair([...edit.slice(0, 3), last], text))
  expect(next('再加一顶帽子')?.reference).toEqual(last)
  for (const text of [
    '随便生成一个蜻蜓',
    '生成图片',
    '生成一张蜻蜓',
    'hello',
    '只要 SVG 代码',
    '不要生成图片',
    'une libellule',
  ]) {
    expect(next(text)).toMatchObject({ prompt: text, reference: last })
  }
  expect(
    imageTurn(start, { kind: 'text', value: 'a', name: 'test.txt' })?.prompt
  ).toContain('猫咪')
})
test('text streams before completion, split UTF-8 and final snapshots do not duplicate text', async () => {
  let writer!: ReadableStreamDefaultController<Uint8Array>
  const data = new ReadableStream<Uint8Array>({
    start(controller) {
      writer = controller
    },
  })
  vi.spyOn(api, 'post').mockResolvedValue({ data })
  const update = vi.fn()
  const result = requestImageTurn(
    { ...props, chat: true, prompt: '你好', quality: 'medium' },
    undefined,
    undefined,
    update
  )
  const encode = new TextEncoder()
  const first = encode.encode(
    'event: response.output_text.delta\r\ndata: {"type":"response.output_text.delta","delta":"蜻蜓"}\r\n\r\n'
  )
  writer.enqueue(first.slice(0, -8))
  writer.enqueue(first.slice(-8))
  await waitFor(() => expect(update).toHaveBeenCalledWith('content', '蜻蜓'))
  writer.enqueue(
    encode.encode(
      'data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"蜻蜓"}]}]}}\n\n'
    )
  )
  await expect(result).resolves.toMatchObject({ text: '蜻蜓', blob: undefined })
  expect(update).toHaveBeenCalledOnce()
})
test('a cancelled stream never creates a second request or a gallery entry', async () => {
  const error = new DOMException('cancelled', 'AbortError')
  const data = new ReadableStream({
    start(controller) {
      controller.error(error)
    },
  })
  const post = vi.spyOn(api, 'post').mockResolvedValue({ data })
  await expect(
    requestImageTurn({
      ...props,
      chat: true,
      prompt: 'hello',
      quality: 'medium',
    })
  ).rejects.toMatchObject({ name: 'AbortError' })
  expect(post).toHaveBeenCalledOnce()
  expect(storage.imageHistory).not.toHaveBeenCalled()
})
test('an optional image turn can finish with only text, without a second call', async () => {
  const output = [
    { type: 'message', content: [{ type: 'output_text', text: 'What size?' }] },
  ]
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: `data: ${JSON.stringify({ type: 'response.completed', response: { status: 'completed', output } })}`,
  })
  const response = await requestImageTurn({
    ...props,
    chat: true,
    prompt: 'about a portrait',
    quality: 'medium',
  })
  expect(response.text).toBe('What size?')
  expect(response.blob).toBeUndefined()
  expect(post).toHaveBeenCalledOnce()
})
